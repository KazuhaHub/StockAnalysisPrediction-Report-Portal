package app

import (
	"log"
	"strconv"
	"time"
)

// announcementExpirySweepInterval is how long an announcement can stay switched on after its end
// time. Readers never see it in that gap — the feed filters by window on every request — so this
// only bounds how long the console shows an ended row with its switch still on.
const announcementExpirySweepInterval = time.Minute

// announcementEnded reports whether a row's end time has passed. An empty or unparseable end means
// "no end", matching announcementWindowOpen: a hand-edited timestamp must not switch a row off.
func announcementEnded(a Announcement, now time.Time) bool {
	t, err := time.Parse(time.RFC3339, a.EndsAt)
	return err == nil && !now.Before(t)
}

// closeEndedAnnouncements switches off every enabled announcement whose end time has passed, so the
// list's switch says what readers actually get. The window is kept: it is the record of when the
// announcement ran, and the console shows the row as ended rather than as an unpublished draft.
func (s *Server) closeEndedAnnouncements(now time.Time) {
	for _, a := range s.st.Announcements() {
		if !a.Enabled || !announcementEnded(a, now) {
			continue
		}
		closed, err := s.st.CloseEndedAnnouncement(a.ID, a.EndsAt)
		if err != nil {
			log.Printf("announcement expiry: close %d: %v", a.ID, err)
			continue
		}
		if closed {
			s.recordChange(nil, auditSystemActor, AuditPolicyChange, "announcement", strconv.FormatInt(a.ID, 10),
				map[string]any{"op": "expire", "title": a.Title, "endsAt": a.EndsAt})
		}
	}
}

func (s *Server) announcementExpiryLoop() {
	for {
		s.closeEndedAnnouncements(time.Now().UTC())
		time.Sleep(announcementExpirySweepInterval)
	}
}
