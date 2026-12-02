package domain

// CommandIdentity is an opt-in permission request, never a credential.
type CommandIdentity struct {
	AppID       string   `yaml:"app_id,omitempty" json:"app_id,omitempty"`
	Permissions []string `yaml:"permissions" json:"permissions"`
}

// RuntimeCommandIdentity is transient mount metadata, never serialized in a Scroll.
type RuntimeCommandIdentity struct {
	DeploymentID string
	Permissions  []string
}

func ValidCommandPermission(permission string) bool {
	switch permission {
	case "commands:list", "commands:run", "commands:create", "commands:remove", "queue:read", "logs:read", "console:write", "runtime:read", "app:publish":
		return true
	}
	return false
}
