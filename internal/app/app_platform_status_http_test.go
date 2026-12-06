package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func platformSeedStatusAudits(t *testing.T, s *Server, installation string, count int) time.Time {
	t.Helper()
	var operation string
	if err := s.st.queryRow(`SELECT id FROM app_platform_operations WHERE installation_id=? ORDER BY updated_ms DESC,id DESC LIMIT 1`, installation).Scan(&operation); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < count; i++ {
		action := "app_platform.operation_stage"
		stage := "probe"
		if i%2 == 1 {
			action = "app_platform.operation_admitted"
			stage = ""
		}
		detail := fmt.Sprintf(`{"stage":%q,"error_code":"safe_error","private":"reader-must-not-see","endpoint":"/run/private.sock"}`, stage)
		mustExec(t, s.st, `INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
			VALUES(?,?,0,?,'app_platform_operation',?,?,'127.0.0.1')`,
			base.Add(time.Duration(i)*time.Second).Format(time.RFC3339),
			"private-admin", action, operation, detail)
	}
	return base
}

func testPlatformInstallationStatusReaderProjection(t *testing.T, pg bool) {
	s, reader, installation := platformLaunchFixture(t, pg)
	if result, err := s.readPlatformInstallationStatus(context.Background(), reader, installation); err == nil || !reflect.DeepEqual(result, platformInstallationStatus{}) {
		t.Fatal("ungranted reader learned installation status")
	}
	platformGrantLaunchUser(t, s, reader, installation)
	base := platformSeedStatusAudits(t, s, installation, 25)
	mustExec(t, s.st, `UPDATE app_platform_operations SET state_revision=7 WHERE installation_id=?`, installation)
	result, err := s.readPlatformInstallationStatus(context.Background(), reader, installation)
	if err != nil || result.State != "installed" || !result.Openable || result.Action != "install" || result.Stage != "complete" || result.ControlPaused {
		t.Fatalf("installed status: %+v %v", result, err)
	}
	stageEvents := 0
	for _, event := range result.Timeline {
		if event.Stage == "probe" && event.ErrorCode == "safe_error" {
			stageEvents++
		}
	}
	if len(result.Timeline) != 20 || stageEvents < 10 {
		t.Fatalf("bounded reader timeline: %+v", result.Timeline)
	}
	if _, err := s.st.DeleteAuditBefore(base.Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	result, err = s.readPlatformInstallationStatus(context.Background(), reader, installation)
	if err != nil || len(result.Timeline) >= 20 {
		t.Fatalf("audit retention did not bound the timeline: %+v %v", result.Timeline, err)
	}

	mustExec(t, s.st, `UPDATE app_platform_installations SET phase='setup_required' WHERE id=?`, installation)
	mustExec(t, s.st, `UPDATE app_platform_operations SET stage='activate',state_revision=6,error_code='install_execution_review_required',completed_ms=NULL WHERE installation_id=?`, installation)
	result, err = s.readPlatformInstallationStatus(context.Background(), reader, installation)
	if err != nil || result.State != "setup_required" || result.Openable || result.Action != "install" || result.Stage != "activate" || result.ErrorCode != "install_execution_review_required" {
		t.Fatalf("setup-required status: %+v %v", result, err)
	}

	mustExec(t, s.st, `UPDATE app_platform_installations SET desired_state='disabled',phase='disabled' WHERE id=?`, installation)
	result, err = s.readPlatformInstallationStatus(context.Background(), reader, installation)
	if err != nil || result.State != "disabled" || result.Openable {
		t.Fatalf("disabled status: %+v %v", result, err)
	}

	mustExec(t, s.st, `UPDATE meta SET v='1' WHERE k='app_platform_restore_paused'`)
	result, err = s.readPlatformInstallationStatus(context.Background(), reader, installation)
	if err != nil || !result.ControlPaused {
		t.Fatalf("paused status: %+v %v", result, err)
	}
	platformCloseAccess(t, s, installation)
	if result, err = s.readPlatformInstallationStatus(context.Background(), reader, installation); err == nil || !reflect.DeepEqual(result, platformInstallationStatus{}) {
		t.Fatal("revoked audience retained status access")
	}
}

func TestPlatformInstallationStatusReaderProjectionSQLite(t *testing.T) {
	t.Parallel()
	testPlatformInstallationStatusReaderProjection(t, false)
}

func TestPlatformInstallationStatusReaderProjectionPostgres(t *testing.T) {
	t.Parallel()
	testPlatformInstallationStatusReaderProjection(t, true)
}

// Only the actions that are outcomes show in the timeline. However many other rows (traffic rollups,
// usage, per-viewer directory reads, denied calls, actions this version does not know) are newer than an
// activation, the activation still shows.
func testPlatformInstallationStatusIgnoresTelemetry(t *testing.T, pg bool) {
	s, reader, installation := platformLaunchFixture(t, pg)
	platformGrantLaunchUser(t, s, reader, installation)
	base := time.Now().UTC().Add(-time.Hour)
	mustExec(t, s.st, `INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
		VALUES(?,'system',0,'app_platform.install_activated','app_platform_installation',?,'{}','')`,
		base.Format(time.RFC3339), installation)
	telemetry := []string{
		"app_platform.proxy_usage", "app_platform.proxy_rollup", "app_platform.machine_read_summary",
		"app_platform.service_egress_summary", "app_platform.ingress_summary",
		"app_platform.public_projection_summary", "app_platform.proxy_refused",
		"app_platform.principal_directory_used", "app_platform.service_egress_denied",
		"app_platform.service_egress_opened", "app_platform.some_future_action",
	}
	for i := 0; i < 60; i++ {
		mustExec(t, s.st, `INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
			VALUES(?,'system',0,?,'app_platform_installation',?,'{}','')`,
			base.Add(time.Duration(i+1)*time.Second).Format(time.RFC3339), telemetry[i%len(telemetry)], installation)
	}
	result, err := s.readPlatformInstallationStatus(context.Background(), reader, installation)
	if err != nil {
		t.Fatal(err)
	}
	activated, activity := 0, 0
	for _, event := range result.Timeline {
		switch event.Event {
		case "activated":
			activated++
		case "activity": // what every telemetry action would show as
			activity++
		}
	}
	if activated != 1 || activity != 0 {
		t.Fatalf("telemetry rows starved or filled the timeline: %+v", result.Timeline)
	}
}

func TestPlatformInstallationStatusIgnoresTelemetrySQLite(t *testing.T) {
	t.Parallel()
	testPlatformInstallationStatusIgnoresTelemetry(t, false)
}

func TestPlatformInstallationStatusIgnoresTelemetryPostgres(t *testing.T) {
	t.Parallel()
	testPlatformInstallationStatusIgnoresTelemetry(t, true)
}

func TestPlatformInstallationStatusHTTPOmitsInternalIdentity(t *testing.T) {
	t.Parallel()
	s, mux, reader, installation, cookie := platformHTTPFixture(t)
	platformSeedStatusAudits(t, s, installation, 1)
	var operation, lease, actor string
	if err := s.st.queryRow(`SELECT id,COALESCE(lease_owner,''),actor_scope FROM app_platform_operations WHERE installation_id=?`, installation).Scan(&operation, &lease, &actor); err != nil {
		t.Fatal(err)
	}
	response := sessionTestRequest(mux, http.MethodGet, "/api/app-platform/installations/"+installation+"/status", cookie, "")
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("status route: %d %v %s", response.Code, response.Header(), response.Body.String())
	}
	for _, hidden := range []string{installation, operation, lease, actor, reader.username, "private-admin", "reader-must-not-see", "/run/private.sock"} {
		if hidden != "" && strings.Contains(response.Body.String(), hidden) {
			t.Fatalf("reader status exposed internal identity %q: %s", hidden, response.Body.String())
		}
	}
	var result platformInstallationStatus
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.State != "installed" || !result.Openable {
		t.Fatalf("reader status json: %s %v", response.Body.String(), err)
	}
	if got := sessionTestRequest(mux, http.MethodGet, "/api/app-platform/installations/"+installation+"/status", "", ""); got.Code != http.StatusUnauthorized {
		t.Fatal("anonymous status read")
	}
	for _, suffix := range []string{"?operation=secret", "?after=x", "?"} {
		if got := sessionTestRequest(mux, http.MethodGet, "/api/app-platform/installations/"+installation+"/status"+suffix, cookie, ""); got.Code != http.StatusNotFound {
			t.Fatalf("status query %q: %d %s", suffix, got.Code, got.Body.String())
		}
	}
	platformCloseAccess(t, s, installation)
	if got := sessionTestRequest(mux, http.MethodGet, "/api/app-platform/installations/"+installation+"/status", cookie, ""); got.Code != http.StatusNotFound || strings.Contains(got.Body.String(), "installed") {
		t.Fatal("revoked status remained visible")
	}
}

// An installation a failed enable or repair left disabled in recovery_required is not plainly disabled: enable is
// refused at review in that phase, and the administrator's next step is to repair or uninstall it. The status says so
// with a next action, and reports the attention state, whatever the operation's typed reason.
func testPlatformInstallationStatusDisabledInRecovery(t *testing.T, pg bool) {
	s, reader, installation := platformLaunchFixture(t, pg)
	platformGrantLaunchUser(t, s, reader, installation)
	for _, code := range []string{"start_never_ran", "start_never_ran_review_required"} {
		mustExec(t, s.st, `UPDATE app_platform_installations SET desired_state='disabled',phase='recovery_required' WHERE id=?`, installation)
		mustExec(t, s.st, `UPDATE app_platform_operations SET error_code=? WHERE installation_id=?`, code, installation)
		result, err := s.readPlatformInstallationStatus(context.Background(), reader, installation)
		if err != nil || result.State != "attention" || result.Openable || result.NextAction != "repair_or_uninstall" || result.ErrorCode != code {
			t.Fatalf("%s: disabled-in-recovery status: %+v %v", code, result, err)
		}
	}
	// A plainly disabled installation has no next action to state, and an installed one neither.
	mustExec(t, s.st, `UPDATE app_platform_installations SET desired_state='disabled',phase='disabled' WHERE id=?`, installation)
	if result, err := s.readPlatformInstallationStatus(context.Background(), reader, installation); err != nil || result.State != "disabled" || result.NextAction != "" {
		t.Fatalf("plain disabled status: %+v %v", result, err)
	}
}

func TestPlatformInstallationStatusDisabledInRecoverySQLite(t *testing.T) {
	t.Parallel()
	testPlatformInstallationStatusDisabledInRecovery(t, false)
}

func TestPlatformInstallationStatusDisabledInRecoveryPostgres(t *testing.T) {
	t.Parallel()
	testPlatformInstallationStatusDisabledInRecovery(t, true)
}
