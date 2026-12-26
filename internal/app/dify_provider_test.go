package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/batch"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/dify"
)

// difyRunStub streams a workflow run ending in the given status, or returns a status
// code to force an HTTP error. The provider runs in streaming mode now.
func difyRunStub(t *testing.T, runStatus string, httpCode int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if httpCode != 0 {
			w.WriteHeader(httpCode)
			w.Write([]byte(`{"code":"x","message":"boom"}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"event":"workflow_started","task_id":"t1","workflow_run_id":"run-9","data":{}}`+"\n\n")
		io.WriteString(w, `data: {"event":"workflow_finished","task_id":"t1","workflow_run_id":"run-9","data":{"status":"`+runStatus+`","error":"detail","outputs":{}}}`+"\n\n")
	}))
}

func TestDifyProviderStatusMapping(t *testing.T) {
	t.Parallel()
	cases := map[string]batch.Outcome{
		"succeeded":         batch.Ok,
		"partial-succeeded": batch.Partial,
		"failed":            batch.Failed,
		"stopped":           batch.Failed,
	}
	for status, want := range cases {
		s := difyRunStub(t, status, 0)
		p := difyProvider{c: dify.New(s.URL, "app-key", s.Client())}
		res, err := p.Run(context.Background(), map[string]string{"symbol": "600160"})
		s.Close()
		if err != nil {
			t.Fatalf("status %s: unexpected err %v", status, err)
		}
		if res.Status != want || res.RunID != "run-9" {
			t.Fatalf("status %s → %v (run %q), want %v", status, res.Status, res.RunID, want)
		}
	}
}

func TestDifyPartialSucceededHasNoFailureFallback(t *testing.T) {
	t.Parallel()
	got := difyResultToBatch(dify.RunResult{
		WorkflowRunID: "run-partial",
		Status:        "partial-succeeded",
	})
	if got.Status != batch.Partial {
		t.Fatalf("status = %v, want partial", got.Status)
	}
	if got.Detail != "" {
		t.Fatalf("detail = %q, want no synthesized failure detail", got.Detail)
	}
}

func TestDifyProviderErrorClassification(t *testing.T) {
	t.Parallel()
	// 4xx (not 429) is permanent; 5xx is transient.
	s4 := difyRunStub(t, "", http.StatusBadRequest)
	defer s4.Close()
	_, err := difyProvider{c: dify.New(s4.URL, "k", s4.Client())}.Run(context.Background(), nil)
	if err == nil || batch.IsTransient(err) {
		t.Fatalf("4xx should be permanent, got transient=%v err=%v", batch.IsTransient(err), err)
	}

	s5 := difyRunStub(t, "", http.StatusBadGateway)
	defer s5.Close()
	_, err = difyProvider{c: dify.New(s5.URL, "k", s5.Client())}.Run(context.Background(), nil)
	if err == nil || !batch.IsTransient(err) {
		t.Fatalf("5xx should be transient, got transient=%v err=%v", batch.IsTransient(err), err)
	}
}

func TestBuildDifyProviderAndInputs(t *testing.T) {
	t.Parallel()
	cfg, _ := json.Marshal(difyTargetConfig{
		BaseURL: "https://dify.example/v1", APIKey: "app-key",
		Inputs: []dify.Input{{Variable: "symbol", Label: "上市公司代码（交易所格式）", DisplayLabel: "上市公司代码", Description: "六位交易所代码", Type: "text-input", Required: true}},
	})
	if _, err := buildDifyProvider(string(cfg), "report-portal", false, 0, 0, nil, nil); err != nil {
		t.Fatalf("buildDifyProvider: %v", err)
	}
	if _, err := buildDifyProvider(`{"base_url":"","api_key":""}`, "", false, 0, 0, nil, nil); err == nil {
		t.Fatal("expected error for missing base_url/api_key")
	}

	// The run form gets explicit presentation metadata from the stored inputs.
	got := difyInputsJSON(string(cfg))
	if len(got) != 1 || got[0]["key"] != "symbol" || got[0]["label"] != "上市公司代码" || got[0]["required"] != true || got[0]["description"] != "六位交易所代码" {
		t.Fatalf("difyInputsJSON = %v", got)
	}
}

// difyEndUser resolves the recorded end-user from the dify_end_user template:
// the fixed default, [username] substitution, and a blank-template fallback.
func TestDifyEndUserTemplate(t *testing.T) {
	t.Parallel()
	s := batchServer(t)
	if got := s.difyEndUser("kazuha"); got != "report-portal" {
		t.Errorf("default = %q, want report-portal", got)
	}
	s.st.SetSetting("dify_end_user", "[username]@anchan.kazuha.org")
	if got := s.difyEndUser("kazuha"); got != "kazuha@anchan.kazuha.org" {
		t.Errorf("templated = %q, want kazuha@anchan.kazuha.org", got)
	}
	s.st.SetSetting("dify_end_user", "   ") // blank falls back to the fixed default
	if got := s.difyEndUser("kazuha"); got != "report-portal" {
		t.Errorf("blank template = %q, want report-portal", got)
	}
}

// The provider forwards its resolved end-user to Dify as the run's `user`.
func TestDifyProviderSendsEndUser(t *testing.T) {
	t.Parallel()
	var gotUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		gotUser, _ = body["user"].(string)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"event":"workflow_finished","task_id":"t","workflow_run_id":"r","data":{"status":"succeeded"}}`+"\n\n")
	}))
	defer srv.Close()
	p := difyProvider{c: dify.New(srv.URL, "k", srv.Client()), user: "kazuha@anchan.kazuha.org"}
	if _, err := p.Run(context.Background(), map[string]string{"symbol": "1"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gotUser != "kazuha@anchan.kazuha.org" {
		t.Errorf("recorded user = %q, want kazuha@anchan.kazuha.org", gotUser)
	}
}

// A stream that drops after the run started must NOT re-run the workflow: the
// provider reconciles the outcome by polling the run id (the duplicate-run fix).
func TestDifyProviderReconnectDoesNotRerun(t *testing.T) {
	t.Parallel()
	var runs int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workflows/run":
			atomic.AddInt32(&runs, 1)
			w.Header().Set("Content-Type", "text/event-stream")
			// Start the run, then drop the connection before workflow_finished.
			io.WriteString(w, `data: {"event":"workflow_started","task_id":"t1","workflow_run_id":"run-42","data":{}}`+"\n\n")
		case "/workflows/run/run-42":
			io.WriteString(w, `{"id":"run-42","status":"succeeded","outputs":{"uid":"x"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := difyProvider{c: dify.New(srv.URL, "k", srv.Client()), user: "u"}
	res, err := p.Run(context.Background(), map[string]string{"symbol": "1"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != batch.Ok || res.RunID != "run-42" {
		t.Fatalf("res = %+v, want Ok run-42", res)
	}
	if n := atomic.LoadInt32(&runs); n != 1 {
		t.Errorf("workflow was started %d times, want 1 (no re-run on reconnect)", n)
	}
}

// Poll mode: the stream returns as soon as the run id is captured (no workflow_finished
// read), then the outcome is polled. The workflow is started exactly once (no re-run).
func TestDifyProviderPollMode(t *testing.T) {
	t.Parallel()
	var runs, gets int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workflows/run":
			atomic.AddInt32(&runs, 1)
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"event":"workflow_started","task_id":"t","workflow_run_id":"run-p","data":{}}`+"\n\n")
			io.WriteString(w, `data: {"event":"workflow_finished","task_id":"t","workflow_run_id":"run-p","data":{"status":"succeeded"}}`+"\n\n")
		case "/workflows/run/run-p":
			atomic.AddInt32(&gets, 1)
			io.WriteString(w, `{"id":"run-p","status":"succeeded"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := difyProvider{c: dify.New(srv.URL, "k", srv.Client()), user: "u", poll: true, reconcilePoll: time.Millisecond, reconcileTimeout: 5 * time.Second}
	res, err := p.Run(context.Background(), map[string]string{"symbol": "1"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != batch.Ok || res.RunID != "run-p" {
		t.Fatalf("res = %+v, want Ok run-p", res)
	}
	if n := atomic.LoadInt32(&runs); n != 1 {
		t.Errorf("workflow started %d times, want 1", n)
	}
	if atomic.LoadInt32(&gets) < 1 {
		t.Error("poll mode should have polled the run status at least once")
	}
}

// A transient blip on the reconcile poll (e.g. a 502 right after the drop) is
// retried within the deadline — the run reconciles to its real outcome and is not
// re-run.
func TestDifyProviderReconcileRetriesTransient(t *testing.T) {
	t.Parallel()
	var runs, gets int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workflows/run":
			atomic.AddInt32(&runs, 1)
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"event":"workflow_started","task_id":"t","workflow_run_id":"run-7","data":{}}`+"\n\n")
		case "/workflows/run/run-7":
			if atomic.AddInt32(&gets, 1) == 1 {
				w.WriteHeader(http.StatusBadGateway) // transient blip on the first poll
				return
			}
			io.WriteString(w, `{"id":"run-7","status":"succeeded"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := difyProvider{c: dify.New(srv.URL, "k", srv.Client()), user: "u", reconcilePoll: time.Millisecond, reconcileTimeout: 5 * time.Second}
	res, err := p.Run(context.Background(), map[string]string{"symbol": "1"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != batch.Ok {
		t.Errorf("status = %v, want Ok (reconcile should retry the transient poll)", res.Status)
	}
	if n := atomic.LoadInt32(&runs); n != 1 {
		t.Errorf("workflow started %d times, want 1 (no re-run)", n)
	}
}

// When reconcile can't reach a terminal state before its deadline, the outcome is UNKNOWN, not a
// failure: the row comes back Untracked with NO error. A nil error is what stops the engine from
// re-running the already-started workflow (the money bug the review caught) — an error, transient
// or not, is the wrong signal here.
func TestDifyProviderReconcileFailureIsUntracked(t *testing.T) {
	t.Parallel()
	var runs int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workflows/run":
			atomic.AddInt32(&runs, 1)
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"event":"workflow_started","task_id":"t","workflow_run_id":"run-8","data":{}}`+"\n\n")
		case "/workflows/run/run-8":
			w.WriteHeader(http.StatusBadGateway) // never recovers → reconcile hits its deadline
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := difyProvider{c: dify.New(srv.URL, "k", srv.Client()), user: "u", reconcilePoll: time.Millisecond, reconcileTimeout: 200 * time.Millisecond}
	res, err := p.Run(context.Background(), map[string]string{"symbol": "1"})
	if err != nil {
		t.Fatalf("reconcile failure must NOT be an error (an error would let the engine re-run the started run): %v", err)
	}
	if res.Status != batch.Untracked {
		t.Errorf("status = %v, want Untracked (reconcile couldn't confirm the started run's outcome)", res.Status)
	}
	if n := atomic.LoadInt32(&runs); n != 1 {
		t.Errorf("workflow started %d times, want 1 (no re-run)", n)
	}
}

// On cancel, the provider stops the run on Dify (via the captured task id) instead
// of leaving the workflow executing server-side.
func TestDifyProviderStopsOnCancel(t *testing.T) {
	t.Parallel()
	stopCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workflows/run":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"event":"workflow_started","task_id":"task-1","workflow_run_id":"run-1","data":{}}`+"\n\n")
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			<-r.Context().Done() // keep the run in flight until the client cancels
		case "/workflows/tasks/task-1/stop":
			stopCh <- "task-1"
			io.WriteString(w, `{"result":"success"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := difyProvider{c: dify.New(srv.URL, "k", srv.Client()), user: "u"}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond) // let the client read workflow_started (capture the task id)
		cancel()
	}()
	p.Run(ctx, map[string]string{"symbol": "1"})

	select {
	case tid := <-stopCh:
		if tid != "task-1" {
			t.Errorf("stopped task = %q, want task-1", tid)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("StopWorkflow was not called on cancel")
	}
}

// A chat-mode target runs via /chat-messages, sending the row's query, and succeeds
// on message_end — the same reconcile/stop machinery applies.
func TestDifyChatProviderRunsChat(t *testing.T) {
	t.Parallel()
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		gotQuery, _ = body["query"].(string)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"event":"message","task_id":"t","message_id":"m1"}`+"\n\n")
		io.WriteString(w, `data: {"event":"message_end","task_id":"t","message_id":"m1"}`+"\n\n")
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(difyTargetConfig{BaseURL: srv.URL, APIKey: "k", Mode: "chat"})
	prov, err := buildDifyProvider(string(cfg), "u", false, 0, 0, nil, nil)
	if err != nil {
		t.Fatalf("buildDifyProvider: %v", err)
	}
	res, err := prov.Run(context.Background(), map[string]string{"query": "研究一下"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gotPath != "/chat-messages" {
		t.Errorf("path = %q, want /chat-messages", gotPath)
	}
	if gotQuery != "研究一下" {
		t.Errorf("query = %q, want 研究一下", gotQuery)
	}
	if res.Status != batch.Ok {
		t.Errorf("status = %v, want Ok", res.Status)
	}
}

// A run Dify reports as failed with an EMPTY error field must still carry a non-empty,
// human-readable detail (so the run queue never shows a reasonless "失败"), naming the run
// id to look up in the console. A real error is passed through verbatim; success has none.
func TestDifyResultFailFallback(t *testing.T) {
	t.Parallel()
	got := difyResultToBatch(dify.RunResult{WorkflowRunID: "run-9", Status: "failed"})
	if got.Status != batch.Failed {
		t.Fatalf("status = %v, want Failed", got.Status)
	}
	if got.Detail == "" || !strings.Contains(got.Detail, "run-9") {
		t.Fatalf("empty-error failure detail = %q, want a non-empty reason naming the run id", got.Detail)
	}
	if got := difyResultToBatch(dify.RunResult{Status: "failed", Error: "model timeout"}); got.Detail != "model timeout" {
		t.Fatalf("detail = %q, want the real error passed through unchanged", got.Detail)
	}
	if got := difyResultToBatch(dify.RunResult{Status: "succeeded"}); got.Status != batch.Ok || got.Detail != "" {
		t.Fatalf("success = %+v, want Ok with an empty detail", got)
	}
}

// End to end: a workflow that finishes 'failed' with an empty error field comes back with a
// synthesized, non-empty detail — the fix for a failed run showing no reason in the queue.
func TestDifyProviderFailedEmptyErrorHasDetail(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"event":"workflow_started","task_id":"t","workflow_run_id":"run-e","data":{}}`+"\n\n")
		io.WriteString(w, `data: {"event":"workflow_finished","task_id":"t","workflow_run_id":"run-e","data":{"status":"failed","error":""}}`+"\n\n")
	}))
	defer srv.Close()

	p := difyProvider{c: dify.New(srv.URL, "k", srv.Client()), user: "u"}
	res, err := p.Run(context.Background(), map[string]string{"symbol": "1"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != batch.Failed {
		t.Fatalf("status = %v, want Failed", res.Status)
	}
	if res.Detail == "" || !strings.Contains(res.Detail, "run-e") {
		t.Fatalf("detail = %q, want a non-empty reason naming the run id", res.Detail)
	}
}

// A chatflow's real failure reason usually lives on the conversation's last message, not on
// the workflow run (whose error field is often empty). When the workflow-run reconcile comes
// back failed-with-no-error, the provider supplements the detail from the message-level error.
func TestDifyChatProviderEnrichesFailFromMessage(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat-messages":
			// chatflow: emits a workflow_run_id + conversation_id, then the stream drops.
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"event":"workflow_started","task_id":"t","workflow_run_id":"run-c","conversation_id":"conv-1","data":{}}`+"\n\n")
		case "/workflows/run/run-c":
			io.WriteString(w, `{"id":"run-c","status":"failed","error":""}`) // workflow run: failed, no detail
		case "/messages":
			io.WriteString(w, `{"data":[{"id":"m1","status":"error","error":"LLM call failed: quota exceeded","created_at":1}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(difyTargetConfig{BaseURL: srv.URL, APIKey: "k", Mode: "chat"})
	prov, err := buildDifyProvider(string(cfg), "u", false, 0, 0, nil, nil)
	if err != nil {
		t.Fatalf("buildDifyProvider: %v", err)
	}
	res, err := prov.Run(context.Background(), map[string]string{"query": "分析"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != batch.Failed {
		t.Fatalf("status = %v, want Failed", res.Status)
	}
	if res.Detail != "LLM call failed: quota exceeded" {
		t.Fatalf("detail = %q, want the message-level error surfaced", res.Detail)
	}
}

// A row carries uploaded files as a JSON array of Dify file ids (a string like every other
// cell). The provider turns them into the file objects Dify expects — an array for a
// file-list input, a single object for a file input — and leaves text inputs alone.
func TestDifyProviderConvertsFileInputs(t *testing.T) {
	t.Parallel()
	gotInputs := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		in, _ := body["inputs"].(map[string]any)
		gotInputs <- in
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"event":"workflow_finished","task_id":"t","workflow_run_id":"r","data":{"status":"succeeded"}}`+"\n\n")
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(difyTargetConfig{BaseURL: srv.URL, APIKey: "k", Inputs: []dify.Input{
		{Variable: "symbol", Type: "text-input", Required: true},
		{Variable: "docs", Type: dify.InputFileList},
		{Variable: "cover", Type: dify.InputFile},
	}})
	prov, err := buildDifyProvider(string(cfg), "u", false, 0, 0, nil, nil)
	if err != nil {
		t.Fatalf("buildDifyProvider: %v", err)
	}
	if _, err := prov.Run(context.Background(), map[string]string{
		"symbol": "600160", "docs": `["f1","f2"]`, "cover": `["f3"]`,
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	in := <-gotInputs
	if in["symbol"] != "600160" {
		t.Errorf("text input = %v, want the string untouched", in["symbol"])
	}
	docs, ok := in["docs"].([]any)
	if !ok || len(docs) != 2 {
		t.Fatalf("file-list input = %#v, want 2 file objects", in["docs"])
	}
	first, _ := docs[0].(map[string]any)
	if first["upload_file_id"] != "f1" || first["transfer_method"] != "local_file" || first["type"] != "document" {
		t.Errorf("file object = %v", first)
	}
	cover, ok := in["cover"].(map[string]any)
	if !ok || cover["upload_file_id"] != "f3" {
		t.Fatalf("file input = %#v, want a single object for f3", in["cover"])
	}
}

// A file cell that holds nothing usable (blank, malformed, or an empty array) is dropped:
// the input is simply absent, exactly as if the operator had not filled it in. A failed run
// would be the wrong answer — the workflow's own required check is the gate.
func TestDifyFileValueDropsUnusableCells(t *testing.T) {
	t.Parallel()
	for _, cell := range []string{"", "not json", "[]", `[""]`, `"f1"`} {
		if v, ok := difyFileValue(dify.InputFileList, cell); ok {
			t.Errorf("cell %q → %v, want dropped", cell, v)
		}
	}
	if v, ok := difyFileValue(dify.InputFile, `["a","b"]`); !ok {
		t.Error(`file input with 2 ids should keep the first`)
	} else if m, _ := v.(map[string]any); m["upload_file_id"] != "a" {
		t.Errorf("file input = %v, want the first id", v)
	}
}

// A cell over Dify's per-run cap is refused outright. Truncating it would ship a report that
// silently lacks evidence it appears to cite, which is worse than a run that fails with a reason.
func TestDifyFileValueRefusesOverCap(t *testing.T) {
	t.Parallel()
	ids := make([]string, 0, dify.MaxRunFiles+1)
	for i := 0; i <= dify.MaxRunFiles; i++ {
		ids = append(ids, fmt.Sprintf("f%d", i))
	}
	over, _ := json.Marshal(ids)
	if v, ok := difyFileValue(dify.InputFileList, string(over)); ok {
		t.Errorf("%d ids → %v, want refused", len(ids), v)
	}
	at, _ := json.Marshal(ids[:dify.MaxRunFiles])
	if _, ok := difyFileValue(dify.InputFileList, string(at)); !ok {
		t.Errorf("%d ids should be accepted", dify.MaxRunFiles)
	}
}

// A select whose choices never reach the form renders as a text box, which is not the field the
// workflow declared — so the options travel with the type.
func TestDifyInputsJSONCarriesOptions(t *testing.T) {
	t.Parallel()
	cfg, _ := json.Marshal(difyTargetConfig{BaseURL: "https://dify.example/v1", APIKey: "k", Inputs: []dify.Input{
		{Variable: "kind", Label: "类型", Type: "select", Options: []string{"a", "b"}},
		{Variable: "symbol", Label: "代码", Type: "text-input"},
	}})
	got := difyInputsJSON(string(cfg))
	opts, _ := got[0]["options"].([]string)
	if len(opts) != 2 || opts[0] != "a" {
		t.Fatalf("options = %v", got[0]["options"])
	}
	if _, ok := got[1]["options"]; ok {
		t.Errorf("a non-select input should carry no options: %v", got[1])
	}
}

// difyFileInputs indexes only the file-carrying declarations, and a workflow with none at all
// gets no table — the existing text-only targets keep running byte-for-byte as before.
func TestDifyFileInputsIndex(t *testing.T) {
	t.Parallel()
	got := difyFileInputs([]dify.Input{
		{Variable: "symbol", Type: "text-input"},
		{Variable: "docs", Type: dify.InputFileList},
		{Variable: "cover", Type: dify.InputFile},
		{Variable: "", Type: dify.InputFile},
	})
	if len(got) != 2 || got["docs"] != dify.InputFileList || got["cover"] != dify.InputFile {
		t.Fatalf("index = %v", got)
	}
	if got := difyFileInputs([]dify.Input{{Variable: "symbol", Type: "text-input"}}); got != nil {
		t.Errorf("text-only workflow → %v, want nil", got)
	}
}

// The run form needs the declared type to know a file picker from a text box, so difyInputsJSON
// carries it through verbatim.
func TestDifyInputsJSONCarriesType(t *testing.T) {
	t.Parallel()
	cfg, _ := json.Marshal(difyTargetConfig{BaseURL: "https://dify.example/v1", APIKey: "k", Inputs: []dify.Input{
		{Variable: "symbol", Label: "代码", Type: "text-input", Required: true},
		{Variable: "docs", Label: "附件", Type: dify.InputFileList},
	}})
	got := difyInputsJSON(string(cfg))
	if len(got) != 2 {
		t.Fatalf("inputs = %v", got)
	}
	if got[0]["type"] != "text-input" || got[1]["type"] != dify.InputFileList {
		t.Fatalf("types = %v / %v", got[0]["type"], got[1]["type"])
	}
	if got[1]["key"] != "docs" || got[1]["label"] != "附件" {
		t.Errorf("input = %v", got[1])
	}
}

// An optional select left unchosen arrives as an empty cell. Dify validates a select against
// its options and rejects "", while an absent key is simply unset — so the key must be
// omitted. A text input keeps its empty string: that is a valid value the workflow may
// already depend on.
func TestDifyProviderOmitsEmptySelectInput(t *testing.T) {
	t.Parallel()
	gotInputs := make(chan map[string]any, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		in, _ := body["inputs"].(map[string]any)
		gotInputs <- in
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"event":"workflow_finished","task_id":"t","workflow_run_id":"r","data":{"status":"succeeded"}}`+"\n\n")
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(difyTargetConfig{BaseURL: srv.URL, APIKey: "k", Inputs: []dify.Input{
		{Variable: "symbol", Type: "text-input", Required: true},
		{Variable: "report_date", Type: "text-input"},
		{Variable: "re_run", Type: dify.InputSelect, Options: []string{"true", "false"}},
	}})
	prov, err := buildDifyProvider(string(cfg), "u", false, 0, 0, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := prov.Run(context.Background(), map[string]string{"symbol": "688535", "report_date": "", "re_run": ""}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	in := <-gotInputs
	if _, sent := in["re_run"]; sent {
		t.Errorf("an unchosen select was sent as %#v; it must be omitted", in["re_run"])
	}
	if v, sent := in["report_date"]; !sent || v != "" {
		t.Errorf("report_date = %#v (sent=%v), want the empty string kept", v, sent)
	}
	if in["symbol"] != "688535" {
		t.Errorf("symbol = %#v", in["symbol"])
	}

	if _, err := prov.Run(context.Background(), map[string]string{"symbol": "688535", "re_run": "true"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if in := <-gotInputs; in["re_run"] != "true" {
		t.Errorf("a chosen select was sent as %#v, want \"true\"", in["re_run"])
	}
}

// A run Dify refuses at input validation answers with an error frame that carries a run id
// for a run it never stored. In poll mode that must end as Failed with Dify's own reason,
// without polling a run that does not exist and reporting it as untracked.
func TestDifyProviderPollModeSurfacesValidationError(t *testing.T) {
	t.Parallel()
	var gets int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/workflows/run" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"event":"error","task_id":"t","workflow_run_id":"run-ghost","message":"re_run in input form must be one of the following","status":400}`+"\n\n")
			return
		}
		atomic.AddInt32(&gets, 1)
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"code":"not_found","message":"Workflow run not found."}`)
	}))
	defer srv.Close()

	p := difyProvider{c: dify.New(srv.URL, "k", srv.Client()), user: "u", poll: true, reconcilePoll: time.Millisecond, reconcileTimeout: 5 * time.Second}
	res, err := p.Run(context.Background(), map[string]string{"symbol": "1"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != batch.Failed || !strings.Contains(res.Detail, "must be one of the following") {
		t.Fatalf("res = %+v, want Failed with Dify's validation message", res)
	}
	if n := atomic.LoadInt32(&gets); n != 0 {
		t.Errorf("polled a run that never existed %d times, want 0", n)
	}
}
