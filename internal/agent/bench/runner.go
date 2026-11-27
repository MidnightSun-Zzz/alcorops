package bench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alcorops/alcorops/internal/agent/apps"
	"github.com/alcorops/alcorops/internal/shared/manifest"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

var (
	ErrBusy     = errors.New("another benchmark run is already active on this node")
	ErrNotFound = errors.New("benchmark run not found")

	runIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	cnameStripRe = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)
)

// SecretScrubber masks sensitive tokens in logs and error strings.
type SecretScrubber struct {
	secrets []string
}

func NewSecretScrubber(secrets ...string) *SecretScrubber {
	var clean []string
	seen := make(map[string]bool)
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if len(s) < 4 || strings.EqualFold(s, "EMPTY") || seen[s] {
			continue
		}
		seen[s] = true
		clean = append(clean, s)
	}
	return &SecretScrubber{secrets: clean}
}

func (sc *SecretScrubber) Scrub(text string) string {
	if sc == nil || len(sc.secrets) == 0 || text == "" {
		return text
	}
	out := text
	for _, s := range sc.secrets {
		out = strings.ReplaceAll(out, s, "***")
	}
	return out
}

type RunCaseExecutor func(
	ctx context.Context,
	cfg RunnerConfig,
	benchRoot string,
	runID string,
	caseName string,
	containerName string,
	apiKey string,
	onLog func(stream, line string),
) error

type StopContainerFunc func(containerName string)

type benchSSEFrame struct {
	Event string
	Data  []byte
}

type benchRunState struct {
	mu               sync.Mutex
	detail           protocol.BenchRunDetail
	cancelled        bool
	cancel           context.CancelFunc
	currentContainer string
	frames           []benchSSEFrame
	subs             map[chan benchSSEFrame]struct{}
	done             bool
	scrubber         *SecretScrubber
	hwSamples        []protocol.BenchHardwareSample
	completedCases   []protocol.BenchCaseResult
}

func newBenchRunState(detail protocol.BenchRunDetail, cancel context.CancelFunc, scrubber *SecretScrubber) *benchRunState {
	return &benchRunState{
		detail:   detail,
		cancel:   cancel,
		subs:     make(map[chan benchSSEFrame]struct{}),
		scrubber: scrubber,
	}
}

func (s *benchRunState) emit(event string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	frame := benchSSEFrame{Event: event, Data: b}

	s.mu.Lock()
	// Bound buffered log frames so long runs cannot exhaust agent memory.
	if event == "log" && len(s.frames) >= 2400 {
		trimmed := make([]benchSSEFrame, 0, len(s.frames))
		droppedLog := false
		for _, f := range s.frames {
			if !droppedLog && f.Event == "log" {
				droppedLog = true
				continue
			}
			trimmed = append(trimmed, f)
		}
		s.frames = trimmed
	}
	s.frames = append(s.frames, frame)
	if event == "done" {
		s.done = true
	}
	subs := make([]chan benchSSEFrame, 0, len(s.subs))
	for ch := range s.subs {
		subs = append(subs, ch)
	}
	s.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- frame:
		default:
			// Slow subscriber; drop oldest only if needed or skip non-terminal frame.
			if event == "done" || event == "case_done" {
				select {
				case <-ch:
				default:
				}
				select {
				case ch <- frame:
				default:
				}
			}
		}
	}
}

func (s *benchRunState) subscribe() (replay []benchSSEFrame, ch chan benchSSEFrame, done bool, unsub func()) {
	ch = make(chan benchSSEFrame, 256)
	s.mu.Lock()
	replay = append([]benchSSEFrame(nil), s.frames...)
	done = s.done
	if !done {
		s.subs[ch] = struct{}{}
	}
	s.mu.Unlock()

	unsub = func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
	return replay, ch, done, unsub
}

// Runner manages offline EvalScope benchmark execution on a single compute node.
type Runner struct {
	BenchRoot      string
	Apps           *apps.Manager
	SampleInterval time.Duration
	RunCaseCmd     RunCaseExecutor
	StopContainer  StopContainerFunc
	SummarizeCmd   SummarizeExecutor

	mu     sync.Mutex
	active *benchRunState
	runs   map[string]*benchRunState
}

func NewRunner(benchRoot string, appsMgr *apps.Manager) *Runner {
	if strings.TrimSpace(benchRoot) == "" {
		benchRoot = "/data/ai/bench"
	}
	r := &Runner{
		BenchRoot:      benchRoot,
		Apps:           appsMgr,
		SampleInterval: 2 * time.Second,
		runs:           make(map[string]*benchRunState),
	}
	r.RunCaseCmd = r.defaultRunCaseCmd
	r.StopContainer = defaultStopContainer
	r.SummarizeCmd = defaultSummarizeExecutor
	return r
}

// PresetsInfo returns runner readiness, active lock state, and parsed presets.
func (r *Runner) PresetsInfo(ctx context.Context) protocol.BenchPresetsResponse {
	resp := protocol.BenchPresetsResponse{
		Presets: []protocol.BenchPreset{},
	}

	r.mu.Lock()
	if r.active != nil {
		resp.ActiveRunID = r.active.detail.ID
	}
	r.mu.Unlock()

	cfg, err := LoadRunnerConfig(r.BenchRoot)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	resp.Engine = cfg.Engine
	resp.EngineVersion = cfg.EngineVersion
	resp.BaseImage = cfg.BaseImage

	if r.Apps != nil && r.Apps.Docker != nil {
		resp.ImageReady = r.Apps.Docker.ImageExists(ctx, cfg.BaseImage)
	} else {
		resp.ImageReady = true
	}

	presets, err := LoadPresets(r.BenchRoot)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	resp.Presets = presets
	resp.Available = resp.ImageReady
	return resp
}

// Start validates inputs, acquires the node-level bench lock, writes meta.json,
// and launches asynchronous benchmark execution.
func (r *Runner) Start(ctx context.Context, req protocol.AgentBenchStartRequest) (protocol.AgentBenchStartResponse, error) {
	if !runIDPattern.MatchString(req.RunID) {
		return protocol.AgentBenchStartResponse{}, fmt.Errorf("invalid run_id %q", req.RunID)
	}
	if r.Apps == nil {
		return protocol.AgentBenchStartResponse{}, fmt.Errorf("apps manager unavailable")
	}

	cfg, err := LoadRunnerConfig(r.BenchRoot)
	if err != nil {
		return protocol.AgentBenchStartResponse{}, err
	}
	if r.Apps.Docker != nil && !r.Apps.Docker.ImageExists(ctx, cfg.BaseImage) {
		return protocol.AgentBenchStartResponse{}, fmt.Errorf("offline benchmark image %q not found locally", cfg.BaseImage)
	}

	inst, err := r.Apps.ResolveInstance(req.AppID, req.InstanceID)
	if err != nil {
		return protocol.AgentBenchStartResponse{}, err
	}

	endpoint := strings.TrimSpace(req.Endpoint)
	if endpoint == "" {
		port := strings.TrimSpace(inst.Port())
		if port == "" {
			return protocol.AgentBenchStartResponse{}, fmt.Errorf("instance %s has no port configured", inst.Ref())
		}
		endpoint = fmt.Sprintf("http://127.0.0.1:%s/v1/chat/completions", port)
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		return protocol.AgentBenchStartResponse{}, fmt.Errorf("endpoint must start with http:// or https://")
	}

	modelEnv := strings.TrimSpace(inst.Manifest.API.ServedModelEnv)
	if modelEnv == "" {
		modelEnv = "SVC_SERVED_MODEL_NAME"
	}
	modelName := strings.TrimSpace(req.ModelName)
	if modelName == "" {
		modelName = strings.TrimSpace(inst.Env[modelEnv])
	}
	if modelName == "" {
		return protocol.AgentBenchStartResponse{}, fmt.Errorf("served model name is required (missing %s)", modelEnv)
	}

	apiKeyEnv := strings.TrimSpace(inst.Manifest.API.APIKeyEnv)
	if apiKeyEnv == "" {
		apiKeyEnv = "SVC_API_KEY"
	}
	apiKey := strings.TrimSpace(inst.Env[apiKeyEnv])
	if apiKey == "" {
		apiKey = "EMPTY"
	}

	tokenizerHost := strings.TrimSpace(inst.Env["SVC_MODEL_HOST_DIR"])
	tokenizerContainer, err := resolveTokenizerContainerPath(cfg.ModelsRoot, tokenizerHost)
	if err != nil {
		return protocol.AgentBenchStartResponse{}, err
	}

	presetName := strings.TrimSpace(req.Preset)
	cases := req.Cases
	if len(cases) == 0 {
		if presetName == "" {
			presetName = "smoke"
		}
		presets, err := LoadPresets(r.BenchRoot)
		if err != nil {
			return protocol.AgentBenchStartResponse{}, err
		}
		var found *protocol.BenchPreset
		for i := range presets {
			if presets[i].ID == presetName {
				found = &presets[i]
				break
			}
		}
		if found == nil {
			return protocol.AgentBenchStartResponse{}, fmt.Errorf("preset %q not found", presetName)
		}
		cases = found.Cases
	} else if presetName == "" {
		presetName = "custom"
	}

	if err := validateCases(cases); err != nil {
		return protocol.AgentBenchStartResponse{}, err
	}

	tpSize, _ := strconv.Atoi(strings.TrimSpace(inst.Env["SVC_TP_SIZE"]))
	if tpSize <= 0 {
		if devs := manifest.ParseDeviceList(inst.Devices()); len(devs) > 0 {
			tpSize = len(devs)
		} else {
			tpSize = 1
		}
	}

	r.mu.Lock()
	if r.active != nil {
		activeID := r.active.detail.ID
		r.mu.Unlock()
		return protocol.AgentBenchStartResponse{}, fmt.Errorf("%w: %s", ErrBusy, activeID)
	}

	runDir := filepath.Join(r.BenchRoot, "runs", req.RunID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		r.mu.Unlock()
		return protocol.AgentBenchStartResponse{}, fmt.Errorf("create run dir: %w", err)
	}

	now := time.Now().UTC()
	metaDoc := map[string]any{
		"run_id":         req.RunID,
		"started_at":     now.Format(time.RFC3339Nano),
		"url":            endpoint,
		"model":          modelName,
		"tokenizer_host": tokenizerHost,
		"preset":         presetName,
		"target": map[string]any{
			"app_ref": inst.Ref(),
			"project": inst.Project,
			"version": inst.Version(),
			"devices": inst.Devices(),
			"tp":      strconv.Itoa(tpSize),
			"port":    inst.Port(),
		},
		"cases": cases,
	}
	metaBytes, _ := json.MarshalIndent(metaDoc, "", "  ")
	if err := os.WriteFile(filepath.Join(runDir, "meta.json"), metaBytes, 0o644); err != nil {
		r.mu.Unlock()
		return protocol.AgentBenchStartResponse{}, fmt.Errorf("write meta.json: %w", err)
	}

	runCtx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.DefaultTimeout)*time.Second)
	detail := protocol.BenchRunDetail{
		ID:         req.RunID,
		AppID:      inst.AppID,
		InstanceID: inst.InstanceID,
		ModelName:  modelName,
		Endpoint:   endpoint,
		AppVersion: inst.Version(),
		Devices:    inst.Devices(),
		TPSize:     tpSize,
		Preset:     presetName,
		Status:     "running",
		Note:       req.Note,
		RemoteDir:  runDir,
		CasesSpec:  cases,
		TotalCases: len(cases),
		Cases:      []protocol.BenchCaseResult{},
		StartedAt:  &now,
		CreatedAt:  now,
	}
	state := newBenchRunState(detail, cancel, NewSecretScrubber(apiKey))
	r.active = state
	r.runs[req.RunID] = state
	r.mu.Unlock()

	go r.execute(runCtx, state, cfg, inst.Ref(), apiKey, tokenizerContainer)

	return protocol.AgentBenchStartResponse{
		RunID:      req.RunID,
		AppID:      inst.AppID,
		InstanceID: inst.InstanceID,
		ModelName:  modelName,
		Endpoint:   endpoint,
		AppVersion: inst.Version(),
		Devices:    inst.Devices(),
		TPSize:     tpSize,
		Preset:     presetName,
		RemoteDir:  runDir,
		Cases:      cases,
		Status:     "running",
		StartedAt:  now,
	}, nil
}

func resolveTokenizerContainerPath(modelsRoot, tokenizerHost string) (string, error) {
	if tokenizerHost == "" {
		return "", nil
	}
	root := modelsRoot
	if resolved, err := filepath.EvalSymlinks(modelsRoot); err == nil {
		root = resolved
	} else if abs, err := filepath.Abs(modelsRoot); err == nil {
		root = abs
	}
	target := tokenizerHost
	if resolved, err := filepath.EvalSymlinks(tokenizerHost); err == nil {
		target = resolved
	} else if abs, err := filepath.Abs(tokenizerHost); err == nil {
		target = abs
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("tokenizer path %q must be inside %s", tokenizerHost, modelsRoot)
	}
	return filepath.ToSlash(filepath.Join("/models", rel)), nil
}

func validateCases(cases []protocol.BenchCaseSpec) error {
	if len(cases) == 0 {
		return fmt.Errorf("at least one benchmark case is required")
	}
	if len(cases) > 20 {
		return fmt.Errorf("too many benchmark cases (%d > 20)", len(cases))
	}
	for i, c := range cases {
		if c.Parallel < 1 || c.Parallel > 512 {
			return fmt.Errorf("case %d: parallel must be between 1 and 512", i+1)
		}
		if c.Number < 1 || c.Number > 100000 {
			return fmt.Errorf("case %d: number of requests must be between 1 and 100000", i+1)
		}
		if c.MinPromptLength < 1 || c.MaxPromptLength < c.MinPromptLength {
			return fmt.Errorf("case %d: invalid prompt length range (%d..%d)", i+1, c.MinPromptLength, c.MaxPromptLength)
		}
		if c.MinTokens < 1 || c.MaxTokens < c.MinTokens {
			return fmt.Errorf("case %d: invalid output token range (%d..%d)", i+1, c.MinTokens, c.MaxTokens)
		}
	}
	return nil
}

func (r *Runner) execute(
	runCtx context.Context,
	state *benchRunState,
	cfg RunnerConfig,
	appRef string,
	apiKey string,
	tokenizerContainer string,
) {
	defer func() {
		state.cancel()
		r.mu.Lock()
		if r.active == state {
			r.active = nil
		}
		r.mu.Unlock()
		time.AfterFunc(15*time.Minute, func() {
			r.mu.Lock()
			if cur, ok := r.runs[state.detail.ID]; ok && cur == state && r.active != state {
				delete(r.runs, state.detail.ID)
			}
			r.mu.Unlock()
		})
	}()

	runID := state.detail.ID
	runDir := state.detail.RemoteDir
	specs := state.detail.CasesSpec
	targetDevices := manifest.ParseDeviceList(state.detail.Devices)

	state.emit("status", protocol.BenchStatusEvent{
		RunID:      runID,
		Status:     "running",
		TotalCases: len(specs),
		Message:    fmt.Sprintf("starting %d benchmark case(s) on %s", len(specs), appRef),
	})

	hwStop := make(chan struct{})
	hwDone := make(chan struct{})
	go r.sampleHardwareLoop(runCtx, hwStop, hwDone, state, filepath.Join(runDir, "hardware.jsonl"))

	var runErrMsg string
	for idx, c := range specs {
		state.mu.Lock()
		cancelled := state.cancelled
		state.mu.Unlock()
		if cancelled || runCtx.Err() != nil {
			break
		}

		caseName := FormatCaseName(idx+1, c)
		caseDir := filepath.Join(runDir, caseName)
		if err := os.MkdirAll(caseDir, 0o755); err != nil {
			runErrMsg = state.scrubber.Scrub(err.Error())
			break
		}

		readTO := c.ReadTimeout
		if readTO <= 0 {
			readTO = 600
		}
		connTO := c.ConnectTimeout
		if connTO <= 0 {
			connTO = 30
		}
		caseCfg := map[string]any{
			"url":               state.detail.Endpoint,
			"model":             state.detail.ModelName,
			"api":               "openai",
			"dataset":           "random",
			"stream":            true,
			"parallel":          c.Parallel,
			"number":            c.Number,
			"min_prompt_length": c.MinPromptLength,
			"max_prompt_length": c.MaxPromptLength,
			"min_tokens":        c.MinTokens,
			"max_tokens":        c.MaxTokens,
			"prefix_length":     c.PrefixLength,
			"read_timeout":      readTO,
			"connect_timeout":   connTO,
			"result_dir":        fmt.Sprintf("/bench/runs/%s/%s", runID, caseName),
		}
		if tokenizerContainer != "" {
			caseCfg["tokenizer_path"] = tokenizerContainer
		}
		cfgBytes, _ := json.MarshalIndent(caseCfg, "", "  ")
		if err := os.WriteFile(filepath.Join(caseDir, "case.json"), cfgBytes, 0o644); err != nil {
			runErrMsg = state.scrubber.Scrub(err.Error())
			break
		}

		state.mu.Lock()
		state.detail.CurrentCase = caseName
		state.detail.CaseIndex = idx + 1
		state.mu.Unlock()

		state.emit("status", protocol.BenchStatusEvent{
			RunID:       runID,
			Status:      "running",
			CurrentCase: caseName,
			CaseIndex:   idx + 1,
			TotalCases:  len(specs),
			Message:     fmt.Sprintf("[%d/%d] running %s (parallel=%d, num=%d, in=%d, out=%d)", idx+1, len(specs), caseName, c.Parallel, c.Number, c.MinPromptLength, c.MaxTokens),
		})
		emitLogLine(state, caseName, "system", fmt.Sprintf("==> [%d/%d] Running %s (parallel=%d, num=%d, in=%d, out=%d)",
			idx+1, len(specs), caseName, c.Parallel, c.Number, c.MinPromptLength, c.MaxTokens))

		cname := deterministicContainerName(runID, idx+1)
		state.mu.Lock()
		state.currentContainer = cname
		state.mu.Unlock()

		caseErr := r.RunCaseCmd(runCtx, cfg, r.BenchRoot, runID, caseName, cname, apiKey, func(stream, line string) {
			emitLogLine(state, caseName, stream, line)
		})

		state.mu.Lock()
		state.currentContainer = ""
		cancelled = state.cancelled
		state.mu.Unlock()

		if cancelled || runCtx.Err() == context.Canceled {
			emitLogLine(state, caseName, "system", "benchmark cancelled by user")
			break
		}

		_, hasResultErr := os.Stat(filepath.Join(caseDir, "result.json"))
		if hasResultErr == nil {
			caseRes := ParseCaseResult(caseDir, caseName, c)
			caseRes.RunID = runID
			state.mu.Lock()
			state.completedCases = append(state.completedCases, caseRes)
			state.detail.Cases = append([]protocol.BenchCaseResult(nil), state.completedCases...)
			state.mu.Unlock()
			state.emit("case_done", protocol.BenchCaseDoneEvent{RunID: runID, Case: caseRes})
		}

		if caseErr != nil {
			scrubbed := state.scrubber.Scrub(caseErr.Error())
			if hasResultErr != nil {
				runErrMsg = fmt.Sprintf("case %s failed: %s", caseName, scrubbed)
				emitLogLine(state, caseName, "stderr", runErrMsg)
				break
			}
			emitLogLine(state, caseName, "stderr", fmt.Sprintf("warning: case %s exited with error: %s", caseName, scrubbed))
		}
	}

	close(hwStop)
	<-hwDone

	state.mu.Lock()
	samples := append([]protocol.BenchHardwareSample(nil), state.hwSamples...)
	cancelled := state.cancelled
	state.mu.Unlock()

	if len(samples) == 0 {
		if loaded, err := LoadHardwareJSONL(filepath.Join(runDir, "hardware.jsonl")); err == nil {
			samples = loaded
		}
	}
	hwSummary := SummarizeHardware(samples, targetDevices)
	downsampled := DownsampleHardware(samples, 300)

	sumCtx, sumCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer sumCancel()
	startedStr := ""
	if state.detail.StartedAt != nil {
		startedStr = state.detail.StartedAt.Format(time.RFC3339)
	}
	cases, reportMD, sumErr := RunSummarize(
		sumCtx,
		r.BenchRoot,
		runDir,
		runID,
		cfg,
		struct {
			Model      string
			Endpoint   string
			AppRef     string
			AppVersion string
			Devices    string
			TPSize     int
			StartedAt  string
			Preset     string
		}{
			Model:      state.detail.ModelName,
			Endpoint:   state.detail.Endpoint,
			AppRef:     appRef,
			AppVersion: state.detail.AppVersion,
			Devices:    state.detail.Devices,
			TPSize:     state.detail.TPSize,
			StartedAt:  startedStr,
			Preset:     state.detail.Preset,
		},
		specs,
		hwSummary,
		r.SummarizeCmd,
	)
	if sumErr != nil {
		emitLogLine(state, "", "stderr", "summarize note: "+state.scrubber.Scrub(sumErr.Error()))
	}

	finishedAt := time.Now().UTC()
	finalStatus := "succeeded"
	if cancelled {
		finalStatus = "cancelled"
	} else if runErrMsg != "" || len(cases) == 0 {
		finalStatus = "failed"
		if runErrMsg == "" {
			if runCtx.Err() == context.DeadlineExceeded {
				runErrMsg = "benchmark timed out"
			} else {
				runErrMsg = "benchmark finished with no completed case results"
			}
		}
	}

	state.mu.Lock()
	state.detail.Status = finalStatus
	state.detail.ErrorMsg = state.scrubber.Scrub(runErrMsg)
	state.detail.ReportMD = state.scrubber.Scrub(reportMD)
	state.detail.HardwareSummary = &hwSummary
	state.detail.HardwareSamples = downsampled
	if cases == nil {
		cases = []protocol.BenchCaseResult{}
	}
	state.detail.Cases = cases
	state.detail.CurrentCase = ""
	state.detail.FinishedAt = &finishedAt
	detailCopy := state.detail
	state.mu.Unlock()

	state.emit("done", protocol.BenchDoneEvent{
		RunID:           runID,
		Status:          finalStatus,
		ErrorMsg:        detailCopy.ErrorMsg,
		ReportMD:        detailCopy.ReportMD,
		HardwareSummary: &hwSummary,
		HardwareSamples: downsampled,
		Cases:           cases,
		FinishedAt:      &finishedAt,
		Run:             &detailCopy,
	})
}

func emitLogLine(state *benchRunState, caseName, stream, line string) {
	clean := state.scrubber.Scrub(line)
	state.emit("log", protocol.BenchLogEvent{
		RunID:    state.detail.ID,
		CaseName: caseName,
		Stream:   stream,
		Line:     clean,
		Ts:       time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (r *Runner) sampleHardwareLoop(
	ctx context.Context,
	stopCh <-chan struct{},
	doneCh chan<- struct{},
	state *benchRunState,
	jsonlPath string,
) {
	defer close(doneCh)
	if r.Apps == nil || r.Apps.Prober == nil {
		return
	}
	interval := r.SampleInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}

	f, err := os.OpenFile(jsonlPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		defer f.Close()
	}

	sampleOnce := func() {
		probeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		snap, perr := r.Apps.Prober.Probe(probeCtx)
		if perr != nil {
			return
		}
		sample := protocol.BenchHardwareSample{
			Ts:          float64(time.Now().UnixNano()) / 1e9,
			Accelerator: snap.Accelerator,
			Cards:       make([]protocol.BenchCardSample, 0, len(snap.Cards)),
		}
		for _, c := range snap.Cards {
			sample.Cards = append(sample.Cards, protocol.BenchCardSample{
				Index:        c.Index,
				TempC:        c.TempC,
				PowerW:       c.PowerW,
				PowerCapW:    c.PowerCapW,
				VRAMPct:      c.VRAMPct,
				UtilPct:      c.UtilPct,
				VRAMUsedMiB:  c.VRAMUsedMiB,
				VRAMTotalMiB: c.VRAMTotalMiB,
			})
		}
		if f != nil {
			if b, jerr := json.Marshal(sample); jerr == nil {
				_, _ = f.Write(append(b, '\n'))
			}
		}
		state.mu.Lock()
		state.hwSamples = append(state.hwSamples, sample)
		state.mu.Unlock()
		state.emit("hardware", protocol.BenchHardwareEvent{
			RunID:  state.detail.ID,
			Sample: sample,
		})
	}

	sampleOnce()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			sampleOnce()
		}
	}
}

func deterministicContainerName(runID string, caseIdx int) string {
	sanitized := cnameStripRe.ReplaceAllString(runID, "-")
	sanitized = strings.Trim(sanitized, ".-")
	if len(sanitized) > 36 {
		sanitized = sanitized[:36]
	}
	if sanitized == "" {
		sanitized = "run"
	}
	return fmt.Sprintf("alcorops-bench-%s-c%d", sanitized, caseIdx)
}

func (r *Runner) defaultRunCaseCmd(
	ctx context.Context,
	cfg RunnerConfig,
	benchRoot string,
	runID string,
	caseName string,
	containerName string,
	apiKey string,
	onLog func(stream, line string),
) error {
	args := []string{
		"run", "--rm", "--pull=never",
		"--name", containerName,
		"--label", "alcorops.bench=true",
		"--label", "alcorops.bench.run_id=" + runID,
		"--network", "host",
		"--restart", "no",
		"-w", "/bench",
		"-e", "HF_HUB_OFFLINE=1",
		"-e", "TRANSFORMERS_OFFLINE=1",
		"-e", "MODELSCOPE_OFFLINE=1",
		"-e", "DO_NOT_TRACK=1",
		"-e", "PYTHONUNBUFFERED=1",
		"-e", "BENCH_API_KEY",
		"-v", cfg.RuntimePath + ":/runtime:ro",
		"-v", benchRoot + ":/bench:rw",
		"-v", cfg.ModelsRoot + ":/models:ro",
		"--entrypoint", "",
		cfg.BaseImage,
		"/runtime/bin/python3.11",
		"/bench/scripts/run_case.py",
		fmt.Sprintf("/bench/runs/%s/%s/case.json", runID, caseName),
	}

	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), "BENCH_API_KEY="+apiKey)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	var wg sync.WaitGroup
	scanPipe := func(stream string, rdr io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(rdr)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			if onLog != nil {
				onLog(stream, sc.Text())
			}
		}
	}
	wg.Add(2)
	go scanPipe("stdout", stdoutPipe)
	go scanPipe("stderr", stderrPipe)

	wg.Wait()
	return cmd.Wait()
}

func defaultStopContainer(containerName string) {
	if strings.TrimSpace(containerName) == "" {
		return
	}
	stopCtx, cancelStop := context.WithTimeout(context.Background(), 10*time.Second)
	_ = exec.CommandContext(stopCtx, "docker", "stop", "-t", "5", containerName).Run()
	cancelStop()

	rmCtx, cancelRM := context.WithTimeout(context.Background(), 10*time.Second)
	_ = exec.CommandContext(rmCtx, "docker", "rm", "-f", containerName).Run()
	cancelRM()
}

// Cancel stops an active benchmark run and forces cleanup of its running container.
func (r *Runner) Cancel(runID string) error {
	r.mu.Lock()
	state := r.runs[runID]
	if state == nil && r.active != nil && r.active.detail.ID == runID {
		state = r.active
	}
	r.mu.Unlock()
	if state == nil {
		return ErrNotFound
	}

	state.mu.Lock()
	if state.done {
		state.mu.Unlock()
		return nil
	}
	state.cancelled = true
	cname := state.currentContainer
	cancel := state.cancel
	state.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if cname != "" && r.StopContainer != nil {
		r.StopContainer(cname)
	}
	return nil
}

// GetRun returns a snapshot of an in-memory benchmark run.
func (r *Runner) GetRun(runID string) (*protocol.BenchRunDetail, error) {
	r.mu.Lock()
	state := r.runs[runID]
	r.mu.Unlock()
	if state == nil {
		return nil, ErrNotFound
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	cp := state.detail
	cp.Cases = append([]protocol.BenchCaseResult(nil), state.detail.Cases...)
	return &cp, nil
}

// Stream writes buffered and live SSE frames for a benchmark run until completion or client disconnect.
func (r *Runner) Stream(ctx context.Context, runID string, w http.ResponseWriter, flusher http.Flusher) error {
	r.mu.Lock()
	state := r.runs[runID]
	r.mu.Unlock()
	if state == nil {
		return ErrNotFound
	}

	replay, ch, done, unsub := state.subscribe()
	defer unsub()

	for _, f := range replay {
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", f.Event, f.Data); err != nil {
			return err
		}
	}
	if flusher != nil {
		flusher.Flush()
	}
	if done {
		return nil
	}

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
		case f := <-ch:
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", f.Event, f.Data); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			if f.Event == "done" {
				return nil
			}
		}
	}
}
