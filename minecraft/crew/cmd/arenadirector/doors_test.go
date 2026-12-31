package main

import "testing"

func TestDoorsAndStopRefuseFWB(t *testing.T) {
	console := fakeLab(t, "")
	lab := "k8s:jdwillmsen-prd/jdwillmsen-fwb-prd-minecraft-bedrock-0"
	for name, cmd := range map[string]func(){
		"doors": func() { doors([]string{"--lab", lab, "--open", "all"}) },
		"stop":  func() { stop([]string{"--lab", "fwb"}) },
	} {
		if code := runCommand(t, cmd); code != 1 {
			t.Errorf("%s: exit %d", name, code)
		}
	}
	if len(console.Cmds) != 0 {
		t.Fatalf("sent %v", console.Cmds)
	}
}
