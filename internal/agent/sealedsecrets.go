package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/sealedsecrets"
)

// sealedSecretCRD is the fully qualified resource, so a same-named CRD from
// another API group can never be read by mistake.
const sealedSecretCRD = "sealedsecrets.bitnami.com"

// sealedSecrets reads the SealedSecrets of a namespace (ciphertexts, scope
// annotations and the controller's Synced condition) and, when asked, the
// controller's public sealing certificate. It never reads a Secret or the
// controller's private keys: what it returns is safe to store and to show.
func (a *Agent) sealedSecrets(ctx context.Context, p agentrpc.SealedSecretsPayload) (agentrpc.SealedSecretsResult, error) {
	result := agentrpc.SealedSecretsResult{Secrets: []agentrpc.SealedSecretInfo{}}
	if err := sealedsecrets.ValidateNamespace(p.Namespace); err != nil {
		return result, err
	}
	if a.cfg.DryRun {
		return result, nil
	}
	raw, err := a.kubectlJSON(ctx, "get", sealedSecretCRD, "-n", p.Namespace, "-o", "json")
	if err != nil {
		if isMissingResourceType(err) {
			return result, nil // no controller installed: Available stays false
		}
		return result, err
	}
	result.Available = true
	result.Secrets, err = parseSealedSecrets(raw)
	if err != nil {
		return result, fmt.Errorf("parse sealedsecrets: %w", err)
	}
	if p.IncludeCert {
		cert, err := a.controllerCert(ctx)
		if err != nil {
			result.CertError = err.Error()
		}
		result.Cert = cert
	}
	return result, nil
}

func isMissingResourceType(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "doesn't have a resource type") || strings.Contains(msg, "the server could not find the requested resource")
}

// controllerCert fetches the public certificate through the API server's
// service proxy, like kubeseal does, so it needs no network path to the
// controller and no access to any Secret.
func (a *Agent) controllerCert(ctx context.Context) (string, error) {
	ns := a.cfg.SealedSecretsControllerNamespace
	name := a.cfg.SealedSecretsControllerName
	if ns == "" {
		ns = "kube-system"
	}
	if name == "" {
		name = "sealed-secrets-controller"
	}
	if err := sealedsecrets.ValidateNamespace(ns); err != nil {
		return "", fmt.Errorf("controller namespace: %w", err)
	}
	if err := sealedsecrets.ValidateObjectName(name); err != nil {
		return "", fmt.Errorf("controller name: %w", err)
	}
	var lastErr error
	for _, port := range []string{"http", "8080"} {
		path := fmt.Sprintf("/api/v1/namespaces/%s/services/http:%s:%s/proxy/v1/cert.pem", ns, name, port)
		out, err := a.kubectl(ctx, "get", "--raw", path).Output()
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				lastErr = fmt.Errorf("read the controller certificate (service %s/%s): %s", ns, name, strings.TrimSpace(string(ee.Stderr)))
			} else {
				lastErr = err
			}
			continue
		}
		if !strings.Contains(string(out), "BEGIN CERTIFICATE") {
			lastErr = errors.New("the controller did not return a certificate")
			continue
		}
		return string(out), nil
	}
	return "", lastErr
}

func parseSealedSecrets(raw []byte) ([]agentrpc.SealedSecretInfo, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string            `json:"name"`
				Namespace         string            `json:"namespace"`
				Labels            map[string]string `json:"labels"`
				Annotations       map[string]string `json:"annotations"`
				Generation        int64             `json:"generation"`
				CreationTimestamp string            `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				EncryptedData map[string]string `json:"encryptedData"`
				Data          string            `json:"data"`
				Template      struct {
					Metadata struct {
						Labels map[string]string `json:"labels"`
					} `json:"metadata"`
				} `json:"template"`
			} `json:"spec"`
			Status struct {
				ObservedGeneration int64 `json:"observedGeneration"`
				Conditions         []struct {
					Type    string `json:"type"`
					Status  string `json:"status"`
					Message string `json:"message"`
					Reason  string `json:"reason"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]agentrpc.SealedSecretInfo, 0, len(list.Items))
	for _, it := range list.Items {
		info := agentrpc.SealedSecretInfo{
			Name:               it.Metadata.Name,
			Namespace:          it.Metadata.Namespace,
			Labels:             it.Metadata.Labels,
			TemplateLabels:     it.Spec.Template.Metadata.Labels,
			EncryptedData:      it.Spec.EncryptedData,
			LegacyData:         it.Spec.Data != "",
			Synced:             "Unknown",
			Generation:         it.Metadata.Generation,
			ObservedGeneration: it.Status.ObservedGeneration,
			CreatedAt:          it.Metadata.CreationTimestamp,
		}
		if info.EncryptedData == nil {
			info.EncryptedData = map[string]string{}
		}
		for _, k := range []string{sealedsecrets.AnnotationClusterWide, sealedsecrets.AnnotationNamespaceWide} {
			if v, ok := it.Metadata.Annotations[k]; ok {
				if info.Annotations == nil {
					info.Annotations = map[string]string{}
				}
				info.Annotations[k] = v
			}
		}
		for _, c := range it.Status.Conditions {
			if c.Type == "Synced" {
				info.Synced = c.Status
				info.Message = strings.TrimSpace(c.Reason + " " + c.Message)
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// restartWorkloads rolls the Deployments, StatefulSets and DaemonSets of the
// namespace that consume the Secret, so they pick up its new value. Only
// workloads that reference the Secret are touched.
func (a *Agent) restartWorkloads(ctx context.Context, p agentrpc.RestartWorkloadsPayload) (agentrpc.RestartWorkloadsResult, error) {
	result := agentrpc.RestartWorkloadsResult{Restarted: []string{}}
	if err := sealedsecrets.ValidateNamespace(p.Namespace); err != nil {
		return result, err
	}
	if err := sealedsecrets.ValidateObjectName(p.Secret); err != nil {
		return result, err
	}
	if p.Secret == provision.SecretName {
		return result, errors.New("verto-managed secrets cannot be restarted here")
	}
	if a.cfg.DryRun {
		return result, nil
	}
	raw, err := a.kubectlJSON(ctx, "get", "deployments,statefulsets,daemonsets", "-n", p.Namespace, "-o", "json")
	if err != nil {
		return result, err
	}
	targets, err := workloadsUsingSecret(raw, p.Secret)
	if err != nil {
		return result, fmt.Errorf("parse workloads: %w", err)
	}
	for _, t := range targets {
		out, err := a.kubectl(ctx, "rollout", "restart", t, "-n", p.Namespace).CombinedOutput()
		if err != nil {
			return result, fmt.Errorf("restart %s: %w: %s", t, err, strings.TrimSpace(string(out)))
		}
		result.Restarted = append(result.Restarted, t)
	}
	return result, nil
}

// workloadsUsingSecret returns "kind/name" of the workloads whose pod
// template reads the named Secret through env, envFrom, a volume or a
// projected volume.
func workloadsUsingSecret(raw []byte, secret string) ([]string, error) {
	type secretRef struct {
		Name string `json:"name"`
	}
	type container struct {
		Env []struct {
			ValueFrom struct {
				SecretKeyRef secretRef `json:"secretKeyRef"`
			} `json:"valueFrom"`
		} `json:"env"`
		EnvFrom []struct {
			SecretRef secretRef `json:"secretRef"`
		} `json:"envFrom"`
	}
	var list struct {
		Items []struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				Template struct {
					Spec struct {
						Containers     []container `json:"containers"`
						InitContainers []container `json:"initContainers"`
						Volumes        []struct {
							Secret struct {
								SecretName string `json:"secretName"`
							} `json:"secret"`
							Projected struct {
								Sources []struct {
									Secret secretRef `json:"secret"`
								} `json:"sources"`
							} `json:"projected"`
						} `json:"volumes"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	var out []string
	for _, it := range list.Items {
		spec := it.Spec.Template.Spec
		uses := false
		for _, c := range append(append([]container{}, spec.Containers...), spec.InitContainers...) {
			for _, e := range c.Env {
				uses = uses || e.ValueFrom.SecretKeyRef.Name == secret
			}
			for _, e := range c.EnvFrom {
				uses = uses || e.SecretRef.Name == secret
			}
		}
		for _, v := range spec.Volumes {
			uses = uses || v.Secret.SecretName == secret
			for _, s := range v.Projected.Sources {
				uses = uses || s.Secret.Name == secret
			}
		}
		if uses && it.Metadata.Name != "" {
			out = append(out, strings.ToLower(it.Kind)+"/"+it.Metadata.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}
