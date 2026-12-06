package app

import (
	"log"
	"strings"
)

// Machine telemetry is not an audit record. Per-window traffic summaries and per-refusal reports
// describe volume, not a decision anyone took, and one row per installation per window would bury
// the rows an administrator reads the audit log for. These are written as one structured log line
// each (platformTelemetryLine) instead; the log carries the same detail the rows did.
//
// Still audit rows, because a console reads them as its only store: proxy_usage and proxy_rollup
// (the proxy console), machine_read_summary (the machine read token usage list), and every
// session, token, stage and outcome row. Every telemetry line goes through Server.logPlatformTelemetry.

// platformTelemetryLine is the one log line of a telemetry record. The detail is the JSON the row
// carried: counts, byte totals and hosts, never a path, query, body, header, token or client address.
func platformTelemetryLine(kind, installation string, detail []byte) string {
	var b strings.Builder
	b.WriteString("app-platform telemetry kind=")
	b.WriteString(kind)
	b.WriteString(" installation=")
	b.WriteString(installation)
	b.WriteString(" detail=")
	b.Write(detail)
	return b.String()
}

// logPlatformTelemetry writes one telemetry line to the log.
func (s *Server) logPlatformTelemetry(kind, installation string, detail []byte) {
	line := platformTelemetryLine(kind, installation, detail)
	if s.platformTelemetrySink != nil {
		s.platformTelemetrySink(line)
		return
	}
	log.Print(line)
}
