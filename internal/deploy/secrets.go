package deploy

import (
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// SecretRef is one Secret or SealedSecret declared by the recipe manifests.
// Only names and key names are inventoried — values never leave the cluster
// or git.
type SecretRef struct {
	Name    string
	Kind    string
	Keys    []string
	Managed bool
}

// SecretInventory extracts the names and keys of every Secret and
// SealedSecret document in the recipe manifests. Documents that are not
// Secrets are ignored; multiple documents with the same kind+name are merged.
// Order is deterministic (kind, then name) and each key list is sorted.
func SecretInventory(manifests []Manifest) []SecretRef {
	type entry struct {
		ref  SecretRef
		keys map[string]bool
	}
	byKey := map[string]*entry{}
	var order []string
	for _, m := range manifests {
		dec := yaml.NewDecoder(strings.NewReader(m.Content))
		for {
			var doc struct {
				Kind     string `yaml:"kind"`
				Metadata struct {
					Name   string            `yaml:"name"`
					Labels map[string]string `yaml:"labels"`
				} `yaml:"metadata"`
				Data       map[string]string `yaml:"data"`
				StringData map[string]string `yaml:"stringData"`
				Spec       struct {
					EncryptedData map[string]string `yaml:"encryptedData"`
				} `yaml:"spec"`
			}
			if err := dec.Decode(&doc); err != nil {
				break // EOF or malformed document: stop on this manifest
			}
			if doc.Kind != "Secret" && doc.Kind != "SealedSecret" {
				continue
			}
			if doc.Metadata.Name == "" {
				continue
			}
			id := doc.Kind + "/" + doc.Metadata.Name
			e, ok := byKey[id]
			if !ok {
				e = &entry{
					ref: SecretRef{
						Name:    doc.Metadata.Name,
						Kind:    doc.Kind,
						Managed: doc.Metadata.Labels["app.kubernetes.io/managed-by"] == "verto",
					},
					keys: map[string]bool{},
				}
				byKey[id] = e
				order = append(order, id)
			}
			switch doc.Kind {
			case "Secret":
				for k := range doc.Data {
					e.keys[k] = true
				}
				for k := range doc.StringData {
					e.keys[k] = true
				}
			case "SealedSecret":
				for k := range doc.Spec.EncryptedData {
					e.keys[k] = true
				}
			}
		}
	}
	refs := make([]SecretRef, 0, len(order))
	for _, id := range order {
		e := byKey[id]
		keys := make([]string, 0, len(e.keys))
		for k := range e.keys {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		e.ref.Keys = keys
		refs = append(refs, e.ref)
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Kind != refs[j].Kind {
			return refs[i].Kind < refs[j].Kind
		}
		return refs[i].Name < refs[j].Name
	})
	return refs
}
