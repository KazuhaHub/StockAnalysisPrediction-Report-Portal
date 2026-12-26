package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/webhook"
)

// Admin HTTP handlers for managing outbound webhooks (PermManage). The secret is
// write-only: it is never returned to the browser (only has_secret).

func availableEvents() []string {
	return []string{EventReportIngested, EventBatchFinished, EventPredictionsRejected, EventPredictionsStoreFailed,
		EventForecastEvaluatorUnhealthy, EventReadQuotaReached}
}

func webhookJSON(w Webhook) map[string]any {
	return map[string]any{
		"id": w.ID, "url": w.URL, "events": w.Events, "active": w.Active, "created_at": w.Created,
		"has_secret": w.Secret != "", "last_status": w.LastStatus, "last_error": w.LastError,
		"last_delivered_at": w.LastDelivered,
	}
}

func (s *Server) apiWebhooks(w http.ResponseWriter, r *http.Request, user string) {
	out := make([]map[string]any, 0)
	for _, wh := range s.st.ListWebhooks() {
		out = append(out, webhookJSON(wh))
	}
	writeJSON(w, map[string]any{"webhooks": out, "events": s.notificationEvents()})
}

func (s *Server) apiWebhookAdd(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		URL    string   `json:"url"`
		Events []string `json:"events"`
		Secret string   `json:"secret"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.URL) == "" || len(in.Events) == 0 {
		jsonError(w, http.StatusBadRequest, "url and at least one event are required")
		return
	}
	id, err := s.st.CreateWebhook(strings.TrimSpace(in.URL), in.Events, in.Secret)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A webhook is an egress: report data starts leaving the portal for an address somebody
	// chose. The URL and the events, never the signing secret.
	s.recordChange(r, user, AuditWebhookCreate, "webhook", itoa64(id),
		map[string]any{"url": strings.TrimSpace(in.URL), "events": in.Events})
	writeJSON(w, map[string]any{"ok": true, "id": id})
}

func (s *Server) apiWebhookDelete(w http.ResponseWriter, r *http.Request, user string) {
	id := pathID(r, "id")
	if err := s.st.DeleteWebhook(id); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordChange(r, user, AuditWebhookDelete, "webhook", itoa64(id), nil)
	writeJSON(w, okJSON)
}

// apiWebhookTest delivers a synchronous "ping" so the admin can confirm a
// subscriber is reachable and verifying signatures correctly.
func (s *Server) apiWebhookTest(w http.ResponseWriter, r *http.Request, user string) {
	wh, ok := s.st.GetWebhook(pathID(r, "id"))
	if !ok {
		jsonError(w, http.StatusNotFound, "webhook not found")
		return
	}
	release, available := s.notificationTestSlot()
	if !available {
		notificationAPIError(w, errNotificationCapacity)
		return
	}
	defer release()
	body, _ := json.Marshal(map[string]any{"event": "ping", "message": "test delivery from report portal", "at": nowStr()})
	ctx, cancel := context.WithTimeout(r.Context(), webhookTimeout)
	defer cancel()
	status, err := webhook.Deliver(ctx, &http.Client{Timeout: webhookTimeout}, wh.URL, wh.Secret, "ping", body)
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	s.st.UpdateWebhookStatus(wh.ID, status, msg)
	writeJSON(w, map[string]any{"ok": err == nil && status < 400, "status": status, "error": msg})
}
