package deploy

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// EnvHostname derives the environment's automatic public hostname from the
// workspace base domain (wildcard prefixes such as "*." are dropped):
// <app>-<env>-<cluster>.<base domain>. The cluster is part of the name so a
// shared base domain can route to workspaces on any cluster without hostname
// collisions.
func EnvHostname(baseDomain, appName, envName, cluster string) string {
	d := strings.TrimSpace(baseDomain)
	d = strings.TrimPrefix(d, "*.")
	d = strings.TrimPrefix(d, ".")
	name := hostLabel(appName + "-" + envName)
	if c := hostLabel(cluster); c != "" {
		name += "-" + c
	}
	if d == "" {
		return name
	}
	return name + "." + d
}

// EnvironmentURL returns the public URL of an environment's automatic
// hostname. It is the single place that decides the URL scheme.
func EnvironmentURL(baseDomain, appName, envName, cluster string) string {
	return "http://" + EnvHostname(baseDomain, appName, envName, cluster)
}

// hostLabel lowercases a hostname label and collapses invalid characters into
// single hyphens (e.g. cluster "Cluster A" -> "cluster-a").
func hostLabel(s string) string {
	return strings.Trim(dnsNameChars.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-"), "-")
}

// ServiceTarget finds the first Kubernetes Service in the recipe manifests and
// returns its name and first exposed port (defaults to 80 when unset).
func ServiceTarget(manifests []Manifest) (name string, port int32, ok bool) {
	for _, m := range manifests {
		dec := yaml.NewDecoder(bytes.NewBufferString(m.Content))
		for {
			var doc struct {
				Kind     string `yaml:"kind"`
				Metadata struct {
					Name string `yaml:"name"`
				} `yaml:"metadata"`
				Spec struct {
					Ports []struct {
						Port int32 `yaml:"port"`
					} `yaml:"ports"`
				} `yaml:"spec"`
			}
			err := dec.Decode(&doc)
			if err == io.EOF {
				break
			}
			if err != nil {
				break // unparseable manifest: keep looking in the next one
			}
			if doc.Kind != "Service" || doc.Metadata.Name == "" {
				continue
			}
			p := int32(80)
			for _, sp := range doc.Spec.Ports {
				if sp.Port > 0 {
					p = sp.Port
					break
				}
			}
			return doc.Metadata.Name, p, true
		}
	}
	return "", 0, false
}

// IngressHost is a host rule of the generated Ingress: the host and the paths
// routed to the environment's Service.
type IngressHost struct {
	Host  string
	Paths []string
}

// MergeIngressHosts merges duplicate hosts preserving order and deduplicating
// paths (used for the automatic hostname + custom domains).
func MergeIngressHosts(entries []IngressHost) []IngressHost {
	var out []IngressHost
	index := map[string]int{}
	for _, e := range entries {
		h := strings.ToLower(strings.TrimSpace(e.Host))
		if h == "" {
			continue
		}
		i, exists := index[h]
		if !exists {
			i = len(out)
			index[h] = i
			out = append(out, IngressHost{Host: h})
		}
		for _, p := range e.Paths {
			p = strings.TrimSpace(p)
			if p == "" {
				p = "/"
			}
			dup := false
			for _, have := range out[i].Paths {
				if have == p {
					dup = true
					break
				}
			}
			if !dup {
				out[i].Paths = append(out[i].Paths, p)
			}
		}
	}
	return out
}

var dnsNameChars = regexp.MustCompile(`[^a-z0-9-]+`)

// IngressName is the name of the Ingress Verto generates for an environment.
func IngressName(app, env string) string { return ingressName(app, env) }

func ingressName(app, env string) string {
	name := dnsNameChars.ReplaceAllString(strings.ToLower("verto-"+app+"-"+env), "-")
	name = strings.Trim(name, "-")
	if len(name) > 63 {
		name = strings.Trim(name[:63], "-")
	}
	if name == "" {
		name = "verto-ingress"
	}
	return name
}

// BuildIngress renders a networking.k8s.io/v1 Ingress routing every host/path
// to the environment's Service. Returns "" when there are no hosts to route.
func BuildIngress(namespace, app, env, serviceName string, servicePort int32, hosts []IngressHost) (string, error) {
	return BuildIngressAnnotated(namespace, app, env, serviceName, servicePort, hosts, nil, nil)
}

// BuildIngressAnnotated is BuildIngress with extra metadata annotations (the
// Traefik middleware reference that puts Verto Access in front of the hosts).
func BuildIngressAnnotated(namespace, app, env, serviceName string, servicePort int32, hosts []IngressHost, annotations, extraLabels map[string]string) (string, error) {
	merged := MergeIngressHosts(hosts)
	if len(merged) == 0 || serviceName == "" {
		return "", nil
	}
	if servicePort <= 0 {
		servicePort = 80
	}
	type backend struct {
		Service struct {
			Name string `yaml:"name"`
			Port struct {
				Number int32 `yaml:"number"`
			} `yaml:"port"`
		} `yaml:"service"`
	}
	type pathEntry struct {
		Path     string  `yaml:"path"`
		PathType string  `yaml:"pathType"`
		Backend  backend `yaml:"backend"`
	}
	type rule struct {
		Host string `yaml:"host"`
		HTTP struct {
			Paths []pathEntry `yaml:"paths"`
		} `yaml:"http"`
	}
	ing := struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Metadata   struct {
			Name        string            `yaml:"name"`
			Namespace   string            `yaml:"namespace"`
			Labels      map[string]string `yaml:"labels"`
			Annotations map[string]string `yaml:"annotations,omitempty"`
		} `yaml:"metadata"`
		Spec struct {
			Rules []rule `yaml:"rules"`
		} `yaml:"spec"`
	}{
		APIVersion: "networking.k8s.io/v1",
		Kind:       "Ingress",
	}
	ing.Metadata.Name = ingressName(app, env)
	ing.Metadata.Namespace = namespace
	ing.Metadata.Labels = map[string]string{"app.kubernetes.io/managed-by": "verto"}
	ing.Metadata.Annotations = annotations
	for k, v := range extraLabels {
		ing.Metadata.Labels[k] = v
	}
	for _, h := range merged {
		var r rule
		r.Host = h.Host
		for _, p := range h.Paths {
			if p == "" {
				p = "/"
			}
			var pe pathEntry
			pe.Path = p
			pe.PathType = "Prefix"
			pe.Backend.Service.Name = serviceName
			pe.Backend.Service.Port.Number = servicePort
			r.HTTP.Paths = append(r.HTTP.Paths, pe)
		}
		ing.Spec.Rules = append(ing.Spec.Rules, r)
	}
	out, err := yaml.Marshal(ing)
	if err != nil {
		return "", fmt.Errorf("marshal ingress: %w", err)
	}
	return string(out), nil
}
