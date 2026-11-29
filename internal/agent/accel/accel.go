package accel

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alcorops/alcorops/internal/shared/protocol"
)

type Prober interface {
	Type() string
	Probe(ctx context.Context) (protocol.HardwareSnapshot, error)
}

func lookBin(candidates ...string) string {
	for _, c := range candidates {
		if strings.Contains(c, "/") {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		} else if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

// AutoDetect picks the host accelerator prober automatically across Hygon DCU,
// NVIDIA GPU, Huawei Ascend NPU, Cambricon MLU, AMD ROCm, Moore Threads MUSA, or CPU fallback.
func AutoDetect() Prober {
	if override := strings.ToLower(strings.TrimSpace(os.Getenv("ALCOROPS_ACCELERATOR"))); override != "" {
		switch override {
		case "dcu", "hygon":
			if p := lookBin("hy-smi", "/opt/hyhal/bin/hy-smi"); p != "" {
				return NewHySMIProber(p)
			}
		case "nvidia", "gpu":
			if p := lookBin("nvidia-smi"); p != "" {
				return NewNvidiaSMIProber(p)
			}
		case "ascend", "npu":
			if p := lookBin("npu-smi", "/usr/local/sbin/npu-smi"); p != "" {
				return NewAscendNPUProber(p)
			}
		case "mlu", "cambricon":
			if p := lookBin("cnmon", "/usr/bin/cnmon"); p != "" {
				return NewCambriconMLUProber(p)
			}
		case "rocm", "amd":
			if p := lookBin("rocm-smi", "/opt/rocm/bin/rocm-smi"); p != "" {
				return NewRocmSMIProber(p)
			}
		case "musa", "mthreads":
			if p := lookBin("mthreads-gmi", "/usr/bin/mthreads-gmi"); p != "" {
				return NewMThreadsProber(p)
			}
		case "cpu", "none":
			return NewNoopProber()
		}
	}

	if p := lookBin("hy-smi", "/opt/hyhal/bin/hy-smi"); p != "" {
		return NewHySMIProber(p)
	}
	if p := lookBin("nvidia-smi"); p != "" {
		return NewNvidiaSMIProber(p)
	}
	if p := lookBin("npu-smi", "/usr/local/sbin/npu-smi"); p != "" {
		return NewAscendNPUProber(p)
	}
	if p := lookBin("cnmon", "/usr/bin/cnmon"); p != "" {
		return NewCambriconMLUProber(p)
	}
	if p := lookBin("rocm-smi", "/opt/rocm/bin/rocm-smi"); p != "" {
		return NewRocmSMIProber(p)
	}
	if p := lookBin("mthreads-gmi", "/usr/bin/mthreads-gmi"); p != "" {
		return NewMThreadsProber(p)
	}
	return NewNoopProber()
}

type NoopProber struct{}

func NewNoopProber() *NoopProber { return &NoopProber{} }

func (p *NoopProber) Type() string { return "cpu" }

func (p *NoopProber) Probe(ctx context.Context) (protocol.HardwareSnapshot, error) {
	host, _ := os.Hostname()
	return protocol.HardwareSnapshot{
		Accelerator: "cpu",
		Hostname:    host,
		CollectedAt: time.Now().UTC(),
		Cards:       []protocol.CardMetrics{},
	}, nil
}

func buildSnapshot(accelType, host string, list []protocol.CardMetrics) protocol.HardwareSnapshot {
	if list == nil {
		list = []protocol.CardMetrics{}
	}
	snap := protocol.HardwareSnapshot{
		Accelerator: accelType,
		Hostname:    host,
		CollectedAt: time.Now().UTC(),
		Cards:       list,
	}
	for _, c := range list {
		snap.TotalVRAMUsedMiB += c.VRAMUsedMiB
		snap.TotalVRAMTotalMiB += c.VRAMTotalMiB
	}
	return snap
}

// HySMIProber collects Hygon DCU metrics via hy-smi.
type HySMIProber struct {
	BinPath string
}

func NewHySMIProber(binPath string) *HySMIProber {
	return &HySMIProber{BinPath: binPath}
}

func (p *HySMIProber) Type() string { return "dcu" }

func (p *HySMIProber) Probe(ctx context.Context) (protocol.HardwareSnapshot, error) {
	host, _ := os.Hostname()
	cards := make(map[int]*protocol.CardMetrics)

	if out, err := exec.CommandContext(ctx, p.BinPath).Output(); err == nil {
		ParseHySMITable(string(out), cards)
	}

	// Prefer JSON for exact VRAM/temp/power/use; fall back to --showmeminfo vram text.
	if out, err := exec.CommandContext(ctx, p.BinPath, "--showtemp", "--showuse", "--showpower", "--showmeminfo", "vram", "--json").Output(); err == nil {
		if err := ParseHySMIJSON(out, cards); err != nil {
			if out2, err2 := exec.CommandContext(ctx, p.BinPath, "--showmeminfo", "vram").Output(); err2 == nil {
				ParseHySMIMemInfo(string(out2), cards)
			}
		}
	} else if out2, err2 := exec.CommandContext(ctx, p.BinPath, "--showmeminfo", "vram").Output(); err2 == nil {
		ParseHySMIMemInfo(string(out2), cards)
	}

	return buildSnapshot("dcu", host, sortedCards(cards)), nil
}

var (
	hyTableRowRe = regexp.MustCompile(`^\s*(\d+)\s+([\d.]+)C\s+([\d.]+)W\s+\S+\s+([\d.]+)W\s+([\d.]+)%\s+([\d.]+)%(?:\s+(\S+))?`)
	hyMemTotalRe = regexp.MustCompile(`HCU\[(\d+)\].*vram Total Memory \(MiB\):\s*(\d+)`)
	hyMemUsedRe  = regexp.MustCompile(`HCU\[(\d+)\].*vram Total Used Memory \(MiB\):\s*(\d+)`)
	hyCardKeyRe  = regexp.MustCompile(`^card(\d+)$`)
)

func ParseHySMITable(output string, cards map[int]*protocol.CardMetrics) {
	for _, line := range strings.Split(output, "\n") {
		m := hyTableRowRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		idx, _ := strconv.Atoi(m[1])
		c := ensureCard(cards, idx)
		c.TempC, _ = strconv.ParseFloat(m[2], 64)
		c.PowerW, _ = strconv.ParseFloat(m[3], 64)
		c.PowerCapW, _ = strconv.ParseFloat(m[4], 64)
		c.VRAMPct, _ = strconv.ParseFloat(m[5], 64)
		c.UtilPct, _ = strconv.ParseFloat(m[6], 64)
		if len(m) > 7 && m[7] != "" {
			c.Mode = m[7]
		}
	}
}

func ParseHySMIMemInfo(output string, cards map[int]*protocol.CardMetrics) {
	for _, line := range strings.Split(output, "\n") {
		if m := hyMemTotalRe.FindStringSubmatch(line); m != nil {
			idx, _ := strconv.Atoi(m[1])
			c := ensureCard(cards, idx)
			c.VRAMTotalMiB, _ = strconv.Atoi(m[2])
		}
		if m := hyMemUsedRe.FindStringSubmatch(line); m != nil {
			idx, _ := strconv.Atoi(m[1])
			c := ensureCard(cards, idx)
			c.VRAMUsedMiB, _ = strconv.Atoi(m[2])
		}
	}
	recomputeVRAMPct(cards)
}

func ParseHySMIJSON(raw []byte, cards map[int]*protocol.CardMetrics) error {
	var parsed map[string]map[string]string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	for k, fields := range parsed {
		m := hyCardKeyRe.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		idx, _ := strconv.Atoi(m[1])
		c := ensureCard(cards, idx)
		if v, ok := parseFloatField(fields, "Average Graphics Package Power (W)"); ok {
			c.PowerW = v
		}
		if v, ok := parseFloatField(fields, "Temperature (Sensor core) (C)", "Temperature (Sensor junction) (C)", "Temperature (Sensor edge) (C)"); ok {
			c.TempC = v
		}
		if v, ok := parseFloatField(fields, "HCU use (%)"); ok {
			c.UtilPct = v
		}
		if v, ok := parseIntField(fields, "vram Total Memory (MiB)"); ok {
			c.VRAMTotalMiB = v
		}
		if v, ok := parseIntField(fields, "vram Total Used Memory (MiB)"); ok {
			c.VRAMUsedMiB = v
		}
	}
	recomputeVRAMPct(cards)
	return nil
}

func parseFloatField(fields map[string]string, keys ...string) (float64, bool) {
	for _, k := range keys {
		if s, ok := fields[k]; ok {
			if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func parseIntField(fields map[string]string, keys ...string) (int, bool) {
	for _, k := range keys {
		if s, ok := fields[k]; ok {
			if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				return int(f), true
			}
		}
	}
	return 0, false
}

func ensureCard(cards map[int]*protocol.CardMetrics, idx int) *protocol.CardMetrics {
	c, ok := cards[idx]
	if !ok {
		c = &protocol.CardMetrics{Index: idx, Owners: []string{}}
		cards[idx] = c
	}
	return c
}

func recomputeVRAMPct(cards map[int]*protocol.CardMetrics) {
	for _, c := range cards {
		if c.VRAMTotalMiB > 0 {
			c.VRAMPct = math.Round((float64(c.VRAMUsedMiB)/float64(c.VRAMTotalMiB))*1000) / 10
		}
	}
}

func sortedCards(cards map[int]*protocol.CardMetrics) []protocol.CardMetrics {
	keys := make([]int, 0, len(cards))
	for k := range cards {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	out := make([]protocol.CardMetrics, 0, len(keys))
	for _, k := range keys {
		c := *cards[k]
		if c.Owners == nil {
			c.Owners = []string{}
		}
		out = append(out, c)
	}
	return out
}

// NvidiaSMIProber collects NVIDIA GPU metrics via nvidia-smi CSV output.
type NvidiaSMIProber struct {
	BinPath string
}

func NewNvidiaSMIProber(binPath string) *NvidiaSMIProber {
	return &NvidiaSMIProber{BinPath: binPath}
}

func (p *NvidiaSMIProber) Type() string { return "nvidia" }

func (p *NvidiaSMIProber) Probe(ctx context.Context) (protocol.HardwareSnapshot, error) {
	host, _ := os.Hostname()
	out, err := exec.CommandContext(
		ctx,
		p.BinPath,
		"--query-gpu=index,name,temperature.gpu,power.draw,power.limit,memory.used,memory.total,utilization.gpu",
		"--format=csv,noheader,nounits",
	).Output()
	if err != nil {
		return buildSnapshot("nvidia", host, nil), err
	}
	return buildSnapshot("nvidia", host, ParseNvidiaSMICSV(string(out))), nil
}

func ParseNvidiaSMICSV(output string) []protocol.CardMetrics {
	return parseGPUQueryCSV(output)
}

func parseGPUQueryCSV(output string) []protocol.CardMetrics {
	var out []protocol.CardMetrics
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 8 {
			continue
		}
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		idx, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		tempC, _ := strconv.ParseFloat(parts[2], 64)
		powerW, _ := strconv.ParseFloat(parts[3], 64)
		powerCapW, _ := strconv.ParseFloat(parts[4], 64)
		usedF, _ := strconv.ParseFloat(parts[5], 64)
		totalF, _ := strconv.ParseFloat(parts[6], 64)
		utilPct, _ := strconv.ParseFloat(parts[7], 64)
		used := int(usedF)
		total := int(totalF)
		vramPct := 0.0
		if total > 0 {
			vramPct = math.Round((float64(used)/float64(total))*1000) / 10
		}
		out = append(out, protocol.CardMetrics{
			Index:        idx,
			Name:         parts[1],
			TempC:        tempC,
			PowerW:       powerW,
			PowerCapW:    powerCapW,
			VRAMUsedMiB:  used,
			VRAMTotalMiB: total,
			VRAMPct:      vramPct,
			UtilPct:      utilPct,
			Owners:       []string{},
		})
	}
	return out
}

// AscendNPUProber collects Huawei Ascend NPU metrics via npu-smi info.
type AscendNPUProber struct {
	BinPath string
}

func NewAscendNPUProber(binPath string) *AscendNPUProber {
	return &AscendNPUProber{BinPath: binPath}
}

func (p *AscendNPUProber) Type() string { return "ascend" }

func (p *AscendNPUProber) Probe(ctx context.Context) (protocol.HardwareSnapshot, error) {
	host, _ := os.Hostname()
	out, err := exec.CommandContext(ctx, p.BinPath, "info").Output()
	if err != nil {
		return buildSnapshot("ascend", host, nil), err
	}
	return buildSnapshot("ascend", host, ParseAscendNPUSMI(string(out))), nil
}

var (
	ascendTopRe  = regexp.MustCompile(`^\|\s*(\d+)\s+(\S[^|]*?)\s*\|\s*[^|]+\|\s*([\d.]+)\s+([\d.]+)`)
	ascendFracRe = regexp.MustCompile(`(\d+)\s*/\s*(\d+)`)
)

// ParseAscendNPUSMI parses `npu-smi info` output into CardMetrics.
func ParseAscendNPUSMI(output string) []protocol.CardMetrics {
	cards := make(map[int]*protocol.CardMetrics)
	currentIdx := -1
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "|") {
			continue
		}
		if m := ascendTopRe.FindStringSubmatch(line); m != nil {
			idx, _ := strconv.Atoi(m[1])
			c := ensureCard(cards, idx)
			c.Name = strings.TrimSpace(m[2])
			c.PowerW, _ = strconv.ParseFloat(m[3], 64)
			c.TempC, _ = strconv.ParseFloat(m[4], 64)
			currentIdx = idx
			continue
		}
		if currentIdx >= 0 {
			c := ensureCard(cards, currentIdx)
			cols := strings.Split(line, "|")
			if len(cols) >= 4 {
				last := cols[len(cols)-2]
				fields := strings.Fields(last)
				if len(fields) > 0 {
					if u, err := strconv.ParseFloat(fields[0], 64); err == nil {
						c.UtilPct = u
					}
				}
				// Prefer HBM-Usage (last non-zero pair) over host Memory-Usage when both exist.
				if fm := ascendFracRe.FindAllStringSubmatch(last, -1); len(fm) > 0 {
					for _, pair := range fm {
						used, _ := strconv.Atoi(pair[1])
						total, _ := strconv.Atoi(pair[2])
						if total > 0 {
							c.VRAMUsedMiB = used
							c.VRAMTotalMiB = total
						}
					}
				}
			}
			currentIdx = -1
		}
	}
	recomputeVRAMPct(cards)
	return sortedCards(cards)
}

// CambriconMLUProber collects Cambricon MLU metrics via cnmon.
type CambriconMLUProber struct {
	BinPath string
}

func NewCambriconMLUProber(binPath string) *CambriconMLUProber {
	return &CambriconMLUProber{BinPath: binPath}
}

func (p *CambriconMLUProber) Type() string { return "mlu" }

func (p *CambriconMLUProber) Probe(ctx context.Context) (protocol.HardwareSnapshot, error) {
	host, _ := os.Hostname()
	out, err := exec.CommandContext(ctx, p.BinPath).Output()
	if err != nil {
		return buildSnapshot("mlu", host, nil), err
	}
	return buildSnapshot("mlu", host, ParseCambriconCNMon(string(out))), nil
}

var (
	cnmonRowRe = regexp.MustCompile(`^\|\s*(\d+)\s+([^|]+?)\s*\|[^|]*\|\s*([\d.]+)\s*C\s*\|\s*([\d.]+)\s*W\s*/\s*([\d.]+)\s*W\s*\|\s*(\d+)\s*MiB\s*/\s*(\d+)\s*MiB\s*\|\s*([\d.]+)\s*%`)
)

// ParseCambriconCNMon parses `cnmon` card rows into CardMetrics.
func ParseCambriconCNMon(output string) []protocol.CardMetrics {
	cards := make(map[int]*protocol.CardMetrics)
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if m := cnmonRowRe.FindStringSubmatch(line); m != nil {
			idx, _ := strconv.Atoi(m[1])
			c := ensureCard(cards, idx)
			c.Name = strings.TrimSpace(m[2])
			c.TempC, _ = strconv.ParseFloat(m[3], 64)
			c.PowerW, _ = strconv.ParseFloat(m[4], 64)
			c.PowerCapW, _ = strconv.ParseFloat(m[5], 64)
			c.VRAMUsedMiB, _ = strconv.Atoi(m[6])
			c.VRAMTotalMiB, _ = strconv.Atoi(m[7])
			c.UtilPct, _ = strconv.ParseFloat(m[8], 64)
		}
	}
	recomputeVRAMPct(cards)
	return sortedCards(cards)
}

// RocmSMIProber collects AMD ROCm GPU metrics via rocm-smi --json.
type RocmSMIProber struct {
	BinPath string
}

func NewRocmSMIProber(binPath string) *RocmSMIProber {
	return &RocmSMIProber{BinPath: binPath}
}

func (p *RocmSMIProber) Type() string { return "rocm" }

func (p *RocmSMIProber) Probe(ctx context.Context) (protocol.HardwareSnapshot, error) {
	host, _ := os.Hostname()
	out, err := exec.CommandContext(ctx, p.BinPath, "--showuse", "--showtemp", "--showpower", "--showmeminfo", "vram", "--json").Output()
	if err != nil {
		return buildSnapshot("rocm", host, nil), err
	}
	list, perr := ParseRocmSMIJSON(out)
	if perr != nil {
		return buildSnapshot("rocm", host, nil), perr
	}
	return buildSnapshot("rocm", host, list), nil
}

// ParseRocmSMIJSON parses `rocm-smi --showuse --showtemp --showpower --showmeminfo vram --json`.
func ParseRocmSMIJSON(raw []byte) ([]protocol.CardMetrics, error) {
	var parsed map[string]map[string]string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	cards := make(map[int]*protocol.CardMetrics)
	for k, fields := range parsed {
		m := hyCardKeyRe.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		idx, _ := strconv.Atoi(m[1])
		c := ensureCard(cards, idx)
		if v, ok := parseFloatField(fields, "Average Graphics Package Power (W)", "Current Socket Graphics Package Power (W)"); ok {
			c.PowerW = v
		}
		if v, ok := parseFloatField(fields, "Temperature (Sensor edge) (C)", "Temperature (Sensor junction) (C)", "Temperature (Sensor memory) (C)"); ok {
			c.TempC = v
		}
		if v, ok := parseFloatField(fields, "GPU use (%)"); ok {
			c.UtilPct = v
		}
		if v, ok := parseIntField(fields, "VRAM Total Memory (B)"); ok {
			c.VRAMTotalMiB = v / (1024 * 1024)
		}
		if v, ok := parseIntField(fields, "VRAM Total Used Memory (B)"); ok {
			c.VRAMUsedMiB = v / (1024 * 1024)
		}
	}
	recomputeVRAMPct(cards)
	return sortedCards(cards), nil
}

// MThreadsProber collects Moore Threads MUSA GPU metrics via mthreads-gmi.
type MThreadsProber struct {
	BinPath string
}

func NewMThreadsProber(binPath string) *MThreadsProber {
	return &MThreadsProber{BinPath: binPath}
}

func (p *MThreadsProber) Type() string { return "musa" }

func (p *MThreadsProber) Probe(ctx context.Context) (protocol.HardwareSnapshot, error) {
	host, _ := os.Hostname()
	out, err := exec.CommandContext(
		ctx,
		p.BinPath,
		"--query-gpu=index,name,temperature.gpu,power.draw,power.limit,memory.used,memory.total,utilization.gpu",
		"--format=csv,noheader,nounits",
	).Output()
	if err != nil {
		return buildSnapshot("musa", host, nil), err
	}
	return buildSnapshot("musa", host, ParseMThreadsCSV(string(out))), nil
}

func ParseMThreadsCSV(output string) []protocol.CardMetrics {
	return parseGPUQueryCSV(output)
}
