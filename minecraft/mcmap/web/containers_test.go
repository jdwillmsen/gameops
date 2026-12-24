package web

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestContainersDoWhatTheySayWhenRun(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on this machine to run the containers' script with")
	}
	out, err := exec.Command(node, "testdata/containers.test.cjs").CombinedOutput()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if !strings.HasPrefix(line, "ok ") {
			t.Log(line)
		}
	}
	if err != nil {
		t.Errorf("the containers' script did not do what is asked of it: %v", err)
	}
}

// Item names and the names players give are drawn as text and nothing else.
func TestContainersAreDrawnAsTextInThePlayerPanel(t *testing.T) {
	usesNoMarkupSink(t, "containers.js")
	if !bytes.Contains(read(t, "index.html"), []byte(`src="containers.js"`)) {
		t.Error("index.html no longer loads containers.js")
	}
}
