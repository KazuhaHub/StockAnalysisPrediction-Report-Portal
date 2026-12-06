package app

import (
	"strings"
	"sync"
	"testing"
)

// telemetryCapture collects the telemetry log lines of a test server.
type telemetryCapture struct {
	mu    sync.Mutex
	lines []string
}

// captureTelemetry routes the telemetry lines of s to the returned capture. Call it before the server
// handles any traffic.
func captureTelemetry(s *Server) *telemetryCapture {
	c := &telemetryCapture{}
	s.platformTelemetrySink = func(line string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.lines = append(c.lines, line)
	}
	return c
}

// details returns the detail JSON of every line of one kind and installation, oldest first.
func (c *telemetryCapture) details(kind, installation string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := platformTelemetryLine(kind, installation, nil)
	var out []string
	for _, line := range c.lines {
		if detail, ok := strings.CutPrefix(line, prefix); ok {
			out = append(out, detail)
		}
	}
	return out
}

func TestPlatformTelemetryLineIsOneStructuredLine(t *testing.T) {
	t.Parallel()
	line := platformTelemetryLine("ingress_summary", "inst-1", []byte(`{"accepted":3}`))
	if line != `app-platform telemetry kind=ingress_summary installation=inst-1 detail={"accepted":3}` || strings.Contains(line, "\n") {
		t.Fatal(line)
	}
}

// The status timeline must leave out every action the app platform treats as telemetry, the names that
// are no longer written included: rows from an earlier version are still in the audit log.
func TestPlatformTelemetryActionsAreTheOnesTheTimelineSkips(t *testing.T) {
	t.Parallel()
	want := []string{
		"app_platform.proxy_usage", "app_platform.proxy_rollup", "app_platform.machine_read_summary",
		"app_platform.service_egress_summary", "app_platform.ingress_summary",
		"app_platform.public_projection_summary", "app_platform.proxy_refused",
	}
	got := map[string]bool{}
	for _, action := range platformTelemetryAuditActions {
		got[action] = true
	}
	for _, action := range want {
		if !got[action] {
			t.Fatal("not skipped by the timeline:", action)
		}
	}
	if len(got) != len(want) {
		t.Fatal("unexpected telemetry actions", platformTelemetryAuditActions)
	}
}
