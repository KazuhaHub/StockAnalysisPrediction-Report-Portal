package app

import (
	"context"
	"errors"
	"slices"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/broker"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/transport"
)

// The forward proxy on the egress session (doc 184): the capability question before a session carries a
// policy, and the audit of what the runner reports about the installation's tunnels.

const (
	platformProxyAuditRollup = "app_platform.proxy_rollup"
	platformProxyAuditUsage  = "app_platform.proxy_usage"

	// platformProxyRefusalRows bounds the refusal entries (host and code) one installation's summary window
	// carries; the host is text the application chose, so further entries are only counted.
	platformProxyRefusalRows = 64
)

// runnerServesProxy asks the runner whether it serves the proxy with the limits this Portal carries, and, for
// a policy that holds pins, whether it serves pinned destinations. A runner that predates the query, or answers
// other limits, or (for pins) predates pins, does not; any other failure to ask is an error, so that a transient
// failure never silently drops a granted proxy from a session.
func (c *platformServiceEgressCoordinator) runnerServesProxy(ctx context.Context, endpoint platformRuntimeEndpoint, pinned bool) (bool, error) {
	state, err := c.transport.QueryProxy(ctx, endpoint)
	switch {
	case errors.Is(err, transport.ErrProxyUnsupported):
		return false, nil
	case err != nil:
		return false, err
	}
	return state.Profile == transport.NewProxyProfile() && (!pinned || state.PinsSupported), nil
}

// serveProxyReport writes what the runner reported: rollups and usage as audit rows (the proxy console reads
// nothing else); refusals are counted into the egress summary window (a telemetry log line). Only a session that carries the proxy may report, and a
// report that is not exactly canonical is dropped: nothing a report says is authority, it is only what the
// console shows.
func (c *platformServiceEgressCoordinator) serveProxyReport(l *platformServiceEgressLive, payload []byte) {
	if !slices.Contains(l.state.resources, platformServiceEgressProxy) {
		return
	}
	report, err := transport.DecodeEgressProxyReport(payload)
	if err != nil {
		return
	}
	installation := l.state.pin.installation
	now := c.now()
	switch report.Kind {
	case broker.ProxyReportRollup:
		for _, h := range report.Hosts {
			c.auditLog(platformProxyAuditRollup, installation, platformProxyPinnedDetail(l.state.proxy, h.Host, map[string]any{
				"session_id": l.state.sessionID, "opened_session_id": l.openedSessionID, "hour": report.Hour, "host": h.Host, "tunnels": h.Tunnels,
				"bytes_in": h.BytesIn, "bytes_out": h.BytesOut, "closes": h.Closes,
			}))
		}
	case broker.ProxyReportRefusal:
		// Counted per host and code and reported once per window, with the egress summary.
		c.audit.recordProxyRefusal(installation, l.ref(), now, report.Host, report.Code, report.Count,
			platformProxyPinnedDetail(l.state.proxy, report.Host, map[string]any{}))
	case broker.ProxyReportUsage:
		c.auditLog(platformProxyAuditUsage, installation, map[string]any{
			"session_id": l.state.sessionID, "opened_session_id": l.openedSessionID, "day": report.Day, "bytes": report.Bytes, "budget": report.Budget,
		})
	}
}

// platformProxyPinnedDetail marks the audit detail of a host that is pinned in the policy of the session that
// carried the report (doc 186): pinned is true and pin is "address:port". Any other host's detail is unchanged.
func platformProxyPinnedDetail(policy *appplatform.ParsedProxyPolicy, host string, detail map[string]any) map[string]any {
	if policy == nil {
		return detail
	}
	if pin, ok := policy.Policy.Pin(host); ok {
		detail["pinned"], detail["pin"] = true, pin.Endpoint()
	}
	return detail
}
