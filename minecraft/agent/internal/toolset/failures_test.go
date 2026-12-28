package toolset

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/agent/internal/knowledge"
	"github.com/jdwillmsen/gameops/minecraft/agent/internal/plugin"
	"github.com/jdwillmsen/gameops/minecraft/agent/internal/waypoints"
)

const asker = "2535411111111111"

type failingKnowledge struct {
	knowledge.Nop
	err error
}

func (failingKnowledge) Enabled() bool { return true }
func (f failingKnowledge) Lookup(context.Context, string, int) ([]knowledge.Entry, error) {
	return nil, f.err
}

type failingWaypoints struct {
	waypoints.Nop
	err error
}

func (failingWaypoints) Enabled() bool { return true }
func (f failingWaypoints) Get(context.Context, string, string) (waypoints.Waypoint, bool, error) {
	return waypoints.Waypoint{}, false, f.err
}
func (f failingWaypoints) List(context.Context, string) ([]waypoints.Waypoint, error) {
	return nil, f.err
}

type fakeFacts struct {
	text string
	err  error
}

func (f fakeFacts) PlayersOnline(context.Context) (string, error) { return f.text, f.err }

type fakeServerInfo struct {
	backup string
	err    error
}

func (f fakeServerInfo) ServerStatus(context.Context) (string, error) { return "", f.err }
func (f fakeServerInfo) Version(context.Context) (string, error)      { return "", f.err }
func (f fakeServerInfo) BackupStatus(context.Context) (string, error) { return f.backup, f.err }
func (fakeServerInfo) StatusEnabled() bool                            { return true }
func (fakeServerInfo) BackupEnabled() bool                            { return true }

func TestToolsPassOnTheirSourcesError(t *testing.T) {
	boom := errors.New("source down")
	registry, _ := Build(&plugin.Context{
		Knowledge:  failingKnowledge{err: boom},
		Waypoints:  failingWaypoints{err: boom},
		Facts:      fakeFacts{err: boom},
		ServerInfo: fakeServerInfo{err: boom},
	})
	for _, tc := range []struct {
		tool string
		args json.RawMessage
	}{
		{"knowledge_lookup", json.RawMessage(`{"query":"farm"}`)},
		{"waypoint_lookup", json.RawMessage(`{"name":"base"}`)},
		{"waypoint_list", noArgs},
		{"players_online", noArgs},
		{"server_status", noArgs},
		{"server_version", noArgs},
		{"backup_status", noArgs},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			out, err := registry.Invoke(t.Context(), tc.tool, tc.args, asker)
			if !errors.Is(err, boom) || out != "" {
				t.Errorf("got %q, %v, want no text and %v", out, err, boom)
			}
		})
	}
}

func TestToolsRefuseMalformedArguments(t *testing.T) {
	for _, tool := range []string{"knowledge_lookup", "waypoint_lookup"} {
		t.Run(tool, func(t *testing.T) {
			registry, scoped := Build(&plugin.Context{Knowledge: failingKnowledge{}, Waypoints: failingWaypoints{}})
			out, err := registry.Invoke(t.Context(), tool, json.RawMessage(`{"query":7,"name":7}`), asker)
			if err == nil || !strings.Contains(err.Error(), tool+": bad arguments") || out != "" {
				t.Errorf("got %q, %v, want no text and a bad-arguments error", out, err)
			}
			if scoped.Happened() {
				t.Error("a refused call marked the answer personal")
			}
		})
	}
}

func TestToolsRelayTheirSource(t *testing.T) {
	registry, _ := Build(&plugin.Context{
		Knowledge:  failingKnowledge{},
		Facts:      fakeFacts{text: "Steve, Alex"},
		ServerInfo: fakeServerInfo{backup: "backed up 3h ago, 1.2 GB"},
	})
	for _, tc := range []struct {
		tool, want string
		args       json.RawMessage
	}{
		{"knowledge_lookup", "nothing recorded about that", json.RawMessage(`{"query":"farm"}`)},
		{"players_online", "Steve, Alex", noArgs},
		{"backup_status", "backed up 3h ago, 1.2 GB", noArgs},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			if out, err := registry.Invoke(t.Context(), tc.tool, tc.args, asker); err != nil || out != tc.want {
				t.Errorf("got %q, %v, want %q", out, err, tc.want)
			}
		})
	}
}
