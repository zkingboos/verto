// Package agent runs inside the cluster: it claims jobs from the central via
// long-poll (outbound, no inbound port) and applies manifests through kubectl.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/services"
	"gopkg.in/yaml.v3"
)

type Agent struct {
	cfg    config.Config
	client *http.Client
}

func New(cfg config.Config) *Agent {
	return &Agent{cfg: cfg, client: &http.Client{Timeout: 90 * time.Second}}
}

// Run keeps the poll loop going until the context is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	if a.cfg.AgentToken == "" {
		return fmt.Errorf("VERTO_AGENT_TOKEN is required")
	}
	log.Printf("agent cluster=%s central=%s dry_run=%v", a.cfg.Cluster, a.cfg.CentralURL, a.cfg.DryRun)
	// Commands (health/logs/cluster/secrets) run in their own long-poll loop
	// so they are served while a job poll is held open.
	go a.commandLoop(ctx)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		job, found, err := a.poll(ctx)
		if err != nil {
			log.Printf("poll failed: %v — retrying in 5s", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
			}
			continue
		}
		if !found {
			continue
		}
		if err := a.process(ctx, job); err != nil {
			log.Printf("job %s failed: %v", job.DeployID, err)
		}
	}
}

func (a *Agent) poll(ctx context.Context) (deploy.Job, bool, error) {
	body, _ := json.Marshal(map[string]string{"cluster": a.cfg.Cluster})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.CentralURL+"/api/agent/poll", bytes.NewReader(body))
	if err != nil {
		return deploy.Job{}, false, err
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.AgentToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return deploy.Job{}, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		return deploy.Job{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		out, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return deploy.Job{}, false, fmt.Errorf("poll status %d: %s", resp.StatusCode, strings.TrimSpace(string(out)))
	}
	var job deploy.Job
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return deploy.Job{}, false, err
	}
	return job, true, nil
}

func (a *Agent) process(ctx context.Context, job deploy.Job) error {
	a.report(ctx, job, deploy.StateRunning, "job received, applying manifests")
	fullImage := resolveFullImage(job.Image, job.Sha)

	if err := a.ensureOwnedNamespace(ctx, job.Namespace, job.WorkspaceID); err != nil {
		a.report(ctx, job, deploy.StateFailed, "namespace failed: "+err.Error())
		return err
	}

	for _, m := range job.Manifests {
		if err := a.applyManifest(ctx, job.Namespace, m.Content); err != nil {
			a.report(ctx, job, deploy.StateFailed, "apply failed: "+err.Error())
			return err
		}
		a.report(ctx, job, deploy.StateRunning, "applied "+m.Name)
	}

	if err := a.pinImageAndRollout(ctx, job, fullImage); err != nil {
		a.report(ctx, job, deploy.StateFailed, "rollout failed: "+err.Error())
		return err
	}

	a.report(ctx, job, deploy.StateDone, "rollout complete, environment healthy")
	return nil
}

// resolveFullImage returns the container image reference to pin on Deployments.
// When image is empty, it returns "". When image already carries a digest
// (@...) or a tag (: after the last /), it is preserved as-is so tagged
// image_template values or digest-pinned overrides are never double-tagged.
func resolveFullImage(image, sha string) string {
	image = strings.TrimSpace(image)
	if image == "" {
		return ""
	}
	if strings.Contains(image, "@") {
		return image
	}
	lastSlash := strings.LastIndex(image, "/")
	if idx := strings.LastIndex(image, ":"); idx > lastSlash {
		return image
	}
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return image
	}
	return image + ":" + sha
}

// kubectl runs kubectl with the configured kubeconfig context (empty
// context means the kubectl default).
func (a *Agent) kubectl(ctx context.Context, args ...string) *exec.Cmd {
	full := args
	if a.cfg.KubectlContext != "" {
		full = append([]string{"--context", a.cfg.KubectlContext}, args...)
	}
	return exec.CommandContext(ctx, "kubectl", full...)
}

// ownerLabel marks the workspace that owns a namespace. The central refuses
// cross-workspace deploys; the agent re-checks on the cluster so a stale or
// forged job can never write into a namespace labeled for another workspace.
const ownerLabel = "verto.dev/workspace-id"

var k8sLabelValuePattern = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?$`)

// ensurePlainNamespace creates a namespace without ownership assertions (used
// for shared cluster operations such as registry pull secret sync).
func (a *Agent) ensurePlainNamespace(ctx context.Context, ns string) error {
	if err := services.ValidateK8sName(ns); err != nil {
		return err
	}
	if a.cfg.DryRun {
		return nil
	}
	if err := a.kubectl(ctx, "get", "namespace", "--", ns).Run(); err == nil {
		return nil
	}
	out, err := a.kubectl(ctx, "create", "namespace", "--", ns).CombinedOutput()
	if err != nil {
		if err2 := a.kubectl(ctx, "get", "namespace", "--", ns).Run(); err2 == nil {
			return nil
		}
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ensureOwnedNamespace fails closed on empty/invalid namespace or workspace ID,
// creates the job namespace when missing (idempotent), labels it with the
// owning workspace, and refuses namespaces owned by another workspace.
// Namespaces that predate the label are adopted by the first job that uses
// them.
func (a *Agent) ensureOwnedNamespace(ctx context.Context, ns, workspaceID string) error {
	if err := services.ValidateK8sName(ns); err != nil {
		return fmt.Errorf("namespace required for deploy: %w", err)
	}
	if !k8sLabelValuePattern.MatchString(workspaceID) {
		return fmt.Errorf("invalid or empty workspace_id %q for deploy", workspaceID)
	}
	if a.cfg.DryRun {
		return nil
	}
	owner, exists, err := a.namespaceOwner(ctx, ns)
	if err != nil {
		return err
	}
	if !exists {
		manifest := fmt.Sprintf("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n  labels:\n    %s: %q\n", ns, ownerLabel, workspaceID)
		cmd := a.kubectl(ctx, "create", "-f", "-")
		cmd.Stdin = strings.NewReader(manifest)
		if out, err := cmd.CombinedOutput(); err != nil {
			// lost a creation race: re-check ownership; if an unlabeled
			// namespace won the race, fall through to label/adopt it.
			owner, exists, err2 := a.namespaceOwner(ctx, ns)
			if err2 != nil || !exists {
				return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
			}
			if err := checkNamespaceOwner(ns, owner, workspaceID); err != nil {
				return err
			}
			if owner != "" {
				return nil
			}
		} else {
			return nil
		}
	}
	if err := checkNamespaceOwner(ns, owner, workspaceID); err != nil {
		return err
	}
	if owner == "" {
		if out, err := a.kubectl(ctx, "label", "namespace", "--", ns, ownerLabel+"="+workspaceID).CombinedOutput(); err != nil {
			// Lost a labeling race: check whether another workspace claimed it.
			if owner2, exists2, err2 := a.namespaceOwner(ctx, ns); err2 == nil && exists2 {
				if err := checkNamespaceOwner(ns, owner2, workspaceID); err != nil {
					return err
				}
				if owner2 == workspaceID {
					return nil
				}
			}
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// checkNamespaceOwner refuses to write into a namespace labeled for another
// workspace. An unlabeled namespace is adoptable.
func checkNamespaceOwner(ns, owner, workspaceID string) error {
	if owner != "" && owner != workspaceID {
		return fmt.Errorf("namespace %s belongs to another workspace, refusing to deploy into it", ns)
	}
	return nil
}

func (a *Agent) namespaceOwner(ctx context.Context, ns string) (owner string, exists bool, err error) {
	out, err := a.kubectl(ctx, "get", "namespace", "-o", `jsonpath={.metadata.labels.verto\.dev/workspace-id}`, "--", ns).CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "NotFound") {
			return "", false, nil
		}
		return "", false, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), true, nil
}

// validateManifestForNamespace rejects invalid YAML, cluster-scoped Namespace
// objects (including inside List items), and objects targeting a different
// namespace than ns.
func validateManifestForNamespace(ns, content string) error {
	if err := services.ValidateK8sName(ns); err != nil {
		return err
	}
	dec := yaml.NewDecoder(strings.NewReader(content))
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("invalid manifest YAML: %w", err)
		}
		if len(doc) == 0 {
			continue
		}
		if err := validateK8sObject(ns, doc); err != nil {
			return err
		}
	}
}

func validateK8sObject(ns string, obj map[string]any) error {
	kind, _ := obj["kind"].(string)
	meta, _ := obj["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	objNS, _ := meta["namespace"].(string)
	if strings.EqualFold(strings.TrimSpace(kind), "Namespace") {
		return fmt.Errorf("manifest must not declare cluster-scoped kind Namespace (%q)", name)
	}
	if objNS != "" && objNS != ns {
		return fmt.Errorf("manifest %s/%s targets namespace %q instead of %q", kind, name, objNS, ns)
	}
	if items, ok := obj["items"].([]any); ok {
		for _, raw := range items {
			if item, ok := raw.(map[string]any); ok {
				if err := validateK8sObject(ns, item); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (a *Agent) applyManifest(ctx context.Context, ns, content string) error {
	if err := validateManifestForNamespace(ns, content); err != nil {
		return err
	}
	if a.cfg.DryRun {
		time.Sleep(300 * time.Millisecond)
		return nil
	}
	cmd := a.kubectl(ctx, "apply", "-n", ns, "-f", "-")
	cmd.Stdin = strings.NewReader(content)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// pinImageAndRollout pins the image to the exact SHA and waits for the rollout.
// In dry-run it simulates the rollout progressing.
func (a *Agent) pinImageAndRollout(ctx context.Context, job deploy.Job, fullImage string) error {
	if a.cfg.DryRun {
		for i := 1; i <= 2; i++ {
			a.report(ctx, job, deploy.StateRunning, fmt.Sprintf("rollout %d/2 pods…", i))
			time.Sleep(700 * time.Millisecond)
		}
		return nil
	}

	for _, d := range deploymentsIn(job.Manifests) {
		// an empty job image means the manifests' own image wins (no pinning).
		if job.Image != "" {
			for _, c := range d.Containers {
				cmd := a.kubectl(ctx, "-n", job.Namespace, "set", "image",
					"deployment/"+d.Name, c+"="+fullImage)
				if out, err := cmd.CombinedOutput(); err != nil {
					return fmt.Errorf("set image %s: %w: %s", d.Name, err, strings.TrimSpace(string(out)))
				}
			}
		}
		cmd := a.kubectl(ctx, "-n", job.Namespace, "rollout", "status",
			"deployment/"+d.Name, "--timeout=180s")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("rollout status %s: %w: %s", d.Name, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

type deploymentRef struct {
	Name       string
	Containers []string
}

// deploymentsIn extracts name+containers from the Deployments in the manifests.
func deploymentsIn(manifests []deploy.Manifest) []deploymentRef {
	var refs []deploymentRef
	for _, m := range manifests {
		dec := yaml.NewDecoder(strings.NewReader(m.Content))
		for {
			var doc struct {
				Kind     string `yaml:"kind"`
				Metadata struct {
					Name string `yaml:"name"`
				} `yaml:"metadata"`
				Spec struct {
					Template struct {
						Spec struct {
							Containers []struct {
								Name string `yaml:"name"`
							} `yaml:"containers"`
						} `yaml:"spec"`
					} `yaml:"template"`
				} `yaml:"spec"`
			}
			if err := dec.Decode(&doc); err != nil {
				break // EOF or error: stop on this manifest
			}
			if doc.Kind != "Deployment" || doc.Metadata.Name == "" {
				continue
			}
			ref := deploymentRef{Name: doc.Metadata.Name}
			for _, c := range doc.Spec.Template.Spec.Containers {
				if c.Name != "" {
					ref.Containers = append(ref.Containers, c.Name)
				}
			}
			refs = append(refs, ref)
		}
	}
	return refs
}

func (a *Agent) report(ctx context.Context, job deploy.Job, stage, detail string) {
	body, _ := json.Marshal(map[string]string{
		"deploy_id": job.DeployID,
		"stage":     stage,
		"detail":    detail,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.CentralURL+"/api/agent/events", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.AgentToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		log.Printf("report %s failed: %v", stage, err)
		return
	}
	defer resp.Body.Close()
	log.Printf("[%s/%s] %s — %s", job.App, job.Env, stage, detail)
}
