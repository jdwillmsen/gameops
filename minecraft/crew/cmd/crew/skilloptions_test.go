package main

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

func TestEveryTaskOfAUnitSharesOneUpkeepMemory(t *testing.T) {
	options := unitSkillOptions(config.Config{ToolUpkeep: true}, nil, skill.Guard{}, nil)
	first, second := skill.UpkeepMemoryOf(options()...), skill.UpkeepMemoryOf(options()...)
	if first == nil || first != second {
		t.Errorf("memories %p and %p, want one kept across tasks", first, second)
	}
}
