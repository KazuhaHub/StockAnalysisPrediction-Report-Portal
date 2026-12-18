package app

// Shared home views (ADR 0055 section 4, step 3): the site's saved views, its default view and the
// live range's days, one revisioned document in meta['home_views'].

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
)

const homeViewsKey = "home_views"

// homeViewsLiveDays are the live range's day counts an administrator may choose.
var homeViewsLiveDays = []int{30, 60, 90}

// homeViewsDoc is the stored document and the shape both endpoints speak.
type homeViewsDoc struct {
	Revision int             `json:"revision"`
	Default  string          `json:"default"`
	LiveDays int             `json:"liveDays"`
	Views    []homeViewEntry `json:"views"`
}

// readHomeViews reads the document from the database; HomeViews is the cached read. What cannot be
// read is the empty document. It keeps the stored revision when that much still parses, so the next
// save is checked against it and a client holding the real revision is not refused forever.
func (s *Store) readHomeViews() homeViewsDoc {
	empty := homeViewsDoc{LiveDays: homeLiveRangeDays, Views: []homeViewEntry{}}
	raw := s.GetSetting(homeViewsKey, "")
	if raw == "" {
		return empty
	}
	var d homeViewsDoc
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		log.Printf("home views: stored document is unreadable, serving none: %v", err)
		var rev struct {
			Revision int `json:"revision"`
		}
		if json.Unmarshal([]byte(raw), &rev) == nil {
			empty.Revision = rev.Revision
		}
		return empty
	}
	if !slices.Contains(homeViewsLiveDays, d.LiveDays) {
		d.LiveDays = homeLiveRangeDays
	}
	if d.Views == nil {
		d.Views = []homeViewEntry{}
	}
	return d
}

// HomeViews is the shared views, cached with the rest of the home config. Callers must not modify it.
func (s *Store) HomeViews() homeViewsDoc { return s.homeConfigSnap().views }

// errHomeViewsInvalid is a document the validation refuses.
var errHomeViewsInvalid = errors.New("the home views are not valid")

// SetHomeViews validates and stores the document. The error is errRevisionConflict (with the current
// revision), errHomeViewsInvalid or a storage error.
func (s *Store) SetHomeViews(d homeViewsDoc, expectRevision int) (int, error) {
	fieldSettingsMu.Lock()
	defer fieldSettingsMu.Unlock()
	current := s.readHomeViews()
	if current.Revision != expectRevision {
		return current.Revision, errRevisionConflict
	}
	views, ok := cleanHomeViews(d.Views, homeSharedViewsMax, "all")
	if !ok || !slices.Contains(homeViewsLiveDays, d.LiveDays) {
		return current.Revision, errHomeViewsInvalid
	}
	if d.Default != "" && !slices.ContainsFunc(views, func(e homeViewEntry) bool { return e.ID == d.Default }) {
		return current.Revision, errHomeViewsInvalid
	}
	d.Views = views
	d.Revision = current.Revision + 1
	b, err := json.Marshal(d)
	if err != nil {
		return current.Revision, err
	}
	if err := s.SetSetting(homeViewsKey, string(b)); err != nil {
		return current.Revision, err
	}
	s.dropHomeConfig()
	return d.Revision, nil
}

// GET /api/home/views — the shared views, for every signed-in reader.
func (s *Server) apiHomeViews(w http.ResponseWriter, r *http.Request, user string) {
	writeJSON(w, s.st.HomeViews())
}

// PUT /api/admin/home-views — replace the document. 409 with the current revision when the save was
// based on an older one.
func (s *Server) apiHomeViewsSave(w http.ResponseWriter, r *http.Request, user string) {
	var in homeViewsDoc
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	rev, err := s.st.SetHomeViews(in, in.Revision)
	switch {
	case errors.Is(err, errRevisionConflict):
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "code": "stale_revision", "revision": rev})
		return
	case errors.Is(err, errHomeViewsInvalid):
		jsonErrorCode(w, http.StatusBadRequest, "home_views_invalid", err.Error())
		return
	case err != nil:
		jsonError(w, http.StatusInternalServerError, "could not save the home views")
		return
	}
	ids := make([]string, 0, len(in.Views))
	for _, v := range in.Views {
		ids = append(ids, v.ID)
	}
	s.recordChange(r, user, AuditPolicyChange, "settings", homeViewsKey, map[string]any{"views": ids, "default": in.Default, "liveDays": in.LiveDays})
	writeJSON(w, map[string]any{"revision": rev})
}
