package deploy

// Job é o payload que a central entrega ao agent ao reclamar um deploy.
type Job struct {
	DeployID  string     `json:"deploy_id"`
	App       string     `json:"app"`
	Env       string     `json:"env"`
	Namespace string     `json:"namespace"`
	Mode      string     `json:"mode"`
	Sha       string     `json:"sha"`
	Image     string     `json:"image"`
	Cluster   string     `json:"cluster"`
	Manifests []Manifest `json:"manifests"`
}
