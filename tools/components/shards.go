package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"
)

func validateTestShards(all, first, second []string) error {
	want := make(map[string]bool, len(all))
	for _, name := range all {
		if want[name] {
			return fmt.Errorf("test %q appears more than once in the complete list", name)
		}
		want[name] = true
	}
	got := make(map[string]string, len(first)+len(second))
	for _, shard := range []struct {
		name  string
		tests []string
	}{{"run", first}, {"skip", second}} {
		for _, name := range shard.tests {
			if previous, ok := got[name]; ok {
				return fmt.Errorf("test %q appears in both %s and %s shards", name, previous, shard.name)
			}
			if !want[name] {
				return fmt.Errorf("test %q is not in the complete list", name)
			}
			got[name] = shard.name
		}
	}
	missing := []string{}
	for name := range want {
		if _, ok := got[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		sort.Strings(missing)
		return fmt.Errorf("tests missing from shards: %s", strings.Join(missing, ", "))
	}
	return nil
}

func listGoTests(pkg, pattern string) ([]string, error) {
	args := []string{"test", "-list", pattern, pkg}
	out, err := exec.Command("go", args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, out)
	}
	names := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if testNamePattern.MatchString(line) {
			names = append(names, line)
		}
	}
	return names, nil
}

var testNamePattern = regexp.MustCompile(`^(Test|Benchmark|Fuzz|Example)[\p{L}\p{Nd}_]*$`)

func verifyTestShards(pkg, run string) (int, error) {
	all, err := listGoTests(pkg, ".")
	if err != nil {
		return 0, err
	}
	first, err := listGoTests(pkg, run)
	if err != nil {
		return 0, err
	}
	match, err := regexp.Compile(run)
	if err != nil {
		return 0, fmt.Errorf("invalid test shard pattern %q: %w", run, err)
	}
	second := []string{}
	for _, name := range all {
		if !match.MatchString(name) {
			second = append(second, name)
		}
	}
	quoted := make([]string, len(second))
	for i, name := range second {
		quoted[i] = regexp.QuoteMeta(name)
	}
	pattern := "^$"
	if len(quoted) != 0 {
		pattern = "^(" + strings.Join(quoted, "|") + ")$"
	}
	listedSecond, err := listGoTests(pkg, pattern)
	if err != nil {
		return 0, err
	}
	if err := validateTestShards(all, first, listedSecond); err != nil {
		return 0, err
	}
	return len(all), nil
}
