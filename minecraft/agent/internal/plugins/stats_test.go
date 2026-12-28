package plugins

import (
	"context"
	"errors"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/agent/internal/plugin"
)

type fakeFacts struct {
	output string
	err    error
}

func (f fakeFacts) PlayersOnline(ctx context.Context) (string, error) {
	return f.output, f.err
}

func TestStats_Players_RelaysRawFactsOutput(t *testing.T) {
	cmd := findCommand(t, NewStats().Commands(), "players")
	pctx := &plugin.Context{Facts: fakeFacts{output: "There are 2/20 players online: Steve, Alex"}}

	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reply != "There are 2/20 players online: Steve, Alex" {
		t.Errorf("reply = %q, want the facts output relayed unchanged", reply)
	}
}

func TestStats_Players_PropagatesFactsError(t *testing.T) {
	cmd := findCommand(t, NewStats().Commands(), "players")
	pctx := &plugin.Context{Facts: fakeFacts{err: errors.New("bridge unreachable")}}

	if _, err := cmd.Run(context.Background(), pctx, plugin.Invocation{}); err == nil {
		t.Fatal("expected the facts error to propagate")
	}
}

func TestStats_Players_NilFactsErrorsRatherThanPanicking(t *testing.T) {
	cmd := findCommand(t, NewStats().Commands(), "players")
	pctx := &plugin.Context{}

	if _, err := cmd.Run(context.Background(), pctx, plugin.Invocation{}); err == nil {
		t.Fatal("expected an error when no Facts source is configured")
	}
}

func TestStats_Players_VisitorPermission(t *testing.T) {
	cmd := findCommand(t, NewStats().Commands(), "players")
	if cmd.Permission != plugin.PermissionVisitor {
		t.Errorf("players permission = %v, want visitor (anyone can ask who's online)", cmd.Permission)
	}
}

type fakeServerInfo struct {
	status, version, backup string
	err                     error
}

func (f fakeServerInfo) ServerStatus(ctx context.Context) (string, error) {
	return f.status, f.err
}

func (f fakeServerInfo) Version(ctx context.Context) (string, error) {
	return f.version, f.err
}

func (f fakeServerInfo) BackupStatus(ctx context.Context) (string, error) {
	return f.backup, f.err
}

func (f fakeServerInfo) StatusEnabled() bool { return true }
func (f fakeServerInfo) BackupEnabled() bool { return true }

func TestStats_ServerInfoCommands(t *testing.T) {
	boom := errors.New("exporter unreachable")

	fake := fakeServerInfo{
		status:  "healthy, 2 online",
		version: "1.26.71",
		backup:  "backed up 3h ago",
	}

	tests := []struct {
		name string
		want string
	}{
		{"online", "healthy, 2 online"},
		{"version", "1.26.71"},
		{"backup", "backed up 3h ago"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := findCommand(t, NewStats().Commands(), tc.name)

			t.Run("happy-path", func(t *testing.T) {
				pctx := &plugin.Context{ServerInfo: fake}
				reply, err := c.Run(context.Background(), pctx, plugin.Invocation{})
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if reply != tc.want {
					t.Errorf("reply = %q, want %q", reply, tc.want)
				}
			})

			t.Run("error-propagates", func(t *testing.T) {
				errFake := fakeServerInfo{err: boom}
				pctx := &plugin.Context{ServerInfo: errFake}
				reply, err := c.Run(context.Background(), pctx, plugin.Invocation{})
				if !errors.Is(err, boom) {
					t.Errorf("err = %v, want it to wrap %v", err, boom)
				}
				if reply != "" {
					t.Errorf("reply = %q, want empty string", reply)
				}
			})

			t.Run("nil-serverinfo", func(t *testing.T) {
				pctx := &plugin.Context{}
				reply, err := c.Run(context.Background(), pctx, plugin.Invocation{})
				if err == nil {
					t.Fatal("expected an error")
				}
				if reply != "" {
					t.Errorf("reply = %q, want empty string", reply)
				}
			})

			t.Run("permission", func(t *testing.T) {
				if c.Permission != plugin.PermissionVisitor {
					t.Errorf("cmd.Permission = %v, want visitor", c.Permission)
				}
			})
		})
	}
}
