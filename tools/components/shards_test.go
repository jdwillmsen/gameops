package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestValidateTestShards(t *testing.T) {
	tests := []struct {
		name    string
		all     []string
		first   []string
		second  []string
		wantErr bool
	}{
		{name: "complete disjoint split", all: []string{"TestA", "TestB"}, first: []string{"TestA"}, second: []string{"TestB"}},
		{name: "dropped test", all: []string{"TestA", "TestB"}, first: []string{"TestA"}, second: []string{}, wantErr: true},
		{name: "overlap", all: []string{"TestA", "TestB"}, first: []string{"TestA", "TestB"}, second: []string{"TestB"}, wantErr: true},
		{name: "unexpected test", all: []string{"TestA"}, first: []string{"TestA", "TestOther"}, second: []string{}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateTestShards(tt.all, tt.first, tt.second)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateTestShards() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestTestNamePatternAcceptsUnicode(t *testing.T) {
	for _, name := range []string{"TestBuild", "TestÉtage", "Example_x2"} {
		if !testNamePattern.MatchString(name) {
			t.Errorf("%q not recognised as a test", name)
		}
	}
	if testNamePattern.MatchString("ok  	pkg	0.01s") {
		t.Error("the package result line counted as a test")
	}
}

func throwawayModule(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module example.invalid/m\n\ngo 1.27\n")
	writeFile(t, dir, "m_test.go", `package m

import "testing"

func TestAlpha(t *testing.T)    {}
func TestAlphaTwo(t *testing.T) {}
func TestBeta(t *testing.T)     {}
func TestGamma(t *testing.T)    {}
`)
	t.Chdir(dir)
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOWORK", "off")
}

func TestVerifyTestShardsCountsEveryTestOnce(t *testing.T) {
	throwawayModule(t)
	for _, pattern := range []string{"^TestAlpha", "^TestBeta$", "^TestNothing", "^Test"} {
		if got, err := verifyTestShards(".", pattern); err != nil || got != 4 {
			t.Errorf("split at %q: %d tests, %v, want 4", pattern, got, err)
		}
	}
}

func TestVerifyTestShardsRefusesABrokenPatternOrPackage(t *testing.T) {
	throwawayModule(t)
	if _, err := verifyTestShards(".", "Test("); err == nil {
		t.Error("a pattern that does not compile was accepted")
	}
	writeFile(t, ".", "broken_test.go", "package m\n\nfunc {")
	if _, err := verifyTestShards(".", "^TestAlpha"); err == nil || !strings.Contains(err.Error(), "go test -list") {
		t.Errorf("a package that does not build: err = %v, want the failed command", err)
	}
}

func TestVerifyTestShardsCommandRefusals(t *testing.T) {
	root, _, _, _, _ := fixture(t)
	for component, want := range map[string]string{
		"nobody": `no component named "nobody"`,
		"bridge": "has no test_shard configuration",
	} {
		var out bytes.Buffer
		err := run(root, []string{"verify-test-shards", "-component", component}, nil, &out)
		if err == nil || !strings.Contains(err.Error(), want) || out.Len() != 0 {
			t.Errorf("%s: err = %v, output %q, want %q and no output", component, err, &out, want)
		}
	}
}
