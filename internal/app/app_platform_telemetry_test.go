package app

import (
	"regexp"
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

// The timeline's SQL spells out its allowlist; it must name exactly the actions the timeline shows.
func TestPlatformStatusTimelineSQLNamesEveryEvent(t *testing.T) {
	t.Parallel()
	got := map[string]bool{}
	for _, m := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(platformStatusTimelineActionsSQL, -1) {
		got[m[1]] = true
	}
	for action := range platformStatusEvents {
		if !got[action] {
			t.Errorf("%s shows on the timeline but the query never reads it", action)
		}
		delete(got, action)
	}
	for action := range got {
		t.Errorf("the query reads %s, which the timeline does not show", action)
	}
}
