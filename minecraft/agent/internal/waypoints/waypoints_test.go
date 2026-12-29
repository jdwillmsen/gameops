package waypoints

import (
	"context"
	"errors"
	"testing"
)

func TestNormalizeDimension(t *testing.T) {
	ok := map[string]string{
		"":           "overworld",
		"Overworld":  "overworld",
		"NETHER":     "nether",
		"end":        "end",
		"the_nether": "nether",
		"the end":    "end",
	}
	for in, want := range ok {
		got, err := NormalizeDimension(in)
		if err != nil {
			t.Errorf("NormalizeDimension(%q) errored: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeDimension(%q) = %q, want %q", in, got, want)
		}
	}

	if _, err := NormalizeDimension("moon"); !errors.Is(err, ErrUnknownDimension) {
		t.Errorf("NormalizeDimension(\"moon\") err = %v, want ErrUnknownDimension", err)
	}
}

func TestNopStoresNothing(t *testing.T) {
	var s Store = Nop{}
	if s.Enabled() {
		t.Fatal("Nop reports itself enabled")
	}
	if err := s.Set(context.Background(), "xuid", Waypoint{Name: "base"}); err != nil {
		t.Fatalf("Set on Nop must not error: %v", err)
	}
	if _, found, err := s.Get(context.Background(), "xuid", "base"); err != nil || found {
		t.Fatalf("Get = (found %v, err %v), want (false, nil)", found, err)
	}
}

func TestNormalizeName(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"Home Base", "home base"},
		{"  home\t\tbase  ", "home base"},
		{"HOME BASE", "home base"},
		{"  \n home \n base \t ", "home base"},
		{"   ", ""},
	}
	for _, tt := range tests {
		if got := NormalizeName(tt.in); got != tt.want {
			t.Errorf("NormalizeName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestNopDeleteAndList(t *testing.T) {
	var s Store = Nop{}
	ctx := context.Background()
	for _, tc := range []struct{ xuid, name string }{
		{"xuid", "base"},
		{"", ""},
	} {
		removed, err := s.Delete(ctx, tc.xuid, tc.name)
		if err != nil {
			t.Errorf("Delete(%q, %q) err = %v, want nil", tc.xuid, tc.name, err)
		}
		if removed {
			t.Errorf("Delete(%q, %q) removed = true, want false", tc.xuid, tc.name)
		}
	}
	list, err := s.List(ctx, "xuid")
	if err != nil {
		t.Errorf("List err = %v, want nil", err)
	}
	if list != nil {
		t.Errorf("List = %v, want nil", list)
	}
}

func TestPostgresEnabledNil(t *testing.T) {
	var nilReceiver *Postgres
	if nilReceiver.Enabled() {
		t.Error("(*Postgres)(nil).Enabled() = true, want false")
	}
	if NewPostgres(nil).Enabled() {
		t.Error("NewPostgres(nil).Enabled() = true, want false")
	}
}

func TestPostgresSetRejectsUnknownDimension(t *testing.T) {
	p := NewPostgres(nil)
	err := p.Set(context.Background(), "xuid", Waypoint{Name: "base", Dimension: "moon"})
	if !errors.Is(err, ErrUnknownDimension) {
		t.Errorf("Set err = %v, want error matching ErrUnknownDimension", err)
	}
}
