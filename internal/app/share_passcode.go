package app

import (
	"errors"
	"log"
	"net/http"
)

// Reading a link's passcode back (ADR 0049, amendment). The passcode is a convenience gate, not a
// credential: whoever may manage the link can see it again. It is stored sealed under the keyring beside
// the bcrypt hash that the visitor's check still uses, and it is returned only by the two endpoints
// below, on request, never in a list. The link's token stays hash-only and is not touched by any of this.

const sharePasscodePurpose = "passcode"

// sharePasscodeSlug binds a sealed passcode to its row: moved to another link, it no longer opens.
func sharePasscodeSlug(id int64) string { return "share:" + itoa64(id) }

// sealSharePasscode seals a passcode for the link id. A failure (no secret_key, an unopenable keyring) is
// the caller's to turn into a failed request: like every other caller of sealSecret, a write that cannot
// be sealed is refused, never stored as a hash alone. It reads the keyring, so it must not be called
// inside a store transaction; a transaction seals with sealWithDEK and a key obtained beforehand.
func (s *Server) sealSharePasscode(id int64, passcode string) (string, error) {
	dek, err := s.dek()
	if err != nil {
		return "", err
	}
	return sealWithDEK(dek, sharePasscodeSlug(id), sharePasscodePurpose, passcode)
}

// revealSharePasscode answers one link's passcode to actor, who the caller has already authorised. A link
// with no passcode answers 409 share_no_passcode; one with a hash and no readable sealed value (made
// before step 0028, or sealed under a key that is gone) answers 409 passcode_unrecoverable, so the page
// can say "set a new passcode". The reveal is audited; the passcode never is.
func (s *Server) revealSharePasscode(w http.ResponseWriter, r *http.Request, actor, by string, id int64) {
	w.Header().Set("Cache-Control", "no-store")
	sealed, hasHash, err := s.st.SharePasscodeSealed(id)
	switch {
	case errors.Is(err, errShareNotFound):
		// The link was revoked after the caller's check, or removed: the read filters on revoked_at.
		shareRefusal(w, http.StatusConflict, "share_revoked", nil)
		return
	case err != nil:
		log.Printf("share %d passcode: %v", id, err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	case !hasHash:
		shareRefusal(w, http.StatusConflict, "share_no_passcode", nil)
		return
	case sealed == nil:
		shareRefusal(w, http.StatusConflict, "passcode_unrecoverable", nil)
		return
	}
	passcode, err := s.openSecret(sharePasscodeSlug(id), sharePasscodePurpose, *sealed)
	if err != nil {
		log.Printf("share %d passcode cannot be opened: %v", id, err)
		shareRefusal(w, http.StatusConflict, "passcode_unrecoverable", nil)
		return
	}
	s.recordChange(r, actor, AuditShareReveal, "share", itoa64(id), map[string]any{"by": by})
	writeJSON(w, map[string]any{"passcode": passcode})
}

// GET /api/shares/{id}/passcode
//
// The same authorisation as editing the link: it is the caller's own, it has not been revoked, the caller
// may still share and the caller may still read the report.
func (s *Server) apiSharePasscode(w http.ResponseWriter, r *http.Request, user string) {
	sh := s.ownShare(w, r, user)
	if sh == nil {
		return
	}
	if sh.RevokedAt != nil {
		shareRefusal(w, http.StatusConflict, "share_revoked", nil)
		return
	}
	pol, err := s.sharePolicyFor(user)
	if err != nil {
		log.Printf("share policy for %q: %v", user, err)
	}
	if err != nil || !pol.Allowed {
		shareRefusal(w, http.StatusForbidden, "share_disabled", nil)
		return
	}
	infos, err := s.shareReportInfos(s.scopedSharer(user), []int64{sh.ResourceID})
	if info, found := infos[sh.ResourceID]; err != nil || !found || !info.Readable {
		shareNotFound(w)
		return
	}
	s.revealSharePasscode(w, r, user, "owner", sh.ID)
}

// GET /api/admin/shares/{id}/passcode
func (s *Server) apiAdminSharePasscode(w http.ResponseWriter, r *http.Request, user string) {
	sh := s.adminShare(w, r)
	if sh == nil {
		return
	}
	if sh.RevokedAt != nil {
		shareRefusal(w, http.StatusConflict, "share_revoked", nil)
		return
	}
	s.revealSharePasscode(w, r, user, "admin", sh.ID)
}
