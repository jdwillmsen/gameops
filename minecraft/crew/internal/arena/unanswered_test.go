package arena

import (
	"errors"
	"testing"
)

// lateConsole answers each command once it has been waited for again waits
// times over.
func lateConsole(waits int, reply string) *FakeConsole {
	return &FakeConsole{Respond: func(cmd string) (string, error) {
		left := waits
		var again func() (string, error)
		again = func() (string, error) {
			if left == 0 {
				return reply, nil
			}
			left--
			return "", &Unanswered{Cmd: cmd, Again: again}
		}
		return again()
	}}
}

// unansweredFirst answers nothing to the first n sends, then reply.
func unansweredFirst(n int, reply string) *FakeConsole {
	sends := 0
	return &FakeConsole{Respond: func(string) (string, error) {
		if sends++; sends <= n {
			return "", ErrNoReply
		}
		return reply, nil
	}}
}

func TestCheckAloneAsksAgainForAnUnansweredList(t *testing.T) {
	f := unansweredFirst(listAttempts-1, "There are 1/10 players online:\nRusty")
	if err := CheckAlone(f, DefaultCrewNames); err != nil {
		t.Errorf("CheckAlone = %v", err)
	}
	var busy *NotAloneError
	f = unansweredFirst(listAttempts-1, "There are 1/10 players online:\nSteve99")
	if err := CheckAlone(f, DefaultCrewNames); !errors.As(err, &busy) {
		t.Errorf("CheckAlone = %v, want a refusal", err)
	}
}

func TestCheckAloneNeverReadsNoAnswerAsAnEmptyServer(t *testing.T) {
	f := unansweredFirst(listAttempts, "There are 0/10 players online:")
	if err := CheckAlone(f, DefaultCrewNames); !errors.Is(err, ErrNoReply) {
		t.Errorf("CheckAlone = %v, want ErrNoReply", err)
	}
	if n := f.Count("list"); n != listAttempts {
		t.Errorf("list sent %d times, want %d", n, listAttempts)
	}
}

func TestDuelSetupWaitsForALateReplyWithoutSendingAgain(t *testing.T) {
	const kit = `execute as @a[name="Rusty",tag=!crew_draining] at @s run function kits/vanguard/t5`
	f := lateConsole(replyTries-1, "")
	if err := (&Duel{Console: f}).run(kit, "kit Rusty"); err != nil {
		t.Errorf("run = %v", err)
	}
	if len(f.Cmds) != 1 {
		t.Errorf("sent %q, want one kit", f.Cmds)
	}

	f = lateConsole(1, "No targets matched selector")
	if err := (&Duel{Console: f}).run(kit, "kit Rusty"); err == nil {
		t.Error("a late refusal was not read")
	}

	f = lateConsole(replyTries, "")
	if err := (&Duel{Console: f}).run(kit, "kit Rusty"); !errors.Is(err, ErrNoReply) || len(f.Cmds) != 1 {
		t.Errorf("run = %v after %q, want ErrNoReply and one send", err, f.Cmds)
	}
}

func TestConsolePolicyWaitsForALateReply(t *testing.T) {
	roster := Roster{Red: []string{"Rusty"}, Blue: []string{"Tinder"}}
	f := lateConsole(replyTries-1, "")
	p := &ConsolePolicy{Console: f}
	if err := p.Arm(roster); err != nil {
		t.Errorf("Arm = %v", err)
	}
	if n := f.Count(" add duel_"); n != 2 {
		t.Errorf("sent %d tags, want each once: %q", n, f.Cmds)
	}

	f = lateConsole(replyTries, "")
	p = &ConsolePolicy{Console: f, armed: roster}
	if err := p.Disarm(); !errors.Is(err, ErrNoReply) {
		t.Errorf("Disarm = %v, want ErrNoReply", err)
	}
	if n := f.Count(" remove "); n != 8 {
		t.Errorf("sent %d removals, want all 8 tried", n)
	}
}

// The tag goes out mid-round, between heartbeats, and nothing reads it.
func TestConsolePolicyWaitsOnceForAnEliminationTag(t *testing.T) {
	waited := 0
	f := &FakeConsole{Respond: func(cmd string) (string, error) {
		return "", &Unanswered{Cmd: cmd, Again: func() (string, error) {
			waited++
			return "", nil
		}}
	}}
	if err := (&ConsolePolicy{Console: f}).Eliminated("Rusty"); err != nil {
		t.Errorf("Eliminated = %v", err)
	}
	if waited != 0 || f.Count("add duel_out") != 1 {
		t.Errorf("waited %d more times after %q", waited, f.Cmds)
	}

	broken := &FakeConsole{Respond: func(string) (string, error) { return "", errors.New("pod is gone") }}
	if err := (&ConsolePolicy{Console: broken}).Eliminated("Rusty"); err == nil {
		t.Error("a command that was never sent passed")
	}
}
