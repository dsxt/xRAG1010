package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newGate(t *testing.T) *Gateway {
	t.Helper()
	g := New()
	g.tokens["good"] = Identity{TenantID: "tenant-a", UserID: "user-a", Roles: []string{"tech"}}
	return g
}

func (g *Gateway) post(body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/tasks", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer good")
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		if k == "Authorization" && v == "" {
			req.Header.Del("Authorization")
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	g.postTask(rec, req)
	return rec
}

func TestMissingOrBadToken(t *testing.T) {
	g := newGate(t)
	body := `{"tenant_id":"forged","agent":"job"}`
	for _, tok := range []string{"", "expired", "badsig"} {
		rec := g.post(body, map[string]string{"Authorization": "Bearer " + tok})
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "unauthorized") {
			t.Fatalf("%q -> %d %s", tok, rec.Code, rec.Body.String())
		}
	}
	if g.store.Len() != 0 {
		t.Fatal("forged tenant created a row")
	}
	payload := map[string]any{"tenant_id": "forged"}
	applyIdentity(g.tokens["good"], payload)
	if payload["tenant_id"] != "tenant-a" {
		t.Fatalf("body tenant took effect: %v", payload["tenant_id"])
	}
}

func TestBodyJSONAndFileRejected(t *testing.T) {
	g := newGate(t)
	g.maxBody = 8
	g.upstream = func(context.Context, []byte) error {
		t.Fatal("orchestrator called")
		return nil
	}
	tooBig := g.post(`{"text":"0123456789"}`, nil)
	if tooBig.Code != http.StatusRequestEntityTooLarge || strings.Contains(tooBig.Body.String(), "error") {
		t.Fatalf("body %d %s", tooBig.Code, tooBig.Body.String())
	}
	badJSON := g.post(`{`, nil)
	if badJSON.Code != http.StatusBadRequest || strings.Contains(badJSON.Body.String(), "error") {
		t.Fatalf("json %d %s", badJSON.Code, badJSON.Body.String())
	}
	file := g.post(`{}`, map[string]string{"Content-Type": "application/octet-stream"})
	if file.Code != http.StatusUnsupportedMediaType || strings.Contains(file.Body.String(), "error") {
		t.Fatalf("file %d %s", file.Code, file.Body.String())
	}
}

func TestMissingIdempotencyKey(t *testing.T) {
	g := newGate(t)
	rec := g.post(`{"agent":"job"}`, map[string]string{"X-Mode": "async"})
	if rec.Code == http.StatusUnauthorized {
		t.Fatal("borrowed unauthorized")
	}
	if strings.Contains(rec.Body.String(), "unauthorized") || strings.Contains(rec.Body.String(), "task_not_found") || strings.Contains(rec.Body.String(), "error") {
		t.Fatalf("body %s", rec.Body.String())
	}
	if g.store.Len() != 0 || g.store.XAddCount() != 0 {
		t.Fatal("row or xadd created")
	}
}

func TestLexiconHit(t *testing.T) {
	g := newGate(t)
	g.lexicon.store(map[string]struct{}{"banned-word": {}})
	rec := g.post(`{"text":"see banned-word"}`, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "blocked_lexicon") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if g.store.Len() != 0 || g.modelCalls.Load() != 0 {
		t.Fatal("lexicon hit created work")
	}
}

func TestOverQuota(t *testing.T) {
	if !strings.Contains(TokenScript, "redis.call('TIME')") {
		t.Fatal("script does not read Redis TIME")
	}
	if strings.Contains(TokenScript, "ARGV[1]") && strings.Contains(TokenScript, "local now = tonumber(ARGV[1])") {
		t.Fatal("script still takes client now")
	}
	left := &LocalBucket{limit: 1, n: map[string]int{}}
	right := &LocalBucket{limit: 1, n: map[string]int{}}
	if !left.allow("u") || !right.allow("u") {
		t.Fatal("local buckets were shared")
	}
	shared := NewRedisBucket(func() time.Time { return time.Unix(0, 0) }, 0, 1)
	ok1, err := shared.Allow("rl:req:t:u", 0, 0)
	ok2, err2 := shared.Allow("rl:req:t:u", 0, 0)
	if err != nil || err2 != nil || !ok1 || ok2 {
		t.Fatalf("shared key ok=%v %v err=%v %v", ok1, ok2, err, err2)
	}
	clock := time.Unix(1_700_000_000, 0)
	timed := NewRedisBucket(func() time.Time { return clock }, 1, 1)
	if ok, _ := timed.Allow("k", 1, 1); !ok {
		t.Fatal("first token")
	}
	client := clock.Add(time.Hour)
	_ = client
	if ok, _ := timed.Allow("k", 1, 1); ok {
		t.Fatal("refilled without Redis time moving")
	}
	clock = clock.Add(2 * time.Second)
	if ok, _ := timed.Allow("k", 1, 1); !ok {
		t.Fatal("Redis time did not refill")
	}

	g := newGate(t)
	bucket := NewRedisBucket(func() time.Time { return time.Unix(0, 0) }, 0, 1)
	g.script = bucket
	if _, err := bucket.Allow(rateKey("req", "tenant-a", "user-a"), 0, 0); err != nil {
		t.Fatal(err)
	}
	rec := g.post(`{"agent":"job"}`, map[string]string{"X-Mode": "async", "Idempotency-Key": "k"})
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "rate_limited") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if g.store.Len() != 0 {
		t.Fatal("over quota created a row")
	}
}

func TestRedisDownOnWrite(t *testing.T) {
	g := newGate(t)
	g.agents["writer"] = AgentCfg{Writes: true}
	bucket := NewRedisBucket(time.Now, 1, 1)
	bucket.SetFail(true)
	g.script = bucket
	g.upstream = func(context.Context, []byte) error {
		t.Fatal("forwarded")
		return nil
	}
	rec := g.post(`{"agent":"writer"}`, map[string]string{"X-Mode": "async", "Idempotency-Key": "k"})
	if !strings.Contains(rec.Body.String(), "rate_limited") || g.store.Len() != 0 || g.store.XAddCount() != 0 {
		t.Fatalf("%d %s rows=%d", rec.Code, rec.Body.String(), g.store.Len())
	}
}

func TestRedisDownOnRead(t *testing.T) {
	g := newGate(t)
	g.agents["reader"] = AgentCfg{}
	g.local.limit = 1
	bucket := NewRedisBucket(time.Now, 1, 1)
	bucket.SetFail(true)
	g.script = bucket
	allowed := 0
	for i := 0; i < 5; i++ {
		rec := g.post(`{"agent":"reader"}`, nil)
		if rec.Code == http.StatusTooManyRequests {
			if !strings.Contains(rec.Body.String(), "rate_limited") {
				t.Fatalf("body %s", rec.Body.String())
			}
			continue
		}
		allowed++
	}
	if allowed != 1 {
		t.Fatalf("allowed %d, want the conservative limit and no unlimited pass", allowed)
	}
}

func TestSyncClientDisconnect(t *testing.T) {
	g := newGate(t)
	g.upstream = func(ctx context.Context, body []byte) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := g.syncCall(ctx, "trace-9", []byte("x"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if g.marks.Has("task:trace-9:cancel") || g.store.XAddCount() != 0 {
		t.Fatal("disconnect wrote a cancel mark or a queue message")
	}
}

func TestProgressDisconnect(t *testing.T) {
	g := newGate(t)
	id, err := Enqueue(context.Background(), g.store, "tenant-a", "k", map[string]any{"q": "a"})
	if err != nil {
		t.Fatal(err)
	}
	g.store.SetStatus(id, "running")
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/progress", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		g.progress(rec, req)
		close(done)
	}()
	waitUntil(t, func() bool { return g.progressHits.Load() == 1 })
	cancel()
	<-done
	row, err := g.store.Get(context.Background(), id)
	if err != nil || row.Status != "running" || g.marks.Has("task:"+id+":cancel") {
		t.Fatalf("status %s err %v", row.Status, err)
	}
}

func TestExplicitCancelSameTenant(t *testing.T) {
	g := newGate(t)
	id, err := Enqueue(context.Background(), g.store, "tenant-a", "k", map[string]any{"q": "a"})
	if err != nil {
		t.Fatal(err)
	}
	g.store.SetStatus(id, "running")
	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()
	code, err := g.Cancel(reqCtx, Identity{TenantID: "tenant-a"}, id)
	if err != nil || code != "" {
		t.Fatalf("code %s err %v", code, err)
	}
	row, _ := g.store.Get(context.Background(), id)
	if row.Status != "running" || !g.marks.Has("task:"+id+":cancel") || g.marks.LastErr() != nil {
		t.Fatalf("status %s mark %v ctx %v", row.Status, g.marks.Has("task:"+id+":cancel"), g.marks.LastErr())
	}
}

func TestExplicitCancelOtherTenant(t *testing.T) {
	g := newGate(t)
	id, err := Enqueue(context.Background(), g.store, "tenant-a", "k", map[string]any{"q": "a"})
	if err != nil {
		t.Fatal(err)
	}
	code, err := g.Cancel(context.Background(), Identity{TenantID: "tenant-b"}, id)
	if code != "task_not_found" || !errors.Is(err, errNotFound) || g.marks.Has("task:"+id+":cancel") {
		t.Fatalf("code %s err %v", code, err)
	}
}

func TestGetOtherTenantTask(t *testing.T) {
	g := newGate(t)
	id, err := Enqueue(context.Background(), g.store, "tenant-a", "k", map[string]any{"q": "a"})
	if err != nil {
		t.Fatal(err)
	}
	before := g.store.Len()
	req := httptest.NewRequest(http.MethodGet, "/v1/agent/tasks/"+id, nil)
	req.SetPathValue("task_id", id)
	rec := httptest.NewRecorder()
	g.getTask(rec, req, Identity{TenantID: "tenant-b"})
	if !strings.Contains(rec.Body.String(), "task_not_found") || g.store.Len() != before {
		t.Fatalf("%s rows %d", rec.Body.String(), g.store.Len())
	}
}

func TestContentFilterNoFailover(t *testing.T) {
	g := newGate(t)
	g.endpoints = []*Endpoint{{threshold: 3, coolDown: time.Second}, {threshold: 3, coolDown: time.Second}}
	g.modelFn = func(ep *Endpoint, probe bool, body string) modelResult {
		return modelResult{status: 200, vendor: "content_filter"}
	}
	if got := g.complete(context.Background(), "user", false); got != "content_blocked" {
		t.Fatal(got)
	}
	if g.modelCalls.Load() != 1 || g.endpoints[0].fails.Load() != 0 || g.endpoints[1].fails.Load() != 0 {
		t.Fatalf("calls %d fails %d %d", g.modelCalls.Load(), g.endpoints[0].fails.Load(), g.endpoints[1].fails.Load())
	}
}

func TestHalfOpenProbeContentFilter(t *testing.T) {
	g := newGate(t)
	ep := &Endpoint{threshold: 3, coolDown: time.Minute}
	ep.fails.Store(3)
	until := uint64(time.Now().Add(-time.Second).UnixMilli())
	ep.openUntil.Store(until)
	var sawProbe bool
	var sawBody string
	g.modelFn = func(ep *Endpoint, probe bool, body string) modelResult {
		sawProbe = probe
		sawBody = body
		return modelResult{status: 200, finish: "content_filter"}
	}
	if !g.probe(ep, time.Now()) {
		t.Fatal("probe was not sent")
	}
	if !sawProbe || sawBody != g.probeBody || sawBody == "delete-the-row" {
		t.Fatalf("probe %v body %q", sawProbe, sawBody)
	}
	if ep.probeOut.Load() || ep.openUntil.Load() != until || ep.fails.Load() != 3 {
		t.Fatalf("probeOut %v until %d fails %d", ep.probeOut.Load(), ep.openUntil.Load(), ep.fails.Load())
	}
}

func TestOpenCircuitRejectsUser(t *testing.T) {
	g := newGate(t)
	ep := &Endpoint{threshold: 2, coolDown: time.Minute}
	ep.openUntil.Store(uint64(time.Now().Add(time.Minute).UnixMilli()))
	g.endpoints = []*Endpoint{ep}
	g.modelFn = func(ep *Endpoint, probe bool, body string) modelResult {
		t.Fatal("user request was sent, probe=" + body)
		return modelResult{}
	}
	if got := g.complete(context.Background(), "delete-the-row", false); got != "model_unavailable" {
		t.Fatal(got)
	}
	if ep.probeOut.Load() || g.modelCalls.Load() != 0 {
		t.Fatal("user request occupied the probe")
	}
}

func TestNoSwitchAfterFlush(t *testing.T) {
	g := newGate(t)
	g.endpoints = []*Endpoint{{threshold: 5, coolDown: time.Second}, {threshold: 5, coolDown: time.Second}}
	g.modelFn = func(ep *Endpoint, probe bool, body string) modelResult {
		return modelResult{status: 500}
	}
	if got := g.complete(context.Background(), "user", true); got != "model_unavailable" {
		t.Fatal(got)
	}
	if g.modelCalls.Load() != 1 || tryNext(true, ClassSwitch, g.budget) {
		t.Fatalf("calls %d", g.modelCalls.Load())
	}
}

func TestCanceledDoesNotTripBreaker(t *testing.T) {
	g := newGate(t)
	g.endpoints = []*Endpoint{{threshold: 1, coolDown: time.Second}, {threshold: 1, coolDown: time.Second}}
	g.modelFn = func(ep *Endpoint, probe bool, body string) modelResult {
		t.Fatal("switched or called model")
		return modelResult{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = g.complete(ctx, "user", false)
	if g.endpoints[0].fails.Load() != 0 || g.endpoints[1].fails.Load() != 0 || tryNext(false, ClassCanceled, g.budget) {
		t.Fatalf("fails %d", g.endpoints[0].fails.Load())
	}
}

func TestIdempotentQueuedReadds(t *testing.T) {
	g := newGate(t)
	payload := map[string]any{"q": "a"}
	first, err := Enqueue(context.Background(), g.store, "tenant-a", "k", payload)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Enqueue(context.Background(), g.store, "tenant-a", "k", payload)
	if err != nil || first != second || g.store.XAddCount() != 2 || g.store.Len() != 1 {
		t.Fatalf("id %s %s xadd %d", first, second, g.store.XAddCount())
	}
}

func TestIdempotentSucceededNoAdd(t *testing.T) {
	g := newGate(t)
	payload := map[string]any{"q": "a"}
	id, err := Enqueue(context.Background(), g.store, "tenant-a", "k", payload)
	if err != nil {
		t.Fatal(err)
	}
	g.store.SetStatus(id, "succeeded")
	again, err := Enqueue(context.Background(), g.store, "tenant-a", "k", payload)
	row, _ := g.store.Get(context.Background(), id)
	if err != nil || again != id || row.Status != "succeeded" || g.store.XAddCount() != 1 {
		t.Fatalf("status %s xadd %d", row.Status, g.store.XAddCount())
	}
}

func TestIdempotentPayloadConflict(t *testing.T) {
	g := newGate(t)
	id, err := Enqueue(context.Background(), g.store, "tenant-a", "k", map[string]any{"q": "old"})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := g.store.Get(context.Background(), id)
	again, err := Enqueue(context.Background(), g.store, "tenant-a", "k", map[string]any{"q": "new"})
	after, _ := g.store.Get(context.Background(), id)
	if err != nil || again != id || g.store.XAddCount() != 1 || !bytes.Equal(before.Payload, after.Payload) {
		t.Fatal("payload changed or xadd happened")
	}
	if len(g.store.Audits()) != 1 {
		t.Fatal("conflict was not audited")
	}
}

func TestIdempotentOtherTenant(t *testing.T) {
	g := newGate(t)
	a, err := Enqueue(context.Background(), g.store, "tenant-a", "k", map[string]any{"q": "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Enqueue(context.Background(), g.store, "tenant-b", "k", map[string]any{"q": "a"})
	if err != nil || a == b || g.store.Len() != 2 {
		t.Fatalf("%s %s", a, b)
	}
}

func TestQueueAdmission(t *testing.T) {
	g := newGate(t)
	id, err := Enqueue(context.Background(), g.store, "tenant-a", "old", map[string]any{"q": "a"})
	if err != nil {
		t.Fatal(err)
	}
	g.queueOpenFn = func() bool { return false }
	rec := g.post(`{"agent":"job"}`, map[string]string{"X-Mode": "async", "Idempotency-Key": "new"})
	row, _ := g.store.Get(context.Background(), id)
	if !strings.Contains(rec.Body.String(), "rate_limited") || g.store.Len() != 1 || row.Status != "queued" {
		t.Fatalf("%s rows %d status %s", rec.Body.String(), g.store.Len(), row.Status)
	}
}

func TestPolicyTimeoutOnWrite(t *testing.T) {
	g := newGate(t)
	g.policy = func(context.Context, AgentCfg) error { return context.DeadlineExceeded }
	code, _, forward := g.syncPolicy(context.Background(), AgentCfg{Writes: true}, true)
	if code != "policy_unavailable" || forward || g.toolCalls.Load() != 0 || g.modelCalls.Load() != 0 {
		t.Fatalf("code %s forward %v", code, forward)
	}
}

func TestPolicyTimeoutOnRead(t *testing.T) {
	g := newGate(t)
	g.policy = func(context.Context, AgentCfg) error { return context.DeadlineExceeded }
	code, body, forward := g.syncPolicy(context.Background(), AgentCfg{}, false)
	if code != "policy_unavailable" || forward || body != g.degraded || g.modelCalls.Load() != 0 {
		t.Fatalf("code %s body %q", code, body)
	}
}

func TestAsyncEnqueueResponse(t *testing.T) {
	g := newGate(t)
	g.policy = func(context.Context, AgentCfg) error {
		t.Fatal("policy ran during enqueue")
		return nil
	}
	rec := g.post(`{"agent":"job","q":"a"}`, map[string]string{"X-Mode": "async", "Idempotency-Key": "k"})
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 || body["task_id"] == "" {
		t.Fatalf("body %s", rec.Body.String())
	}
	if g.policyCalls.Load() != 0 {
		t.Fatal("policy allow was recorded")
	}
	for _, item := range g.store.Audits() {
		if strings.Contains(item, "policy_allow") {
			t.Fatal(item)
		}
	}
}

func TestDrainOrder(t *testing.T) {
	g := newGate(t)
	g.ready.Store(true)
	g.accepting.Store(true)
	var flushed atomic.Int32
	var sawDrain atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := bindDrain(r.Context(), g.drainCtx)
		defer cancel()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		flushed.Add(1)
		<-ctx.Done()
		if context.Cause(ctx) == errDraining {
			sawDrain.Store(true)
		}
	}))
	defer srv.Close()
	go func() {
		res, err := http.Get(srv.URL)
		if err == nil {
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
		}
	}()
	waitUntil(t, func() bool { return flushed.Load() >= 1 })
	var duringReady, duringAccept bool
	errc := make(chan error, 1)
	go func() {
		errc <- g.Drain(srv.Config, func() {
			duringReady = g.ready.Load()
			duringAccept = g.accepting.Load()
		}, 40*time.Millisecond, 2*time.Second)
	}()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("drain hung")
	}
	if duringReady || !duringAccept {
		t.Fatalf("during LB ready=%v accepting=%v", duringReady, duringAccept)
	}
	if g.accepting.Load() || flushed.Load() < 1 || !sawDrain.Load() {
		t.Fatalf("accepting %v flush %d drain %v", g.accepting.Load(), flushed.Load(), sawDrain.Load())
	}
	if g.marks.Has("task:any:cancel") {
		t.Fatal("drain wrote a cancel mark")
	}
	code, status := g.admitNew(context.Background(), Identity{})
	if status != http.StatusServiceUnavailable || code != "" || g.store.Len() != 0 {
		t.Fatalf("insert after drain code %s status %d", code, status)
	}
}

func TestWriteCodeRejectsUnknown(t *testing.T) {
	rec := httptest.NewRecorder()
	err := writeCode(rec, "timed_out")
	if err == nil || strings.Contains(rec.Body.String(), "timed_out") {
		t.Fatalf("err %v body %s", err, rec.Body.String())
	}
}

func TestRateLimitMapRace(t *testing.T) {
	local := &LocalBucket{limit: 1000, n: map[string]int{}}
	shared := NewRedisBucket(time.Now, 1000, 1000)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				local.allow("u")
				_, _ = shared.Allow("rl:req:t:u", 1000, 1000)
			}
		}()
	}
	wg.Wait()
}

func TestBreakerCountRace(t *testing.T) {
	ep := &Endpoint{threshold: 1000, coolDown: time.Millisecond}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = ep.AdmitUser()
				_ = ep.TryProbe(time.Now())
				ep.Finish(ClassSwitch, time.Now())
				ep.Finish(ClassSafety, time.Now())
			}
		}()
	}
	wg.Wait()
}

func TestStructuredLog(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	logLine("t1", "ten", "rate_limited")
	if !strings.Contains(buf.String(), `"trace":"t1"`) || !strings.Contains(buf.String(), `"tenant":"ten"`) {
		t.Fatal(buf.String())
	}
}

func TestPublicCodesMatch(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", "..", "..", "04-Agent架构"))
	ledger := mustRead(t, filepath.Join(root, "16-口径总表.md"))
	skeleton := mustRead(t, filepath.Join(root, "code", "language-skeletons.md"))
	fromLedger := codesInSection(ledger, "## 3.", "## 4.")
	fromSkeleton := goConstStrings(skeleton, "### 6.11")
	got := map[string]struct{}{}
	for _, code := range PublicCodes {
		got[code] = struct{}{}
	}
	if len(got) != 12 || !sameSet(got, fromLedger) || !sameSet(got, fromSkeleton) {
		t.Fatalf("public %d ledger %v skeleton %v", len(got), fromLedger, fromSkeleton)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func codesInSection(text, start, end string) map[string]struct{} {
	i := strings.Index(text, start)
	j := strings.Index(text[i+len(start):], end)
	section := text[i : i+len(start)+j]
	set := map[string]struct{}{}
	for _, line := range strings.Split(section, "\n") {
		if m := regexp.MustCompile("^\\| `([a-z0-9_]+)` \\|").FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			set[m[1]] = struct{}{}
		}
	}
	return set
}

func goConstStrings(text, heading string) map[string]struct{} {
	i := strings.Index(text, heading)
	rest := text[i:]
	constAt := strings.Index(rest, "const (")
	rest = rest[constAt+len("const ("):]
	end := strings.Index(rest, ")")
	block := rest[:end]
	set := map[string]struct{}{}
	for _, m := range regexp.MustCompile(`= "([a-z0-9_]+)"`).FindAllStringSubmatch(block, -1) {
		set[m[1]] = struct{}{}
	}
	return set
}

func sameSet(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timeout")
}
