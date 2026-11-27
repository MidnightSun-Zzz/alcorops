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

// AutoDetect picks Hygon hy-smi, NVIDIA nvidia-smi, or CPU/none fallback.
func AutoDetect() Prober {
	if p, err := exec.LookPath("hy-smi"); err == nil {
		return NewHySMIProber(p)
	}
	if _, err := os.Stat("/opt/hyhal/bin/hy-smi"); err == nil {
		return NewHySMIProber("/opt/hyhal/bin/hy-smi")
	}
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		return NewNvidiaSMIProber(p)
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

	list := sortedCards(cards)
	snap := protocol.HardwareSnapshot{
		Accelerator: "dcu",
		Hostname:    host,
		CollectedAt: time.Now().UTC(),
		Cards:       list,
	}
	for _, c := range list {
		snap.TotalVRAMUsedMiB += c.VRAMUsedMiB
		snap.TotalVRAMTotalMiB += c.VRAMTotalMiB
	}
	return snap, nil
}

var (
	hyTableRowRe   = regexp.MustCompile(`^\s*(\d+)\s+([\d.]+)C\s+([\d.]+)W\s+\S+\s+([\d.]+)W\s+([\d.]+)%\s+([\d.]+)%(?:\s+(\S+))?`)
	hyMemTotalRe   = regexp.MustCompile(`HCU\[(\d+)\].*vram Total Memory \(MiB\):\s*(\d+)`)
	hyMemUsedRe    = regexp.MustCompile(`HCU\[(\d+)\].*vram Total Used Memory \(MiB\):\s*(\d+)`)
	hyCardKeyRe    = regexp.MustCompile(`^card(\d+)$`)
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
		return protocol.HardwareSnapshot{Accelerator: "nvidia", Hostname: host, CollectedAt: time.Now().UTC(), Cards: []protocol.CardMetrics{}}, err
	}
	list := ParseNvidiaSMICSV(string(out))
	snap := protocol.HardwareSnapshot{
		Accelerator: "nvidia",
		Hostname:    host,
		CollectedAt: time.Now().UTC(),
		Cards:       list,
	}
	for _, c := range list {
		snap.TotalVRAMUsedMiB += c.VRAMUsedMiB
		snap.TotalVRAMTotalMiB += c.VRAMTotalMiB
	}
	return snap, nil
}

func ParseNvidiaSMICSV(output string) []protocol.CardMetrics {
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
