package config

type MCPServer struct {
	Name       string            `json:"name"`
	Command    []string          `json:"command"`
	Sandbox    string            `json:"sandbox,omitempty"`
	WorkDir    string            `json:"work_dir,omitempty"`
	Network    string            `json:"network,omitempty"`
	ReadRoots  []string          `json:"read_roots,omitempty"`
	WriteRoots []string          `json:"write_roots,omitempty"`
	DenyRoots  []string          `json:"deny_roots,omitempty"`
	EnvPass    []string          `json:"env_pass,omitempty"`
	EnvSet     map[string]string `json:"env_set,omitempty"`
	CPUSeconds int               `json:"cpu_seconds,omitempty"`
	MemoryMB   int               `json:"memory_mb,omitempty"`
	MaxPIDs    int               `json:"max_pids,omitempty"`

	TrustAnnotations bool `json:"trust_annotations,omitempty"`
}
