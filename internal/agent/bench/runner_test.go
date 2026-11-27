package bench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alcorops/alcorops/internal/agent/accel"
	"github.com/alcorops/alcorops/internal/agent/apps"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

type fakeProber struct{}

func (f fakeProber) Type() string { return "dcu" }
func (f fakeProber) Probe(ctx context.Context) (protocol.HardwareSnapshot, error) {
	return protocol.HardwareSnapshot{
		Accelerator: "dcu",
		Hostname:    "test-node",
		CollectedAt: time.Now().UTC(),
		Cards: []protocol.CardMetrics{
			{Index: 0, TempC: 50, PowerW: 210, PowerCapW: 400, VRAMUsedMiB: 60000, VRAMTotalMiB: 65520, VRAMPct: 91.5, UtilPct: 75},
			{Index: 1, TempC: 52, PowerW: 220, PowerCapW: 400, VRAMUsedMiB: 60100, VRAMTotalMiB: 65520, VRAMPct: 91.7, UtilPct: 85},
			{Index: 2, TempC: 40, PowerW: 90, PowerCapW: 400, VRAMUsedMiB: 1000, VRAMTotalMiB: 65520, VRAMPct: 1.5, UtilPct: 0},
		},
	}, nil
}

func setupTestBenchWorkspace(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	modelsRoot := filepath.Join(root, "models")
	benchRoot := filepath.Join(root, "bench")

	modelDir := filepath.Join(modelsRoot, "DemoModel")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(appsRoot, "demo-llm")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	serviceYAML := `schema_version: 1
id: demo-llm
name: Demo LLM
category: llm
runtime: vllm
api:
  protocol: openai-chat
  served_model_env: SVC_SERVED_MODEL_NAME
  api_key_env: SVC_API_KEY
`
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	envContent := "COMPOSE_PROJECT_NAME=demo-llm-1\nSVC_INSTANCE_ID=1\nSVC_VERSION=v1.0\nSVC_PORT=8000\nSVC_DEVICES=0,1\nSVC_TP_SIZE=2\nSVC_SERVED_MODEL_NAME=Demo-7B\nSVC_MODEL_HOST_DIR=" + modelDir + "\nSVC_API_KEY=sk-top-secret-key-999\n"
	if err := os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte(envContent), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(benchRoot, "presets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(benchRoot, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	runnerYAML := "schema_version: 1\nengine: evalscope\nengine_version: \"1.14.1\"\nbase_image: local/evalscope:test\nruntime_path: " + filepath.Join(benchRoot, "runtime") + "\nmodels_root: " + modelsRoot + "\ndefault_timeout: 600\n"
	if err := os.WriteFile(filepath.Join(benchRoot, "runner.yaml"), []byte(runnerYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	smokeJSON := `{"name":"smoke","description":"Smoke preset","cases":[{"parallel":1,"number":4,"min_prompt_length":64,"max_prompt_length":64,"min_tokens":32,"max_tokens":32}]}`
	if err := os.WriteFile(filepath.Join(benchRoot, "presets", "smoke.json"), []byte(smokeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	// macOS AppleDouble hidden file that must be ignored
	if err := os.WriteFile(filepath.Join(benchRoot, "presets", "._smoke.json"), []byte{0x00, 0x05, 0x16, 0x07}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(benchRoot, "presets", ".DS_Store"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	return appsRoot, modelsRoot, benchRoot
}

func TestLoadPresetsIgnoresAppleDouble(t *testing.T) {
	_, _, benchRoot := setupTestBenchWorkspace(t)
	presets, err := LoadPresets(benchRoot)
	if err != nil {
		t.Fatalf("LoadPresets failed: %v", err)
	}
	if len(presets) != 1 || presets[0].ID != "smoke" {
		t.Fatalf("expected only smoke preset (ignoring ._*), got %+v", presets)
	}
}

func TestParseCaseResultAndSummarizeHardware(t *testing.T) {
	dir := t.TempDir()
	resultJSON := `{
  "parallel_1_number_4": {
    "metrics": {
      "Success Requests": 4,
      "Failed Requests": 0,
      "Req Throughput (req/s)": 2.4454,
      "Avg Latency (s)": 0.4089,
      "Output Throughput (tok/s)": 78.2518,
      "Total Throughput (tok/s)": 234.7554,
      "Avg TTFT (ms)": 99.73,
      "Avg TPOT (ms)": 9.97
    },
    "percentiles": {
      "rows": [
        {"Percentiles": "50%", "Latency (s)": 0.4164, "TTFT (ms)": 99.83, "TPOT (ms)": 10.20},
        {"Percentiles": "95%", "Latency (s)": 0.4171, "TTFT (ms)": 100.76, "TPOT (ms)": 10.27},
        {"Percentiles": "99%", "Latency (s)": 0.4175, "TTFT (ms)": 101.20, "TPOT (ms)": 10.30}
      ]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(resultJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	res := ParseCaseResult(dir, "c1-p1-in64-out32", protocol.BenchCaseSpec{
		Parallel: 1, Number: 4, MinPromptLength: 64, MaxTokens: 32,
	})
	if res.Success != 4 || res.SuccessRate != 100 || res.QPS != 2.445 || res.OutTokS != 78.25 || res.TotalTokS != 234.76 {
		t.Fatalf("unexpected metrics parsed: %+v", res)
	}
	if res.TTFTAvgS != 0.1 || res.TTFTP50S != 0.1 || res.TTFTP95S != 0.101 || res.TTFTP99S != 0.101 || res.TPOTAvgS != 0.01 || res.TPOTP95S != 0.0103 || res.LatencyP95S != 0.417 {
		t.Fatalf("unexpected percentiles parsed: %+v", res)
	}

	var samples []protocol.BenchHardwareSample
	for i := 0; i < 400; i++ {
		samples = append(samples, protocol.BenchHardwareSample{
			Ts: float64(1000 + i),
			Cards: []protocol.BenchCardSample{
				{Index: 0, UtilPct: 60, PowerW: 200, VRAMPct: 90, VRAMUsedMiB: 60000, TempC: 50},
				{Index: 2, UtilPct: 99, PowerW: 390, VRAMPct: 99, VRAMUsedMiB: 64000, TempC: 80},
			},
		})
	}
	hwSum := SummarizeHardware(samples, []int{0})
	if hwSum.SampleCount != 400 || hwSum.PeakUtilPct != 60 || hwSum.PeakPowerW != 200 || hwSum.PeakTempC != 50 {
		t.Fatalf("expected target device filtering to exclude card 2, got %+v", hwSum)
	}
	ds := DownsampleHardware(samples, 300)
	if len(ds) != 300 || ds[0].Ts != 1000 || ds[len(ds)-1].Ts != 1399 {
		t.Fatalf("unexpected downsample result len=%d first=%v last=%v", len(ds), ds[0].Ts, ds[len(ds)-1].Ts)
	}
}

func TestRunnerExecuteScrubMutexAndCancel(t *testing.T) {
	appsRoot, modelsRoot, benchRoot := setupTestBenchWorkspace(t)
	var prober accel.Prober = fakeProber{}
	mgr := apps.NewManager(appsRoot, modelsRoot, nil, prober)
	runner := NewRunner(benchRoot, mgr)
	runner.SampleInterval = 50 * time.Millisecond

	blockFirst := make(chan struct{})
	firstRunning := make(chan struct{})
	var stopMu sync.Mutex
	var stoppedContainers []string

	runner.RunCaseCmd = func(ctx context.Context, cfg RunnerConfig, bRoot, runID, caseName, cname, apiKey string, onLog func(string, string)) error {
		if apiKey != "sk-top-secret-key-999" {
			t.Errorf("expected local apiKey injection, got %q", apiKey)
		}
		onLog("stdout", "using key sk-top-secret-key-999 for request")
		if runID == "run-1" {
			// Write fake result.json so summarization succeeds
			caseDir := filepath.Join(bRoot, "runs", runID, caseName)
			_ = os.WriteFile(filepath.Join(caseDir, "result.json"), []byte(`{"metrics":{"Success Requests":4,"Failed Requests":0,"Req Throughput (req/s)":2.5,"Output Throughput (tok/s)":80.0,"Total Throughput (tok/s)":200.0,"Avg Latency (s)":0.4,"Avg TTFT (ms)":100.0,"Avg TPOT (ms)":10.0}}`), 0o644)
			return nil
		}
		close(firstRunning)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-blockFirst:
			return nil
		}
	}
	runner.StopContainer = func(cname string) {
		stopMu.Lock()
		stoppedContainers = append(stoppedContainers, cname)
		stopMu.Unlock()
	}
	runner.SummarizeCmd = func(ctx context.Context, benchRoot, runDir, runID string, cfg RunnerConfig) error {
		return nil
	}

	// 1. Run-1 succeeds and scrubs secret from SSE logs and meta.json
	_, err := runner.Start(context.Background(), protocol.AgentBenchStartRequest{
		RunID:      "run-1",
		AppID:      "demo-llm",
		InstanceID: "1",
		Preset:     "smoke",
	})
	if err != nil {
		t.Fatalf("Start run-1 failed: %v", err)
	}

	rec := httptest.NewRecorder()
	if err := runner.Stream(context.Background(), "run-1", rec, rec); err != nil {
		t.Fatalf("Stream run-1 failed: %v", err)
	}
	sseBody := rec.Body.String()
	if strings.Contains(sseBody, "sk-top-secret-key-999") {
		t.Fatalf("SSE output leaked API key: %s", sseBody)
	}
	if !strings.Contains(sseBody, "event: log") || !strings.Contains(sseBody, "event: case_done") || !strings.Contains(sseBody, "event: done") {
		t.Fatalf("SSE output missing expected events: %s", sseBody)
	}
	if !strings.Contains(sseBody, "using key *** for request") {
		t.Fatalf("expected scrubbed secret in SSE log: %s", sseBody)
	}
	metaRaw, _ := os.ReadFile(filepath.Join(benchRoot, "runs", "run-1", "meta.json"))
	if strings.Contains(string(metaRaw), "sk-top-secret-key-999") {
		t.Fatalf("meta.json leaked API key")
	}

	// 2. Run-2 blocks, Run-3 hits ErrBusy, Cancel stops Run-2 and calls StopContainer
	_, err = runner.Start(context.Background(), protocol.AgentBenchStartRequest{
		RunID:      "run-2",
		AppID:      "demo-llm",
		InstanceID: "1",
		Preset:     "smoke",
	})
	if err != nil {
		t.Fatalf("Start run-2 failed: %v", err)
	}
	<-firstRunning

	_, err = runner.Start(context.Background(), protocol.AgentBenchStartRequest{
		RunID:      "run-3",
		AppID:      "demo-llm",
		InstanceID: "1",
		Preset:     "smoke",
	})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy for concurrent run-3, got %v", err)
	}

	if err := runner.Cancel("run-2"); err != nil {
		t.Fatalf("Cancel run-2 failed: %v", err)
	}
	rec2 := httptest.NewRecorder()
	_ = runner.Stream(context.Background(), "run-2", rec2, rec2)

	detail2, err := runner.GetRun("run-2")
	if err != nil || detail2.Status != "cancelled" {
		t.Fatalf("expected run-2 cancelled, got %+v (err=%v)", detail2, err)
	}
	stopMu.Lock()
	if len(stoppedContainers) != 1 || !strings.HasPrefix(stoppedContainers[0], "alcorops-bench-run-2-c1") {
		t.Fatalf("expected StopContainer called for run-2, got %v", stoppedContainers)
	}
	stopMu.Unlock()

	// Ensure report.md does not leak key
	repRaw, _ := os.ReadFile(filepath.Join(benchRoot, "runs", "run-1", "report.md"))
	if strings.Contains(string(repRaw), "sk-top-secret-key-999") {
		t.Fatalf("report.md leaked API key")
	}
	var unused json.RawMessage
	_ = unused
}
