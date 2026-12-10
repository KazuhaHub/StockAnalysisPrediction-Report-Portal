package app

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// endAnnouncement moves a row's window into the past without going through the save path, which
// refuses to write an enabled row whose window has already closed. It stands for the clock passing
// ends_at while the row sits untouched.
func endAnnouncement(t *testing.T, s *Server, id int64, ends time.Time) {
	t.Helper()
	if _, err := s.st.exec("UPDATE announcements SET ends_at=? WHERE id=?",
		ends.UTC().Format(time.RFC3339), id); err != nil {
		t.Fatalf("end announcement: %v", err)
	}
}

func TestExpirySweepClosesOnlyEndedAnnouncements(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	now := time.Now().UTC()
	future := now.Add(2 * time.Hour).Format(time.RFC3339)

	ended := mustAddAnnouncement(t, s, `{"title":"ended"}`)
	endAnnouncement(t, s, ended, now.Add(-time.Minute))
	open := mustAddAnnouncement(t, s, fmt.Sprintf(`{"title":"open","endsAt":%q}`, future))
	endless := mustAddAnnouncement(t, s, `{"title":"endless"}`)
	draft := mustAddAnnouncement(t, s, `{"title":"draft","enabled":false}`)
	endAnnouncement(t, s, draft, now.Add(-time.Hour))
	before := s.st.GetAnnouncement(ended).UpdatedAt

	s.closeEndedAnnouncements(now)

	got := s.st.GetAnnouncement(ended)
	if got.Enabled {
		t.Errorf("an announcement past its end time is still enabled")
	}
	// The window is the record of when it ran; closing must not erase it.
	if got.EndsAt == "" {
		t.Errorf("closing cleared the window; it should stay until somebody re-enables the row")
	}
	// Flipping the switch is not an edit of what the announcement says (see SetAnnouncementEnabled),
	// and bumping updated_at would turn an open edit dialog's save into a spurious conflict.
	if got.UpdatedAt != before {
		t.Errorf("closing bumped updated_at: %q -> %q", before, got.UpdatedAt)
	}
	for _, id := range []int64{open, endless} {
		if !s.st.GetAnnouncement(id).Enabled {
			t.Errorf("announcement %d was closed although its window is still open", id)
		}
	}

	entries, _ := s.st.ListAudit(AuditFilter{TargetType: "announcement", TargetID: fmt.Sprint(ended)})
	found := false
	for _, e := range entries {
		if e.Actor == auditSystemActor && strings.Contains(e.Detail, `"expire"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("closing an ended announcement left no system audit line: %+v", entries)
	}
	if entries, _ := s.st.ListAudit(AuditFilter{TargetType: "announcement", TargetID: fmt.Sprint(draft), Actor: auditSystemActor}); len(entries) != 0 {
		t.Errorf("an already-disabled row was audited as closed: %+v", entries)
	}

	// Running again finds nothing left to do.
	s.closeEndedAnnouncements(now)
	entries, _ = s.st.ListAudit(AuditFilter{TargetType: "announcement", TargetID: fmt.Sprint(ended), Actor: auditSystemActor})
	if len(entries) != 1 {
		t.Errorf("a second sweep audited the same row again: %d lines", len(entries))
	}
}

// Re-enabling an ended row from the list switch clears its spent window in the same write. Without
// that, the next sweep would switch it off again within a minute and the operator would see the
// switch flip back on its own.
func TestReEnablingAnEndedAnnouncementClearsItsWindow(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	now := time.Now().UTC()
	id := mustAddAnnouncement(t, s, fmt.Sprintf(`{"title":"ended","startsAt":%q}`, now.Add(-3*time.Hour).Format(time.RFC3339)))
	endAnnouncement(t, s, id, now.Add(-time.Hour))
	s.closeEndedAnnouncements(now)
	cur := s.st.GetAnnouncement(id)

	if rec := announcementReq(t, s, http.MethodPatch, fmt.Sprintf("/api/admin/announcements/%d", id),
		`{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("re-enable status=%d body=%s", rec.Code, rec.Body.String())
	}
	got := s.st.GetAnnouncement(id)
	if got.UpdatedAt == cur.UpdatedAt {
		t.Errorf("clearing the window left updated_at alone; an edit dialog opened earlier could write the old window back")
	}
	if !got.Enabled || got.StartsAt != "" || got.EndsAt != "" {
		t.Errorf("re-enabled row = enabled:%v starts:%q ends:%q, want enabled with no window",
			got.Enabled, got.StartsAt, got.EndsAt)
	}
	s.closeEndedAnnouncements(time.Now().UTC())
	if !s.st.GetAnnouncement(id).Enabled {
		t.Errorf("the sweep closed a row that was just re-enabled")
	}
	if titles := feedTitles(readerFeed(t, s, "admin")); strings.Join(titles, ",") != "ended" {
		t.Errorf("re-enabled row is not in the reader feed: %v", titles)
	}
}

// A window that is still open, or still to come, is the operator's decision and the switch leaves
// it alone.
func TestEnablingKeepsAWindowThatHasNotEnded(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	starts := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	ends := time.Now().UTC().Add(3 * time.Hour).Format(time.RFC3339)
	id := mustAddAnnouncement(t, s, fmt.Sprintf(`{"title":"later","enabled":false,"startsAt":%q,"endsAt":%q}`, starts, ends))
	if rec := announcementReq(t, s, http.MethodPatch, fmt.Sprintf("/api/admin/announcements/%d", id),
		`{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("enable status=%d", rec.Code)
	}
	got := s.st.GetAnnouncement(id)
	if got.StartsAt != starts || got.EndsAt != ends {
		t.Errorf("enabling changed a live window: %q..%q", got.StartsAt, got.EndsAt)
	}
}

// The edit dialog shows the window, so there the operator is told rather than having it cleared
// behind their back: an enabled row whose window has already ended would be closed by the next
// sweep, which is never what saving meant.
func TestSavingAnEnabledAnnouncementWithAnEndedWindowIsRefused(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)

	rec := announcementReq(t, s, http.MethodPost, "/api/admin/announcements",
		fmt.Sprintf(`{"title":"late","endsAt":%q}`, past))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "announcement_window_ended") {
		t.Fatalf("create enabled+ended: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if s.st.CountAnnouncements() != 0 {
		t.Fatalf("a refused create still wrote a row")
	}
	// A disabled row may keep a past window: that is what an ended announcement is.
	id := mustAddAnnouncement(t, s, fmt.Sprintf(`{"title":"late","enabled":false,"endsAt":%q}`, past))

	cur := s.st.GetAnnouncement(id)
	rec = announcementReq(t, s, http.MethodPut, fmt.Sprintf("/api/admin/announcements/%d", id),
		fmt.Sprintf(`{"enabled":true,"updatedAt":%q}`, cur.UpdatedAt))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "announcement_window_ended") {
		t.Fatalf("re-enable via save with the old window: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = announcementReq(t, s, http.MethodPut, fmt.Sprintf("/api/admin/announcements/%d", id),
		fmt.Sprintf(`{"enabled":true,"endsAt":%q,"updatedAt":%q}`, future, cur.UpdatedAt))
	if rec.Code != http.StatusOK {
		t.Fatalf("re-enable with an extended window: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.st.GetAnnouncement(id); !got.Enabled {
		t.Errorf("save with an extended window did not enable the row")
	}
}

// The clearing write repeats the end it read, so a window another admin saved between the read and
// the write survives, and the switch is told so instead of reporting success.
func TestClearingWindowYieldsToAConcurrentlySavedWindow(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	id := mustAddAnnouncement(t, s, `{"title":"ended","enabled":false}`)
	endAnnouncement(t, s, id, time.Now().Add(-time.Hour))
	read := s.st.GetAnnouncement(id).EndsAt

	future := time.Now().UTC().Add(time.Hour)
	endAnnouncement(t, s, id, future) // the other admin's save lands first
	done, err := s.st.EnableAnnouncementClearingWindow(id, read)
	if err != nil || done {
		t.Fatalf("clearing over a changed window: done=%v err=%v, want refused", done, err)
	}
	if got := s.st.GetAnnouncement(id); got.EndsAt != future.Format(time.RFC3339) || got.Enabled {
		t.Errorf("the concurrently saved window was overwritten: %+v", got)
	}
}
