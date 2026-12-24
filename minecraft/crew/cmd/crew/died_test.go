package main

import (
	"reflect"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestDiedFieldsNameTheCause(t *testing.T) {
	f := diedFields(&packet.DeathInfo{Cause: "death.attack.mob", Messages: []string{"Witch"}})
	if f["cause"] != "death.attack.mob" {
		t.Errorf("cause = %v", f["cause"])
	}
	if !reflect.DeepEqual(f["messages"], []string{"Witch"}) {
		t.Errorf("messages = %v", f["messages"])
	}
}
