package protocol

import (
	"time"

	"github.com/alcorops/alcorops/internal/shared/manifest"
)

type CardMetrics struct {
	Index        int      `json:"index"`
	Name         string   `json:"name,omitempty"`
	TempC        float64  `json:"temp_c"`
	PowerW       float64  `json:"power_w"`
	PowerCapW    float64  `json:"power_cap_w"`
	VRAMUsedMiB  int      `json:"vram_used_mib"`
	VRAMTotalMiB int      `json:"vram_total_mib"`
	VRAMPct      float64  `json:"vram_pct"`
	UtilPct      float64  `json:"util_pct"`
	Mode         string   `json:"mode,omitempty"`
	Owners       []string `json:"owners"`
}

type HardwareSnapshot struct {
	Accelerator       string        `json:"accelerator"` // dcu | nvidia | cpu | none
	Hostname          string        `json:"hostname"`
	CollectedAt       time.Time     `json:"collected_at"`
	Cards             []CardMetrics `json:"cards"`
	TotalVRAMUsedMiB  int           `json:"total_vram_used_mib"`
	TotalVRAMTotalMiB int           `json:"total_vram_total_mib"`
}

type ContainerState struct {
	Name           string `json:"name"`
	Role           string `json:"role"`
	ComposeService string `json:"compose_service"`
	Status         string `json:"status"` // running | exited | not-created | ...
	Health         string `json:"health"` // healthy | unhealthy | starting | -
	Uptime         string `json:"uptime"`
	StartedAt      string `json:"started_at,omitempty"`
	Image          string `json:"image,omitempty"`
	Managed        bool   `json:"managed"`
	ExitCode       int    `json:"exit_code,omitempty"`
	OOMKilled      bool   `json:"oom_killed,omitempty"`
	LastHealthLog  string `json:"last_health_log,omitempty"`
}

type InstanceSummary struct {
	AppID      string            `json:"app_id"`
	InstanceID string            `json:"instance_id"`
	Ref        string            `json:"ref"`
	Project    string            `json:"project"`
	Version    string            `json:"version"`
	Port       string            `json:"port"`
	Devices    string            `json:"devices"`
	Status     string            `json:"status"`
	Health     string            `json:"health"`
	Uptime     string            `json:"uptime"`
	Managed    bool              `json:"managed"`
	Drift      []string          `json:"drift"`
	Note       string            `json:"note,omitempty"`
	Containers []ContainerState  `json:"containers"`
	EnvMasked  map[string]string `json:"env_masked"`
}

type AppSummary struct {
	NodeID           string                     `json:"node_id,omitempty"`
	ID               string                     `json:"id"`
	Name             string                     `json:"name"`
	Category         string                     `json:"category"`
	Runtime          string                     `json:"runtime"`
	Topology         string                     `json:"topology"`
	MultiInstance    bool                       `json:"multi_instance"`
	Accelerator      manifest.AcceleratorSpec   `json:"accelerator"`
	Network          manifest.NetworkSpec       `json:"network"`
	ConfigurableEnvs []manifest.ConfigurableEnv `json:"configurable_envs"`
	API              manifest.APISpec           `json:"api"`
	Instances        []InstanceSummary          `json:"instances"`
}

type HeartbeatPayload struct {
	NodeID         string           `json:"node_id"`
	AgentVersion   string           `json:"agent_version"`
	Arch           string           `json:"arch,omitempty"`
	AgentBuildTime string           `json:"agent_build_time,omitempty"`
	TunnelUpgrade  bool             `json:"tunnel_upgrade,omitempty"`
	UpgradeID      string           `json:"upgrade_id,omitempty"`
	Hostname       string           `json:"hostname"`
	AppsRoot       string           `json:"apps_root,omitempty"`
	ModelsRoot     string           `json:"models_root,omitempty"`
	BenchRoot      string           `json:"bench_root,omitempty"`
	Timestamp      time.Time        `json:"timestamp"`
	Hardware       HardwareSnapshot `json:"hardware"`
	Apps           []AppSummary     `json:"apps"`
}

type ConflictInstance struct {
	AppID         string `json:"app_id,omitempty"`
	InstanceID    string `json:"instance_id,omitempty"`
	ContainerName string `json:"container_name"`
	Managed       bool   `json:"managed"`
}

type CardConflict struct {
	CardIndex  int                `json:"card_index"`
	Containers []string           `json:"containers"`
	Details    []ConflictInstance `json:"details,omitempty"`
}

type ActionRequest struct {
	Remove        bool `json:"remove,omitempty"`
	Snapshot      bool `json:"snapshot,omitempty"`
	NoWait        bool `json:"no_wait,omitempty"`
	StopConflicts bool `json:"stop_conflicts,omitempty"`
	Force         bool `json:"force,omitempty"`
}

type ActionResponse struct {
	OK                bool           `json:"ok"`
	Message           string         `json:"message"`
	SnapshotTag       string         `json:"snapshot_tag,omitempty"`
	Conflicts         []CardConflict `json:"conflicts,omitempty"`
	StoppedConflicts  []string       `json:"stopped_conflicts,omitempty"`
	RestoredInstances []string       `json:"restored_instances,omitempty"`
	StoppedInstances  []string       `json:"stopped_instances,omitempty"`
}

type UpdateConfigRequest struct {
	Updates  map[string]string `json:"updates"`
	Apply    bool              `json:"apply,omitempty"`
	Snapshot bool              `json:"snapshot,omitempty"`
	NoWait   bool              `json:"no_wait,omitempty"`
	Note     string            `json:"note,omitempty"`
}

type UpdateConfigResponse struct {
	OK                bool              `json:"ok"`
	Applied           bool              `json:"applied"`
	EnvMasked         map[string]string `json:"env_masked"`
	SnapshotTag       string            `json:"snapshot_tag,omitempty"`
	SnapshotEnvMasked map[string]string `json:"snapshot_env_masked,omitempty"`
	Message           string            `json:"message"`
}

type CreateInstanceRequest struct {
	InstanceID string            `json:"instance_id"`
	CloneFrom  string            `json:"clone_from,omitempty"`
	Updates    map[string]string `json:"updates,omitempty"`
	Start      bool              `json:"start,omitempty"`
}

type RevisionInfo struct {
	Tag         string            `json:"tag"`
	Version     string            `json:"version"`
	CreatedAt   time.Time         `json:"created_at"`
	EnvMasked   map[string]string `json:"env_masked,omitempty"`
	ComposeYAML string            `json:"compose_yaml,omitempty"`
}

type RollbackRequest struct {
	Revision     string `json:"revision"`
	NoWait       bool   `json:"no_wait,omitempty"`
	SkipRecreate bool   `json:"skip_recreate,omitempty"`
}

type ModelDirInfo struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	IsDir      bool      `json:"is_dir"`
	ModifiedAt time.Time `json:"modified_at"`
}

type DockerImageInfo struct {
	ID        string    `json:"id"`
	RepoTags  []string  `json:"repo_tags"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

type TemplateInfo struct {
	ID            string         `yaml:"id" json:"id"`
	Name          string         `yaml:"name" json:"name"`
	Description   string         `yaml:"description" json:"description"`
	Category      string         `yaml:"category" json:"category"`
	Runtime       string         `yaml:"runtime" json:"runtime"`
	Accelerator   string         `yaml:"accelerator" json:"accelerator"`
	Topology      string         `yaml:"topology" json:"topology"`
	MultiInstance bool           `yaml:"multi_instance" json:"multi_instance"`
	Defaults      map[string]any `yaml:"defaults,omitempty" json:"defaults,omitempty"`
	ServiceYAML   string         `yaml:"-" json:"service_yaml,omitempty"`
	ComposeYAML   string         `yaml:"-" json:"compose_yaml,omitempty"`
	EnvExample    string         `yaml:"-" json:"env_example,omitempty"`
}

type DeployAppRequest struct {
	AppID         string              `json:"app_id"`
	AppName       string              `json:"app_name"`
	TemplateID    string              `json:"template_id,omitempty"`
	ServiceYAML   string              `json:"service_yaml"`
	ComposeYAML   string              `json:"compose_yaml"`
	Env           map[string]string   `json:"env"`
	Instances     []map[string]string `json:"instances,omitempty"`
	Start         bool                `json:"start,omitempty"`
	NoWait        bool                `json:"no_wait,omitempty"`
	StopConflicts bool                `json:"stop_conflicts,omitempty"`
}

type ValidationResult struct {
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors,omitempty"`
}

type PreflightInstanceReport struct {
	InstanceID string         `json:"instance_id"`
	Ref        string         `json:"ref"`
	Port       string         `json:"port,omitempty"`
	Devices    string         `json:"devices,omitempty"`
	OK         bool           `json:"ok"`
	Errors     []string       `json:"errors,omitempty"`
	Warnings   []string       `json:"warnings,omitempty"`
	Conflicts  []CardConflict `json:"conflicts,omitempty"`
}

type PreflightResponse struct {
	OK        bool                      `json:"ok"`
	Errors    []string                  `json:"errors,omitempty"`
	Warnings  []string                  `json:"warnings,omitempty"`
	Instances []PreflightInstanceReport `json:"instances"`
}

type InstancePreflightRequest struct {
	Updates       map[string]string `json:"updates,omitempty"`
	StopConflicts bool              `json:"stop_conflicts,omitempty"`
}

type RollbackPreflightResponse struct {
	OK                bool                      `json:"ok"`
	Revision          string                    `json:"revision"`
	Errors            []string                  `json:"errors,omitempty"`
	Warnings          []string                  `json:"warnings,omitempty"`
	RecreateInstances []string                  `json:"recreate_instances"`
	StopInstances     []string                  `json:"stop_instances"`
	Instances         []PreflightInstanceReport `json:"instances"`
}

type TaskInstanceProgress struct {
	InstanceID       string         `json:"instance_id"`
	Ref              string         `json:"ref"`
	Status           string         `json:"status"` // pending | config_written | starting | ready | failed | skipped
	Detail           string         `json:"detail,omitempty"`
	Error            string         `json:"error,omitempty"`
	Conflicts        []CardConflict `json:"conflicts,omitempty"`
	StoppedConflicts []string       `json:"stopped_conflicts,omitempty"`
}

type AppTaskProgress struct {
	Phase            string                 `json:"phase"` // preparing | starting | succeeded | failed
	Message          string                 `json:"message"`
	Revision         string                 `json:"revision,omitempty"`
	SnapshotTag      string                 `json:"snapshot_tag,omitempty"`
	StoppedInstances []string               `json:"stopped_instances,omitempty"`
	Instances        []TaskInstanceProgress `json:"instances"`
}

type UpdateAppSettingsRequest struct {
	MultiInstance *bool   `json:"multi_instance,omitempty"`
	Name          *string `json:"name,omitempty"`
}

type UpdateAppSettingsResponse struct {
	OK            bool   `json:"ok"`
	AppID         string `json:"app_id"`
	MultiInstance bool   `json:"multi_instance"`
	Name          string `json:"name"`
	Message       string `json:"message"`
}

type BootstrapNodeRequest struct {
	ResetConfig     bool   `json:"reset_config,omitempty"`
	Operation       string `json:"operation,omitempty"` // install | upgrade | reinstall
	HostFingerprint string `json:"host_fingerprint"`
	JumpFingerprint string `json:"jump_fingerprint,omitempty"`
	SSHHost         string `json:"ssh_host,omitempty"`
	SSHPort         int    `json:"ssh_port,omitempty"`
	SSHUser         string `json:"ssh_user,omitempty"`
	AuthMethod      string `json:"auth_method"` // "key" | "password"
	PrivateKey      string `json:"private_key,omitempty"`
	Passphrase      string `json:"passphrase,omitempty"`
	Password        string `json:"password,omitempty"`
	JumpHost        string `json:"jump_host,omitempty"`
	JumpPort        int    `json:"jump_port,omitempty"`
	JumpUser        string `json:"jump_user,omitempty"`
	DisableJump     bool   `json:"disable_jump,omitempty"`
	JumpAuthMethod  string `json:"jump_auth_method,omitempty"` // "" | "same" | "key" | "password"
	JumpPrivateKey  string `json:"jump_private_key,omitempty"`
	JumpPassphrase  string `json:"jump_passphrase,omitempty"`
	JumpPassword    string `json:"jump_password,omitempty"`
	ServerWSURL     string `json:"server_ws_url"`
	AgentToken      string `json:"agent_token,omitempty"`
	RotateToken     bool   `json:"rotate_token,omitempty"`
	AppsRoot        string `json:"apps_root,omitempty"`
	ModelsRoot      string `json:"models_root,omitempty"`
	BenchRoot       string `json:"bench_root,omitempty"`
	UseSudo         bool   `json:"use_sudo,omitempty"`
}

const (
	AgentUpgradeRollbackDelay = 55 * time.Second
	MaxAgentUpgradeBytes      = 64 << 20
)

type SelfUpgradeResponse struct {
	OK              bool   `json:"ok"`
	Message         string `json:"message"`
	PreviousVersion string `json:"previous_version,omitempty"`
	TargetVersion   string `json:"target_version,omitempty"`
	BackupPath      string `json:"backup_path,omitempty"`
}

type BootstrapStep struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Status string `json:"status"` // pending | running | done | failed
	Detail string `json:"detail,omitempty"`
}

type ArchiveAppRequest struct {
	StopRunning bool   `json:"stop_running,omitempty"`
	Note        string `json:"note,omitempty"`
}

type ArchiveAppResponse struct {
	OK               bool     `json:"ok"`
	ArchiveID        string   `json:"archive_id"`
	AppID            string   `json:"app_id"`
	StoppedInstances []string `json:"stopped_instances,omitempty"`
	Message          string   `json:"message"`
}

type ArchivedAppInfo struct {
	ArchiveID      string    `json:"archive_id"`
	AppID          string    `json:"app_id"`
	Name           string    `json:"name"`
	Category       string    `json:"category,omitempty"`
	Runtime        string    `json:"runtime,omitempty"`
	InstancesCount int       `json:"instances_count"`
	Note           string    `json:"note,omitempty"`
	ArchivedAt     time.Time `json:"archived_at"`
}
