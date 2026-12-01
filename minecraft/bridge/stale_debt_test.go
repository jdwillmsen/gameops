package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// serverStamped prints message as the server logs it at t.
func serverStamped(t time.Time, message string) string {
	t = t.UTC()
	return fmt.Sprintf("[%s:%03d INFO] %s", t.Format(serverTimeLayout), t.Nanosecond()/int(time.Millisecond), message)
}

// owedForever leaves a debt that asking cannot clear: every resume is answered
// with the unfinished-save refusal, as a server with nothing held answers it.
func owedForever(t *testing.T) (*snapshotter, *scriptedResumeConsole) {
	t.Helper()
	worlds, _ := snapshotFixture(t)
	console := &scriptedResumeConsole{
		fakeSaveConsole: fakeSaveConsole{hold: outNotReady, queries: []string{outNotReady}},
		resumes:         []string{outNotReady},
	}
	s := testSnapshotter(console, worlds)
	if rec := postSnapshot(t, snapshotMux(s), `{}`); rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", rec.Code)
	}
	if !s.resumeOwed() {
		t.Fatal("setup: no debt owed")
	}
	return s, console
}

// A server-only restart ends any pause, but the new process answers every
// resume with the refusal, so the debt used to stay until the bridge restarted.
func TestSnapshot_ServerStartAfterThePausePaysTheDebt(t *testing.T) {
	s, console := owedForever(t)
	resumes := console.count("save resume")

	s.noteLine(serverStamped(time.Now().Add(time.Second), "Server started."))
	s.settle()
	if s.resumeOwed() {
		t.Fatal("a server start after the pause left the debt owed")
	}
	if got := console.count("save resume"); got != resumes {
		t.Errorf("sent %d more resumes; the start line alone proves saving is on", got-resumes)
	}
}

// A person running `save resume` from the console gets the resumed line; the
// bridge's own next try would only get the refusal.
func TestSnapshot_ResumeSeenOnTheConsolePaysTheDebt(t *testing.T) {
	s, _ := owedForever(t)
	s.noteLine(serverStamped(time.Now().Add(time.Second), "Changes to the world are resumed.") + "\r\n")
	s.settle()
	if s.resumeOwed() {
		t.Fatal("a resume seen on the console after the pause left the debt owed")
	}
}

// mc-server-runner replays history on every reconnect, so old proof arrives
// late; and players can put the words in front of the console.
func TestSnapshot_OnlyLaterWholeServerLinesPayTheDebt(t *testing.T) {
	s, console := owedForever(t)
	before := time.Unix(0, s.owedSince.Load()).Add(-time.Minute)
	for _, line := range []string{
		serverStamped(before, "Server started."),
		serverStamped(before, "Changes to the world are resumed."),
		serverStamped(time.Now().Add(time.Second), "<Steve> Server started."),
		serverStamped(time.Now().Add(time.Second), "Server started. Not really"),
		"Server started.",
		"[Scripting] " + serverStamped(time.Now().Add(time.Second), "Server started."),
	} {
		s.noteLine(line)
	}
	resumes := console.count("save resume")
	s.settle()
	if !s.resumeOwed() {
		t.Fatal("a line that proves nothing paid the debt")
	}
	if got := console.count("save resume"); got != resumes+1 {
		t.Errorf("settle sent %d resumes, want it to keep asking", got-resumes)
	}
}

// The proof must postdate the debt it pays: a later pause is not paid by the
// line that ended an earlier one.
func TestSnapshot_ProofBeforeANewPauseDoesNotPayIt(t *testing.T) {
	worlds, _ := snapshotFixture(t)
	console := &scriptedResumeConsole{
		fakeSaveConsole: fakeSaveConsole{hold: outNotReady, queries: []string{outNotReady}},
		resumes:         []string{outNotReady},
	}
	s := testSnapshotter(console, worlds)
	s.noteLine(serverStamped(time.Now().Add(-time.Second), "Server started."))
	if rec := postSnapshot(t, snapshotMux(s), `{}`); rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", rec.Code)
	}
	s.settle()
	if !s.resumeOwed() {
		t.Fatal("a start line from before the pause paid it")
	}
}

func TestConsole_OnLineSeesHistoryAndLiveLinesButNotMapRecords(t *testing.T) {
	c := NewConsole("", "", "", time.Second, testLogger())
	var seen []string
	c.OnLine = func(line string) { seen = append(seen, line) }
	c.ingestEvents(wsMessage{Type: "logHistory", Lines: []string{"[2026-12-01 06:00:00:001 INFO] Server started."}})
	c.ingestEvents(wsMessage{Type: "stdout", Data: scriptLine(testScriptPayload) + "\n[2026-12-01 06:00:01:002 INFO] Changes to the world are resumed.\npartial"})
	want := []string{
		"[2026-12-01 06:00:00:001 INFO] Server started.",
		"[2026-12-01 06:00:01:002 INFO] Changes to the world are resumed.",
	}
	if fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Errorf("OnLine saw %q, want %q", seen, want)
	}
}

// holdRacingConsole has the server print another job's resume while our hold
// waits behind some other console command.
type holdRacingConsole struct {
	*fakeSaveConsole
	s *snapshotter
}

func (r *holdRacingConsole) SendCommand(ctx context.Context, cmd string) (string, error) {
	if cmd == "save hold" {
		time.Sleep(5 * time.Millisecond)
		r.s.noteLine(serverStamped(time.Now(), "Changes to the world are resumed."))
	}
	return r.fakeSaveConsole.SendCommand(ctx, cmd)
}

// The debt is recorded before the hold is sent; a resume printed in between
// came before our pause and must not pay it.
func TestSnapshot_ResumePrintedBeforeOurHoldTookEffectDoesNotPayIt(t *testing.T) {
	worlds, queryOut := snapshotFixture(t)
	fc := &fakeSaveConsole{hold: outSaving, queries: []string{queryOut}, resume: outResumed}
	rc := &holdRacingConsole{fakeSaveConsole: fc}
	s := testSnapshotter(rc, worlds)
	rc.s = s
	if rec := postSnapshot(t, snapshotMux(s), `{}`); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if fc.count("save resume") != 1 {
		t.Fatalf("sent %v; our hold was released without its own resume", fc.commands())
	}
}

func TestSnapshot_FutureStampedLineProvesNothing(t *testing.T) {
	worlds, queryOut := snapshotFixture(t)
	fc := &fakeSaveConsole{hold: outSaving, queries: []string{queryOut}, resume: outResumed}
	s := testSnapshotter(fc, worlds)
	s.noteLine("[2099-01-01 00:00:00:000 INFO] Server started.")
	if rec := postSnapshot(t, snapshotMux(s), `{}`); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if fc.count("save resume") != 1 {
		t.Fatalf("sent %v; a future-stamped line skipped a live hold's resume", fc.commands())
	}
}

// Bedrock has one global hold: a resume from anyone during our snapshot turns
// saving on, so the release has nothing left to pay.
func TestSnapshot_ResumeSeenDuringOurHoldPaysItsRelease(t *testing.T) {
	worlds, queryOut := snapshotFixture(t)
	fc := &fakeSaveConsole{hold: outSaving, queries: []string{outSaving, queryOut}, resume: outNotReady}
	s := testSnapshotter(fc, worlds)
	queries := 0
	fc.onQuery = func() {
		if queries++; queries == 2 {
			time.Sleep(2 * time.Millisecond)
			s.noteLine(serverStamped(time.Now(), "Changes to the world are resumed."))
		}
	}
	if rec := postSnapshot(t, snapshotMux(s), `{}`); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if s.resumeOwed() {
		t.Fatal("a resume seen after our hold was answered left the debt owed")
	}
}

// The wiring main.go sets up: console lines reach the snapshotter.
func TestConsole_StartLineReachesTheSnapshotterAndPaysTheDebt(t *testing.T) {
	s, _ := owedForever(t)
	c := NewConsole("", "", "", time.Second, testLogger())
	c.OnLine = s.noteLine
	c.ingestEvents(wsMessage{Type: "stdout", Data: serverStamped(time.Now(), "Server started.") + "\n"})
	s.settle()
	if s.resumeOwed() {
		t.Fatal("a live server start line did not pay the debt")
	}
}

// A slow server answers nothing to the hold within the collect window, so the
// send returning does not mean the hold is in force; the first answered query
// does.
func TestSnapshot_ResumeBeforeAnUnansweredHoldWasHandledDoesNotPayIt(t *testing.T) {
	worlds, queryOut := snapshotFixture(t)
	fc := &fakeSaveConsole{hold: "", queries: []string{queryOut}, resume: outResumed}
	s := testSnapshotter(fc, worlds)
	fc.onQuery = func() {
		// Past the hold's send by more than the stamp's millisecond grain.
		time.Sleep(3 * time.Millisecond)
		s.noteLine(serverStamped(time.Now(), "Changes to the world are resumed."))
		time.Sleep(2 * time.Millisecond)
	}
	if rec := postSnapshot(t, snapshotMux(s), `{}`); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if fc.count("save resume") != 1 {
		t.Fatalf("sent %v; a resume printed before the hold was handled paid it", fc.commands())
	}
}
