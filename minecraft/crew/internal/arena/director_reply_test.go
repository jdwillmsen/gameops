package arena

import (
	"fmt"
	"testing"
)

// silentFirst answers nothing to the first n sends of each command.
func silentFirst(n int, reply string) *FakeConsole {
	seen := map[string]int{}
	return &FakeConsole{Respond: func(cmd string) (string, error) {
		if seen[cmd]++; seen[cmd] <= n {
			return "", fmt.Errorf("%w to %q", ErrNoReply, cmd)
		}
		return reply, nil
	}}
}

func TestDirectorAsksAgainForACountThatWasNotAnswered(t *testing.T) {
	f := silentFirst(2, "Found Zombie")
	d := newDirector(f, testBook(wave("one", "zombie", 1, 1, 1)), newFakeClock())
	n, err := d.countMobs(countCommand(), "wave")
	if err != nil || n != 1 {
		t.Errorf("count = %d, %v, want 1", n, err)
	}
}

func TestDirectorNeverReadsNoAnswerAsAnEmptyArena(t *testing.T) {
	f := silentFirst(countTries, "No targets matched selector")
	d := newDirector(f, testBook(wave("one", "zombie", 1, 1, 1)), newFakeClock())
	if n, err := d.countMobs(countCommand(), "wave"); err == nil {
		t.Errorf("count = %d, want an error", n)
	}
}

// A console too far behind to answer is no reason to end a fight.
func TestDirectorGoesOnWhenACommandIsNotAnswered(t *testing.T) {
	f := silentFirst(1, "")
	d := newDirector(f, testBook(wave("one", "zombie", 1, 1, 1)), newFakeClock())
	if err := d.repairFloor(); err != nil {
		t.Errorf("repairFloor: %v", err)
	}
}
