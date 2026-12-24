package main

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/tactics"
)

func TestALapsedDuelIsNotScored(t *testing.T) {
	cards := []tactics.Scorecard{{Outcome: tactics.OutcomeWin, KitHoldLapsed: true}, {Outcome: tactics.OutcomeLoss}}
	skipLapsed(cards, func(string, ...any) {})
	if cards[0].Outcome != tactics.OutcomeAborted || cards[1].Outcome != tactics.OutcomeLoss {
		t.Errorf("cards = %+v", cards)
	}
}
