package main

import (
	"errors"
	"testing"
)

type failingPlanFile struct{ write, sync, close error }

func (f failingPlanFile) Write(b []byte) (int, error) {
	if f.write != nil {
		return 0, f.write
	}
	return len(b), nil
}
func (f failingPlanFile) Sync() error  { return f.sync }
func (f failingPlanFile) Close() error { return f.close }

func TestSavePlanReportsEveryFailure(t *testing.T) {
	write, sync, closing := errors.New("write"), errors.New("sync"), errors.New("close")
	for name, c := range map[string]struct {
		f    failingPlanFile
		want []error
	}{
		"write and close": {failingPlanFile{write: write, close: closing}, []error{write, closing}},
		"sync":            {failingPlanFile{sync: sync}, []error{sync}},
		"close":           {failingPlanFile{close: closing}, []error{closing}},
	} {
		err := savePlan(c.f, plan{})
		for _, want := range c.want {
			if !errors.Is(err, want) {
				t.Errorf("%s: got %v, want it to include %v", name, err, want)
			}
		}
	}
}
