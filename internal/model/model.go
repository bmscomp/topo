// Package model holds the cluster topology types shared by build, compare and render.
package model

// Role is what a component does inside its app.
type Role string

const (
	RoleEntrypoint Role = "entrypoint"
	RoleFrontend   Role = "frontend"
	RoleBackend    Role = "backend"
	RoleDatabase   Role = "database"
	RoleCache      Role = "cache"
	RoleQueue      Role = "queue"
	RoleWorker     Role = "worker"
	RoleJob        Role = "job"
	RoleStorage    Role = "storage"
	RoleConfig     Role = "config"
	RoleExternal   Role = "external"
)

// EdgeType is the kind of interaction between two components.
type EdgeType string

const (
	EdgeRoutes  EdgeType = "routes"  // ingress → service
	EdgeSelects EdgeType = "selects" // service → workload
	EdgeMounts  EdgeType = "mounts"  // workload → configmap/secret/pvc
	EdgeCalls   EdgeType = "calls"   // workload → service, inferred
	EdgeScales  EdgeType = "scales"  // hpa → workload
	EdgeAllows  EdgeType = "allows"  // networkpolicy
)

type Component struct {
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Role      Role     `json:"role"`
	Images    []string `json:"images"`
	Replicas  int32    `json:"replicas"`
	Ports     []int32  `json:"ports"`
	Exposure  string   `json:"exposure"` // "" | "ingress" | "LoadBalancer" | "NodePort"
}

// Key returns "Kind/namespace/name".
func (c Component) Key() string { return c.Kind + "/" + c.Namespace + "/" + c.Name }

type Edge struct {
	From     string   `json:"from"`
	To       string   `json:"to"`
	Type     EdgeType `json:"type"`
	Inferred bool     `json:"inferred"`
	Dangling bool     `json:"dangling,omitempty"` // To names an object the cluster does not have (an Ingress to a deleted Service)
	// ClosedPorts, on a selects edge, are the Service's target ports (number or name) that To's containers do not declare.
	ClosedPorts []string `json:"closedPorts,omitempty"`
}

type App struct {
	Name       string      `json:"name"`
	Namespace  string      `json:"namespace"`
	Pattern    string      `json:"pattern"`
	Components []Component `json:"components"`
	Edges      []Edge      `json:"edges"`
}

type Node struct {
	Name           string `json:"name"`
	Role           string `json:"role"`
	Arch           string `json:"arch"`
	OS             string `json:"os"`
	KubeletVersion string `json:"kubeletVersion"`
	Ready          bool   `json:"ready"`
}

type ClusterInfo struct {
	Context    string   `json:"context"`
	Version    string   `json:"version"`
	Nodes      []Node   `json:"nodes"`
	Namespaces []string `json:"namespaces"`
}

// SchemaVersion is the Snapshot format this build writes. Bump it whenever a field is added,
// so an older topo reading the file knows to ignore what it does not know.
const SchemaVersion = 1

type Snapshot struct {
	SchemaVersion int         `json:"schemaVersion"` // 0 in snapshots from before it existed (v0.3 and older)
	Cluster       ClusterInfo `json:"cluster"`
	Apps          []App       `json:"apps"`
	Warnings      []string    `json:"warnings"`
}
