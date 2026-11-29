package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

// Reason codes of the backend send path (viewer and admin routes). The browser sees the same opaque
// answer for most of them; the code names which check refused, so one grep separates them in the log.
const (
	backendReasonBadPath             = "bad_path"              // malformed path or installation id
	backendReasonOrigin              = "origin_denied"         // cross-origin request
	backendReasonContentType         = "content_type"          // not application/json
	backendReasonSession             = "session_unavailable"   // cookie, session or account not valid
	backendReasonBusy                = "busy"                  // request admission budget full
	backendReasonBadRequest          = "invalid_request"       // body failed the request schema
	backendReasonAccessUnavailable   = "access_unavailable"    // no current writable-backend access (not ready, not admitted, revoked)
	backendReasonBindingMismatch     = "binding_mismatch"      // request binding differs from the installed release
	backendReasonUpdateIntentMissing = "update_intent_missing" // generation 2+ access without its update start intent
	backendReasonRuntimeUnavailable  = "runtime_unavailable"   // no runner endpoint configured
	backendReasonRegistration        = "registration_invalid"  // stored backend registration did not verify
	backendReasonRootGate            = "root_gate"             // managed-root check of the operation refused
	backendReasonSigner              = "signer_unavailable"    // registration signer or challenge failed
	backendReasonHandshake           = "handshake_failed"      // runner handshake failed (runner unreachable or refused)
	backendReasonHandshakeEvidence   = "handshake_evidence"    // runner handshake answer did not match the registration
	backendReasonAccessChanged       = "access_changed"        // access changed between the checks of one request
	backendReasonSign                = "sign_failed"           // request or assertion could not be signed
	backendReasonRunnerRequest       = "runner_request"        // runner request failed after it may have been sent
	backendReasonRunnerEvidence      = "runner_evidence"       // runner response did not match what was sent
	backendReasonSendFailed          = "send_failed"           // any other failure of the send
)

// platformBackendReasonError tags an error of the send path with the reason code of the check that
// produced it. It unwraps, so errors.Is on the underlying error keeps working.
type platformBackendReasonError struct {
	reason string
	err    error
}

func (e *platformBackendReasonError) Error() string { return e.err.Error() }
func (e *platformBackendReasonError) Unwrap() error { return e.err }

// platformBackendReason tags err with a reason unless it already carries one (the innermost wins).
func platformBackendReason(reason string, err error) error {
	var tagged *platformBackendReasonError
	if err == nil || errors.As(err, &tagged) {
		return err
	}
	return &platformBackendReasonError{reason: reason, err: err}
}

func platformBackendReasonOf(err error, fallback string) string {
	var tagged *platformBackendReasonError
	if errors.As(err, &tagged) {
		return tagged.reason
	}
	return fallback
}

// logPlatformBackendRefusal writes one warning line for a refused or failed request of the backend send
// path. The line names the installation, the route kind, the method and app path, the reason code and the
// underlying error; it never carries the request body, cookies, the binding or any header. Repeats of the
// same installation, kind and reason are suppressed for platformRefusalLogInterval (the limiter of the
// other app-platform refusals), so a polling frontend cannot flood the log. A client that went away is
// not a refusal.
func logPlatformBackendRefusal(r *http.Request, admin bool, method, path, reason string, err error) {
	if r.Context().Err() != nil && errors.Is(err, context.Canceled) {
		return
	}
	installation := r.PathValue("installation")
	if !platformValidUUID(installation) {
		installation = "invalid"
	}
	kind := "viewer"
	if admin {
		kind = "admin"
	}
	if method == "" {
		method, path = r.Method, "-"
	}
	// The app path may carry a query, which can hold a token: log the path alone and only that a query existed.
	query := 0
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path, query = path[:i], 1
	}
	text := "-"
	if err != nil {
		text = err.Error()
	}
	key := "backend\x00" + installation + "\x00" + kind + "\x00" + reason
	now := time.Now()
	platformRefusals.Lock()
	if at, ok := platformRefusals.last[key]; ok && now.Sub(at) < platformRefusalLogInterval {
		platformRefusals.Unlock()
		return
	}
	if len(platformRefusals.last) >= platformRefusalLogMax {
		clear(platformRefusals.last)
	}
	platformRefusals.last[key] = now
	platformRefusals.Unlock()
	log.Printf("WARNING: app platform backend request refused: installation=%s kind=%s method=%s path=%q query=%d reason=%s error=%q (repeats are not logged for %s)", installation, kind, method, path, query, reason, text, platformRefusalLogInterval)
}
