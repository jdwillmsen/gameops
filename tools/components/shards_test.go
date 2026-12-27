package main

import "testing"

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
