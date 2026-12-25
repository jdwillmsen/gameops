package main

import (
	"strings"
	"testing"
)

func m(v int, name, sql, source string) migration {
	return migration{version: v, name: name, sql: sql, source: source}
}

func TestMergeAddsOnlyWhatIsNotShippedInVersionOrder(t *testing.T) {
	got, err := merge(
		[]migration{m(10, "V10__b.sql", "b\n", "platform"), m(9, "V9__a.sql", "a\n", "platform")},
		[]migration{m(11, "V11__c.sql", "c\n", "local"), m(10, "V10__b.sql", "b", "local")})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, g := range got {
		names = append(names, g.name+" "+g.source)
	}
	want := "V9__a.sql platform, V10__b.sql platform, V11__c.sql local"
	if s := strings.Join(names, ", "); s != want {
		t.Fatalf("got %s, want %s", s, want)
	}
}

func TestMergeRefusesAVersionThatDiffers(t *testing.T) {
	for name, local := range map[string]migration{
		"other sql":  m(9, "V9__a.sql", "changed", "local/V9__a.sql"),
		"other name": m(9, "V9__z.sql", "a", "local/V9__z.sql"),
	} {
		_, err := merge([]migration{m(9, "V9__a.sql", "a", "platform@abc")}, []migration{local})
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		for _, want := range []string{"V9", "platform@abc", local.source, "Fix the local file"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %q lacks %q", name, err, want)
			}
		}
	}
}

func TestConfigMapEntriesAreRead(t *testing.T) {
	got, err := fromConfigMap([]byte("data:\n  V1__init.sql: |\n    SELECT 1;\n\n    SELECT 2;\n"), "src")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].version != 1 || got[0].sql != "SELECT 1;\n\nSELECT 2;\n" {
		t.Fatalf("got %+v", got)
	}
	for name, bad := range map[string]string{
		"no data":      "kind: ConfigMap\n",
		"unknown name": "data:\n  R__views.sql: x\n",
		"not yaml":     "<html>",
	} {
		if _, err := fromConfigMap([]byte(bad), "src"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
