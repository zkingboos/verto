package deploy

// Job is the payload the central hands to the agent when a deploy is claimed.
type Job struct {
	DeployID  string `json:"deploy_id"`
	App       string `json:"app"`
	Env       string `json:"env"`
	Namespace string `json:"namespace"`
	// WorkspaceID owns Namespace; the agent refuses to write into a
	// namespace labeled for another workspace.
	WorkspaceID string     `json:"workspace_id"`
	Mode        string     `json:"mode"`
	Sha         string     `json:"sha"`
	Image       string     `json:"image"`
	Cluster     string     `json:"cluster"`
	Manifests   []Manifest `json:"manifests"`
}
