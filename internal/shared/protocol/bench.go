package protocol

import "time"

// BenchCaseSpec describes a single EvalScope concurrency/length test case.
type BenchCaseSpec struct {
	Parallel        int `json:"parallel"`
	Number          int `json:"number"`
	MinPromptLength int `json:"min_prompt_length"`
	MaxPromptLength int `json:"max_prompt_length"`
	MinTokens       int `json:"min_tokens"`
	MaxTokens       int `json:"max_tokens"`
	PrefixLength    int `json:"prefix_length,omitempty"`
	ReadTimeout     int `json:"read_timeout,omitempty"`
	ConnectTimeout  int `json:"connect_timeout,omitempty"`
}

// BenchPreset describes a preset benchmark suite loaded from /data/ai/bench/presets/*.json.
type BenchPreset struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Cases       []BenchCaseSpec `json:"cases"`
}

// BenchPresetsResponse reports runner readiness, active lock status, and available presets on a node.
type BenchPresetsResponse struct {
	Available     bool          `json:"available"`
	Engine        string        `json:"engine"`
	EngineVersion string        `json:"engine_version"`
	BaseImage     string        `json:"base_image"`
	ImageReady    bool          `json:"image_ready"`
	ActiveRunID   string        `json:"active_run_id,omitempty"`
	Presets       []BenchPreset `json:"presets"`
	Error         string        `json:"error,omitempty"`
}

// StartBenchRequest is submitted by the frontend/API client to start a benchmark run.
type StartBenchRequest struct {
	NodeID     string          `json:"node_id"`
	AppID      string          `json:"app_id"`
	InstanceID string          `json:"instance_id"`
	Preset     string          `json:"preset,omitempty"`
	Cases      []BenchCaseSpec `json:"cases,omitempty"`
	ModelName  string          `json:"model_name,omitempty"`
	Endpoint   string          `json:"endpoint,omitempty"`
	Note       string          `json:"note,omitempty"`
}

// AgentBenchStartRequest is sent from the control plane to the node agent over yamux.
type AgentBenchStartRequest struct {
	RunID      string          `json:"run_id"`
	AppID      string          `json:"app_id"`
	InstanceID string          `json:"instance_id"`
	Preset     string          `json:"preset,omitempty"`
	Cases      []BenchCaseSpec `json:"cases,omitempty"`
	ModelName  string          `json:"model_name,omitempty"`
	Endpoint   string          `json:"endpoint,omitempty"`
	Note       string          `json:"note,omitempty"`
}

// AgentBenchStartResponse is returned by the node agent when a benchmark run is accepted.
type AgentBenchStartResponse struct {
	RunID      string          `json:"run_id"`
	AppID      string          `json:"app_id"`
	InstanceID string          `json:"instance_id"`
	ModelName  string          `json:"model_name"`
	Endpoint   string          `json:"endpoint"`
	AppVersion string          `json:"app_version"`
	Devices    string          `json:"devices"`
	TPSize     int             `json:"tp_size"`
	Preset     string          `json:"preset"`
	RemoteDir  string          `json:"remote_dir"`
	Cases      []BenchCaseSpec `json:"cases"`
	Status     string          `json:"status"`
	StartedAt  time.Time       `json:"started_at"`
}

// BenchCardSample stores a single card hardware sample compatible with hardware.jsonl.
type BenchCardSample struct {
	Index        int     `json:"index"`
	TempC        float64 `json:"temp_c"`
	PowerW       float64 `json:"power_w"`
	PowerCapW    float64 `json:"power_cap_w"`
	VRAMPct      float64 `json:"vram_pct"`
	UtilPct      float64 `json:"util_pct"`
	VRAMUsedMiB  int     `json:"vram_used_mib"`
	VRAMTotalMiB int     `json:"vram_total_mib"`
}

// BenchHardwareSample represents one timestamped hardware.jsonl row.
type BenchHardwareSample struct {
	Ts          float64           `json:"ts"`
	Accelerator string            `json:"accelerator"`
	Cards       []BenchCardSample `json:"cards"`
}

// BenchHardwareSummary summarizes peak and average metrics across target accelerator cards.
type BenchHardwareSummary struct {
	TargetDevices []int   `json:"target_devices"`
	SampleCount   int     `json:"sample_count"`
	PeakUtilPct   float64 `json:"peak_util_pct"`
	AvgUtilPct    float64 `json:"avg_util_pct"`
	PeakVRAMMiB   int     `json:"peak_vram_mib"`
	PeakVRAMPct   float64 `json:"peak_vram_pct"`
	PeakPowerW    float64 `json:"peak_power_w"`
	AvgPowerW     float64 `json:"avg_power_w"`
	PeakTempC     float64 `json:"peak_temp_c"`
}

// BenchCaseResult captures metrics and latency percentiles for one executed case.
type BenchCaseResult struct {
	ID          int64   `json:"id,omitempty"`
	RunID       string  `json:"run_id,omitempty"`
	CaseName    string  `json:"case_name"`
	Parallel    int     `json:"parallel"`
	NumRequests int     `json:"num_requests"`
	InTokens    int     `json:"in_tokens"`
	OutTokens   int     `json:"out_tokens"`
	Success     int     `json:"success"`
	Failed      int     `json:"failed"`
	SuccessRate float64 `json:"success_rate"`
	QPS         float64 `json:"qps"`
	OutTokS     float64 `json:"out_tok_s"`
	TotalTokS   float64 `json:"total_tok_s"`
	TTFTAvgS    float64 `json:"ttft_avg_s"`
	TTFTP50S    float64 `json:"ttft_p50_s"`
	TTFTP95S    float64 `json:"ttft_p95_s"`
	TTFTP99S    float64 `json:"ttft_p99_s"`
	TPOTAvgS    float64 `json:"tpot_avg_s"`
	TPOTP95S    float64 `json:"tpot_p95_s"`
	LatencyAvgS float64 `json:"latency_avg_s"`
	LatencyP95S float64 `json:"latency_p95_s"`
}

// BenchRunDetail represents a full benchmark run record, case results, hardware trace, and Markdown report.
type BenchRunDetail struct {
	ID              string                `json:"id"`
	NodeID          string                `json:"node_id"`
	AppID           string                `json:"app_id"`
	InstanceID      string                `json:"instance_id"`
	ModelName       string                `json:"model_name"`
	Endpoint        string                `json:"endpoint"`
	AppVersion      string                `json:"app_version"`
	Devices         string                `json:"devices"`
	TPSize          int                   `json:"tp_size"`
	Preset          string                `json:"preset"`
	Status          string                `json:"status"`
	Note            string                `json:"note"`
	ErrorMsg        string                `json:"error_msg"`
	RemoteDir       string                `json:"remote_dir"`
	ReportMD        string                `json:"report_md"`
	OperatorID      string                `json:"operator_id"`
	CasesSpec       []BenchCaseSpec       `json:"cases_spec,omitempty"`
	HardwareSummary *BenchHardwareSummary `json:"hardware_summary,omitempty"`
	HardwareSamples []BenchHardwareSample `json:"hardware_samples,omitempty"`
	Cases           []BenchCaseResult     `json:"cases"`
	CurrentCase     string                `json:"current_case,omitempty"`
	CaseIndex       int                   `json:"case_index,omitempty"`
	TotalCases      int                   `json:"total_cases,omitempty"`
	StartedAt       *time.Time            `json:"started_at,omitempty"`
	FinishedAt      *time.Time            `json:"finished_at,omitempty"`
	CreatedAt       time.Time             `json:"created_at"`
}

// BenchCompareResponse returns multiple benchmark runs for side-by-side comparison.
type BenchCompareResponse struct {
	Runs []BenchRunDetail `json:"runs"`
}

// BenchStatusEvent is emitted over SSE when benchmark progress changes.
type BenchStatusEvent struct {
	RunID       string `json:"run_id"`
	Status      string `json:"status"`
	CurrentCase string `json:"current_case,omitempty"`
	CaseIndex   int    `json:"case_index,omitempty"`
	TotalCases  int    `json:"total_cases,omitempty"`
	Message     string `json:"message,omitempty"`
}

// BenchLogEvent is emitted over SSE for scrubbed container stdout/stderr lines.
type BenchLogEvent struct {
	RunID    string `json:"run_id"`
	CaseName string `json:"case_name,omitempty"`
	Stream   string `json:"stream"`
	Line     string `json:"line"`
	Ts       string `json:"ts"`
}

// BenchHardwareEvent wraps a hardware sample frame emitted over SSE.
type BenchHardwareEvent struct {
	RunID  string              `json:"run_id"`
	Sample BenchHardwareSample `json:"sample"`
}

// BenchCaseDoneEvent is emitted over SSE when a single concurrency case finishes.
type BenchCaseDoneEvent struct {
	RunID string          `json:"run_id"`
	Case  BenchCaseResult `json:"case"`
}

// BenchDoneEvent is the terminal SSE frame carrying complete persisted benchmark state.
type BenchDoneEvent struct {
	RunID           string                `json:"run_id"`
	Status          string                `json:"status"`
	ErrorMsg        string                `json:"error_msg,omitempty"`
	ReportMD        string                `json:"report_md,omitempty"`
	HardwareSummary *BenchHardwareSummary `json:"hardware_summary,omitempty"`
	HardwareSamples []BenchHardwareSample `json:"hardware_samples,omitempty"`
	Cases           []BenchCaseResult     `json:"cases"`
	FinishedAt      *time.Time            `json:"finished_at,omitempty"`
	Run             *BenchRunDetail       `json:"run,omitempty"`
}
