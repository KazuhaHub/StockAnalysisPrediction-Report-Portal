package app

import (
	"context"
	"testing"
)

// The candidate scan rotates and wraps: a position past every candidate does not hide them, and an ineligible update
// is filtered in SQL so it never occupies the window.
func TestAutoRollbackScanWrapsAround(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	f.s.autoRollback.afterMS, f.s.autoRollback.afterID = 1<<60, "zzzz"
	if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 1 {
		t.Fatalf("admitted %d after a position past the end: %v", n, err)
	}
}

func TestAutoRollbackIneligibleUpdatesAreNotCandidates(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	mustExec(t, f.s.st, `UPDATE app_platform_installations SET desired_state='disabled' WHERE id=?`, f.lease.installationID)
	got, err := f.s.platformAutoRollbackCandidates(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("an update on a disabled installation is a candidate: %v %v", got, err)
	}
}
