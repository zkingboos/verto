package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agentrpc"
	"gopkg.in/yaml.v3"
)

// rbacHint is added when the cluster refuses one of the calls below.
const rbacHint = "the agent's service account needs the rules in deploy/agent-rbac.yaml"

// liveObject is the part of a Kubernetes object the ownership checks read.
type liveObject struct {
	Exists         bool
	Labels         map[string]string
	Annotations    map[string]string
	Hosts          []string // Ingress rule hosts (non-empty, lowercased)
	HasHostless    bool     // Ingress has a rule with an empty host (catch-all)
	DefaultBackend bool     // Ingress has spec.defaultBackend set
	Namespace      string
	Name           string
}

type rawObject struct {
	Metadata struct {
		Name        string            `json:"name"`
		Namespace   string            `json:"namespace"`
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		DefaultBackend map[string]any `json:"defaultBackend"`
		Rules          []struct {
			Host string `json:"host"`
		} `json:"rules"`
		Routes []struct {
			Match string `json:"match"`
		} `json:"routes"`
	} `json:"spec"`
}

func (r rawObject) live() liveObject {
	o := liveObject{
		Exists:         true,
		Labels:         r.Metadata.Labels,
		Annotations:    r.Metadata.Annotations,
		DefaultBackend: r.Spec.DefaultBackend != nil,
		Namespace:      r.Metadata.Namespace,
		Name:           r.Metadata.Name,
	}
	for _, rule := range r.Spec.Rules {
		h := normalizeHost(rule.Host)
		if h == "" {
			o.HasHostless = true
		} else {
			o.Hosts = append(o.Hosts, h)
		}
	}
	return o
}

func normalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// ownedBy reports whether the object carries this environment's label.
func (o liveObject) ownedBy(envID string) bool { return o.Labels[access.EnvLabel] == envID }

// proxyAccess wires Traefik for one environment: that environment's
// forwardAuth Middleware and the annotation that attaches it to the
// environment's Ingress.
//
// Ownership: namespaces are free text and Ingress names are derived from app
// and environment names, so neither identifies an environment. Every object
// is checked against the environment id in the command; an Ingress or
// Middleware that is not labeled for exactly that environment is refused, not
// adopted and not deleted.
//
// Enabling applies the Middleware before the annotation and disabling removes
// the annotation before the Middleware, so the Ingress never references a
// Middleware that does not exist (Traefik answers 404 for such a router).
func (a *Agent) proxyAccess(ctx context.Context, p agentrpc.ProxyAccessPayload) (agentrpc.ProxyAccessResult, error) {
	if !access.ValidName(p.Namespace) || !access.ValidName(p.Ingress) || !access.ValidEnvID(p.EnvironmentID) {
		return agentrpc.ProxyAccessResult{}, errors.New("invalid namespace, ingress name or environment id")
	}
	var manifest string
	if p.Enabled {
		var err error
		if _, err = access.VerifyAddress(strings.TrimSuffix(p.VerifyAddress, access.VerifyPath)); err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
		if manifest, err = access.BuildMiddleware(p.Namespace, p.EnvironmentID, p.VerifyAddress, p.ForceHTTPS); err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
		if len(p.Hosts) == 0 {
			return agentrpc.ProxyAccessResult{}, errors.New("no hostnames to protect")
		}
	}
	if a.cfg.DryRun {
		return agentrpc.ProxyAccessResult{Applied: true, Detail: "dry run"}, nil
	}
	// Enabling needs Traefik's CRD; disabling must still clean up without it.
	if p.Enabled {
		if out, err := a.kubectl(ctx, "get", "crd", access.MiddlewareCRD, "-o", "name").CombinedOutput(); err != nil {
			if strings.Contains(string(out), "NotFound") {
				return agentrpc.ProxyAccessResult{}, errors.New("Traefik's Middleware CRD (traefik.io) is not installed on this cluster; Verto only automates Traefik, use the manual snippet for other proxies")
			}
			return agentrpc.ProxyAccessResult{}, kubectlErr("check Traefik CRD", out, err)
		}
	}

	ing, err := a.getObject(ctx, "ingress", p.Namespace, p.Ingress)
	if err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	if ing.Exists && !ing.ownedBy(p.EnvironmentID) {
		return agentrpc.ProxyAccessResult{}, ownershipError("ingress", p.Namespace, p.Ingress, ing)
	}
	mwName := access.MiddlewareName(p.EnvironmentID)
	mw, err := a.getObject(ctx, access.MiddlewareCRD, p.Namespace, mwName)
	if err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	if mw.Exists && !mw.ownedBy(p.EnvironmentID) && p.Enabled {
		return agentrpc.ProxyAccessResult{}, ownershipError("middleware", p.Namespace, mwName, mw)
	}

	ref := access.MiddlewareRef(p.Namespace, p.EnvironmentID)
	if p.Enabled {
		// A second router for the same host would serve the app without the
		// check, so refuse before changing anything.
		if err := a.competingRouters(ctx, p); err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
		if !ing.Exists {
			return agentrpc.ProxyAccessResult{Detail: "no ingress yet; the next deploy creates it protected"}, nil
		}
		if err := a.applyManifest(ctx, p.Namespace, manifest); err != nil {
			return agentrpc.ProxyAccessResult{}, withHint("apply Middleware", err)
		}
		if err := a.setIngressMiddleware(ctx, p.Namespace, p.Ingress, ing, ref, true); err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
		return agentrpc.ProxyAccessResult{Applied: true}, nil
	}

	if ing.Exists {
		if err := a.setIngressMiddleware(ctx, p.Namespace, p.Ingress, ing, ref, false); err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
	}
	if mw.Exists && mw.ownedBy(p.EnvironmentID) {
		if out, err := a.kubectl(ctx, "delete", access.MiddlewareCRD, mwName, "-n", p.Namespace, "--ignore-not-found").CombinedOutput(); err != nil {
			return agentrpc.ProxyAccessResult{}, withHint("delete Middleware", kubectlErr("delete middleware", out, err))
		}
	}
	return agentrpc.ProxyAccessResult{Applied: ing.Exists}, nil
}

func ownershipError(kind, ns, name string, o liveObject) error {
	if o.Labels[access.EnvLabel] == "" {
		return fmt.Errorf("%s %s/%s exists but is not labeled for this environment (created before ownership labels, or by someone else); deploy the environment once to adopt it, or wire the proxy manually", kind, ns, name)
	}
	return fmt.Errorf("%s %s/%s belongs to another environment; refusing to touch it (two environments share this namespace and name)", kind, ns, name)
}

// getObject reads one namespaced object; a missing one is not an error. A
// missing resource type (Traefik not installed) reads as "does not exist".
func (a *Agent) getObject(ctx context.Context, resource, ns, name string) (liveObject, error) {
	out, err := a.kubectl(ctx, "get", resource, name, "-n", ns, "--ignore-not-found", "-o", "json").CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "doesn't have a resource type") {
			return liveObject{}, nil
		}
		return liveObject{}, withHint("read "+resource, kubectlErr("get "+resource, out, err))
	}
	if strings.TrimSpace(string(out)) == "" {
		return liveObject{}, nil
	}
	var raw rawObject
	if err := json.Unmarshal(out, &raw); err != nil {
		return liveObject{}, fmt.Errorf("parse %s %s/%s: %w", resource, ns, name, err)
	}
	return raw.live(), nil
}

// competingRouters fails when another Ingress (not protected by a Verto
// Access Middleware) or a Traefik IngressRoute also serves one of the hosts.
// Such a router would answer without asking Verto. It also flags catch-all
// routers (hostless Ingress rules, defaultBackend, matching wildcard hosts,
// HostRegexp, and hostless IngressRoute branches) because Traefik can route
// requests for the target host to them by rule priority.
func (a *Agent) competingRouters(ctx context.Context, p agentrpc.ProxyAccessPayload) error {
	hosts := map[string]bool{}
	for _, h := range p.Hosts {
		if n := normalizeHost(h); n != "" {
			hosts[n] = true
		}
	}
	seen := map[string]bool{}
	var found []string
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			found = append(found, s)
		}
	}
	out, err := a.kubectl(ctx, "get", "ingress", "-A", "-o", "json").CombinedOutput()
	if err != nil {
		return withHint("scan ingresses", kubectlErr("list ingresses", out, err))
	}
	var list struct {
		Items []rawObject `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return fmt.Errorf("parse ingress list: %w", err)
	}
	for _, it := range list.Items {
		o := it.live()
		if o.Namespace == p.Namespace && o.Name == p.Ingress {
			continue
		}
		if o.Labels[access.ManagedByLabel] == access.ManagedByValue && o.Labels[access.EnvLabel] != "" &&
			protectedByVerto(o) {
			continue // another environment's own, protected, Ingress
		}
		if o.DefaultBackend {
			add(fmt.Sprintf("ingress %s/%s (defaultBackend)", o.Namespace, o.Name))
		}
		if o.HasHostless {
			add(fmt.Sprintf("ingress %s/%s (catch-all)", o.Namespace, o.Name))
		}
		for _, h := range o.Hosts {
			for target := range hosts {
				if ingressHostMatches(h, target) {
					add(fmt.Sprintf("ingress %s/%s (%s)", o.Namespace, o.Name, h))
				}
			}
		}
	}
	irOut, err := a.kubectl(ctx, "get", "ingressroutes.traefik.io", "-A", "-o", "json").CombinedOutput()
	switch {
	case err == nil:
		var routes struct {
			Items []rawObject `json:"items"`
		}
		if err := json.Unmarshal(irOut, &routes); err != nil {
			return fmt.Errorf("parse ingressroute list: %w", err)
		}
		for _, it := range routes.Items {
			for _, r := range it.Spec.Routes {
				expr, err := parseTraefikRule(r.Match)
				if err != nil {
					add(fmt.Sprintf("ingressroute %s/%s (unparsed rule)", it.Metadata.Namespace, it.Metadata.Name))
					continue
				}
				for h := range hosts {
					switch evalTraefikRule(expr, h) {
					case ruleMatchHost:
						add(fmt.Sprintf("ingressroute %s/%s (%s)", it.Metadata.Namespace, it.Metadata.Name, h))
					case ruleUnknown:
						add(fmt.Sprintf("ingressroute %s/%s (catch-all)", it.Metadata.Namespace, it.Metadata.Name))
					}
				}
			}
		}
	case strings.Contains(string(irOut), "doesn't have a resource type"):
	default:
		return withHint("scan ingressroutes", kubectlErr("list ingressroutes", irOut, err))
	}
	if len(found) > 0 {
		sort.Strings(found)
		return fmt.Errorf("another router also serves this environment's hostname and would bypass Verto Access: %s; remove it or wire the proxy manually", strings.Join(found, ", "))
	}
	return nil
}

// ingressHostMatches reports whether an Ingress rule host pattern covers
// target. Exact matches and leading wildcard patterns (*.suffix) are matched
// conservatively.
func ingressHostMatches(pattern, target string) bool {
	if pattern == "" || pattern == target {
		return true
	}
	if suffix, ok := strings.CutPrefix(pattern, "*."); ok && suffix != "" {
		return strings.HasSuffix(target, "."+suffix)
	}
	return false
}

// ruleMatch is a 3-valued result for whether a Traefik IngressRoute rule
// matches a given normalized target host.
type ruleMatch uint8

const (
	ruleNoMatch ruleMatch = iota
	ruleMatchHost
	ruleUnknown
)

type ruleTokKind uint8

const (
	tokEOF ruleTokKind = iota
	tokIdent
	tokString
	tokLParen
	tokRParen
	tokComma
	tokNot
	tokAnd
	tokOr
)

type ruleTok struct {
	kind ruleTokKind
	val  string
}

func lexTraefikRule(s string) ([]ruleTok, error) {
	var toks []ruleTok
	for i := 0; i < len(s); {
		c := s[i]
		switch c {
		case ' ', '\t', '\n', '\r':
			i++
		case '(':
			toks = append(toks, ruleTok{kind: tokLParen})
			i++
		case ')':
			toks = append(toks, ruleTok{kind: tokRParen})
			i++
		case ',':
			toks = append(toks, ruleTok{kind: tokComma})
			i++
		case '!':
			toks = append(toks, ruleTok{kind: tokNot})
			i++
		case '&':
			if i+1 >= len(s) || s[i+1] != '&' {
				return nil, fmt.Errorf("unexpected '&' at %d", i)
			}
			toks = append(toks, ruleTok{kind: tokAnd})
			i += 2
		case '|':
			if i+1 >= len(s) || s[i+1] != '|' {
				return nil, fmt.Errorf("unexpected '|' at %d", i)
			}
			toks = append(toks, ruleTok{kind: tokOr})
			i += 2
		case '`':
			end := strings.IndexByte(s[i+1:], '`')
			if end < 0 {
				return nil, fmt.Errorf("unterminated backtick string at %d", i)
			}
			toks = append(toks, ruleTok{kind: tokString, val: s[i+1 : i+1+end]})
			i += end + 2
		case '"':
			start := i
			i++
			closed := false
			for i < len(s) {
				if s[i] == '\\' {
					i += 2
					continue
				}
				if s[i] == '"' {
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated double-quoted string at %d", start)
			}
			val, err := strconv.Unquote(s[start:i])
			if err != nil {
				return nil, fmt.Errorf("invalid double-quoted string at %d: %w", start, err)
			}
			toks = append(toks, ruleTok{kind: tokString, val: val})
		case '\'':
			start := i
			i++
			var b strings.Builder
			closed := false
			for i < len(s) {
				if s[i] == '\\' {
					if i+1 >= len(s) {
						return nil, fmt.Errorf("unterminated escape in single-quoted string at %d", start)
					}
					next := s[i+1]
					switch next {
					case '\'', '\\', '"':
						b.WriteByte(next)
					default:
						return nil, fmt.Errorf("unsupported escape in single-quoted string at %d", i)
					}
					i += 2
					continue
				}
				if s[i] == '\'' {
					i++
					closed = true
					break
				}
				b.WriteByte(s[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated single-quoted string at %d", start)
			}
			toks = append(toks, ruleTok{kind: tokString, val: b.String()})
		default:
			if isRuleIdentStart(c) {
				start := i
				i++
				for i < len(s) && isRuleIdentPart(s[i]) {
					i++
				}
				toks = append(toks, ruleTok{kind: tokIdent, val: s[start:i]})
				continue
			}
			return nil, fmt.Errorf("unexpected character %q at %d", c, i)
		}
	}
	toks = append(toks, ruleTok{kind: tokEOF})
	return toks, nil
}

func isRuleIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isRuleIdentPart(c byte) bool {
	return isRuleIdentStart(c) || (c >= '0' && c <= '9')
}

type ruleNodeKind uint8

const (
	nodeMatcher ruleNodeKind = iota
	nodeNot
	nodeAnd
	nodeOr
)

type ruleNode struct {
	kind  ruleNodeKind
	name  string
	args  []string
	left  *ruleNode
	right *ruleNode
}

type ruleParser struct {
	toks []ruleTok
	pos  int
}

func (p *ruleParser) peek() ruleTok {
	if p.pos >= len(p.toks) {
		return ruleTok{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *ruleParser) next() ruleTok {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

// parseTraefikRule parses a Traefik IngressRoute boolean matcher expression.
func parseTraefikRule(s string) (*ruleNode, error) {
	if strings.TrimSpace(s) == "" {
		return nil, errors.New("empty rule")
	}
	toks, err := lexTraefikRule(s)
	if err != nil {
		return nil, err
	}
	p := &ruleParser{toks: toks}
	node, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("unexpected trailing token %q", p.peek().val)
	}
	return node, nil
}

func (p *ruleParser) parseOr() (*ruleNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &ruleNode{kind: nodeOr, left: left, right: right}
	}
	return left, nil
}

func (p *ruleParser) parseAnd() (*ruleNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &ruleNode{kind: nodeAnd, left: left, right: right}
	}
	return left, nil
}

func (p *ruleParser) parseUnary() (*ruleNode, error) {
	switch p.peek().kind {
	case tokNot:
		p.next()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ruleNode{kind: nodeNot, left: operand}, nil
	case tokLParen:
		p.next()
		expr, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.next().kind != tokRParen {
			return nil, errors.New("missing closing parenthesis")
		}
		return expr, nil
	case tokIdent:
		return p.parseMatcher()
	default:
		return nil, fmt.Errorf("unexpected token in rule")
	}
}

func (p *ruleParser) parseMatcher() (*ruleNode, error) {
	name := p.next().val
	if p.next().kind != tokLParen {
		return nil, fmt.Errorf("expected '(' after matcher %q", name)
	}
	var args []string
	if p.peek().kind != tokRParen {
		for {
			t := p.next()
			if t.kind != tokString {
				return nil, fmt.Errorf("expected string argument in matcher %q", name)
			}
			args = append(args, t.val)
			if p.peek().kind == tokComma {
				p.next()
				continue
			}
			break
		}
	}
	if p.next().kind != tokRParen {
		return nil, fmt.Errorf("expected ')' to close matcher %q", name)
	}
	return &ruleNode{kind: nodeMatcher, name: name, args: args}, nil
}

// evalTraefikRule evaluates a parsed Traefik rule for a normalized target host
// using Kleene 3-valued logic. Only Host(...) matchers produce definite
// matches or mismatches; HostRegexp, HostHeader, and all other matchers
// evaluate to ruleUnknown so callers fail closed.
func evalTraefikRule(n *ruleNode, target string) ruleMatch {
	if n == nil {
		return ruleUnknown
	}
	switch n.kind {
	case nodeNot:
		switch evalTraefikRule(n.left, target) {
		case ruleMatchHost:
			return ruleNoMatch
		case ruleNoMatch:
			return ruleMatchHost
		default:
			return ruleUnknown
		}
	case nodeAnd:
		a := evalTraefikRule(n.left, target)
		b := evalTraefikRule(n.right, target)
		if a == ruleNoMatch || b == ruleNoMatch {
			return ruleNoMatch
		}
		if a == ruleMatchHost && b == ruleMatchHost {
			return ruleMatchHost
		}
		return ruleUnknown
	case nodeOr:
		a := evalTraefikRule(n.left, target)
		b := evalTraefikRule(n.right, target)
		if a == ruleMatchHost || b == ruleMatchHost {
			return ruleMatchHost
		}
		if a == ruleNoMatch && b == ruleNoMatch {
			return ruleNoMatch
		}
		return ruleUnknown
	case nodeMatcher:
		if !strings.EqualFold(n.name, "host") || len(n.args) == 0 {
			return ruleUnknown
		}
		hasUnknown := false
		for _, arg := range n.args {
			h := normalizeHost(arg)
			if h == "" {
				hasUnknown = true
				continue
			}
			if h == target {
				return ruleMatchHost
			}
		}
		if hasUnknown {
			return ruleUnknown
		}
		return ruleNoMatch
	default:
		return ruleUnknown
	}
}

func protectedByVerto(o liveObject) bool {
	for _, m := range strings.Split(o.Annotations[access.MiddlewaresAnnotation], ",") {
		if access.IsVertoMiddlewareRef(strings.TrimSpace(m), o.Namespace) {
			return true
		}
	}
	return false
}

func (a *Agent) setIngressMiddleware(ctx context.Context, ns, name string, cur liveObject, ref string, present bool) error {
	next := access.SetMiddleware(cur.Annotations[access.MiddlewaresAnnotation], ref, present)
	arg := access.MiddlewaresAnnotation + "=" + next
	if next == "" {
		arg = access.MiddlewaresAnnotation + "-"
	}
	if out, err := a.kubectl(ctx, "annotate", "ingress", name, "-n", ns, "--overwrite", arg).CombinedOutput(); err != nil {
		return withHint("annotate Ingress", kubectlErr("annotate ingress", out, err))
	}
	return nil
}

// prepareManifest guards the Ingress and Middleware Verto generates before a
// deploy applies them. It refuses to overwrite a live object that belongs to
// another environment (a colliding namespace would otherwise let one
// workspace replace another's Ingress, and its protection), and it keeps the
// middlewares other parties put on the live Ingress when the manifest adds
// Verto's own.
func (a *Agent) prepareManifest(ctx context.Context, jobNS, content string) (string, error) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil || doc == nil {
		return content, nil // not ours to judge; kubectl reports syntax errors
	}
	kind, _ := doc["kind"].(string)
	meta, _ := doc["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)
	envID, _ := labels[access.EnvLabel].(string)
	if (kind != "Ingress" && kind != "Middleware") || envID == "" || a.cfg.DryRun {
		return content, nil
	}
	name, _ := meta["name"].(string)
	ns, _ := meta["namespace"].(string)
	if ns == "" {
		ns = jobNS
	}
	if !access.ValidName(name) || !access.ValidName(ns) || !access.ValidEnvID(envID) {
		return "", fmt.Errorf("invalid %s identity in manifest", kind)
	}
	resource := "ingress"
	if kind == "Middleware" {
		resource = access.MiddlewareCRD
	}
	live, err := a.getObject(ctx, resource, ns, name)
	if err != nil {
		return "", err
	}
	if !live.Exists {
		return content, nil
	}
	if owner := live.Labels[access.EnvLabel]; owner != "" && owner != envID {
		return "", ownershipError(strings.ToLower(kind), ns, name, live)
	}
	if kind != "Ingress" {
		return content, nil
	}
	annotations, _ := meta["annotations"].(map[string]any)
	ours, _ := annotations[access.MiddlewaresAnnotation].(string)
	if ours == "" {
		// After switching from auto to public or manual mode, the manifest
		// omits router.middlewares. kubectl apply's 3-way merge against
		// last-applied-configuration would delete it and wipe any user or
		// manual middlewares on the live Ingress, so preserve non-Verto refs.
		kept := access.SetMiddleware(live.Annotations[access.MiddlewaresAnnotation], access.MiddlewareRef(ns, envID), false)
		if kept == "" {
			return content, nil
		}
		if annotations == nil {
			annotations = map[string]any{}
			meta["annotations"] = annotations
		}
		annotations[access.MiddlewaresAnnotation] = kept
	} else {
		annotations[access.MiddlewaresAnnotation] = access.SetMiddleware(live.Annotations[access.MiddlewaresAnnotation], ours, true)
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("marshal ingress: %w", err)
	}
	return string(out), nil
}

func kubectlErr(what string, out []byte, err error) error {
	return fmt.Errorf("%s: %w: %s", what, err, strings.TrimSpace(string(out)))
}

func withHint(what string, err error) error {
	if strings.Contains(strings.ToLower(err.Error()), "forbidden") {
		return fmt.Errorf("%s was refused by the cluster (%s): %w", what, rbacHint, err)
	}
	return err
}
