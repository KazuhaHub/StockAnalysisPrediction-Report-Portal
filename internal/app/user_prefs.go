package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// Personal preferences that follow the account (ADR 0053): theme, language, price colours and the
// reading settings. The browser keeps a copy for the first paint and for pages before sign-in; once
// signed in, the account's values win, and every change is written to both.
//
// userPreferenceRegistry is the closed list of keys and what each accepts. Adding a preference is one
// entry here and one in the SPA (web/src/lib/accountPrefs.ts); the table never changes. A key this build
// does not know is refused on write and skipped on read, so a rollback past a newer preference, or a
// retired one, breaks nothing.

const maxPreferenceValueLen = 64

var (
	errPreferenceOwnerGone = errors.New("preference owner no longer exists")
	langTagPattern         = regexp.MustCompile(`^[a-z]{2,3}(-[A-Z][a-z]{3})?(-[A-Z]{2})?$`)
)

// preferenceError names the key a write was refused for, so the client can say which setting.
type preferenceError struct {
	Key    string
	Reason string
}

func (e *preferenceError) Error() string { return fmt.Sprintf("preference %q: %s", e.Key, e.Reason) }

func oneOf(values ...string) func(string) bool {
	return func(v string) bool {
		for _, ok := range values {
			if v == ok {
				return true
			}
		}
		return false
	}
}

func intRange(lo, hi int) func(string) bool {
	return func(v string) bool {
		n, err := strconv.Atoi(v)
		return err == nil && strconv.Itoa(n) == v && n >= lo && n <= hi
	}
}

var userPreferenceRegistry = map[string]func(string) bool{
	"theme": oneOf("light", "dark", "auto"),
	// A BCP-47 shape rather than the list of bundled languages, so adding a language stays a change to
	// the SPA alone; the SPA falls back to its base language for a tag it has no bundle for.
	"lang":               langTagPattern.MatchString,
	"market_colors":      oneOf(marketColorsRedUp, marketColorsGreenUp),
	"reader.font_size":   intRange(13, 26),
	"reader.font_weight": oneOf("400", "500", "600"),
	"reader.wide":        oneOf("true", "false"),
	// The home page's personal saved views and the default one (ADR 0055): a JSON document and an id.
	"home.views":        validHomeViews,
	"home.view_default": validHomeViewDefault,
}

// preferenceValueLimits raises the length limit for the preferences that hold a document.
var preferenceValueLimits = map[string]int{
	"home.views": homeViewsMaxLen,
}

func validatePreference(key, value string) error {
	check, known := userPreferenceRegistry[key]
	if !known {
		return &preferenceError{key, "unknown preference"}
	}
	limit := maxPreferenceValueLen
	if l, ok := preferenceValueLimits[key]; ok {
		limit = l
	}
	if len(value) > limit || !check(value) {
		return &preferenceError{key, "value not accepted"}
	}
	return nil
}

// UserPreferences returns the account's saved preferences that this build knows and still accepts.
func (s *Store) UserPreferences(username string) map[string]string {
	out, err := s.userPreferences(username)
	if err != nil {
		log.Printf("read preferences for %s: %v", username, err)
	}
	return out
}

func (s *Store) userPreferences(username string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := s.query(`SELECT k,v FROM user_preferences WHERE username=?`, username)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return out, err
		}
		if validatePreference(k, v) == nil {
			out[k] = v
		}
	}
	return out, rows.Err()
}

// SetUserPreferences writes a batch for one account: a value saves the key, nil resets it to the default
// by deleting the row. Every value is checked first and nothing is written if one is refused. Returns the
// account's preferences after the write.
func (s *Store) SetUserPreferences(username string, changes map[string]*string) (map[string]string, error) {
	keys := make([]string, 0, len(changes))
	for k, v := range changes {
		if v != nil {
			if err := validatePreference(k, *v); err != nil {
				return nil, err
			}
		} else if _, known := userPreferenceRegistry[k]; !known {
			return nil, &preferenceError{k, "unknown preference"}
		}
		keys = append(keys, k)
	}
	sort.Strings(keys) // a stable write order, so two batches never lock rows in opposite orders
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := s.lockPreferenceOwner(tx, username); err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, k := range keys {
		var q string
		args := []any{username, k}
		if v := changes[k]; v == nil {
			q = `DELETE FROM user_preferences WHERE username=? AND k=?`
		} else {
			q = `INSERT INTO user_preferences(username,k,v,updated_at) VALUES(?,?,?,?)
				ON CONFLICT(username,k) DO UPDATE SET v=excluded.v,updated_at=excluded.updated_at`
			args = append(args, *v, now)
		}
		if _, err := tx.Exec(s.bind(q), args...); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.userPreferences(username)
}

// lockPreferenceOwner proves the session owner still exists inside the write's transaction, so a write
// racing an account deletion cannot leave rows the next holder of the username would inherit. The
// no-value UPDATE takes the user-row lock on both drivers (see lockStockFavoriteOwner).
func (s *Store) lockPreferenceOwner(tx *sql.Tx, username string) error {
	res, err := tx.Exec(s.bind("UPDATE users SET session_rev=COALESCE(session_rev,0) WHERE username=?"), username)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errPreferenceOwnerGone
	}
	return nil
}

func (s *Server) apiMyPreferences(w http.ResponseWriter, _ *http.Request, user string) {
	prefs, err := s.st.userPreferences(user)
	if err != nil {
		log.Printf("read preferences for %s: %v", user, err)
		jsonErrorCode(w, http.StatusInternalServerError, "preference_read_failed", "读取个人偏好失败")
		return
	}
	writeJSON(w, map[string]any{"preferences": prefs})
}

// apiMyPreferencesUpdate takes {"key": "value" | null, ...}. Values are strings: the client sends a
// number or a boolean as its text, so one rule checks every key.
func (s *Server) apiMyPreferencesUpdate(w http.ResponseWriter, r *http.Request, user string) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&raw); err != nil || len(raw) == 0 {
		jsonErrorCode(w, http.StatusBadRequest, "bad_preference", "无效的个人偏好")
		return
	}
	changes := make(map[string]*string, len(raw))
	for k, v := range raw {
		if string(v) == "null" {
			changes[k] = nil
			continue
		}
		var str string
		if err := json.Unmarshal(v, &str); err != nil {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "无效的个人偏好", "code": "bad_preference", "key": k})
			return
		}
		changes[k] = &str
	}
	prefs, err := s.st.SetUserPreferences(user, changes)
	var bad *preferenceError
	switch {
	case errors.As(err, &bad):
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "无效的个人偏好", "code": "bad_preference", "key": bad.Key})
		return
	case errors.Is(err, errPreferenceOwnerGone):
		jsonErrorCode(w, http.StatusUnauthorized, "session_expired", "登录已过期，请重新登录")
		return
	case err != nil:
		log.Printf("write preferences for %s: %v", user, err)
		jsonErrorCode(w, http.StatusInternalServerError, "preference_write_failed", "保存个人偏好失败")
		return
	}
	writeJSON(w, map[string]any{"preferences": prefs})
}
