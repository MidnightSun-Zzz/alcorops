package bench

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/alcorops/alcorops/internal/shared/protocol"
)

type SummarizeExecutor func(ctx context.Context, benchRoot, runDir, runID string, cfg RunnerConfig) error

// ParseCaseResult parses EvalScope result.json (metrics + percentiles.rows) and length_audit.json.
func ParseCaseResult(caseDir, caseName string, spec protocol.BenchCaseSpec) protocol.BenchCaseResult {
	res := protocol.BenchCaseResult{
		CaseName:    caseName,
		Parallel:    spec.Parallel,
		NumRequests: spec.Number,
		InTokens:    spec.MinPromptLength,
		OutTokens:   spec.MaxTokens,
	}

	rawBytes, err := os.ReadFile(filepath.Join(caseDir, "result.json"))
	if err == nil {
		var top map[string]any
		if json.Unmarshal(rawBytes, &top) == nil {
			block := extractResultBlock(top)
			if metrics := asMap(block["metrics"]); metrics != nil {
				res.QPS = roundTo(firstFloat(metrics, "Req Throughput (req/s)", "Request throughput (req/s)"), 3)
				res.OutTokS = roundTo(firstFloat(metrics, "Output Throughput (tok/s)", "Output token throughput (tok/s)"), 2)
				res.TotalTokS = roundTo(firstFloat(metrics, "Total Throughput (tok/s)", "Total token throughput (tok/s)"), 2)
				res.LatencyAvgS = roundTo(firstFloat(metrics, "Avg Latency (s)"), 3)
				ttftMs := firstFloat(metrics, "Avg TTFT (ms)")
				tpotMs := firstFloat(metrics, "Avg TPOT (ms)")
				res.TTFTAvgS = roundTo(ttftMs/1000.0, 3)
				res.TPOTAvgS = roundTo(tpotMs/1000.0, 4)
				if s := int(firstFloat(metrics, "Success Requests")); s > 0 || hasKey(metrics, "Success Requests") {
					res.Success = s
				}
				if f := int(firstFloat(metrics, "Failed Requests")); f > 0 || hasKey(metrics, "Failed Requests") {
					res.Failed = f
				}
			}
			if pctBlock := asMap(block["percentiles"]); pctBlock != nil {
				if rows, ok := pctBlock["rows"].([]any); ok {
					for _, item := range rows {
						row := asMap(item)
						if row == nil {
							continue
						}
						label, _ := row["Percentiles"].(string)
						switch strings.TrimSpace(label) {
						case "50%":
							res.TTFTP50S = roundTo(firstFloat(row, "TTFT (ms)")/1000.0, 3)
						case "95%":
							res.TTFTP95S = roundTo(firstFloat(row, "TTFT (ms)")/1000.0, 3)
							res.TPOTP95S = roundTo(firstFloat(row, "TPOT (ms)")/1000.0, 4)
							res.LatencyP95S = roundTo(firstFloat(row, "Latency (s)"), 3)
						case "99%":
							res.TTFTP99S = roundTo(firstFloat(row, "TTFT (ms)")/1000.0, 3)
						}
					}
				}
			}
		}
	}

	if auditBytes, err := os.ReadFile(filepath.Join(caseDir, "length_audit.json")); err == nil {
		var audit struct {
			Total   int `json:"total"`
			Success int `json:"success"`
			Failed  int `json:"failed"`
		}
		if json.Unmarshal(auditBytes, &audit) == nil && audit.Total > 0 {
			res.Success = audit.Success
			res.Failed = audit.Failed
		}
	}

	total := res.Success + res.Failed
	if total == 0 && res.NumRequests > 0 {
		total = res.NumRequests
	}
	if total > 0 && res.Success > 0 {
		res.SuccessRate = roundTo(float64(res.Success)*100.0/float64(total), 2)
	}
	return res
}

func extractResultBlock(top map[string]any) map[string]any {
	if _, ok := top["metrics"]; ok {
		return top
	}
	for _, v := range top {
		if m := asMap(v); m != nil {
			if _, ok := m["metrics"]; ok {
				return m
			}
		}
	}
	return top
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func hasKey(m map[string]any, key string) bool {
	_, ok := m[key]
	return ok
}

func firstFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch val := v.(type) {
			case float64:
				return val
			case int:
				return float64(val)
			case int64:
				return float64(val)
			case string:
				if f, err := strconv.ParseFloat(val, 64); err == nil {
					return f
				}
			}
		}
	}
	return 0
}

func roundTo(v float64, digits int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow(10, float64(digits))
	return math.Round(v*pow) / pow
}

// LoadHardwareJSONL reads all valid JSON lines from hardware.jsonl.
func LoadHardwareJSONL(path string) ([]protocol.BenchHardwareSample, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var out []protocol.BenchHardwareSample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var s protocol.BenchHardwareSample
		if json.Unmarshal([]byte(line), &s) == nil {
			out = append(out, s)
		}
	}
	return out, sc.Err()
}

// SummarizeHardware computes peak and average metrics over targetDevices (all cards if empty).
func SummarizeHardware(samples []protocol.BenchHardwareSample, targetDevices []int) protocol.BenchHardwareSummary {
	summary := protocol.BenchHardwareSummary{
		TargetDevices: append([]int(nil), targetDevices...),
		SampleCount:   len(samples),
	}
	if summary.TargetDevices == nil {
		summary.TargetDevices = []int{}
	}
	if len(samples) == 0 {
		return summary
	}

	targetSet := make(map[int]bool, len(targetDevices))
	for _, d := range targetDevices {
		targetSet[d] = true
	}

	var utilSum, powerSum float64
	var cardPoints int
	for _, s := range samples {
		for _, c := range s.Cards {
			if len(targetSet) > 0 && !targetSet[c.Index] {
				continue
			}
			cardPoints++
			utilSum += c.UtilPct
			powerSum += c.PowerW
			if c.UtilPct > summary.PeakUtilPct {
				summary.PeakUtilPct = c.UtilPct
			}
			if c.VRAMUsedMiB > summary.PeakVRAMMiB {
				summary.PeakVRAMMiB = c.VRAMUsedMiB
			}
			if c.VRAMPct > summary.PeakVRAMPct {
				summary.PeakVRAMPct = c.VRAMPct
			}
			if c.PowerW > summary.PeakPowerW {
				summary.PeakPowerW = c.PowerW
			}
			if c.TempC > summary.PeakTempC {
				summary.PeakTempC = c.TempC
			}
		}
	}
	if cardPoints > 0 {
		summary.AvgUtilPct = roundTo(utilSum/float64(cardPoints), 2)
		summary.AvgPowerW = roundTo(powerSum/float64(cardPoints), 1)
	}
	summary.PeakUtilPct = roundTo(summary.PeakUtilPct, 2)
	summary.PeakVRAMPct = roundTo(summary.PeakVRAMPct, 2)
	summary.PeakPowerW = roundTo(summary.PeakPowerW, 1)
	summary.PeakTempC = roundTo(summary.PeakTempC, 1)
	return summary
}

// DownsampleHardware evenly samples hardware frames down to at most maxPoints entries.
func DownsampleHardware(samples []protocol.BenchHardwareSample, maxPoints int) []protocol.BenchHardwareSample {
	if maxPoints <= 0 || len(samples) <= maxPoints {
		out := make([]protocol.BenchHardwareSample, len(samples))
		copy(out, samples)
		return out
	}
	if maxPoints == 1 {
		return []protocol.BenchHardwareSample{samples[0]}
	}
	out := make([]protocol.BenchHardwareSample, 0, maxPoints)
	step := float64(len(samples)-1) / float64(maxPoints-1)
	lastIdx := -1
	for i := 0; i < maxPoints; i++ {
		idx := int(math.Round(float64(i) * step))
		if idx >= len(samples) {
			idx = len(samples) - 1
		}
		if idx <= lastIdx {
			idx = lastIdx + 1
			if idx >= len(samples) {
				break
			}
		}
		out = append(out, samples[idx])
		lastIdx = idx
	}
	return out
}

func defaultSummarizeExecutor(ctx context.Context, benchRoot, runDir, runID string, cfg RunnerConfig) error {
	scriptPath := filepath.Join(benchRoot, "scripts", "summarize.py")
	if _, err := os.Stat(scriptPath); err != nil {
		return fmt.Errorf("summarize.py not found: %w", err)
	}
	if py, err := exec.LookPath("python3"); err == nil {
		cmd := exec.CommandContext(ctx, py, scriptPath, runDir)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			return fmt.Errorf("python3 summarize.py failed: %w: %s", cerr, strings.TrimSpace(string(out)))
		}
		return nil
	}

	args := []string{
		"run", "--rm", "--pull=never",
		"--network", "host",
		"--restart", "no",
		"-w", "/bench",
		"-v", cfg.RuntimePath + ":/runtime:ro",
		"-v", benchRoot + ":/bench:rw",
		"--entrypoint", "",
		cfg.BaseImage,
		"/runtime/bin/python3.11",
		"/bench/scripts/summarize.py",
		fmt.Sprintf("/bench/runs/%s", runID),
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker summarize.py failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RunSummarize executes summarize.py (when cases exist), enriches case metrics with
// percentiles from result.json, computes hardware summary, and builds report.md.
func RunSummarize(
	ctx context.Context,
	benchRoot, runDir, runID string,
	cfg RunnerConfig,
	metaMeta struct {
		Model      string
		Endpoint   string
		AppRef     string
		AppVersion string
		Devices    string
		TPSize     int
		StartedAt  string
		Preset     string
	},
	specs []protocol.BenchCaseSpec,
	hwSummary protocol.BenchHardwareSummary,
	execFn SummarizeExecutor,
) ([]protocol.BenchCaseResult, string, error) {
	if execFn == nil {
		execFn = defaultSummarizeExecutor
	}
	var sumErr error
	if err := execFn(ctx, benchRoot, runDir, runID, cfg); err != nil {
		sumErr = err
	}

	type summaryRow struct {
		Case       string  `json:"case"`
		Parallel   int     `json:"parallel"`
		Number     int     `json:"number"`
		InLen      int     `json:"in_len"`
		OutLen     int     `json:"out_len"`
		Success    int     `json:"success"`
		Failed     int     `json:"failed"`
		QPS        float64 `json:"qps"`
		OutTokS    float64 `json:"out_tok_s"`
		TTFTAvg    float64 `json:"ttft_avg"`
		TTFTP95    float64 `json:"ttft_p95"`
		TPOTAvg    float64 `json:"tpot_avg"`
		LatencyAvg float64 `json:"latency_avg"`
	}
	summaryByCase := make(map[string]summaryRow)
	if sumBytes, err := os.ReadFile(filepath.Join(runDir, "summary.json")); err == nil {
		var sumDoc struct {
			Results []summaryRow `json:"results"`
		}
		if json.Unmarshal(sumBytes, &sumDoc) == nil {
			for _, r := range sumDoc.Results {
				summaryByCase[r.Case] = r
			}
		}
	}

	results := make([]protocol.BenchCaseResult, 0, len(specs))
	for idx, spec := range specs {
		caseName := FormatCaseName(idx+1, spec)
		caseDir := filepath.Join(runDir, caseName)
		if _, err := os.Stat(filepath.Join(caseDir, "case.json")); err != nil {
			continue
		}
		parsed := ParseCaseResult(caseDir, caseName, spec)
		parsed.RunID = runID
		if row, ok := summaryByCase[caseName]; ok {
			if parsed.Success == 0 && parsed.Failed == 0 {
				parsed.Success = row.Success
				parsed.Failed = row.Failed
				total := parsed.Success + parsed.Failed
				if total > 0 {
					parsed.SuccessRate = roundTo(float64(parsed.Success)*100.0/float64(total), 2)
				}
			}
			if parsed.QPS == 0 {
				parsed.QPS = row.QPS
			}
			if parsed.OutTokS == 0 {
				parsed.OutTokS = row.OutTokS
			}
			if parsed.TTFTAvgS == 0 {
				parsed.TTFTAvgS = row.TTFTAvg
			}
			if parsed.TTFTP95S == 0 {
				parsed.TTFTP95S = row.TTFTP95
			}
			if parsed.TPOTAvgS == 0 {
				parsed.TPOTAvgS = row.TPOTAvg
			}
			if parsed.LatencyAvgS == 0 {
				parsed.LatencyAvgS = row.LatencyAvg
			}
		}
		results = append(results, parsed)
	}

	reportMD := buildBenchmarkReportMD(runID, metaMeta, results, hwSummary)
	_ = os.WriteFile(filepath.Join(runDir, "report.md"), []byte(reportMD), 0o644)
	return results, reportMD, sumErr
}

func buildBenchmarkReportMD(
	runID string,
	meta struct {
		Model      string
		Endpoint   string
		AppRef     string
		AppVersion string
		Devices    string
		TPSize     int
		StartedAt  string
		Preset     string
	},
	cases []protocol.BenchCaseResult,
	hw protocol.BenchHardwareSummary,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# EvalScope Benchmark Report: %s\n\n", runID)
	fmt.Fprintf(&b, "- Target: `%s` (version `%s`, devices `%s`, TP `%d`)\n", meta.AppRef, meta.AppVersion, meta.Devices, meta.TPSize)
	fmt.Fprintf(&b, "- Model: `%s`\n", meta.Model)
	fmt.Fprintf(&b, "- Endpoint: `%s`\n", meta.Endpoint)
	fmt.Fprintf(&b, "- Preset: `%s`\n", meta.Preset)
	fmt.Fprintf(&b, "- Started: `%s`\n\n", meta.StartedAt)

	b.WriteString("## Performance Summary\n\n")
	if len(cases) == 0 {
		b.WriteString("_No completed cases recorded._\n\n")
	} else {
		b.WriteString("| Case | Parallel | In/Out | Success/Total | Out Tok/s | Total Tok/s | QPS | TTFT Avg (s) | TTFT P95 (s) | TPOT Avg (s) | Latency Avg (s) |\n")
		b.WriteString("| --- | ---: | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		for _, c := range cases {
			fmt.Fprintf(&b, "| %s | %d | %d/%d | %d/%d | %.2f | %.2f | %.3f | %.3f | %.3f | %.4f | %.3f |\n",
				c.CaseName, c.Parallel, c.InTokens, c.OutTokens,
				c.Success, c.NumRequests, c.OutTokS, c.TotalTokS, c.QPS,
				c.TTFTAvgS, c.TTFTP95S, c.TPOTAvgS, c.LatencyAvgS)
		}
		b.WriteByte('\n')
	}

	if hw.SampleCount > 0 {
		b.WriteString("## Hardware Summary\n\n")
		fmt.Fprintf(&b, "- Samples: `%d`\n", hw.SampleCount)
		fmt.Fprintf(&b, "- Target Devices: `%v`\n", hw.TargetDevices)
		fmt.Fprintf(&b, "- Utilization: Peak `%.1f%%` / Avg `%.1f%%`\n", hw.PeakUtilPct, hw.AvgUtilPct)
		fmt.Fprintf(&b, "- VRAM Peak: `%d MiB` (`%.1f%%`)\n", hw.PeakVRAMMiB, hw.PeakVRAMPct)
		fmt.Fprintf(&b, "- Power: Peak `%.1f W` / Avg `%.1f W`\n", hw.PeakPowerW, hw.AvgPowerW)
		fmt.Fprintf(&b, "- Temperature Peak: `%.1f °C`\n", hw.PeakTempC)
	}
	return b.String()
}

// FormatCaseName produces deterministic case directory names for benchmark result directories.
func FormatCaseName(idx int, c protocol.BenchCaseSpec) string {
	return fmt.Sprintf("c%d-p%d-in%d-out%d", idx, c.Parallel, c.MinPromptLength, c.MaxTokens)
}
