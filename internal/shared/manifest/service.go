package manifest

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

var appIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

type AcceleratorSpec struct {
	Type       string `yaml:"type" json:"type"`             // dcu | nvidia | cpu
	Allocation string `yaml:"allocation" json:"allocation"` // env | dri-device | none
}

type NetworkSpec struct {
	Mode          string `yaml:"mode" json:"mode"`                       // host | bridge
	PortEnv       string `yaml:"port_env" json:"port_env"`               // default SVC_PORT
	HealthPath    string `yaml:"health_path" json:"health_path"`         // e.g. /health
	HealthAuthEnv string `yaml:"health_auth_env" json:"health_auth_env"` // e.g. SVC_API_KEY
}

type ContainerSpec struct {
	Suffix         string `yaml:"suffix" json:"suffix"`
	ComposeService string `yaml:"compose_service" json:"compose_service"`
	Role           string `yaml:"role" json:"role"` // primary | sidecar
}

type LifecycleSpec struct {
	StartupTimeout  int    `yaml:"startup_timeout" json:"startup_timeout"`
	StopGracePeriod int    `yaml:"stop_grace_period" json:"stop_grace_period"`
	PreStartHook    string `yaml:"pre_start_hook" json:"pre_start_hook"`
}

type ConfigurableEnv struct {
	Key     string   `yaml:"key" json:"key"`
	Label   string   `yaml:"label" json:"label"`
	Type    string   `yaml:"type" json:"type"`
	Options []string `yaml:"options,omitempty" json:"options,omitempty"`
}

type APISpec struct {
	Protocol       string `yaml:"protocol" json:"protocol"`
	ServedModelEnv string `yaml:"served_model_env" json:"served_model_env"`
	APIKeyEnv      string `yaml:"api_key_env" json:"api_key_env"`
}

type ServiceManifest struct {
	SchemaVersion    int               `yaml:"schema_version" json:"schema_version"`
	ID               string            `yaml:"id" json:"id"`
	Name             string            `yaml:"name" json:"name"`
	Category         string            `yaml:"category" json:"category"`
	Runtime          string            `yaml:"runtime" json:"runtime"`
	Topology         string            `yaml:"topology" json:"topology"`
	MultiInstance    bool              `yaml:"multi_instance" json:"multi_instance"`
	Accelerator      AcceleratorSpec   `yaml:"accelerator" json:"accelerator"`
	Network          NetworkSpec       `yaml:"network" json:"network"`
	Containers       []ContainerSpec   `yaml:"containers" json:"containers"`
	Lifecycle        LifecycleSpec     `yaml:"lifecycle" json:"lifecycle"`
	ConfigurableEnvs []ConfigurableEnv `yaml:"configurable_envs" json:"configurable_envs"`
	API              APISpec           `yaml:"api" json:"api"`
}

// SecretEnvKeys returns env keys the manifest declares as credentials.
func (sm *ServiceManifest) SecretEnvKeys() []string {
	if sm == nil {
		return nil
	}
	var keys []string
	for _, k := range []string{sm.API.APIKeyEnv, sm.Network.HealthAuthEnv} {
		if k = strings.TrimSpace(k); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

func ValidateAppID(id string) error {
	if !appIDPattern.MatchString(id) {
		return fmt.Errorf("invalid app id %q: must match ^[a-z0-9][a-z0-9-]{0,47}$", id)
	}
	return nil
}

func ParseServiceYAML(data []byte) (*ServiceManifest, error) {
	var m ServiceManifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse service.yaml: %w", err)
	}
	if m.SchemaVersion == 0 {
		m.SchemaVersion = 1
	}
	if m.Network.PortEnv == "" {
		m.Network.PortEnv = "SVC_PORT"
	}
	if m.Lifecycle.StartupTimeout <= 0 {
		m.Lifecycle.StartupTimeout = 600
	}
	if m.Topology == "" {
		m.Topology = "single"
	}
	return &m, nil
}

func LoadServiceYAML(path string) (*ServiceManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseServiceYAML(data)
}

func (m *ServiceManifest) PortEnvKey() string {
	if m.Network.PortEnv != "" {
		return m.Network.PortEnv
	}
	return "SVC_PORT"
}

func (m *ServiceManifest) ContainerNames(project string) []string {
	if len(m.Containers) == 0 {
		return []string{project}
	}
	out := make([]string, 0, len(m.Containers))
	for _, c := range m.Containers {
		out = append(out, project+c.Suffix)
	}
	return out
}

func (m *ServiceManifest) PrimaryContainer(project string) string {
	for _, c := range m.Containers {
		if c.Role == "primary" {
			return project + c.Suffix
		}
	}
	names := m.ContainerNames(project)
	return names[0]
}

// IsConfigurableKey checks whether key is allowed to be modified through the API whitelist.
func (m *ServiceManifest) IsConfigurableKey(key string) bool {
	for _, item := range m.ConfigurableEnvs {
		if item.Key == key {
			return true
		}
	}
	switch key {
	case "COMPOSE_PROJECT_NAME", "SVC_INSTANCE_ID", "SVC_VERSION", "SVC_IMAGE",
		"SVC_API_IMAGE", "SVC_BACKEND_IMAGE", "SVC_PORT", "SVC_INTERNAL_PORT",
		"SVC_DEVICES", "SVC_TP_SIZE", "SVC_MAX_MODEL_LEN", "SVC_GPU_MEM_UTIL",
		"SVC_RESTART_POLICY", "SVC_STARTUP_TIMEOUT", "SVC_MODEL_HOST_DIR",
		"SVC_CACHE_ROOT", "SVC_SERVED_MODEL_NAME", "SVC_API_KEY", "SVC_EXTRA_ARGS":
		return true
	}
	return false
}
