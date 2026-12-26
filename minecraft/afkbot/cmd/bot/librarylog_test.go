package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/afkbot/internal/logging"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

func TestTheDialersLibraryErrorsReachTheLog(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	out, errOut := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = f, f
	// A logger takes its writers when it is built.
	log := logging.New("info")
	os.Stdout, os.Stderr = out, errOut

	dialer, _ := newDialer(nil, minecraft.DefaultProtocol, login.ClientData{}, log)
	if dialer.ErrorLog == nil {
		t.Fatal("the dialer has nowhere to log")
	}
	dialer.ErrorLog.Error("read batch: boom")

	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"event":"library_log"`) || !strings.Contains(string(b), "read batch: boom") {
		t.Errorf("logged %q", b)
	}
}
