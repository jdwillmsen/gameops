package plugins

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/internal/knowledge"
	"github.com/jdwillmsen/gameops/minecraft/agent/internal/plugin"
)

type fakeKnowledge struct {
	entries  map[string]knowledge.Entry
	upserted int
}

func newFakeKnowledge() *fakeKnowledge {
	return &fakeKnowledge{entries: map[string]knowledge.Entry{}}
}

func (f *fakeKnowledge) Lookup(_ context.Context, q string, limit int) ([]knowledge.Entry, error) {
	var out []knowledge.Entry
	for _, e := range f.entries {
		if strings.Contains(e.Topic, knowledge.NormalizeTopic(q)) {
			out = append(out, e)
		}
	}
	return out, nil
}
func (f *fakeKnowledge) Upsert(_ context.Context, topic, body, author string) error {
	f.upserted++
	f.entries[knowledge.NormalizeTopic(topic)] = knowledge.Entry{
		Topic: knowledge.NormalizeTopic(topic), Body: body, AuthorXUID: author, UpdatedAt: time.Now(),
	}
	return nil
}
func (f *fakeKnowledge) Delete(_ context.Context, topic string) (bool, error) {
	key := knowledge.NormalizeTopic(topic)
	if _, ok := f.entries[key]; !ok {
		return false, nil
	}
	delete(f.entries, key)
	return true, nil
}
func (f *fakeKnowledge) List(context.Context) ([]knowledge.Entry, error) {
	out := make([]knowledge.Entry, 0, len(f.entries))
	for _, e := range f.entries {
		out = append(out, e)
	}
	return out, nil
}
func (f *fakeKnowledge) Enabled() bool { return true }

func kbCommand(t *testing.T) plugin.Command {
	t.Helper()
	for _, c := range NewKnowledge().Commands() {
		if c.Name == "kb" {
			return c
		}
	}
	t.Fatal("kb command not registered")
	return plugin.Command{}
}

func TestKBWriteRequiresOperator(t *testing.T) {
	cmd := kbCommand(t)
	if cmd.Permission != plugin.PermissionVisitor {
		t.Fatalf("kb base permission = %v, want visitor (reads are open)", cmd.Permission)
	}

	fake := newFakeKnowledge()
	pctx := &plugin.Context{Knowledge: fake}
	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID:       "member",
		ActorPermission: plugin.PermissionMember,
		Args:            []string{"set", "rules", "be", "nice"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if fake.upserted != 0 {
		t.Fatal("a member wrote to the knowledge store")
	}
	if !strings.Contains(strings.ToLower(reply), "operator") {
		t.Errorf("reply %q should say why the write was refused", reply)
	}
}

func TestKBSetThenGet(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	pctx := &plugin.Context{Knowledge: fake}

	if _, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID:       "op",
		ActorPermission: plugin.PermissionOperator,
		Args:            []string{"set", "gold", "farm", "is", "under", "spawn"},
	}); err != nil {
		t.Fatalf("set: %v", err)
	}

	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID:       "visitor",
		ActorPermission: plugin.PermissionVisitor,
		Args:            []string{"gold"},
	})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !strings.Contains(reply, "under spawn") {
		t.Errorf("reply = %q, want the stored body", reply)
	}
}

// A fallback-only match (ts_rank 0, found by substring alone rather than
// full-text) is a guess, not a lookup of the topic the player actually
// meant, and !kb must say so rather than state it with the same confidence
// as a real answer.
func TestKBHedgesAFallbackOnlyMatch(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	fake.entries["weather"] = knowledge.Entry{
		Topic: "weather", Body: "ask an operator", Matched: knowledge.MatchFallback,
	}
	pctx := &plugin.Context{Knowledge: fake}

	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID: "visitor", ActorPermission: plugin.PermissionVisitor,
		Args: []string{"weather"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(reply, "Closest I have is") {
		t.Errorf("reply = %q, want it to hedge a fallback-only match", reply)
	}
}

func TestKBDoesNotHedgeAConfirmedMatch(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	fake.entries["rules"] = knowledge.Entry{Topic: "rules", Body: "be nice"}
	pctx := &plugin.Context{Knowledge: fake}

	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID: "visitor", ActorPermission: plugin.PermissionVisitor,
		Args: []string{"rules"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(reply, "Closest I have is") {
		t.Errorf("reply = %q, a confirmed match should not be hedged", reply)
	}
}

func TestKBWithoutStore(t *testing.T) {
	cmd := kbCommand(t)
	reply, err := cmd.Run(context.Background(), &plugin.Context{}, plugin.Invocation{
		ActorXUID: "someone", ActorPermission: plugin.PermissionVisitor, Args: []string{"rules"},
	})
	if err != nil {
		t.Fatalf("a nil Knowledge must not error: %v", err)
	}
	if reply == "" {
		t.Error("reply should explain the feature is unconfigured")
	}
}

func TestKBSetRefusesReservedTopic(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	pctx := &plugin.Context{Knowledge: fake}

	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID:       "op",
		ActorPermission: plugin.PermissionOperator,
		Args:            []string{"set", "list", "not", "actually", "a", "subcommand"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if fake.upserted != 0 {
		t.Fatal("a reserved topic name was stored")
	}
	if !strings.Contains(strings.ToLower(reply), "reserved") {
		t.Errorf("reply %q should say the name is reserved", reply)
	}
}

func TestKBHelpExplainsTheSubcommands(t *testing.T) {
	cmd := kbCommand(t)
	pctx := &plugin.Context{Knowledge: newFakeKnowledge()}

	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID: "a", ActorPermission: plugin.PermissionVisitor,
		Args: []string{"help"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Without a help case this is a lookup for a topic called "help", which
	// answers "I don't know anything about help" -- indistinguishable from
	// the command being broken.
	if strings.Contains(strings.ToLower(reply), "don't know anything about") {
		t.Fatalf("!kb help was treated as a topic lookup: %q", reply)
	}
	for _, want := range []string{"set", "del", "list"} {
		if !strings.Contains(strings.ToLower(reply), want) {
			t.Errorf("help reply %q does not mention %q", reply, want)
		}
	}
}

func TestKBSetRefusesHelpAsATopic(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	pctx := &plugin.Context{Knowledge: fake}

	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID: "op", ActorPermission: plugin.PermissionOperator,
		Args: []string{"set", "help", "this", "would", "be", "unreadable"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if fake.upserted != 0 {
		t.Fatal("a fact stored under help would be unreachable through !kb help")
	}
	if !strings.Contains(strings.ToLower(reply), "reserved") {
		t.Errorf("reply %q should say the name is reserved", reply)
	}
}

// A confirmed delete of a topic that was never there teaches an operator
// that the fact is gone, so the one that is still being quoted at players
// goes unexamined. The waypoint store already reports this honestly.
func TestKBDeleteReportsWhenNothingExisted(t *testing.T) {
	cmd := kbCommand(t)
	pctx := &plugin.Context{Knowledge: newFakeKnowledge()}

	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID:       "op",
		ActorPermission: plugin.PermissionOperator,
		Args:            []string{"del", "nope"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(strings.ToLower(reply), "forgotten") {
		t.Errorf("reply %q claims a delete that never happened", reply)
	}
}

func TestKBDeleteConfirmsARealDelete(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	pctx := &plugin.Context{Knowledge: fake}
	op := plugin.Invocation{ActorXUID: "op", ActorPermission: plugin.PermissionOperator}

	set := op
	set.Args = []string{"set", "rules", "be", "nice"}
	if _, err := cmd.Run(context.Background(), pctx, set); err != nil {
		t.Fatalf("set: %v", err)
	}

	del := op
	del.Args = []string{"del", "Rules"}
	reply, err := cmd.Run(context.Background(), pctx, del)
	if err != nil {
		t.Fatalf("del: %v", err)
	}
	if !strings.Contains(strings.ToLower(reply), "forgotten") {
		t.Errorf("reply = %q, want it to confirm the delete", reply)
	}
	if len(fake.entries) != 0 {
		t.Errorf("entries = %v, want the topic gone", fake.entries)
	}
}

// A zero plugin.Context is what an unconfigured binary hands a plugin:
// Knowledge and Waypoints are nil interfaces, and a command that
// dereferenced one would take down the dispatcher on a player's first !kb.
// Dispatched rather than field-checked -- that a zero interface field is
// nil is a language guarantee and says nothing about these commands --
// and asserted through the error, since Dispatch turns a panic into
// ErrCommandPanicked rather than a failed test.
func TestCommandsSurviveAZeroContext(t *testing.T) {
	registry := plugin.NewRegistry()
	for _, p := range []plugin.Plugin{NewKnowledge(), NewWaypoints()} {
		if err := registry.Register(p); err != nil {
			t.Fatalf("register %s: %v", p.Name(), err)
		}
	}

	for _, name := range []string{"kb", "wp"} {
		reply, err := registry.Dispatch(context.Background(), &plugin.Context{}, name, plugin.Invocation{
			ActorXUID: "a", ActorPermission: plugin.PermissionOperator, Args: []string{"del", "anything"},
		})
		if err != nil {
			t.Errorf("!%s against a zero context: %v", name, err)
		}
		if reply == "" {
			t.Errorf("!%s said nothing about being unconfigured", name)
		}
	}
}

// A partial match answers a different compound that shares its head word
// with the query, so !kb has to open by saying it has nothing on what was
// asked before offering the nearest topic it does have.
func TestKBHedgesAPartialMatch(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	fake.entries["gold farm"] = knowledge.Entry{
		Topic: "gold farm", Body: "in the nether at 120 64 -340", Matched: knowledge.MatchPartial,
	}
	pctx := &plugin.Context{Knowledge: fake}

	// The store decides the kind of match; this command only renders it, so
	// the query here just has to reach the row through the fake's substring
	// search.
	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID: "visitor", ActorPermission: plugin.PermissionVisitor,
		Args: []string{"farm"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(reply, "I have nothing on that") {
		t.Errorf("reply = %q, want it to deny the topic asked about", reply)
	}
	if !strings.Contains(reply, "gold farm") {
		t.Errorf("reply = %q, want the nearest topic still offered", reply)
	}
}

func TestKBUsageReplies(t *testing.T) {
	cmd := kbCommand(t)
	cases := []struct {
		name      string
		args      []string
		wantReply string
	}{
		{
			name:      "no args",
			args:      []string{},
			wantReply: "Usage: !kb <topic>, !kb list, !kb set <topic> <text>, !kb del <topic>.",
		},
		{
			name:      "set with insufficient args",
			args:      []string{"set", "rules"},
			wantReply: "Usage: !kb set <topic> <text>.",
		},
		{
			name:      "del with insufficient args",
			args:      []string{"del"},
			wantReply: "Usage: !kb del <topic>.",
		},
		{
			name:      "list on empty store",
			args:      []string{"list"},
			wantReply: "I know nothing yet. An operator can teach me with !kb set.",
		},
		{
			name:      "unknown topic",
			args:      []string{"gold", "farm"},
			wantReply: "I don't know anything about gold farm.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pctx := &plugin.Context{Knowledge: newFakeKnowledge()}
			reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
				ActorXUID:       "test",
				ActorPermission: plugin.PermissionOperator,
				Args:            tc.args,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if reply != tc.wantReply {
				t.Errorf("reply = %q, want %q", reply, tc.wantReply)
			}
		})
	}
}

func TestKBListNamesTheTopics(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	if err := fake.Upsert(context.Background(), "gold", "under spawn", "op"); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	pctx := &plugin.Context{Knowledge: fake}
	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID:       "visitor",
		ActorPermission: plugin.PermissionVisitor,
		Args:            []string{"list"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if reply != "I know about: gold" {
		t.Errorf("reply = %q, want %q", reply, "I know about: gold")
	}
}

func TestKBDeleteRequiresOperator(t *testing.T) {
	cmd := kbCommand(t)
	fake := newFakeKnowledge()
	if err := fake.Upsert(context.Background(), "gold", "under spawn", "op"); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	pctx := &plugin.Context{Knowledge: fake}
	reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
		ActorXUID:       "member",
		ActorPermission: plugin.PermissionMember,
		Args:            []string{"del", "gold"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if reply != "Only an operator can make me forget." {
		t.Errorf("reply = %q, want %q", reply, "Only an operator can make me forget.")
	}
	if _, ok := fake.entries["gold"]; !ok {
		t.Error("gold should still be in the store")
	}
}

type failingKnowledge struct{ err error }

func (f *failingKnowledge) Lookup(_ context.Context, _ string, _ int) ([]knowledge.Entry, error) {
	return nil, f.err
}
func (f *failingKnowledge) Upsert(_ context.Context, _, _, _ string) error {
	return f.err
}
func (f *failingKnowledge) Delete(_ context.Context, _ string) (bool, error) {
	return false, f.err
}
func (f *failingKnowledge) List(_ context.Context) ([]knowledge.Entry, error) {
	return nil, f.err
}
func (f *failingKnowledge) Enabled() bool { return true }

func TestKBReportsStoreErrors(t *testing.T) {
	cmd := kbCommand(t)
	boom := errors.New("boom")
	cases := []struct {
		name string
		args []string
	}{
		{name: "list", args: []string{"list"}},
		{name: "set rules be nice", args: []string{"set", "rules", "be", "nice"}},
		{name: "del rules", args: []string{"del", "rules"}},
		{name: "lookup", args: []string{"rules"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failFake := &failingKnowledge{err: boom}
			pctx := &plugin.Context{Knowledge: failFake}
			reply, err := cmd.Run(context.Background(), pctx, plugin.Invocation{
				ActorXUID:       "op",
				ActorPermission: plugin.PermissionOperator,
				Args:            tc.args,
			})
			if reply != "" {
				t.Errorf("reply = %q, want empty string", reply)
			}
			if !errors.Is(err, boom) {
				t.Errorf("err = %v, want errors.Is(err, boom) to be true", err)
			}
		})
	}
}
