package sealedsecrets

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrUnsafeInsert means a new key cannot be added to the file without
// guessing: the caller should ask for another file or show the sealed value.
var ErrUnsafeInsert = errors.New("cannot add the key to this file safely")

func unsafeInsert(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsafeInsert, fmt.Sprintf(format, args...))
}

// entryLine is one `key: value` line of a block mapping (YAML) or object
// (pretty-printed JSON).
type entryLine struct {
	json     bool
	indent   string
	key      string
	keyQuote string // "", `"` or `'` around the key
	sep      string // text between the key (and its quote) and the value quote
	quote    string // quote around the value
	comma    bool   // JSON: a comma follows the value
	start    int    // offset of the line start
	end      int    // offset of the newline (or EOF): the line, CR included, is [start,end)
	valEnd   int    // offset just after the closing value quote
}

var (
	yamlEntry    = regexp.MustCompile(`^([ \t]+)(["']?)([A-Za-z0-9._-]+)(["']?)(:[ \t]+)(["']?)([A-Za-z0-9+/=]+)(["']?)([ \t]*(?:#.*)?)$`)
	jsonEntry    = regexp.MustCompile(`^([ \t]+)(")([A-Za-z0-9._-]+)(")([ \t]*:[ \t]*)(")([A-Za-z0-9+/=]+)(")([ \t]*,?[ \t]*)$`)
	yamlParentRe = regexp.MustCompile(`^[ \t]*encryptedData[ \t]*:[ \t]*(?:#.*)?$`)
	jsonParentRe = regexp.MustCompile(`^[ \t]*"encryptedData"[ \t]*:[ \t]*\{[ \t]*$`)
)

// parseEntry recognises a single-line entry between lineStart and lineEnd
// using the parent mapping's format (JSON object vs YAML block mapping).
func parseEntry(content []byte, lineStart, lineEnd int, wantJSON bool) (entryLine, string, bool) {
	raw := content[lineStart:lineEnd]
	line := string(bytes.TrimSuffix(raw, []byte{'\r'}))
	var m []string
	if wantJSON {
		m = jsonEntry.FindStringSubmatch(line)
		if m == nil {
			return entryLine{}, "", false
		}
	} else {
		m = yamlEntry.FindStringSubmatch(line)
		if m == nil {
			return entryLine{}, "", false
		}
		// quotes must pair up: "k": "v", 'k': 'v', k: v, never half quoted
		if m[2] != m[4] || m[6] != m[8] {
			return entryLine{}, "", false
		}
	}
	e := entryLine{
		json: wantJSON, indent: m[1], keyQuote: m[2], key: m[3], sep: m[5], quote: m[6],
		comma: wantJSON && strings.Contains(m[9], ","), start: lineStart, end: lineEnd,
	}
	e.valEnd = lineStart + len(m[1]+m[2]+m[3]+m[4]+m[5]+m[6]+m[7]+m[8])
	return e, m[7], true
}

// lineBounds returns the start and end (before the newline) of the line
// containing offset.
func lineBounds(content []byte, offset int) (int, int) {
	start := bytes.LastIndexByte(content[:offset], '\n') + 1
	end := len(content)
	if i := bytes.IndexByte(content[offset:], '\n'); i >= 0 {
		end = offset + i
	}
	return start, end
}

func isBlank(b []byte) bool { return len(bytes.TrimSpace(b)) == 0 }

func indentOf(b []byte) string {
	i := 0
	for i < len(b) && (b[i] == ' ' || b[i] == '\t') {
		i++
	}
	return string(b[:i])
}

type sibling struct {
	e   entryLine
	val string
}

// siblings collects the run of entry lines with the anchor's indentation
// around it, in file order. For YAML, blank lines and `#` comment lines inside
// the mapping are skipped so duplicate-key detection sees siblings separated
// by comments.
func siblings(content []byte, anchor entryLine, value string) []sibling {
	var before, after []sibling
	skipIgnored := func(s, e int) bool {
		if anchor.json {
			return false
		}
		trim := bytes.TrimSpace(bytes.TrimSuffix(content[s:e], []byte{'\r'}))
		return len(trim) == 0 || trim[0] == '#'
	}
	for pos := anchor.start; pos > 0; {
		e := pos - 1
		s := bytes.LastIndexByte(content[:e], '\n') + 1
		pos = s
		if skipIgnored(s, e) {
			continue
		}
		ent, v, ok := parseEntry(content, s, e, anchor.json)
		if !ok || ent.indent != anchor.indent {
			break
		}
		before = append(before, sibling{ent, v})
	}
	for pos := anchor.end + 1; pos < len(content); {
		_, e := lineBounds(content, pos)
		if skipIgnored(pos, e) {
			pos = e + 1
			continue
		}
		ent, v, ok := parseEntry(content, pos, e, anchor.json)
		pos = e + 1
		if !ok || ent.indent != anchor.indent {
			break
		}
		after = append(after, sibling{ent, v})
	}
	run := make([]sibling, 0, len(before)+1+len(after))
	for i := len(before) - 1; i >= 0; i-- {
		run = append(run, before[i])
	}
	run = append(run, sibling{anchor, value})
	return append(run, after...)
}

// InsertKeyNextTo adds `key: ciphertext` to the encryptedData mapping that
// contains the existing entry whose value starts at anchorOffset. It only
// acts when that is unambiguous:
//
//   - the anchor is a single-line `key: value` entry (YAML block style, or
//     pretty-printed JSON) whose parent line is `encryptedData:`, so a
//     ciphertext copied into a values file or a template is never mistaken
//     for a manifest;
//   - the neighbouring entries share its indentation and style.
//
// The new line copies the anchor's indentation, quoting, separator and line
// ending, and is placed alphabetically among the siblings when they are
// sorted (as kubeseal writes them), otherwise after the last one. Every other
// byte of the file is preserved.
func InsertKeyNextTo(content []byte, anchorOffset int, anchorCT, key, ciphertext string) ([]byte, error) {
	if anchorOffset < 0 || anchorOffset+len(anchorCT) > len(content) || string(content[anchorOffset:anchorOffset+len(anchorCT)]) != anchorCT {
		return nil, unsafeInsert("the existing entry moved")
	}
	if err := ValidateKeyName(key); err != nil {
		return nil, err
	}
	ls, le := lineBounds(content, anchorOffset)
	anchorIndent := indentOf(bytes.TrimSuffix(content[ls:le], []byte{'\r'}))

	// The parent must be `encryptedData:` (YAML) or `"encryptedData": {` (JSON):
	// walk up to the first line that is less indented, skipping blank lines and
	// comments. Determine JSON vs YAML from the parent so double-quoted YAML
	// entries are never misclassified as JSON.
	parentOK := false
	isJSON := false
	for pos := ls; pos > 0; {
		prevEnd := pos - 1
		prevStart := bytes.LastIndexByte(content[:prevEnd], '\n') + 1
		line := bytes.TrimSuffix(content[prevStart:prevEnd], []byte{'\r'})
		pos = prevStart
		trim := bytes.TrimSpace(line)
		if len(trim) == 0 || trim[0] == '#' {
			continue
		}
		if len(indentOf(line)) < len(anchorIndent) {
			if jsonParentRe.Match(line) {
				parentOK = true
				isJSON = true
			} else if yamlParentRe.Match(line) {
				parentOK = true
				isJSON = false
			}
			break
		}
	}
	if !parentOK {
		return nil, unsafeInsert("the entry is not under an encryptedData mapping")
	}

	anchor, value, ok := parseEntry(content, ls, le, isJSON)
	if !ok || value != anchorCT {
		return nil, unsafeInsert("the existing entry is not a single-line key/value pair")
	}

	run := siblings(content, anchor, value)
	for _, s := range run {
		if s.e.key == key {
			return nil, unsafeInsert("key %q is already in the file", key)
		}
		if s.e.json != anchor.json {
			return nil, unsafeInsert("mixed entry styles")
		}
	}
	last := run[len(run)-1].e
	// The line after the run must not continue the last value.
	if last.end < len(content) {
		ns := last.end + 1
		if ns < len(content) {
			_, ne := lineBounds(content, ns)
			next := content[ns:ne]
			if !isBlank(next) && len(indentOf(next)) > len(anchor.indent) {
				return nil, unsafeInsert("the entry continues on the next line")
			}
		}
	}

	nl := "\n"
	if le > ls && content[le-1] == '\r' {
		nl = "\r\n"
	}
	newKey := anchor.keyQuote + key + anchor.keyQuote
	if anchor.keyQuote == "" && needsYAMLQuoting(key) {
		newKey = `"` + key + `"`
	}
	entry := func(comma bool) string {
		s := anchor.indent + newKey + anchor.sep + anchor.quote + ciphertext + anchor.quote
		if comma {
			s += ","
		}
		return s
	}

	// Sorted siblings: insert in order; anything else: after the last.
	at := len(run)
	if sort.SliceIsSorted(run, func(i, j int) bool { return run[i].e.key < run[j].e.key }) {
		for i, s := range run {
			if s.e.key > key {
				at = i
				break
			}
		}
	}

	var out bytes.Buffer
	if at < len(run) { // before an existing entry: the new one is never last
		target := run[at].e
		out.Write(content[:target.start])
		out.WriteString(entry(anchor.json))
		out.WriteString(nl)
		out.Write(content[target.start:])
		return out.Bytes(), nil
	}
	// After the last entry.
	if anchor.json {
		if last.end >= len(content) {
			return nil, unsafeInsert("the JSON object is not closed")
		}
		out.Write(content[:last.valEnd])
		if !last.comma {
			out.WriteByte(',')
		}
		out.Write(content[last.valEnd : last.end+1])
		out.WriteString(entry(last.comma))
		out.WriteString(nl)
		out.Write(content[last.end+1:])
		return out.Bytes(), nil
	}
	if last.end >= len(content) { // no newline at the end of the file
		out.Write(content)
		out.WriteString(nl)
		out.WriteString(entry(false))
		return out.Bytes(), nil
	}
	out.Write(content[:last.end+1])
	out.WriteString(entry(false))
	out.WriteString(nl)
	out.Write(content[last.end+1:])
	return out.Bytes(), nil
}

var yamlSpecial = regexp.MustCompile(`^(?i:true|false|null|yes|no|on|off|y|n|~|\.inf|-\.inf|\+\.inf|\.nan)$|^[-+]?(\d[\d_]*)?\.?\d+([eE][-+]?\d+)?$|^0[xo][0-9a-fA-F]+$`)

// needsYAMLQuoting reports keys a YAML parser would not read as strings.
func needsYAMLQuoting(key string) bool { return yamlSpecial.MatchString(key) }

// InsertKeyIntoSealedSecret adds a key to the SealedSecret named name (in
// namespace, when the document states one) of a multi-document YAML file the
// operator picked, when none of its existing ciphertexts were found to anchor
// on. The file must parse as YAML and the document must have a block-style
// spec.encryptedData mapping with at least one single-line entry.
func InsertKeyIntoSealedSecret(content []byte, name, namespace, key, ciphertext string) ([]byte, error) {
	dec := yaml.NewDecoder(bytes.NewReader(content))
	var found *yaml.Node
	matches := 0
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, unsafeInsert("the file is not plain YAML (%v)", err)
		}
		root := &doc
		if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
			root = root.Content[0]
		}
		if root.Kind != yaml.MappingNode {
			continue
		}
		if scalarAt(root, "kind") != "SealedSecret" {
			continue
		}
		meta := mapAt(root, "metadata")
		if meta == nil || scalarAt(meta, "name") != name {
			continue
		}
		if ns := scalarAt(meta, "namespace"); ns != "" && namespace != "" && ns != namespace {
			continue
		}
		spec := mapAt(root, "spec")
		if spec == nil {
			continue
		}
		enc := mapAt(spec, "encryptedData")
		if enc == nil {
			continue
		}
		matches++
		found = enc
	}
	if matches == 0 {
		return nil, unsafeInsert("no SealedSecret %q with encryptedData in this file", name)
	}
	if matches > 1 {
		return nil, unsafeInsert("%d SealedSecrets named %q in this file", matches, name)
	}
	if found.Style&yaml.FlowStyle != 0 || len(found.Content) < 2 {
		return nil, unsafeInsert("encryptedData is empty or written in flow style")
	}
	v := found.Content[len(found.Content)-1]
	if v.Kind != yaml.ScalarNode || v.Value == "" {
		return nil, unsafeInsert("the last entry is not a plain value")
	}
	// Locate the value's bytes: line/column are 1-based; quoted scalars start
	// at the quote.
	off := offsetOf(content, v.Line, v.Column)
	if off < 0 {
		return nil, unsafeInsert("cannot locate the last entry")
	}
	if off < len(content) && (content[off] == '"' || content[off] == '\'') {
		off++
	}
	return InsertKeyNextTo(content, off, v.Value, key, ciphertext)
}

func scalarAt(m *yaml.Node, key string) string {
	if n := valueAt(m, key); n != nil && n.Kind == yaml.ScalarNode {
		return n.Value
	}
	return ""
}

func mapAt(m *yaml.Node, key string) *yaml.Node {
	if n := valueAt(m, key); n != nil && n.Kind == yaml.MappingNode {
		return n
	}
	return nil
}

func valueAt(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// offsetOf converts a 1-based line and column (yaml.v3 counts runes) to a
// byte offset, or -1.
func offsetOf(content []byte, line, col int) int {
	pos := 0
	for l := 1; l < line; l++ {
		i := bytes.IndexByte(content[pos:], '\n')
		if i < 0 {
			return -1
		}
		pos += i + 1
	}
	rest := content[pos:]
	if i := bytes.IndexByte(rest, '\n'); i >= 0 {
		rest = rest[:i]
	}
	runes := 0
	for i := range string(rest) {
		if runes == col-1 {
			return pos + i
		}
		runes++
	}
	if runes == col-1 {
		return pos + len(rest)
	}
	return -1
}
