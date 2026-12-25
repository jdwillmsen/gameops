package arena

import (
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// The squad service's lifetime is unexported, so it is read from its source: a
// change there that is not made here would let a lapsed round be scored.
func TestDuelSignalTTLMatchesTheSquadService(t *testing.T) {
	src, err := os.ReadFile("../../../internal/squad/duel.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`duelTTL\s*=\s*(\d+) \* time\.Second`).FindSubmatch(src)
	if m == nil {
		t.Fatal("duelTTL is no longer written as a number of seconds")
	}
	secs, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Duration(secs) * time.Second; duelSignalTTL != want {
		t.Errorf("duelSignalTTL = %s, the squad service's is %s", duelSignalTTL, want)
	}
	if duelSignalOld <= MaxDuelPoll || duelSignalOld+replyWait >= duelSignalTTL {
		t.Errorf("a signal renewed at %s must be past the poll and leave a command's wait inside %s", duelSignalOld, duelSignalTTL)
	}
}
