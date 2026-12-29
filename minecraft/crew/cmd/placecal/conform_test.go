package main

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/quirks"
)

func TestJudgeCountsAWrongCellAsReportedOnlyWhereTheBuildLeftItOut(t *testing.T) {
	cell := func(x, y int32, block string, states map[string]any, right bool) finding {
		return finding{cell: quirks.Cell{Kind: block, Block: block, States: states}, at: protocol.BlockPos{x, y, 0}, right: right}
	}
	lower, upper := map[string]any{"upper_block_bit": false}, map[string]any{"upper_block_bit": true}
	found := []finding{
		cell(0, 1, "lever", nil, true),
		cell(1, 1, "candle", nil, false),
		cell(2, 1, "candle", nil, false),
		cell(3, 1, "wooden_door", lower, false),
		cell(3, 2, "wooden_door", upper, false),
		cell(4, 2, "wooden_door", upper, false),
	}
	if stands := judge(found, map[protocol.BlockPos]bool{{0, 1, 0}: true, {2, 1, 0}: true, {3, 1, 0}: true}); stands != 1 {
		t.Errorf("%d reported cells stand right, want 1", stands)
	}
	want := []string{verdictExact, verdictWrong, verdictReported, verdictReported, verdictReported, verdictWrong}
	for i, f := range found {
		if f.verdict != want[i] {
			t.Errorf("cell %d is %s, want %s", i, f.verdict, want[i])
		}
	}
	if table := resultTable(found); !strings.Contains(table, "| candle | 2 | 0 | 1 | 1 |") || !strings.Contains(table, "| all | 6 | 1 | 3 | 2 |") {
		t.Errorf("table:\n%s", table)
	}
}

func TestConformRefusesAPageThatReachesTheColosseum(t *testing.T) {
	pages, err := quirks.Pages()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPages(config{originX: 1000, originZ: 1000, floorY: 220}, pages); err != nil {
		t.Errorf("the default origin: %v", err)
	}
	if err := checkPages(config{originX: colosseumX1 - 20, originZ: colosseumZ1, floorY: 64}, pages); err == nil {
		t.Error("an origin beside the Colosseum was accepted")
	}
}
