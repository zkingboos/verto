package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The test binary doubles as a tiny kubectl: fakeCluster puts a /bin/sh shim
// named kubectl on PATH that re-executes it with VERTO_FAKE_KUBECTL set.
// Cluster state is one JSON file, so no tool besides sh is needed.
func TestMain(m *testing.M) {
	if os.Getenv("VERTO_FAKE_KUBECTL") == "1" {
		os.Exit(runFakeKubectl(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

type fakeState struct {
	CRD     bool                      `json:"crd"`
	NoIRCRD bool                      `json:"no_ingressroute_crd"`
	Forbid  map[string]bool           `json:"forbid"` // verb -> refuse with "forbidden"
	Objects map[string]map[string]any `json:"objects"`
}

func fakeStatePath() string { return filepath.Join(os.Getenv("FAKE_CLUSTER"), "state.json") }

func loadFake() fakeState {
	st := fakeState{Forbid: map[string]bool{}, Objects: map[string]map[string]any{}}
	if b, err := os.ReadFile(fakeStatePath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Objects == nil {
		st.Objects = map[string]map[string]any{}
	}
	return st
}

func (s fakeState) save() {
	b, _ := json.Marshal(s)
	_ = os.WriteFile(fakeStatePath(), b, 0o644)
}

// kindOf maps a kubectl resource argument to the stored kind.
func kindOf(resource string) string {
	switch resource {
	case "ingress", "ingresses":
		return "ingress"
	case "middlewares.traefik.io":
		return "middleware"
	case "ingressroutes.traefik.io":
		return "ingressroute"
	}
	return resource
}

func runFakeKubectl(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	st := loadFake()
	fail := func(format string, a ...any) int { fmt.Fprintf(stderr, format+"\n", a...); return 1 }
	flag := func(name string) string {
		for i, a := range args {
			if a == name && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	has := func(name string) bool {
		for _, a := range args {
			if a == name {
				return true
			}
		}
		return false
	}
	if len(args) == 0 {
		return fail("no command")
	}
	verb := args[0]
	if st.Forbid[verb] {
		return fail("Error from server (Forbidden): %s is forbidden: User cannot %s", verb, verb)
	}
	ns := flag("-n")
	switch verb {
	case "get":
		res := args[1]
		if res == "crd" {
			if st.CRD {
				fmt.Fprintln(stdout, "customresourcedefinition.apiextensions.k8s.io/middlewares.traefik.io")
				return 0
			}
			return fail(`Error from server (NotFound): customresourcedefinitions "middlewares.traefik.io" not found`)
		}
		kind := kindOf(res)
		if (kind == "middleware" && !st.CRD) || (kind == "ingressroute" && (!st.CRD || st.NoIRCRD)) {
			return fail(`error: the server doesn't have a resource type "%s"`, res)
		}
		if has("-A") {
			items := []any{}
			for _, o := range st.Objects[kind] {
				items = append(items, o)
			}
			b, _ := json.Marshal(map[string]any{"items": items})
			fmt.Fprintln(stdout, string(b))
			return 0
		}
		name := args[2]
		o, ok := st.Objects[kind][ns+"/"+name]
		if !ok {
			if has("--ignore-not-found") {
				return 0
			}
			return fail("Error from server (NotFound): %s %q not found", res, name)
		}
		b, _ := json.Marshal(o)
		fmt.Fprintln(stdout, string(b))
		return 0
	case "annotate":
		obj, ok := st.Objects[kindOf(args[1])][ns+"/"+args[2]].(map[string]any)
		if !ok {
			return fail("not found")
		}
		meta := obj["metadata"].(map[string]any)
		ann, _ := meta["annotations"].(map[string]any)
		if ann == nil {
			ann = map[string]any{}
		}
		arg := args[len(args)-1]
		if strings.HasSuffix(arg, "-") {
			delete(ann, strings.TrimSuffix(arg, "-"))
		} else {
			k, v, _ := strings.Cut(arg, "=")
			ann[k] = v
		}
		meta["annotations"] = ann
		st.save()
		return 0
	case "apply":
		b, _ := io.ReadAll(stdin)
		var doc map[string]any
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return fail("parse: %v", err)
		}
		kind := kindOf(strings.ToLower(fmt.Sprint(doc["kind"])))
		if kind == "middleware" && !st.CRD {
			return fail(`error: no matches for kind "Middleware"`)
		}
		meta := doc["metadata"].(map[string]any)
		key := ns + "/" + fmt.Sprint(meta["name"])
		if st.Objects[kind] == nil {
			st.Objects[kind] = map[string]any{}
		}
		const lastAppliedKey = "kubectl.kubernetes.io/last-applied-configuration"
		// Record the applied manifest before merging, like kubectl apply does.
		appliedJSON, _ := json.Marshal(normalize(doc))
		na, _ := meta["annotations"].(map[string]any)
		if live, ok := st.Objects[kind][key].(map[string]any); ok {
			// Model kubectl's 3-way merge for annotations: keys present in
			// last-applied-configuration and omitted from the new manifest are
			// deleted; all other live keys survive.
			la, _ := live["metadata"].(map[string]any)["annotations"].(map[string]any)
			var lastAnns map[string]any
			if raw, ok := la[lastAppliedKey].(string); ok {
				var prev map[string]any
				if json.Unmarshal([]byte(raw), &prev) == nil {
					if pm, ok := prev["metadata"].(map[string]any); ok {
						lastAnns, _ = pm["annotations"].(map[string]any)
					}
				}
			}
			merged := map[string]any{}
			for k, v := range la {
				if k == lastAppliedKey {
					continue
				}
				if _, wasApplied := lastAnns[k]; wasApplied {
					if _, stillSet := na[k]; !stillSet {
						continue
					}
				}
				merged[k] = v
			}
			for k, v := range na {
				merged[k] = v
			}
			na = merged
		} else {
			copied := map[string]any{}
			for k, v := range na {
				copied[k] = v
			}
			na = copied
		}
		na[lastAppliedKey] = string(appliedJSON)
		meta["annotations"] = na
		st.Objects[kind][key] = normalize(doc)
		st.save()
		return 0
	case "delete":
		kind := kindOf(args[1])
		delete(st.Objects[kind], ns+"/"+args[2])
		st.save()
		return 0
	}
	return fail("unexpected kubectl call: %v", args)
}

// normalize turns yaml.v3's map types into JSON-friendly ones.
func normalize(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// ---- helpers used by the tests ----

const testEnv = "0123456789abcdef0123456789abcdef"
const otherEnv = "fedcba9876543210fedcba9876543210"

type cluster struct {
	t *testing.T
	a *Agent
}

func newCluster(t *testing.T) *cluster {
	t.Helper()
	dir, bin := t.TempDir(), t.TempDir()
	shim := "#!/bin/sh\nVERTO_FAKE_KUBECTL=1 exec '" + os.Args[0] + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CLUSTER", dir)
	c := &cluster{t: t, a: New(testCfg())}
	st := loadFake()
	st.CRD = true
	st.save()
	return c
}

func (c *cluster) state() fakeState { return loadFake() }

func (c *cluster) edit(f func(*fakeState)) {
	st := loadFake()
	f(&st)
	st.save()
}

func (c *cluster) put(kind, ns, name string, labels, annotations map[string]any, hosts ...string) {
	c.edit(func(st *fakeState) {
		if st.Objects[kind] == nil {
			st.Objects[kind] = map[string]any{}
		}
		rules := []any{}
		for _, h := range hosts {
			rules = append(rules, map[string]any{"host": h})
		}
		st.Objects[kind][ns+"/"+name] = map[string]any{
			"metadata": map[string]any{"name": name, "namespace": ns, "labels": labels, "annotations": annotations},
			"spec":     map[string]any{"rules": rules},
		}
	})
}

func (c *cluster) annotation(ns, name string) string {
	o, _ := c.state().Objects["ingress"][ns+"/"+name].(map[string]any)
	if o == nil {
		return "<missing>"
	}
	a, _ := o["metadata"].(map[string]any)["annotations"].(map[string]any)
	s, _ := a["traefik.ingress.kubernetes.io/router.middlewares"].(string)
	return s
}

func (c *cluster) has(kind, ns, name string) bool {
	_, ok := c.state().Objects[kind][ns+"/"+name]
	return ok
}
