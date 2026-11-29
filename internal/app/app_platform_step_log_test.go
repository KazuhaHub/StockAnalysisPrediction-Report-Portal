package app

import (
	"errors"
	"testing"
)

// An idle sweep that fails the same way on every tick is logged once per step, not once per tick, and the
// steps do not hide one another.
func TestPlatformStepLogReportsChangesPerStep(t *testing.T) {
	t.Parallel()
	var l platformStepLog
	conflict := errors.New("conflict")
	count := func(step string, err error) int {
		if _, ok := l.report(step, err); ok {
			return 1
		}
		return 0
	}
	got := 0
	for i := 0; i < 20; i++ {
		got += count("reclaim", conflict) + count("load", conflict)
	}
	if got != 2 {
		t.Fatalf("repeated failures logged %d times, want once per step", got)
	}
	if count("reclaim", errors.New("other")) != 1 || count("reclaim", nil) != 1 || count("reclaim", nil) != 0 {
		t.Fatal("a changed or cleared failure was not reported exactly once")
	}
}
