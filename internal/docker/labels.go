package docker

const (
	// LabelManaged marks Docker resources created and owned by dotdev.
	LabelManaged = "com.dotdev.managed"
	// LabelName identifies the dotdev container name owning the resource.
	LabelName = "com.dotdev.name"
	// LabelWorkdir records the host root path bind-mounted to /workspace.
	LabelWorkdir = "com.dotdev.workdir"
	// WorkspaceDir is the fixed mount point and default working directory inside containers.
	WorkspaceDir = "/workspace"
)

// ManagedLabels returns the standard ownership labels attached to dotdev-managed resources.
func ManagedLabels(name string) map[string]string {
	return map[string]string{
		LabelManaged: "true",
		LabelName:    name,
	}
}

// ContainerLabels returns ownership and workdir labels attached to dotdev containers.
func ContainerLabels(name, workdir string) map[string]string {
	labels := ManagedLabels(name)
	labels[LabelWorkdir] = workdir
	return labels
}

// ImageTag returns the deterministic image tag for a dotdev container name.
func ImageTag(name string) string {
	return "dotdev/" + name + ":latest"
}

// NetworkName returns the deterministic bridge network name for a dotdev container name.
func NetworkName(name string) string {
	return "dotdev-net-" + name
}
