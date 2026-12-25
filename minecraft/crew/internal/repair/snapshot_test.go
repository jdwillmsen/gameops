package repair

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
)

func tarOf(t *testing.T, files map[string]string, w io.Writer) {
	t.Helper()
	tw := tar.NewWriter(w)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
}

func snapshotter(t *testing.T, c *arena.FakeConsole, files map[string]string) Snapshotter {
	return Snapshotter{
		Console: c, Tar: []string{"tar"}, Sleep: func(time.Duration) {},
		Start: func(_ context.Context, args []string, w io.Writer) error { tarOf(t, files, w); return nil },
	}
}

// serverResumed is what the server logs when `save resume` took.
const serverResumed = "Changes to the world are resumed."

func readyConsole() *arena.FakeConsole {
	return &arena.FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "save query" {
			return "Data saved. Files are now ready to be copied.\nworlds/crew-lab/db/CURRENT:11, worlds/crew-lab/db/000001.ldb:1", nil
		}
		if cmd == "save resume" {
			return serverResumed, nil
		}
		return "", nil
	}}
}

func TestFetchHoldsCopiesAndResumes(t *testing.T) {
	c := readyConsole()
	dest := t.TempDir()
	snap, err := snapshotter(t, c, map[string]string{"db/CURRENT": "MANIFEST-1\n", "db/000001.ldb": "x"}).Fetch(context.Background(), dest)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(snap.Dir, "CURRENT")); string(got) != "MANIFEST-1\n" {
		t.Errorf("CURRENT = %q", got)
	}
	want := []string{"save hold", "save query", "save resume"}
	if strings.Join(c.Cmds, "|") != strings.Join(want, "|") {
		t.Errorf("console saw %v, want %v", c.Cmds, want)
	}
}

func TestFetchResumesWhenTheCopyFails(t *testing.T) {
	c := readyConsole()
	s := snapshotter(t, c, nil)
	s.Start = func(context.Context, []string, io.Writer) error { return errors.New("pod gone") }
	if _, err := s.Fetch(context.Background(), t.TempDir()); err == nil {
		t.Fatal("want an error")
	}
	if c.Count("save resume") != 1 {
		t.Errorf("saving must be resumed after a failed copy: %v", c.Cmds)
	}
}

func TestFetchGivesUpWhenFilesNeverSettle(t *testing.T) {
	c := &arena.FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "save resume" {
			return serverResumed, nil
		}
		return "", nil
	}}
	_, err := snapshotter(t, c, nil).Fetch(context.Background(), t.TempDir())
	if !errors.Is(err, ErrSnapshotNotReady) {
		t.Fatalf("err = %v", err)
	}
	if c.Count("save query") != holdTries || c.Count("save resume") != 1 {
		t.Errorf("queries %d, resumes %d", c.Count("save query"), c.Count("save resume"))
	}
}

// A console that is behind answers late, and the hold it was sent still takes.
func TestFetchAsksAgainWhenTheConsoleDoesNotAnswer(t *testing.T) {
	c := readyConsole()
	ready, asked := c.Respond, 0
	c.Respond = func(cmd string) (string, error) {
		if asked++; cmd != "save resume" && asked <= 3 {
			return "", fmt.Errorf("%w to %q", arena.ErrNoReply, cmd)
		}
		return ready(cmd)
	}
	_, err := snapshotter(t, c, map[string]string{"db/CURRENT": "MANIFEST-1\n", "db/000001.ldb": "x"}).Fetch(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if c.Count("save query") != 3 || c.Count("save resume") != 1 {
		t.Errorf("sent %q", c.Cmds)
	}
}

func TestFetchGivesUpOnAConsoleThatNeverAnswers(t *testing.T) {
	c := &arena.FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "save resume" {
			return serverResumed, nil
		}
		return "", fmt.Errorf("%w to %q", arena.ErrNoReply, cmd)
	}}
	_, err := snapshotter(t, c, nil).Fetch(context.Background(), t.TempDir())
	if !errors.Is(err, ErrSnapshotNotReady) {
		t.Fatalf("err = %v", err)
	}
	if c.Count("save query") != holdTries || c.Count("save resume") != 1 {
		t.Errorf("queries %d, resumes %d", c.Count("save query"), c.Count("save resume"))
	}
}

// Saving stays paused while the server is asked, so the asking stops by the
// clock, whether it says nothing or answers slowly with something else.
func TestFetchLimitsHowLongSavingIsHeld(t *testing.T) {
	for name, tc := range map[string]struct {
		takes time.Duration
		reply string
		err   error
	}{
		"silence":              {takes: 10 * time.Second, err: arena.ErrNoReply},
		"slow fill noise":      {takes: 9 * time.Second, reply: "1 blocks filled"},
		"slow not ready yet":   {takes: 7 * time.Second, reply: "A previous save has not been completed."},
		"slower than the wait": {takes: 25 * time.Second},
	} {
		clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		var held, resumed time.Time
		c := &arena.FakeConsole{Respond: func(cmd string) (string, error) {
			switch cmd {
			case "save hold":
				held = clock
			case "save resume":
				resumed = clock
				return serverResumed, nil
			}
			clock = clock.Add(tc.takes)
			return tc.reply, tc.err
		}}
		s := snapshotter(t, c, nil)
		s.Now = func() time.Time { return clock }
		s.Sleep = func(d time.Duration) { clock = clock.Add(d) }
		_, err := s.Fetch(context.Background(), t.TempDir())
		if !errors.Is(err, ErrSnapshotNotReady) || !strings.Contains(err.Error(), "after save hold") {
			t.Errorf("%s: err = %v", name, err)
		}
		// One ask under way at the limit may still finish.
		if took := resumed.Sub(held); took > queryLimit+tc.takes+time.Second {
			t.Errorf("%s: saving held %v", name, took)
		}
		if c.Count("save resume") != 1 {
			t.Errorf("%s: resumes %d", name, c.Count("save resume"))
		}
	}
}

// lateResume answers `save resume` only once it has been waited for again
// waits times over, and counts those waits.
func lateResume(waits int, waited *int) *arena.FakeConsole {
	c := readyConsole()
	ready := c.Respond
	c.Respond = func(cmd string) (string, error) {
		if cmd != "save resume" {
			return ready(cmd)
		}
		var again func() (string, error)
		again = func() (string, error) {
			if *waited++; *waited == waits {
				return serverResumed, nil
			}
			return "", &arena.Unanswered{Cmd: cmd, Again: again}
		}
		return "", &arena.Unanswered{Cmd: cmd, Again: again}
	}
	return c
}

func TestFetchWaitsForALateResume(t *testing.T) {
	files := map[string]string{"db/CURRENT": "MANIFEST-1\n", "db/000001.ldb": "x"}
	waited := 0
	c := lateResume(2, &waited)
	if _, err := snapshotter(t, c, files).Fetch(context.Background(), t.TempDir()); err != nil {
		t.Errorf("err = %v", err)
	}
	if waited != 2 || c.Count("save resume") != 1 {
		t.Errorf("waited %d times, sent %q", waited, c.Cmds)
	}

	waited = 0
	c = lateResume(100, &waited)
	_, err := snapshotter(t, c, files).Fetch(context.Background(), t.TempDir())
	if !errors.Is(err, arena.ErrNoReply) || !strings.Contains(err.Error(), "may still be held") {
		t.Errorf("err = %v", err)
	}
	if waited != 2 || c.Count("save resume") != 1 {
		t.Errorf("waited %d times, sent %q", waited, c.Cmds)
	}
}

func TestFetchRefusesEntriesOutsideDB(t *testing.T) {
	for _, name := range []string{"../evil", "db/../../evil", "other/file", "db/sub/file"} {
		c := readyConsole()
		dest := t.TempDir()
		if _, err := snapshotter(t, c, map[string]string{name: "x"}).Fetch(context.Background(), dest); err == nil {
			t.Errorf("%q was accepted", name)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "evil")); err == nil {
			t.Errorf("%q escaped the destination", name)
		}
	}
}

func TestParseSaveQuery(t *testing.T) {
	reply := "[2026-10-27 12:00:00:000 INFO] Data saved. Files are now ready to be copied.\n" +
		"[2026-10-27 12:00:00:001 INFO] crew-lab/db/000005.ldb:1234, crew-lab/db/CURRENT:16, crew-lab/db/MANIFEST-000004:258, crew-lab/level.dat:2000"
	got := ParseSaveQuery(reply)
	want := map[string]int64{"000005.ldb": 1234, "CURRENT": 16, "MANIFEST-000004": 258, "level.dat": 2000}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %d, want %d", k, got[k], v)
		}
	}
	if ParseSaveQuery("Data saved. Files are now ready to be copied.") != nil {
		t.Error("a reply with no list must parse to nothing")
	}
}

func TestFetchTruncatesToListedLengths(t *testing.T) {
	c := &arena.FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "save query" {
			return "Data saved. Files are now ready to be copied.\ncrew-lab/db/000007.log:4, crew-lab/db/CURRENT:3", nil
		}
		if cmd == "save resume" {
			return serverResumed, nil
		}
		return "", nil
	}}
	snap, err := snapshotter(t, c, map[string]string{"db/000007.log": "abcdefgh", "db/CURRENT": "abc", "db/000009.ldb": "unlisted"}).Fetch(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(snap.Dir, "000007.log")); string(got) != "abcd" {
		t.Errorf("log = %q, want it cut to 4 bytes", got)
	}
	if got, _ := os.ReadFile(filepath.Join(snap.Dir, "CURRENT")); string(got) != "abc" {
		t.Errorf("CURRENT = %q", got)
	}
}

func TestFetchRejectsACopyShorterThanListed(t *testing.T) {
	c := readyConsole() // lists CURRENT:11 and 000001.ldb:1
	if _, err := snapshotter(t, c, map[string]string{"db/CURRENT": "short", "db/000001.ldb": "x"}).Fetch(context.Background(), t.TempDir()); err == nil {
		t.Fatal("a file shorter than listed must fail")
	}
	if _, err := snapshotter(t, readyConsole(), map[string]string{"db/CURRENT": "12345678901"}).Fetch(context.Background(), t.TempDir()); err == nil {
		t.Fatal("a listed file missing from the copy must fail")
	}
	if c.Count("save resume") != 1 {
		t.Errorf("resume: %v", c.Cmds)
	}
}

func TestFetchWaitsForTheFileList(t *testing.T) {
	n := 0
	c := &arena.FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "save resume" {
			return serverResumed, nil
		}
		if cmd != "save query" {
			return "", nil
		}
		n++
		if n == 1 {
			return "Data saved. Files are now ready to be copied.", nil
		}
		return "Data saved. Files are now ready to be copied.\ncrew-lab/db/CURRENT:3", nil
	}}
	if _, err := snapshotter(t, c, map[string]string{"db/CURRENT": "abc"}).Fetch(context.Background(), t.TempDir()); err != nil || n != 2 {
		t.Fatalf("queries %d, err %v", n, err)
	}
}

func TestFetchCancelledStopsPollingAndResumes(t *testing.T) {
	c := readyConsole()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := snapshotter(t, c, nil).Fetch(ctx, t.TempDir())
	if !errors.Is(err, context.Canceled) || c.Count("save query") != 0 || c.Count("save resume") != 1 {
		t.Errorf("err %v, commands %v", err, c.Cmds)
	}
}

func TestFetchKeepsBothErrorsWhenResumeFails(t *testing.T) {
	c := &arena.FakeConsole{Respond: func(cmd string) (string, error) {
		if cmd == "save resume" {
			return "", errors.New("resume boom")
		}
		return "", nil
	}}
	s := snapshotter(t, c, nil)
	s.Sleep = func(time.Duration) {}
	_, err := s.Fetch(context.Background(), t.TempDir())
	if !errors.Is(err, ErrSnapshotNotReady) || !strings.Contains(err.Error(), "resume boom") {
		t.Errorf("err = %v", err)
	}
}

// answeringResume is a ready console that answers `save resume` with reply.
func answeringResume(reply string) *arena.FakeConsole {
	c := readyConsole()
	ready := c.Respond
	c.Respond = func(cmd string) (string, error) {
		if cmd == "save resume" {
			return reply, nil
		}
		return ready(cmd)
	}
	return c
}

var wholeCopy = map[string]string{"db/CURRENT": "MANIFEST-1\n", "db/000001.ldb": "x"}

func TestFetchFailsWhenTheResumeIsNotConfirmed(t *testing.T) {
	for name, reply := range map[string]string{
		"refused":         "[2026-10-01 05:48:25:714 ERROR] A previous save has not been completed.",
		"unknown command": "Unknown command: save. Please check that the command exists.",
		"something else":  "1 blocks filled",
		"nothing":         "",
		// The words in a player's line are not the server saying it.
		"quoted": "[2026-10-01 05:48:39:699 INFO] <Steve> Changes to the world are resumed.",
	} {
		c := answeringResume(reply)
		_, err := snapshotter(t, c, wholeCopy).Fetch(context.Background(), t.TempDir())
		if !errors.Is(err, errResume) || !strings.Contains(err.Error(), fmt.Sprintf("%q", reply)) {
			t.Errorf("%s: err = %v, want a failed resume quoting the server", name, err)
		}
		if c.Count("save resume") != 10 {
			t.Errorf("%s: resume sent %d times, want it repeated to the limit", name, c.Count("save resume"))
		}
	}
}

// A save still being written is answered with a refusal that leaves saving off
// until the resume is sent again.
func TestFetchSendsARefusedResumeAgain(t *testing.T) {
	c := readyConsole()
	ready, refused := c.Respond, false
	c.Respond = func(cmd string) (string, error) {
		if cmd == "save resume" && !refused {
			refused = true
			return "A previous save has not been completed.", nil
		}
		return ready(cmd)
	}
	s := snapshotter(t, c, wholeCopy)
	var waited []time.Duration
	s.Sleep = func(d time.Duration) { waited = append(waited, d) }
	snap, err := s.Fetch(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(snap.Dir, "CURRENT")); string(got) != "MANIFEST-1\n" {
		t.Errorf("CURRENT = %q, want the copy kept", got)
	}
	if c.Count("save resume") != 2 || len(waited) != 1 || waited[0] != time.Second {
		t.Errorf("sent %q, waited %v", c.Cmds, waited)
	}
}

func TestFetchAcceptsTheServersResumedLine(t *testing.T) {
	for name, reply := range map[string]string{
		"bare":          serverResumed,
		"stamped":       "[2026-10-01 05:48:39:699 INFO] " + serverResumed,
		"no log file":   "NO LOG FILE! - [2026-10-01 05:48:39:699 INFO] " + serverResumed,
		"among others":  "1 blocks filled\n[2026-10-01 05:48:39:699 INFO] " + serverResumed + "\r\nSaving...",
		"other wording": "changes to the level are resumed",
	} {
		if _, err := snapshotter(t, answeringResume(reply), wholeCopy).Fetch(context.Background(), t.TempDir()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

const (
	serverSaving = "[2026-10-01 05:48:29:789 INFO] Saving..."
	serverBusy   = "[2026-10-01 05:48:31:684 ERROR] The command is already running"
	serverAgain  = "[2026-10-01 05:48:25:714 ERROR] A previous save has not been completed."
	readyFiles   = "Data saved. Files are now ready to be copied.\ncrew-lab/db/CURRENT:11, crew-lab/db/000001.ldb:1"
)

// savingConsole is a ready console whose `save hold` is answered with reply
// and err.
func savingConsole(reply string, err error) *arena.FakeConsole {
	c := readyConsole()
	ready := c.Respond
	c.Respond = func(cmd string) (string, error) {
		if cmd == "save hold" {
			return reply, err
		}
		return ready(cmd)
	}
	return c
}

// answers makes cmd say reply, and leaves every other command as it was.
func answers(c *arena.FakeConsole, cmd, reply string) *arena.FakeConsole {
	base := c.Respond
	c.Respond = func(sent string) (string, error) {
		if sent == cmd {
			return reply, nil
		}
		return base(sent)
	}
	return c
}

func copiesCounted(t *testing.T, c *arena.FakeConsole, copies *int) Snapshotter {
	s := snapshotter(t, c, nil)
	s.Start = func(_ context.Context, _ []string, w io.Writer) error {
		*copies++
		tarOf(t, wholeCopy, w)
		return nil
	}
	return s
}

func TestFetchLeavesAnotherJobsHoldAlone(t *testing.T) {
	for name, err := range map[string]error{"answered": nil, "errored": errors.New("send failed")} {
		c, copies := savingConsole(serverBusy, err), 0
		_, got := copiesCounted(t, c, &copies).Fetch(context.Background(), t.TempDir())
		if !errors.Is(got, ErrSavingHeld) || !strings.Contains(got.Error(), "run this again") {
			t.Errorf("%s: err = %v", name, got)
		}
		if copies != 0 || strings.Join(c.Cmds, "|") != "save hold" {
			t.Errorf("%s: %d copies, sent %q", name, copies, c.Cmds)
		}
	}
}

func TestFetchTakesALateRefusalAsAnotherJobsHold(t *testing.T) {
	c := answers(savingConsole("", arena.ErrNoReply), "save query", serverBusy+"\n"+readyFiles)
	copies := 0
	_, err := copiesCounted(t, c, &copies).Fetch(context.Background(), t.TempDir())
	if !errors.Is(err, ErrSavingHeld) || copies != 0 || c.Count("save resume") != 0 {
		t.Errorf("err %v, %d copies, sent %q", err, copies, c.Cmds)
	}
}

// lateHold is an unanswered `save hold` whose reply can be read once ready says
// the server has got to it.
func lateHold(reply string, ready func() bool) error {
	var again func() (string, error)
	again = func() (string, error) {
		if ready() {
			return reply, nil
		}
		return "", &arena.Unanswered{Cmd: "save hold", Again: again}
	}
	return &arena.Unanswered{Cmd: "save hold", Again: again}
}

// The real console's reply to a late command sits between that command's own
// markers, so no later command shows it: it has to be asked for.
func TestFetchReadsTheAnswerOfAHoldThatWasLate(t *testing.T) {
	for name, silentQueries := range map[string]int{"before the copy": 0, "only as it gives up": holdTries} {
		asked := 0
		c := savingConsole("", lateHold(serverBusy, func() bool { return true }))
		base := c.Respond
		c.Respond = func(cmd string) (string, error) {
			if cmd == "save query" {
				if asked++; asked <= silentQueries {
					return "", arena.ErrNoReply
				}
			}
			return base(cmd)
		}
		copies := 0
		_, err := copiesCounted(t, c, &copies).Fetch(context.Background(), t.TempDir())
		if !errors.Is(err, ErrSavingHeld) || copies != 0 || c.Count("save resume") != 0 {
			t.Errorf("%s: err %v, %d copies, sent %q", name, err, copies, c.Cmds)
		}
	}
}

// A hold that may have arrived is still owed its resume, and the error admits
// that nothing showed whose hold that resume ended.
func TestFetchSaysWhenItResumedWithoutKnowingTheHoldTook(t *testing.T) {
	for name, tc := range map[string]struct {
		hold    error
		queries error
	}{
		"send failed":    {hold: errors.New("send failed")},
		"never answered": {hold: lateHold("", func() bool { return false }), queries: arena.ErrNoReply},
	} {
		c := savingConsole("", tc.hold)
		base := c.Respond
		c.Respond = func(cmd string) (string, error) {
			if cmd == "save query" && tc.queries != nil {
				return "", tc.queries
			}
			return base(cmd)
		}
		_, err := snapshotter(t, c, wholeCopy).Fetch(context.Background(), t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "another job's") {
			t.Errorf("%s: err = %v", name, err)
		}
		if c.Count("save resume") != 1 {
			t.Errorf("%s: sent %q", name, c.Cmds)
		}
	}
}

// Once our hold has ended, whatever is paused now belongs to somebody else.
func TestFetchSendsNoResumeForAHoldThatEnded(t *testing.T) {
	for name, line := range map[string]string{
		"somebody else resumed":  "[2026-10-01 05:48:39:699 INFO] " + serverResumed,
		"the server restarted":   "[2026-10-01 05:48:39:699 INFO] Server started.",
		"another hold was taken": serverSaving,
	} {
		hold := serverSaving
		// A restart drops every hold, acknowledged or not.
		for _, acked := range []bool{true, false} {
			if !acked {
				if line == serverSaving {
					continue // may be our own, arriving late
				}
				hold = ""
			}
			c := answers(savingConsole(hold, nil), "save query", line+"\n"+readyFiles)
			copies := 0
			_, err := copiesCounted(t, c, &copies).Fetch(context.Background(), t.TempDir())
			if !errors.Is(err, errHoldEnded) || copies != 0 || c.Count("save resume") != 0 {
				t.Errorf("%s, acknowledged %v: err %v, %d copies, sent %q", name, acked, err, copies, c.Cmds)
			}
		}
	}
}

// Nothing here shows the hold is anyone else's, so it stays ours to end. A job
// that tries to pause during our copy is refused and takes nothing, and a
// player's words are not the server's.
func TestFetchStillResumesItsOwnHold(t *testing.T) {
	noise := "[2026-10-01 05:48:31:684 INFO] <Steve> The command is already running\n" +
		"[2026-10-01 05:48:31:684 INFO] <Steve> Server started."
	answered := func() bool { return true }
	for name, tc := range map[string]struct {
		hold  string
		err   error
		query string
	}{
		"another job was refused":             {hold: serverSaving, query: serverBusy},
		"refused after a late acknowledgment": {err: lateHold(serverSaving, answered), query: serverBusy},
		"our own acknowledgment arrives late": {query: serverSaving},
		"hold answered with unfinished save":  {hold: serverAgain},
		"hold never read back":                {err: lateHold("", func() bool { return false })},
		"players quoting the server":          {query: noise},
	} {
		c := answers(savingConsole(tc.hold, tc.err), "save query", tc.query+"\n"+readyFiles)
		if _, err := snapshotter(t, c, wholeCopy).Fetch(context.Background(), t.TempDir()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if c.Count("save resume") != 1 {
			t.Errorf("%s: sent %q", name, c.Cmds)
		}
	}
}

// Both lines in the hold's own reply could be read either way round, so the
// refusal is what counts.
func TestFetchTakesARefusalBesideAnAcknowledgmentAsARefusal(t *testing.T) {
	for name, reply := range map[string]string{
		"acknowledged first": serverSaving + "\n" + serverBusy,
		"refused first":      serverBusy + "\n" + serverSaving,
	} {
		for when, c := range map[string]*arena.FakeConsole{
			"at once": savingConsole(reply, nil),
			"late":    savingConsole("", lateHold(reply, func() bool { return true })),
		} {
			_, err := snapshotter(t, c, wholeCopy).Fetch(context.Background(), t.TempDir())
			if !errors.Is(err, ErrSavingHeld) || c.Count("save resume") != 0 {
				t.Errorf("%s, %s: err %v, sent %q", name, when, err, c.Cmds)
			}
		}
	}
}

// refusedResume is a console that refuses `save resume` the given number of
// times, then answers it with sign beside the refusal, and after that confirms
// it if confirm is set.
func refusedResume(hold string, refusals int, sign string, confirm bool, sent *int) *arena.FakeConsole {
	c := savingConsole(hold, nil)
	base := c.Respond
	c.Respond = func(cmd string) (string, error) {
		if cmd != "save resume" {
			return base(cmd)
		}
		switch *sent++; {
		case *sent <= refusals:
			return serverAgain, nil
		case *sent > refusals+1 && confirm:
			return serverResumed, nil
		}
		return serverAgain + "\n" + sign, nil
	}
	return c
}

func TestFetchStopsResendingOnceTheHoldIsOver(t *testing.T) {
	restarted := "[2026-10-01 05:48:39:699 INFO] Server started."
	for name, tc := range map[string]struct{ hold, sign string }{
		"another hold accepted":              {serverSaving, serverSaving},
		"the server restarted":               {serverSaving, restarted},
		"restarted, hold never acknowledged": {"", restarted},
	} {
		for _, refusals := range []int{0, 2} {
			sent := 0
			c := refusedResume(tc.hold, refusals, tc.sign, true, &sent)
			_, err := snapshotter(t, c, wholeCopy).Fetch(context.Background(), t.TempDir())
			if !errors.Is(err, errResume) || !strings.Contains(err.Error(), "not sent again") {
				t.Errorf("%s after %d: err = %v", name, refusals, err)
			}
			if sent != refusals+1 {
				t.Errorf("%s after %d: resume sent %d times", name, refusals, sent)
			}
		}
	}
}

// Each of these also happens while our own hold is still in force.
func TestFetchKeepsResendingPastAReplyThatCouldBeEither(t *testing.T) {
	for name, tc := range map[string]struct{ hold, sign string }{
		"somebody else's query is answered":  {serverSaving, readyFiles},
		"another job was refused":            {serverSaving, serverBusy},
		"refused, hold never acknowledged":   {"", serverBusy},
		"our own acknowledgment arrives now": {"", serverSaving},
	} {
		sent := 0
		c := refusedResume(tc.hold, 1, tc.sign, true, &sent)
		if _, err := snapshotter(t, c, wholeCopy).Fetch(context.Background(), t.TempDir()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if sent != 3 {
			t.Errorf("%s: resume sent %d times, want until confirmed", name, sent)
		}
	}
}

// Only a resume that took can have ended anyone's hold, and only a hold that
// was never answered leaves that in question.
func TestFetchDoesNotGuessThatItEndedAnotherJobsHold(t *testing.T) {
	const guess = "another job's"
	for name, tc := range map[string]struct {
		hold   error
		resume func() (string, error)
	}{
		"resume errored": {hold: errors.New("send failed"), resume: func() (string, error) { return "", errors.New("resume boom") }},
		"resume refused": {hold: errors.New("send failed"), resume: func() (string, error) { return serverAgain, nil }},
		"hold answered late": {
			hold:   lateHold(serverSaving, func() bool { return true }),
			resume: func() (string, error) { return serverResumed, nil },
		},
	} {
		c := savingConsole("", tc.hold)
		base := c.Respond
		c.Respond = func(cmd string) (string, error) {
			switch cmd {
			case "save resume":
				return tc.resume()
			case "save query":
				return "", nil
			}
			return base(cmd)
		}
		_, err := snapshotter(t, c, wholeCopy).Fetch(context.Background(), t.TempDir())
		if err == nil || strings.Contains(err.Error(), guess) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestFetchClearsAnEarlierCopy(t *testing.T) {
	dest := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dest, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dest, "db", "000999.ldb")
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshotter(t, readyConsole(), map[string]string{"db/CURRENT": "12345678901", "db/000001.ldb": "x"}).Fetch(context.Background(), dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("a file of the earlier copy survived")
	}
}

func TestFetchDrainsTarPaddingAfterTheArchive(t *testing.T) {
	s := snapshotter(t, readyConsole(), map[string]string{"db/CURRENT": "MANIFEST-1\n", "db/000001.ldb": "x"})
	s.Start = func(_ context.Context, _ []string, w io.Writer) error {
		tarOf(t, map[string]string{"db/CURRENT": "MANIFEST-1\n", "db/000001.ldb": "x"}, w)
		// GNU tar pads to a 10 KiB record; the reader never asks for it.
		_, err := w.Write(make([]byte, 10240))
		return err
	}
	errc := make(chan error, 1)
	go func() { _, err := s.Fetch(context.Background(), t.TempDir()); errc <- err }()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Fetch blocked on the unread tar padding")
	}
}

func TestExtractDBRefusesUnsafeEntries(t *testing.T) {
	cases := []tar.Header{
		{Name: "/etc/evil", Typeflag: tar.TypeReg},
		{Name: "/db/evil", Typeflag: tar.TypeReg},
		{Name: "db/../../evil", Typeflag: tar.TypeReg},
		{Name: `db\..\evil`, Typeflag: tar.TypeReg},
		{Name: "db/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "db/hard", Typeflag: tar.TypeLink, Linkname: "db/other"},
	}
	for _, h := range cases {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		parent := t.TempDir()
		dest := filepath.Join(parent, "dest")
		if err := os.Mkdir(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := extractDB(&buf, dest); err == nil {
			t.Errorf("%q (type %c) was accepted", h.Name, h.Typeflag)
		}
		if _, err := os.Lstat(filepath.Join(parent, "evil")); err == nil {
			t.Errorf("%q escaped the destination", h.Name)
		}
	}
}

const changedUnderTar = "exit status 1: tar: db/735579.ldb: file changed as we read it\ncommand terminated with exit code 1"

// flakyCopy fails the first `failures` copies with msg, leaving a file behind
// that only a failed copy has.
func flakyCopy(t *testing.T, failures int, msg string, copies *int) Snapshotter {
	s := snapshotter(t, readyConsole(), nil)
	s.Start = func(_ context.Context, _ []string, w io.Writer) error {
		*copies++
		files := map[string]string{"db/CURRENT": "12345678901", "db/000001.ldb": "x"}
		if *copies > failures {
			tarOf(t, files, w)
			return nil
		}
		files["db/735579.ldb"] = "partial"
		tarOf(t, files, w)
		return errors.New(msg)
	}
	return s
}

func pairedSaves(t *testing.T, s Snapshotter, want int) {
	t.Helper()
	c := s.Console.(*arena.FakeConsole)
	var saves []string
	for _, cmd := range c.Cmds {
		if cmd != "save query" {
			saves = append(saves, cmd)
		}
	}
	if got, w := strings.Join(saves, "|"), strings.TrimSuffix(strings.Repeat("save hold|save resume|", want), "|"); got != w {
		t.Errorf("saves = %v, want %d hold and resume pairs", saves, want)
	}
}

func TestFetchRetriesAFileThatChangedUnderTar(t *testing.T) {
	copies := 0
	s := flakyCopy(t, 2, changedUnderTar, &copies)
	told := 0
	s.Retrying = func(error) { told++ }
	snap, err := s.Fetch(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if copies != 3 {
		t.Errorf("copies = %d, want 3", copies)
	}
	if _, err := os.Stat(filepath.Join(snap.Dir, "735579.ldb")); err == nil {
		t.Error("a file of a failed copy survived")
	}
	if told != 2 {
		t.Errorf("told of %d retries, want 2", told)
	}
	pairedSaves(t, s, 3)
}

func TestFetchGivesUpOnAFileThatKeepsChanging(t *testing.T) {
	copies := 0
	s := flakyCopy(t, 100, changedUnderTar, &copies)
	told := 0
	s.Retrying = func(error) { told++ }
	dest := t.TempDir()
	_, err := s.Fetch(context.Background(), dest)
	if err == nil || !strings.Contains(err.Error(), "gave up copying the world after 3 tries") || !strings.Contains(err.Error(), "735579.ldb") {
		t.Fatalf("err = %v", err)
	}
	if copies != 3 {
		t.Errorf("copies = %d, want 3", copies)
	}
	if _, err := os.Stat(filepath.Join(dest, "db")); err == nil {
		t.Error("a partial copy was left")
	}
	// The third failure is the error itself, not a retry.
	if told != 2 {
		t.Errorf("told of %d retries, want 2", told)
	}
	pairedSaves(t, s, 3)
}

func TestFetchDoesNotRetryOtherTarFailures(t *testing.T) {
	for _, msg := range []string{
		"exit status 2: tar: db/735579.ldb: Cannot open: Permission denied",
		"exit status 1: tar: db/1.ldb: file changed as we read it\ntar: db/2.ldb: File removed before we read it\ncommand terminated with exit code 1",
		"exit status 2: tar: db/735579.ldb: file changed as we read it",
		"exit status 1: command terminated with exit code 1",
		"signal: killed: ",
	} {
		copies := 0
		s := flakyCopy(t, 100, msg, &copies)
		dest := t.TempDir()
		if _, err := s.Fetch(context.Background(), dest); err == nil {
			t.Errorf("%q: want an error", msg)
		}
		if copies != 1 {
			t.Errorf("%q: copied %d times", msg, copies)
		}
		if _, err := os.Stat(filepath.Join(dest, "db")); err == nil {
			t.Errorf("%q: a partial copy was left", msg)
		}
		pairedSaves(t, s, 1)
	}
}

func TestFetchDoesNotRetryWhenResumeFails(t *testing.T) {
	copies := 0
	s := flakyCopy(t, 100, changedUnderTar, &copies)
	told := 0
	s.Retrying = func(error) { told++ }
	c := s.Console.(*arena.FakeConsole)
	base := c.Respond
	c.Respond = func(cmd string) (string, error) {
		if cmd == "save resume" {
			return "", errors.New("resume boom")
		}
		return base(cmd)
	}
	_, err := s.Fetch(context.Background(), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "resume boom") || copies != 1 || told != 0 {
		t.Errorf("copies %d, told of %d retries, err %v", copies, told, err)
	}
	pairedSaves(t, s, 1)
}

func TestOnlyFileChangedIgnoresKubectlNotices(t *testing.T) {
	msg := "exit status 1: Defaulted container \"server\" out of: server, side\ntar: db: file changed as we read it\ncommand terminated with exit code 1"
	if !onlyFileChanged(errors.New(msg)) {
		t.Error("a kubectl notice stopped the retry")
	}
}
