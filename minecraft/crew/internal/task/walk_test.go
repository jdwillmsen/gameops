package task

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

func TestReturnHomeNeedsAConfiguredHome(t *testing.T) {
	tpl, err := ParseTemplate([]byte(`{"template":"return_home"}`))
	if err != nil {
		t.Fatal(err)
	}
	self := func() belief.Snapshot { return belief.Snapshot{} }
	if _, err := Expand(tpl, nil, self); !errors.Is(err, errNoHome) {
		t.Fatalf("err = %v, want errNoHome", err)
	}
	sk, err := Expand(tpl, nil, self, skill.WithHome(protocol.BlockPos{1, 64, 1}))
	if err != nil || len(sk) != 1 || sk[0].Name() != "go_home" {
		t.Fatalf("got %v, %v", sk, err)
	}
}

func TestTaskRecordNeverNamesThePlayer(t *testing.T) {
	tpl, err := ParseTemplate([]byte(`{"template":"follow","player":"Alex"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(Task{Template: tpl.Template, Item: tpl.Item, Qty: tpl.Qty})
	if err != nil || strings.Contains(string(body), "Alex") {
		t.Fatalf("task record %s, %v", body, err)
	}
}
