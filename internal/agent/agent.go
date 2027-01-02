// Package agent runs inside the cluster: it claims jobs from the central via
// long-poll (outbound, no inbound port) and applies manifests through kubectl.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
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

	if err := a.ensureNamespace(ctx, job.Namespace); err != nil {
		a.report(ctx, job, deploy.StateFailed, "namespace failed: "+err.Error())
		return err
	}

	for _, m := range job.Manifests {
		content, err := a.prepareManifest(ctx, job.Namespace, m.Content)
		if err != nil {
			a.report(ctx, job, deploy.StateFailed, "refused "+m.Name+": "+err.Error())
			return err
		}
		if err := a.applyManifest(ctx, job.Namespace, content); err != nil {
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

// ensureNamespace creates the job namespace when missing (idempotent).
func (a *Agent) ensureNamespace(ctx context.Context, ns string) error {
	if a.cfg.DryRun || ns == "" {
		return nil
	}
	// The name is validated instead of guarded with "--": current kubectl
	// versions reject `create namespace -- NAME` ("exactly one NAME is
	// required"), and a DNS-1123 label can never be read as a flag.
	if !access.ValidName(ns) {
		return fmt.Errorf("invalid namespace %q", ns)
	}
	cmd := a.kubectl(ctx, "get", "namespace", ns)
	if err := cmd.Run(); err == nil {
		return nil // already exists
	}
	out, err := a.kubectl(ctx, "create", "namespace", ns).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (a *Agent) applyManifest(ctx context.Context, ns, content string) error {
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
