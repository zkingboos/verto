package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agentrpc"
)

// rbacHint is added when the cluster refuses one of the calls below.
const rbacHint = "the agent's service account needs the rules in deploy/agent-rbac.yaml"

// proxyAccess wires Traefik for one environment: the forwardAuth Middleware
// and the annotation that attaches it to the Ingress. Only objects labeled
// managed-by=verto are touched, so an Ingress someone else owns under the same
// name is refused rather than edited.
//
// Enabling applies the Middleware before the annotation and disabling removes
// the annotation before the Middleware, so at no point does the Ingress
// reference a Middleware that does not exist (Traefik answers 404 for such a
// router, which is safe but would take the app down).
func (a *Agent) proxyAccess(ctx context.Context, p agentrpc.ProxyAccessPayload) (agentrpc.ProxyAccessResult, error) {
	if !access.ValidName(p.Namespace) || !access.ValidName(p.Ingress) {
		return agentrpc.ProxyAccessResult{}, errors.New("invalid namespace or ingress name")
	}
	var manifest string
	if p.Enabled {
		var err error
		if _, err = access.VerifyAddress(strings.TrimSuffix(p.VerifyAddress, access.VerifyPath)); err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
		if manifest, err = access.BuildMiddleware(p.Namespace, p.VerifyAddress); err != nil {
			return agentrpc.ProxyAccessResult{}, err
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

	managed, found, err := a.ingressManaged(ctx, p.Namespace, p.Ingress)
	if err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	if found && !managed {
		return agentrpc.ProxyAccessResult{}, fmt.Errorf("ingress %s/%s is not managed by Verto; wire the proxy manually", p.Namespace, p.Ingress)
	}

	ref := access.MiddlewareRef(p.Namespace)
	if p.Enabled {
		if !found {
			return agentrpc.ProxyAccessResult{Detail: "no ingress yet; the next deploy creates it protected"}, nil
		}
		if err := a.applyManifest(ctx, p.Namespace, manifest); err != nil {
			return agentrpc.ProxyAccessResult{}, withHint("apply Middleware", err)
		}
		if err := a.setIngressMiddleware(ctx, p.Namespace, p.Ingress, ref, true); err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
		return agentrpc.ProxyAccessResult{Applied: true}, nil
	}

	if found {
		if err := a.setIngressMiddleware(ctx, p.Namespace, p.Ingress, ref, false); err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
	}
	if err := a.deleteManagedMiddleware(ctx, p.Namespace); err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	return agentrpc.ProxyAccessResult{Applied: found}, nil
}

// ingressManaged reports whether the Ingress exists and carries Verto's label.
func (a *Agent) ingressManaged(ctx context.Context, ns, name string) (managed, found bool, err error) {
	out, err := a.kubectl(ctx, "get", "ingress", name, "-n", ns, "--ignore-not-found",
		"-o", `jsonpath={.metadata.labels.app\.kubernetes\.io/managed-by}`).CombinedOutput()
	if err != nil {
		return false, false, withHint("read Ingress", kubectlErr("get ingress", out, err))
	}
	// --ignore-not-found prints nothing for a missing object, and so does an
	// unlabeled one: tell them apart.
	if strings.TrimSpace(string(out)) == access.ManagedByValue {
		return true, true, nil
	}
	names, err := a.kubectl(ctx, "get", "ingress", name, "-n", ns, "--ignore-not-found", "-o", "name").CombinedOutput()
	if err != nil {
		return false, false, withHint("read Ingress", kubectlErr("get ingress", names, err))
	}
	return false, strings.TrimSpace(string(names)) != "", nil
}

func (a *Agent) setIngressMiddleware(ctx context.Context, ns, name, ref string, present bool) error {
	cur, err := a.kubectl(ctx, "get", "ingress", name, "-n", ns,
		"-o", `jsonpath={.metadata.annotations.traefik\.ingress\.kubernetes\.io/router\.middlewares}`).CombinedOutput()
	if err != nil {
		return withHint("read Ingress", kubectlErr("get ingress", cur, err))
	}
	next := access.SetMiddleware(strings.TrimSpace(string(cur)), ref, present)
	arg := access.MiddlewaresAnnotation + "=" + next
	if next == "" {
		arg = access.MiddlewaresAnnotation + "-"
	}
	if out, err := a.kubectl(ctx, "annotate", "ingress", name, "-n", ns, "--overwrite", arg).CombinedOutput(); err != nil {
		return withHint("annotate Ingress", kubectlErr("annotate ingress", out, err))
	}
	return nil
}

// deleteManagedMiddleware removes Verto's Middleware, never someone else's
// object that happens to share the name.
func (a *Agent) deleteManagedMiddleware(ctx context.Context, ns string) error {
	out, err := a.kubectl(ctx, "get", access.MiddlewareCRD, access.MiddlewareName, "-n", ns, "--ignore-not-found",
		"-o", `jsonpath={.metadata.labels.app\.kubernetes\.io/managed-by}`).CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "doesn't have a resource type") || strings.Contains(string(out), "the server doesn't have") {
			return nil // Traefik was never installed: nothing to remove
		}
		return withHint("read Middleware", kubectlErr("get middleware", out, err))
	}
	if strings.TrimSpace(string(out)) != access.ManagedByValue {
		return nil
	}
	if out, err := a.kubectl(ctx, "delete", access.MiddlewareCRD, access.MiddlewareName, "-n", ns, "--ignore-not-found").CombinedOutput(); err != nil {
		return withHint("delete Middleware", kubectlErr("delete middleware", out, err))
	}
	return nil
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
