package browser

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const maxRedisValueBytes = 4096

// RedisKey is one entry of a SCAN result.
type RedisKey struct {
	Key  string
	Type string
	TTL  string
}

// RedisEntry is one field/value row of a Redis value.
type RedisEntry struct {
	Field string
	Value string
}

// RedisValue is the rendered value of one Redis key.
type RedisValue struct {
	Key     string
	Type    string
	TTL     string
	Entries []RedisEntry
}

func redisClient(rawURL string) (*redis.Client, error) {
	opt, err := redis.ParseURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid redis url: %w", err)
	}
	return redis.NewClient(opt), nil
}

func formatTTL(d time.Duration) string {
	if d < 0 {
		return "no expiry"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

func scanTTL(ctx context.Context, c *redis.Client, key string) (string, error) {
	d, err := c.TTL(ctx, key).Result()
	if err != nil {
		return "", err
	}
	return formatTTL(d), nil
}

func scanType(ctx context.Context, c *redis.Client, key string) (string, error) {
	return c.Type(ctx, key).Result()
}

// RedisScan returns up to count keys matching match from cursor, with their
// type and TTL, using the environment's ACL user (which restricts patterns).
func RedisScan(ctx context.Context, rawURL, match string, cursor uint64, count int64) ([]RedisKey, uint64, error) {
	c, err := redisClient(rawURL)
	if err != nil {
		return nil, 0, err
	}
	defer c.Close()
	if match == "" {
		match = "*"
	}
	if count <= 0 || count > 200 {
		count = 100
	}
	keys, next, err := c.Scan(ctx, cursor, match, count).Result()
	if err != nil {
		return nil, 0, err
	}
	sort.Strings(keys)
	out := make([]RedisKey, 0, len(keys))
	for _, k := range keys {
		typ, err := scanType(ctx, c, k)
		if err != nil {
			return nil, 0, err
		}
		ttl, err := scanTTL(ctx, c, k)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, RedisKey{Key: k, Type: typ, TTL: ttl})
	}
	return out, next, nil
}

func truncateValue(s string) string {
	if len(s) > maxRedisValueBytes {
		return s[:maxRedisValueBytes] + "… (truncated)"
	}
	return s
}

// RedisGet reads one key's value according to its type.
func RedisGet(ctx context.Context, rawURL, key string) (RedisValue, error) {
	c, err := redisClient(rawURL)
	if err != nil {
		return RedisValue{}, err
	}
	defer c.Close()
	typ, err := scanType(ctx, c, key)
	if err != nil {
		return RedisValue{}, err
	}
	ttl, err := scanTTL(ctx, c, key)
	if err != nil {
		return RedisValue{}, err
	}
	out := RedisValue{Key: key, Type: typ, TTL: ttl}
	switch typ {
	case "none":
		return out, fmt.Errorf("key %q does not exist", key)
	case "string":
		v, err := c.Get(ctx, key).Result()
		if err != nil {
			return RedisValue{}, err
		}
		out.Entries = []RedisEntry{{Field: "value", Value: truncateValue(v)}}
	case "hash":
		m, err := c.HGetAll(ctx, key).Result()
		if err != nil {
			return RedisValue{}, err
		}
		fields := make([]string, 0, len(m))
		for f := range m {
			fields = append(fields, f)
		}
		sort.Strings(fields)
		for _, f := range fields {
			out.Entries = append(out.Entries, RedisEntry{Field: f, Value: truncateValue(m[f])})
		}
	case "list":
		items, err := c.LRange(ctx, key, 0, 99).Result()
		if err != nil {
			return RedisValue{}, err
		}
		for i, v := range items {
			out.Entries = append(out.Entries, RedisEntry{Field: strconv.Itoa(i), Value: truncateValue(v)})
		}
	case "set":
		members, err := c.SMembers(ctx, key).Result()
		if err != nil {
			return RedisValue{}, err
		}
		sort.Strings(members)
		for _, m := range members {
			out.Entries = append(out.Entries, RedisEntry{Field: m})
		}
	case "zset":
		items, err := c.ZRangeWithScores(ctx, key, 0, 99).Result()
		if err != nil {
			return RedisValue{}, err
		}
		for _, z := range items {
			out.Entries = append(out.Entries, RedisEntry{
				Field: strconv.FormatFloat(z.Score, 'f', -1, 64),
				Value: fmt.Sprint(z.Member),
			})
		}
	case "stream":
		msgs, err := c.XRangeN(ctx, key, "-", "+", 50).Result()
		if err != nil {
			return RedisValue{}, err
		}
		for _, msg := range msgs {
			parts := make([]string, 0, len(msg.Values))
			for k, v := range msg.Values {
				parts = append(parts, fmt.Sprintf("%v=%v", k, v))
			}
			out.Entries = append(out.Entries, RedisEntry{Field: msg.ID, Value: truncateValue(strings.Join(parts, " "))})
		}
	}
	return out, nil
}
