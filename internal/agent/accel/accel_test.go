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

func TestParseAscendNPUSMI(t *testing.T) {
	out := `
+------------------------------------------------------------------------------------------------+
| npu-smi 23.0.0                   Version: 23.0.0                                               |
+---------------------------+---------------+----------------------------------------------------+
| NPU   Name                | Health        | Power(W)    Temp(C)           Hugepages-Usage(page)|
| Chip                      | Bus-Id        | AICore(%)   Memory-Usage(MB)  HBM-Usage(MB)        |
+===========================+===============+====================================================+
| 0     910B2               | OK            | 89.4        42                0    / 0             |
| 0                         | 0000:C1:00.0  | 65          2840 / 15000      32768 / 65536        |
+===========================+===============+====================================================+
| 1     910B2               | OK            | 76.2        40                0    / 0             |
| 0                         | 0000:C2:00.0  | 0           2100 / 15000      512   / 65536        |
+===========================+===============+====================================================+
`
	cards := ParseAscendNPUSMI(out)
	if len(cards) != 2 {
		t.Fatalf("expected 2 ascend cards, got %d", len(cards))
	}
	if cards[0].Name != "910B2" || cards[0].PowerW != 89.4 || cards[0].TempC != 42 || cards[0].UtilPct != 65 || cards[0].VRAMUsedMiB != 32768 || cards[0].VRAMTotalMiB != 65536 || cards[0].VRAMPct != 50.0 {
		t.Fatalf("unexpected ascend card0: %+v", cards[0])
	}
	if cards[1].VRAMUsedMiB != 512 {
		t.Fatalf("unexpected ascend card1: %+v", cards[1])
	}
}

func TestParseCambriconCNMonAndMThreadsCSV(t *testing.T) {
	cnmonOut := `
| 0    MLU370-S4 | 0000:1A:00.0 | 45 C | 68.5 W / 150.0 W | 12288 MiB / 24576 MiB | 72 % |
| 1    MLU370-S4 | 0000:1B:00.0 | 42 C | 35.0 W / 150.0 W | 0 MiB / 24576 MiB     | 0 %  |
`
	mlu := ParseCambriconCNMon(cnmonOut)
	if len(mlu) != 2 || mlu[0].Name != "MLU370-S4" || mlu[0].VRAMPct != 50.0 || mlu[0].UtilPct != 72 || mlu[0].PowerCapW != 150.0 {
		t.Fatalf("unexpected cambricon mlu parsed: %+v", mlu)
	}

	musaCSV := `0, MTT S4000, 51, 140.0, 300.0, 24576, 49152, 80`
	musa := ParseMThreadsCSV(musaCSV)
	if len(musa) != 1 || musa[0].Name != "MTT S4000" || musa[0].VRAMPct != 50.0 || musa[0].UtilPct != 80 {
		t.Fatalf("unexpected musa parsed: %+v", musa)
	}
}
