package main

import "strings"

type Mode int

const (
	// ModeCI decides what to build and test.
	ModeCI Mode = iota
	// ModeRelease decides what a commit ships.
	ModeRelease
)

// Root files whose change can alter every component in that language: a
// bumped dependency or workspace entry reaches all of them.
var toolchainFiles = map[string][]string{
	"go":         {"go.mod", "go.sum"},
	"typescript": {"package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml"},
}

// These change how every component is checked, so CI reruns them all, but
// they change no shipped code, so they never cause a release.
var ciOnlyEverything = []string{"tools/", ".github/"}

func Affected(ms []Manifest, paths []string, mode Mode) []Manifest {
	if mode == ModeRelease {
		paths = withoutDocs(ms, paths)
	}
	out := []Manifest{}
	for _, m := range ms {
		if affects(m, paths, mode) {
			out = append(out, m)
		}
	}
	return out
}

// A releasable component's docs/ is in no image or binary, so what changes
// there ships nothing, neither for that component nor for one depending on
// it. A file that has to ship must live elsewhere.
func withoutDocs(ms []Manifest, paths []string) []string {
	docs := []string{}
	for _, m := range ms {
		if m.Release != nil {
			docs = append(docs, m.Dir+"docs/")
		}
	}
	out := []string{}
	for _, p := range paths {
		if !within(p, docs) {
			out = append(out, p)
		}
	}
	return out
}

func affects(m Manifest, paths []string, mode Mode) bool {
	prefixes := append([]string{m.Dir}, m.Depends...)
	if mode == ModeCI {
		prefixes = append(prefixes, ciOnlyEverything...)
	}
	for _, p := range paths {
		for _, pre := range prefixes {
			if strings.HasPrefix(p, pre) && !(pre == m.Dir && within(p, m.Inner)) {
				return true
			}
		}
		for _, f := range toolchainFiles[m.Language] {
			if p == f {
				return true
			}
		}
	}
	return false
}

func within(path string, dirs []string) bool {
	for _, dir := range dirs {
		if strings.HasPrefix(path, dir) {
			return true
		}
	}
	return false
}
