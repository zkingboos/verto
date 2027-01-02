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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zkingboos/verto/internal/agentrpc"
)

type rpcCommand struct {
	ID      string          `json:"id"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

// commandLoop long-polls the central for read-only RPC commands and executes
// them inside the cluster with kubectl.
func (a *Agent) commandLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		cmd, found, err := a.claimCommand(ctx)
		if err != nil {
			log.Printf("command claim failed: %v — retrying in 3s", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}
		if !found {
			continue
		}
		result, err := a.executeCommand(ctx, cmd)
		if err != nil {
			log.Printf("command %s (%s) failed: %v", cmd.ID, cmd.Kind, err)
			a.completeCommand(ctx, cmd.ID, nil, err.Error())
			continue
		}
		raw, err := json.Marshal(result)
		if err != nil {
			a.completeCommand(ctx, cmd.ID, nil, err.Error())
			continue
		}
		a.completeCommand(ctx, cmd.ID, raw, "")
	}
}

func (a *Agent) claimCommand(ctx context.Context) (rpcCommand, bool, error) {
	body, _ := json.Marshal(map[string]string{"cluster": a.cfg.Cluster})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.CentralURL+"/api/agent/commands/claim", bytes.NewReader(body))
	if err != nil {
		return rpcCommand{}, false, err
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.AgentToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return rpcCommand{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return rpcCommand{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		out, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return rpcCommand{}, false, fmt.Errorf("claim status %d: %s", resp.StatusCode, strings.TrimSpace(string(out)))
	}
	var cmd rpcCommand
	if err := json.NewDecoder(resp.Body).Decode(&cmd); err != nil {
		return rpcCommand{}, false, err
	}
	return cmd, true, nil
}

func (a *Agent) completeCommand(ctx context.Context, id string, result json.RawMessage, errMsg string) {
	payload := struct {
		Result json.RawMessage `json:"result,omitempty"`
		Error  string          `json:"error,omitempty"`
	}{Result: result, Error: errMsg}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.cfg.CentralURL+"/api/agent/commands/"+id+"/result", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.AgentToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		log.Printf("complete command %s failed: %v", id, err)
		return
	}
	defer resp.Body.Close()
}

func (a *Agent) executeCommand(ctx context.Context, cmd rpcCommand) (any, error) {
	switch cmd.Kind {
	case agentrpc.KindHealth:
		var p agentrpc.HealthPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, fmt.Errorf("invalid health payload: %w", err)
		}
		return a.health(ctx, p.Namespace)
	case agentrpc.KindLogs:
		var p agentrpc.LogsPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, fmt.Errorf("invalid logs payload: %w", err)
		}
		return a.logs(ctx, p)
	case agentrpc.KindCluster:
		return a.clusterInfo(ctx)
	case agentrpc.KindSecrets:
		var p agentrpc.SecretsPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, fmt.Errorf("invalid secrets payload: %w", err)
		}
		return a.secrets(ctx, p.Namespace)
	case agentrpc.KindProvision:
		var p agentrpc.ProvisionPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, fmt.Errorf("invalid provision payload: %w", err)
		}
		return a.provisionResource(ctx, p)
	case agentrpc.KindDeprovision:
		var p agentrpc.DeprovisionPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, fmt.Errorf("invalid deprovision payload: %w", err)
		}
		return a.deprovisionResource(ctx, p)
	case agentrpc.KindSyncRegistrySecret:
		var p agentrpc.SyncRegistrySecretPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, fmt.Errorf("invalid sync_registry_secret payload: %w", err)
		}
		return a.syncRegistrySecret(ctx, p)
	case agentrpc.KindSealedSecrets:
		var p agentrpc.SealedSecretsPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, fmt.Errorf("invalid sealedsecrets payload: %w", err)
		}
		return a.sealedSecrets(ctx, p)
	case agentrpc.KindRestartWorkloads:
		var p agentrpc.RestartWorkloadsPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, fmt.Errorf("invalid restart_workloads payload: %w", err)
		}
		return a.restartWorkloads(ctx, p)
	default:
		return nil, fmt.Errorf("unknown command kind %q", cmd.Kind)
	}
}

func (a *Agent) kubectlJSON(ctx context.Context, args ...string) ([]byte, error) {
	out, err := a.kubectl(ctx, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("kubectl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("kubectl %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// ---- health ----

func (a *Agent) health(ctx context.Context, namespace string) (agentrpc.HealthResult, error) {
	result := agentrpc.HealthResult{Pods: []agentrpc.PodInfo{}, Deployments: []agentrpc.DeploymentInfo{}, Events: []agentrpc.EventInfo{}}
	if namespace == "" {
		return result, errors.New("namespace is required")
	}
	if a.cfg.DryRun {
		return result, nil
	}
	podsRaw, err := a.kubectlJSON(ctx, "get", "pods", "-n", namespace, "-o", "json")
	if err != nil {
		return result, err
	}
	result.Pods, err = parsePods(podsRaw)
	if err != nil {
		return result, fmt.Errorf("parse pods: %w", err)
	}
	depsRaw, err := a.kubectlJSON(ctx, "get", "deployments", "-n", namespace, "-o", "json")
	if err != nil {
		return result, err
	}
	result.Deployments, err = parseDeployments(depsRaw)
	if err != nil {
		return result, fmt.Errorf("parse deployments: %w", err)
	}
	eventsRaw, err := a.kubectlJSON(ctx, "get", "events", "-n", namespace, "-o", "json")
	if err != nil {
		return result, err
	}
	result.Events, err = parseEvents(eventsRaw)
	if err != nil {
		return result, fmt.Errorf("parse events: %w", err)
	}
	return result, nil
}

func parsePods(raw []byte) ([]agentrpc.PodInfo, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				NodeName   string `json:"nodeName"`
				Containers []struct {
					Name string `json:"name"`
				} `json:"containers"`
			} `json:"spec"`
			Status struct {
				Phase             string `json:"phase"`
				PodIP             string `json:"podIP"`
				ContainerStatuses []struct {
					Name         string `json:"name"`
					Ready        bool   `json:"ready"`
					RestartCount int32  `json:"restartCount"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]agentrpc.PodInfo, 0, len(list.Items))
	for _, it := range list.Items {
		info := agentrpc.PodInfo{
			Name:       it.Metadata.Name,
			Phase:      it.Status.Phase,
			Node:       it.Spec.NodeName,
			IP:         it.Status.PodIP,
			CreatedAt:  it.Metadata.CreationTimestamp,
			Containers: []string{},
		}
		for _, c := range it.Spec.Containers {
			info.Containers = append(info.Containers, c.Name)
		}
		total := len(it.Status.ContainerStatuses)
		if total == 0 {
			total = len(it.Spec.Containers)
		}
		ready := 0
		for _, cs := range it.Status.ContainerStatuses {
			if cs.Ready {
				ready++
			}
			info.Restarts += cs.RestartCount
		}
		info.Ready = strconv.Itoa(ready) + "/" + strconv.Itoa(total)
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func parseDeployments(raw []byte) ([]agentrpc.DeploymentInfo, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				Replicas *int32 `json:"replicas"`
			} `json:"spec"`
			Status struct {
				ReadyReplicas     int32 `json:"readyReplicas"`
				UpdatedReplicas   int32 `json:"updatedReplicas"`
				AvailableReplicas int32 `json:"availableReplicas"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]agentrpc.DeploymentInfo, 0, len(list.Items))
	for _, it := range list.Items {
		desired := int32(1)
		if it.Spec.Replicas != nil {
			desired = *it.Spec.Replicas
		}
		out = append(out, agentrpc.DeploymentInfo{
			Name:      it.Metadata.Name,
			Ready:     strconv.Itoa(int(it.Status.ReadyReplicas)) + "/" + strconv.Itoa(int(desired)),
			Updated:   it.Status.UpdatedReplicas,
			Available: it.Status.AvailableReplicas,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func parseEvents(raw []byte) ([]agentrpc.EventInfo, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Namespace         string `json:"namespace"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			InvolvedObject struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"involvedObject"`
			Type          string `json:"type"`
			Reason        string `json:"reason"`
			Message       string `json:"message"`
			LastTimestamp string `json:"lastTimestamp"`
			EventTime     string `json:"eventTime"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]agentrpc.EventInfo, 0, len(list.Items))
	for _, it := range list.Items {
		when := it.LastTimestamp
		if when == "" {
			when = it.EventTime
		}
		if when == "" {
			when = it.Metadata.CreationTimestamp
		}
		obj := strings.TrimSpace(it.InvolvedObject.Kind + "/" + it.InvolvedObject.Name)
		out = append(out, agentrpc.EventInfo{
			Namespace: it.Metadata.Namespace,
			Type:      it.Type,
			Reason:    it.Reason,
			Object:    obj,
			Message:   it.Message,
			When:      when,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].When > out[j].When })
	if len(out) > 30 {
		out = out[:30]
	}
	return out, nil
}

// ---- logs ----

func (a *Agent) logs(ctx context.Context, p agentrpc.LogsPayload) (agentrpc.LogsResult, error) {
	result := agentrpc.LogsResult{Pod: p.Pod, Container: p.Container, Previous: p.Previous}
	if p.Namespace == "" || p.Pod == "" {
		return result, errors.New("namespace and pod are required")
	}
	if a.cfg.DryRun {
		result.Text = "dry-run agent: no cluster logs available\n"
		return result, nil
	}
	tail := p.TailLines
	if tail <= 0 {
		tail = 200
	}
	if tail > 2000 {
		tail = 2000
	}
	args := []string{"logs", "-n", p.Namespace, p.Pod}
	if p.Container != "" {
		args = append(args, "-c", p.Container)
	}
	if p.Previous {
		args = append(args, "--previous")
	}
	args = append(args, "--tail="+strconv.Itoa(tail))
	out, err := a.kubectl(ctx, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return result, fmt.Errorf("kubectl logs: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return result, fmt.Errorf("kubectl logs: %w", err)
	}
	if len(out) > 128<<10 {
		out = out[len(out)-(128<<10):]
	}
	result.Text = string(out)
	return result, nil
}

// ---- cluster snapshot ----

func (a *Agent) clusterInfo(ctx context.Context) (agentrpc.ClusterResult, error) {
	result := agentrpc.ClusterResult{Nodes: []agentrpc.NodeInfo{}, Workloads: []agentrpc.WorkloadInfo{}, Events: []agentrpc.EventInfo{}}
	if a.cfg.DryRun {
		return result, nil
	}
	nodesRaw, err := a.kubectlJSON(ctx, "get", "nodes", "-o", "json")
	if err != nil {
		return result, err
	}
	result.Nodes, err = parseNodes(nodesRaw)
	if err != nil {
		return result, fmt.Errorf("parse nodes: %w", err)
	}
	depsRaw, err := a.kubectlJSON(ctx, "get", "deployments", "--all-namespaces", "-o", "json")
	if err != nil {
		return result, err
	}
	result.Workloads, err = parseWorkloads(depsRaw)
	if err != nil {
		return result, fmt.Errorf("parse deployments: %w", err)
	}
	eventsRaw, err := a.kubectlJSON(ctx, "get", "events", "--all-namespaces", "-o", "json")
	if err != nil {
		return result, err
	}
	result.Events, err = parseEvents(eventsRaw)
	if err != nil {
		return result, fmt.Errorf("parse events: %w", err)
	}
	return result, nil
}

func parseNodes(raw []byte) ([]agentrpc.NodeInfo, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string            `json:"name"`
				Labels            map[string]string `json:"labels"`
				CreationTimestamp string            `json:"creationTimestamp"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
				NodeInfo struct {
					KubeletVersion string `json:"kubeletVersion"`
				} `json:"nodeInfo"`
				Capacity map[string]string `json:"capacity"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]agentrpc.NodeInfo, 0, len(list.Items))
	for _, it := range list.Items {
		ready := false
		for _, c := range it.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				ready = true
			}
		}
		role := "worker"
		if it.Metadata.Labels["node-role.kubernetes.io/control-plane"] == "true" ||
			it.Metadata.Labels["node-role.kubernetes.io/master"] == "true" ||
			it.Metadata.Labels["node-role.kubernetes.io/server"] == "true" {
			role = "control-plane"
		}
		out = append(out, agentrpc.NodeInfo{
			Name:      it.Metadata.Name,
			Ready:     ready,
			Roles:     role,
			Version:   it.Status.NodeInfo.KubeletVersion,
			CPU:       it.Status.Capacity["cpu"],
			Memory:    it.Status.Capacity["memory"],
			CreatedAt: it.Metadata.CreationTimestamp,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func parseWorkloads(raw []byte) ([]agentrpc.WorkloadInfo, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Namespace         string `json:"namespace"`
				Name              string `json:"name"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				Replicas *int32 `json:"replicas"`
			} `json:"spec"`
			Status struct {
				ReadyReplicas int32 `json:"readyReplicas"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]agentrpc.WorkloadInfo, 0, len(list.Items))
	for _, it := range list.Items {
		desired := int32(1)
		if it.Spec.Replicas != nil {
			desired = *it.Spec.Replicas
		}
		out = append(out, agentrpc.WorkloadInfo{
			Kind:      "Deployment",
			Namespace: it.Metadata.Namespace,
			Name:      it.Metadata.Name,
			Ready:     strconv.Itoa(int(it.Status.ReadyReplicas)) + "/" + strconv.Itoa(int(desired)),
			CreatedAt: it.Metadata.CreationTimestamp,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ---- live secrets inventory ----

func (a *Agent) secrets(ctx context.Context, namespace string) (agentrpc.SecretsResult, error) {
	result := agentrpc.SecretsResult{Secrets: []agentrpc.SecretInfo{}}
	if namespace == "" {
		return result, errors.New("namespace is required")
	}
	if a.cfg.DryRun {
		return result, nil
	}
	raw, err := a.kubectlJSON(ctx, "get", "secrets", "-n", namespace, "-o", "json")
	if err != nil {
		return result, err
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Type string            `json:"type"`
			Data map[string]string `json:"data"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return result, err
	}
	for _, it := range list.Items {
		if it.Type == "kubernetes.io/service-account-token" {
			continue
		}
		keys := make([]string, 0, len(it.Data))
		for k := range it.Data {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		result.Secrets = append(result.Secrets, agentrpc.SecretInfo{
			Name:      it.Metadata.Name,
			Type:      it.Type,
			Keys:      keys,
			CreatedAt: it.Metadata.CreationTimestamp,
		})
	}
	sort.Slice(result.Secrets, func(i, j int) bool { return result.Secrets[i].Name < result.Secrets[j].Name })
	return result, nil
}
