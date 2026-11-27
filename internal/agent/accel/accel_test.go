package accel

import (
	"testing"

	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func TestParseHySMITableAndJSON(t *testing.T) {
	table := `
================================= System Management Interface ==================================
HCU     Temp     AvgPwr     Perf     PwrCap     VRAM%      HCU%      Mode
0       46.0C    108.0W     auto     400.0W     94%        12.5%     Normal
1       46.0C    111.0W     auto     400.0W     94%        0.0%      Normal
`
	jsonOut := `{"card0": {"Average Graphics Package Power (W)": "108.0", "Temperature (Sensor core) (C)": "47.0", "HCU use (%)": "12.5", "vram Total Memory (MiB)": "65520", "vram Total Used Memory (MiB)": "61327"}, "card1": {"Average Graphics Package Power (W)": "111.0", "Temperature (Sensor core) (C)": "46.0", "HCU use (%)": "0.0", "vram Total Memory (MiB)": "65520", "vram Total Used Memory (MiB)": "61327"}}`

	cards := make(map[int]*protocol.CardMetrics)
	ParseHySMITable(table, cards)
	if err := ParseHySMIJSON([]byte(jsonOut), cards); err != nil {
		t.Fatal(err)
	}
	list := sortedCards(cards)
	if len(list) != 2 {
		t.Fatalf("expected 2 cards, got %d", len(list))
	}
	if list[0].PowerCapW != 400.0 || list[0].VRAMTotalMiB != 65520 || list[0].VRAMUsedMiB != 61327 || list[0].Mode != "Normal" {
		t.Fatalf("unexpected card0: %+v", list[0])
	}
	if list[0].VRAMPct < 93.0 || list[0].VRAMPct > 94.0 {
		t.Fatalf("expected ~93.6%% VRAM, got %.1f", list[0].VRAMPct)
	}
}

func TestParseNvidiaSMICSV(t *testing.T) {
	csv := `
0, NVIDIA H100 80GB HBM3, 38, 95.40, 700.00, 40960, 81920, 42
1, NVIDIA H100 80GB HBM3, 36, 72.10, 700.00, 1024, 81920, 0
`
	cards := ParseNvidiaSMICSV(csv)
	if len(cards) != 2 {
		t.Fatalf("expected 2 nvidia cards, got %d", len(cards))
	}
	if cards[0].Name != "NVIDIA H100 80GB HBM3" || cards[0].VRAMPct != 50.0 || cards[0].UtilPct != 42 {
		t.Fatalf("unexpected nvidia card0: %+v", cards[0])
	}
}
