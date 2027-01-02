package deploy

import (
	"bytes"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// InjectImagePullSecrets ensures every Deployment document in manifests
// includes each secret name in spec.template.spec.imagePullSecrets (without
// duplicating existing entries). Non-Deployment documents are preserved as-is.
func InjectImagePullSecrets(manifests []Manifest, secretNames []string) []Manifest {
	if len(secretNames) == 0 {
		return manifests
	}
	out := make([]Manifest, len(manifests))
	for i, m := range manifests {
		out[i] = Manifest{
			Name:    m.Name,
			Content: injectImagePullSecretsYAML(m.Content, secretNames),
		}
	}
	return out
}

func injectImagePullSecretsYAML(content string, secretNames []string) string {
	dec := yaml.NewDecoder(strings.NewReader(content))
	var docs []any
	modified := false
	for {
		var doc any
		err := dec.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			return content // leave unparseable YAML untouched
		}
		if m, ok := doc.(map[string]any); ok {
			if kind, _ := m["kind"].(string); kind == "Deployment" {
				if ensurePullSecretsOnDeployment(m, secretNames) {
					modified = true
				}
			}
		}
		docs = append(docs, doc)
	}
	if !modified {
		return content
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	for _, doc := range docs {
		if err := enc.Encode(doc); err != nil {
			return content
		}
	}
	_ = enc.Close()
	return buf.String()
}

func ensurePullSecretsOnDeployment(doc map[string]any, secretNames []string) bool {
	spec, ok := doc["spec"].(map[string]any)
	if !ok {
		return false
	}
	tmpl, ok := spec["template"].(map[string]any)
	if !ok {
		return false
	}
	podSpec, ok := tmpl["spec"].(map[string]any)
	if !ok {
		return false
	}
	existing := map[string]bool{}
	var list []any
	if cur, ok := podSpec["imagePullSecrets"].([]any); ok {
		list = cur
		for _, item := range cur {
			if entry, ok := item.(map[string]any); ok {
				if name, _ := entry["name"].(string); name != "" {
					existing[name] = true
				}
			}
		}
	}
	added := false
	for _, name := range secretNames {
		if name == "" || existing[name] {
			continue
		}
		list = append(list, map[string]any{"name": name})
		existing[name] = true
		added = true
	}
	if added {
		podSpec["imagePullSecrets"] = list
	}
	return added
}
