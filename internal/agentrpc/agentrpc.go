// Package agentrpc defines the outbound-only agent RPC commands (health,
// logs, cluster snapshot, live secrets inventory) shared by the central API,
// the agent and the web UI, plus the central-side command queue helper.
package agentrpc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/store"
)

// Command kinds.
const (
	KindHealth             = "health"
	KindLogs               = "logs"
	KindCluster            = "cluster"
	KindSecrets            = "secrets"
	KindProvision          = "provision"
	KindDeprovision        = "deprovision"
	KindSyncRegistrySecret = "sync_registry_secret"
	KindSealedSecrets      = "sealedsecrets"
	KindRestartWorkloads   = "restart_workloads"
)

// Command statuses.
const (
	StatusPending = "pending"
	StatusClaimed = "claimed"
	StatusDone    = "done"
	StatusError   = "error"
)

// ErrNoCommand is returned when the queue has nothing for the agent.
var ErrNoCommand = errors.New("no pending agent command")

// Payloads sent from the central to the agent.
type HealthPayload struct {
	Namespace string `json:"namespace"`
}

type LogsPayload struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container,omitempty"`
	Previous  bool   `json:"previous,omitempty"`
	TailLines int    `json:"tail_lines,omitempty"`
}

type SecretsPayload struct {
	Namespace string `json:"namespace"`
}

// ProvisionPayload instructs a cluster's agent to provision an in-cluster
// managed resource (postgres, redis, or s3) against the cluster-local
// ClusterIP endpoint using admin credentials stored in an in-cluster Secret.
type ProvisionPayload struct {
	Kind        string            `json:"kind"`
	Workspace   string            `json:"workspace"`
	App         string            `json:"app"`
	Env         string            `json:"env"`
	Name        string            `json:"name"`
	Secret      string            `json:"secret,omitempty"`
	AccessKeyID string            `json:"access_key_id,omitempty"`
	Endpoint    string            `json:"endpoint"`
	SecretRef   string            `json:"secret_ref,omitempty"`
	Config      map[string]string `json:"config,omitempty"`
}

// ProvisionResult carries the created resource credentials and app-facing
// endpoint back to the central so it can record them in managed_resources.
type ProvisionResult struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	AccessKeyID string `json:"access_key_id,omitempty"`
	Secret      string `json:"secret"`
	Ref         string `json:"ref"`
	S3Region    string `json:"s3_region,omitempty"`
}

// DeprovisionPayload instructs a cluster's agent to remove an in-cluster
// managed resource during environment teardown.
type DeprovisionPayload struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	AccessKeyID string `json:"access_key_id,omitempty"`
	Endpoint    string `json:"endpoint"`
	SecretRef   string `json:"secret_ref,omitempty"`
}

// DeprovisionResult reports whether the in-cluster resource was removed.
type DeprovisionResult struct {
	Deleted bool `json:"deleted"`
}

// SyncRegistrySecretPayload instructs a cluster's agent to create or update a
// kubernetes.io/dockerconfigjson imagePullSecret in a namespace.
type SyncRegistrySecretPayload struct {
	Namespace   string `json:"namespace"`
	SecretName  string `json:"secret_name"`
	RegistryURL string `json:"registry_url"`
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty"`
	SecretRef   string `json:"secret_ref,omitempty"`
}

// SyncRegistrySecretResult reports the synced imagePullSecret details.
type SyncRegistrySecretResult struct {
	Namespace   string `json:"namespace"`
	SecretName  string `json:"secret_name"`
	RegistryURL string `json:"registry_url"`
	Synced      bool   `json:"synced"`
}

// SealedSecretsPayload asks the agent to read the SealedSecrets of a
// namespace and, optionally, the sealing certificate of the controller.
// Everything returned is public (ciphertexts and a certificate): the agent
// never reads a Secret or the controller's private key for this.
type SealedSecretsPayload struct {
	Namespace   string `json:"namespace"`
	IncludeCert bool   `json:"include_cert,omitempty"`
}

// SealedSecretsResult is the live state of a namespace's SealedSecrets.
type SealedSecretsResult struct {
	// Available is false when the cluster has no SealedSecret resource.
	Available bool               `json:"available"`
	Secrets   []SealedSecretInfo `json:"secrets"`
	// Cert is the controller's current sealing certificate (PEM), when asked
	// for; CertError says why it could not be read.
	Cert      string `json:"cert,omitempty"`
	CertError string `json:"cert_error,omitempty"`
}

// SealedSecretInfo is one live SealedSecret.
type SealedSecretInfo struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Annotations holds only the sealedsecrets.bitnami.com/* ones, which
	// decide the sealing scope.
	Annotations map[string]string `json:"annotations,omitempty"`
	// Labels holds metadata.labels of the SealedSecret object itself.
	Labels map[string]string `json:"labels,omitempty"`
	// TemplateLabels are the labels of the Secret it produces.
	TemplateLabels map[string]string `json:"template_labels,omitempty"`
	// EncryptedData maps each key to its ciphertext.
	EncryptedData map[string]string `json:"encrypted_data"`
	// LegacyData is set for the deprecated single-blob spec.data format,
	// which cannot be changed per key.
	LegacyData bool `json:"legacy_data,omitempty"`
	// Synced is the controller's Synced condition: "True", "False" or
	// "Unknown" (no status yet); Message explains a failure.
	Synced             string `json:"synced"`
	Message            string `json:"message,omitempty"`
	Generation         int64  `json:"generation"`
	ObservedGeneration int64  `json:"observed_generation"`
	CreatedAt          string `json:"created_at,omitempty"`
}

// RestartWorkloadsPayload asks the agent to restart the workloads of a
// namespace that use a Secret (environment variable, envFrom or volume).
type RestartWorkloadsPayload struct {
	Namespace string `json:"namespace"`
	Secret    string `json:"secret"`
}

// RestartWorkloadsResult lists what was restarted ("deployment/api").
type RestartWorkloadsResult struct {
	Restarted []string `json:"restarted"`
}

// HealthResult is what the agent returns for a health command.
type HealthResult struct {
	Pods        []PodInfo        `json:"pods"`
	Deployments []DeploymentInfo `json:"deployments"`
	Events      []EventInfo      `json:"events"`
}

type PodInfo struct {
	Name       string   `json:"name"`
	Phase      string   `json:"phase"`
	Ready      string   `json:"ready"`
	Restarts   int32    `json:"restarts"`
	Node       string   `json:"node"`
	IP         string   `json:"ip"`
	Containers []string `json:"containers"`
	CreatedAt  string   `json:"created_at"`
}

type DeploymentInfo struct {
	Name      string `json:"name"`
	Ready     string `json:"ready"`
	Updated   int32  `json:"updated"`
	Available int32  `json:"available"`
}

type EventInfo struct {
	Namespace string `json:"namespace,omitempty"`
	Type      string `json:"type"`
	Reason    string `json:"reason"`
	Object    string `json:"object"`
	Message   string `json:"message"`
	When      string `json:"when"`
}

// LogsResult is the container log text (current or previous container).
type LogsResult struct {
	Text      string `json:"text"`
	Pod       string `json:"pod"`
	Container string `json:"container,omitempty"`
	Previous  bool   `json:"previous,omitempty"`
}

// ClusterResult is the read-only cluster snapshot for the Clusters page.
type ClusterResult struct {
	Nodes     []NodeInfo     `json:"nodes"`
	Workloads []WorkloadInfo `json:"workloads"`
	Events    []EventInfo    `json:"events"`
}

type NodeInfo struct {
	Name      string `json:"name"`
	Ready     bool   `json:"ready"`
	Roles     string `json:"roles"`
	Version   string `json:"version"`
	CPU       string `json:"cpu"`
	Memory    string `json:"memory"`
	CreatedAt string `json:"created_at"`
}

type WorkloadInfo struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Ready     string `json:"ready"`
	CreatedAt string `json:"created_at"`
}

// SecretsResult lists live Secret names, types and key names (never values).
type SecretsResult struct {
	Secrets []SecretInfo `json:"secrets"`
}

type SecretInfo struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Keys      []string `json:"keys"`
	CreatedAt string   `json:"created_at"`
}

// Service queues commands and retrieves their results from the central DB.
type Service struct {
	q *store.Queries
}

func New(q *store.Queries) *Service { return &Service{q: q} }

// Enqueue inserts a pending command for the agent of the given cluster.
func (s *Service) Enqueue(ctx context.Context, cluster, kind string, payload any) (store.AgentCommand, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return store.AgentCommand{}, err
	}
	return s.q.CreateAgentCommand(ctx, store.CreateAgentCommandParams{
		Cluster: cluster, Kind: kind, Column3: raw,
	})
}

// Claim atomically claims the next pending command for the cluster.
func (s *Service) Claim(ctx context.Context, cluster string) (store.AgentCommand, error) {
	row, err := s.q.ClaimNextAgentCommand(ctx, cluster)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return store.AgentCommand{}, ErrNoCommand
		}
		return store.AgentCommand{}, err
	}
	return row, nil
}

// Complete records the agent result (or error) on a claimed command.
func (s *Service) Complete(ctx context.Context, id pgtype.UUID, result []byte, errMsg string) (store.AgentCommand, error) {
	status := StatusDone
	if errMsg != "" {
		status = StatusError
	}
	if len(result) == 0 {
		result = []byte("null")
	}
	return s.q.CompleteAgentCommand(ctx, store.CompleteAgentCommandParams{
		ID: id, Status: status, Column3: result, Error: errMsg,
	})
}

// Get loads one command by id.
func (s *Service) Get(ctx context.Context, id pgtype.UUID) (store.AgentCommand, error) {
	return s.q.GetAgentCommand(ctx, id)
}

// Wait polls the command until it leaves claimed/pending or the timeout
// elapses, returning the latest row.
func (s *Service) Wait(ctx context.Context, id pgtype.UUID, timeout time.Duration) (store.AgentCommand, error) {
	deadline := time.Now().Add(timeout)
	for {
		row, err := s.q.GetAgentCommand(ctx, id)
		if err != nil {
			return store.AgentCommand{}, err
		}
		if row.Status == StatusDone || row.Status == StatusError || time.Now().After(deadline) {
			return row, nil
		}
		select {
		case <-ctx.Done():
			return row, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// LatestForNamespace returns the latest completed (done or error) command of
// a kind whose payload targets the namespace.
func (s *Service) LatestForNamespace(ctx context.Context, cluster, kind, namespace string) (store.AgentCommand, bool, error) {
	row, err := s.q.GetLatestAgentCommand(ctx, store.GetLatestAgentCommandParams{
		Cluster: cluster, Kind: kind, Column3: namespace,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return store.AgentCommand{}, false, nil
		}
		return store.AgentCommand{}, false, err
	}
	return row, true, nil
}

// LatestForCluster returns the latest completed cluster-level command.
func (s *Service) LatestForCluster(ctx context.Context, cluster, kind string) (store.AgentCommand, bool, error) {
	row, err := s.q.GetLatestAgentCommandForCluster(ctx, store.GetLatestAgentCommandForClusterParams{
		Cluster: cluster, Kind: kind,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return store.AgentCommand{}, false, nil
		}
		return store.AgentCommand{}, false, err
	}
	return row, true, nil
}

// DecodeResult unmarshals a command's JSON result into v.
func DecodeResult(row store.AgentCommand, v any) error {
	if len(row.Result) == 0 {
		return errors.New("command has no result")
	}
	return json.Unmarshal(row.Result, v)
}
