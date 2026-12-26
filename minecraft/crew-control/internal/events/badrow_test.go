package events

import "testing"

func TestCleanVersionRefusesControlCharacters(t *testing.T) {
	for _, v := range []string{"1.2\x00", "1.2\x01", "\x7f", "a\u0085b"} {
		if got := CleanVersion(v); got != "" {
			t.Errorf("%q kept as %q", v, got)
		}
	}
	if CleanVersion("1.79.0-rc+1") != "1.79.0-rc+1" {
		t.Error("a plain version was refused")
	}
}

// A NUL can be sent to no column; one row of them must not take its batch, or
// any later one, with it.
func TestANULCostsItsOwnRowOnly(t *testing.T) {
	p := pgStore(t)
	bad := numbered(1, 3)
	bad[1].CrewVersion = "1\x00"
	if err := p.Append(ctx, bad); !rejected(err) {
		t.Fatalf("not refused as bad data: %v", err)
	}
	f := newFallback()
	f.SetPrimary(p)
	if err := f.Append(ctx, bad); err != nil {
		t.Fatal(err)
	}
	if err := f.Append(ctx, numbered(10, 1)); err != nil {
		t.Fatal(err)
	}
	if got := units(t, p); len(got) != 3 || f.Lost() != 1 || f.Degraded() {
		t.Fatalf("stored %v, lost %d", got, f.Lost())
	}
}
