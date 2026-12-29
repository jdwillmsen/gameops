package main

import (
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/quirks"
)

func TestJudgeCountsAWrongCellAsReportedOnlyWhenTheBuildLeftItOut(t *testing.T) {
	cell := func(block string, states map[string]any, right bool) finding {
		return finding{cell: quirks.Cell{Kind: block, Block: block, States: states}, right: right}
	}
	found := []finding{
		cell("lever", nil, true),
		cell("candle", nil, false),
		cell("candle", nil, false),
		cell("wooden_door", map[string]any{"upper_block_bit": false}, false),
		cell("wooden_door", map[string]any{"upper_block_bit": true}, false),
	}
	judge(found, map[string]int{"candle": 1, "wooden_door": 1})
	want := []string{verdictExact, verdictReported, verdictWrong, verdictReported, verdictReported}
	for i, f := range found {
		if f.verdict != want[i] {
			t.Errorf("cell %d is %s, want %s", i, f.verdict, want[i])
		}
	}
	if table := resultTable(found); !strings.Contains(table, "| candle | 2 | 0 | 1 | 1 |") || !strings.Contains(table, "| all | 5 | 1 | 3 | 1 |") {
		t.Errorf("table:\n%s", table)
	}
}
