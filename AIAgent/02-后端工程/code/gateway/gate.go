package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var errDraining = errors.New("draining")
var errUnauthorized = errors.New("unauthorized")

type Identity struct {
	TenantID string
	UserID   string
	Roles    []string
}

type AgentCfg struct {
	Writes    bool
	MultiStep bool
	HighRisk  bool
}

type Gateway struct {
	mu            sync.Mutex
	tokens        map[string]Identity
	script        Script
	store         *Mem
	marks         *Marks
	lexicon       *lexicon
	accepting     atomic.Bool
	ready         atomic.Bool
	queueOpenFn   func() bool
	maxBody       int64
	local         *LocalBucket
	agents        map[string]AgentCfg
	degraded      string
	policy        func(context.Context, AgentCfg) error
	policyTimeout time.Duration
	policyCalls   atomic.Int32
	upstream      func(context.Context, []byte) error
	modelFn       func(ep *Endpoint, probe bool, body string) modelResult
	endpoints     []*Endpoint
	budget        *Budget
	now           func() time.Time
	probeBody     string
	modelCalls    atomic.Int32
	toolCalls     atomic.Int32
	drainCtx      context.Context
	drainCancel   context.CancelCauseFunc
	cancelMark    time.Duration
	traceCode     string
	progressHits  atomic.Int32
}

func New() *Gateway {
	g := &Gateway{
		tokens:        map[string]Identity{},
		script:        allowAll{},
		store:         NewMem(),
		marks:         NewMarks(),
		lexicon:       &lexicon{},
		agents:        map[string]AgentCfg{},
		maxBody:       1 << 20,
		local:         &LocalBucket{n: map[string]int{}, limit: 100},
		degraded:      "策略暂不可用，本次没有调用模型",
		policyTimeout: time.Second,
		now:           time.Now,
		probeBody:     "probe-ping",
		queueOpenFn:   func() bool { return true },
		cancelMark:    time.Second,
	}
	g.lexicon.store(map[string]struct{}{})
	g.accepting.Store(true)
	g.ready.Store(true)
	ctx, cancel := context.WithCancelCause(context.Background())
	g.drainCtx = ctx
	g.drainCancel = cancel
	g.budget = &Budget{}
	g.budget.left.Store(1)
	return g
}

type lexicon struct {
	words atomic.Value
}

func (l *lexicon) hit(text string) bool {
	words, _ := l.words.Load().(map[string]struct{})
	for w := range words {
		if w != "" && strings.Contains(text, w) {
			return true
		}
	}
	return false
}

func (l *lexicon) store(next map[string]struct{}) {
	l.words.Store(next)
}

func (g *Gateway) postTask(w http.ResponseWriter, r *http.Request) {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		writeStatus(w, http.StatusUnsupportedMediaType)
		return
	}
	raw, err := readBody(w, r, g.maxBody)
	if err != nil {
		writeStatus(w, http.StatusRequestEntityTooLarge)
		return
	}
	id, err := g.verify(r)
	if err != nil {
		_ = writeCode(w, "unauthorized")
		return
	}
	payload, err := decodeObject(raw)
	if err != nil {
		writeStatus(w, http.StatusBadRequest)
		return
	}
	applyIdentity(id, payload)
	name, _ := payload["agent"].(string)
	if code := g.admitRate(r.Context(), id, g.highRisk(name)); code != "" {
		_ = writeCode(w, code)
		return
	}
	if g.lexicon.hit(textOf(payload)) {
		_ = writeCode(w, "blocked_lexicon")
		return
	}
	if r.Header.Get("X-Mode") == "async" {
		g.asyncTask(w, r, id, payload)
		return
	}
	g.syncTask(w, r, name, raw)
}

func (g *Gateway) asyncTask(w http.ResponseWriter, r *http.Request, id Identity, payload map[string]any) {
	if r.Header.Get("Idempotency-Key") == "" {
		writeStatus(w, http.StatusBadRequest)
		return
	}
	code, status := g.admitNew(r.Context(), id)
	if status != 0 {
		if code != "" {
			_ = writeCode(w, code)
		} else {
			writeStatus(w, status)
		}
		return
	}
	tid, err := Enqueue(r.Context(), g.store, id.TenantID, r.Header.Get("Idempotency-Key"), payload)
	if err != nil {
		writeStatus(w, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"task_id": tid})
}

func (g *Gateway) syncTask(w http.ResponseWriter, r *http.Request, name string, raw []byte) {
	agent, ok := g.agents[name]
	failClosed := !ok || agent.Writes
	code, body, forward := g.syncPolicy(r.Context(), agent, failClosed)
	if code != "" {
		g.mu.Lock()
		g.traceCode = code
		g.mu.Unlock()
		if failClosed {
			_ = writeCode(w, code)
			return
		}
		w.Header().Set("X-Trace-Code", code)
		_, _ = io.WriteString(w, body)
		return
	}
	if forward && g.upstream != nil {
		_ = g.upstream(r.Context(), raw)
	}
}

func (g *Gateway) syncPolicy(ctx context.Context, agent AgentCfg, failClosed bool) (string, string, bool) {
	g.policyCalls.Add(1)
	pctx, cancel := context.WithTimeout(ctx, g.policyTimeout)
	defer cancel()
	var err error
	if g.policy != nil {
		err = g.policy(pctx, agent)
	}
	if err == nil {
		return "", "", true
	}
	if failClosed || agent.Writes {
		return "policy_unavailable", "", false
	}
	return "policy_unavailable", g.degraded, false
}

func (g *Gateway) highRisk(name string) bool {
	agent, ok := g.agents[name]
	if !ok {
		return true
	}
	return agent.Writes || agent.HighRisk
}

func (g *Gateway) admitRate(ctx context.Context, id Identity, highRisk bool) string {
	ok, err := g.script.Allow(rateKey("req", id.TenantID, id.UserID), 0, 0)
	if err == nil {
		if ok {
			return ""
		}
		return "rate_limited"
	}
	if highRisk || !g.local.allow(id.UserID) {
		return "rate_limited"
	}
	return ""
}

func (g *Gateway) admitNew(ctx context.Context, id Identity) (string, int) {
	if !g.accepting.Load() {
		return "", http.StatusServiceUnavailable
	}
	if g.queueOpenFn != nil && !g.queueOpenFn() {
		return "rate_limited", http.StatusTooManyRequests
	}
	return "", 0
}

func (g *Gateway) verify(r *http.Request) (Identity, error) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, ok := g.tokens[tok]
	if !ok || tok == "" {
		return Identity{}, errUnauthorized
	}
	return id, nil
}

func applyIdentity(id Identity, payload map[string]any) {
	payload["tenant_id"] = id.TenantID
	payload["user_id"] = id.UserID
	payload["roles"] = id.Roles
}

func (g *Gateway) getTask(w http.ResponseWriter, r *http.Request, id Identity) {
	if _, err := g.ownTask(r, id); err != nil {
		_ = writeCode(w, "task_not_found")
	}
}

func (g *Gateway) ownTask(r *http.Request, id Identity) (string, error) {
	taskID := r.PathValue("task_id")
	row, err := g.store.Get(r.Context(), taskID)
	if err != nil || row.TenantID != id.TenantID {
		return "", errNotFound
	}
	return taskID, nil
}

func (g *Gateway) Cancel(ctx context.Context, id Identity, taskID string) (string, error) {
	row, err := g.store.Get(ctx, taskID)
	if err != nil || row.TenantID != id.TenantID {
		return "task_not_found", errNotFound
	}
	status := row.Status
	if err := g.markCancel(ctx, taskID); err != nil {
		return "", err
	}
	again, err := g.store.Get(context.Background(), taskID)
	if err != nil {
		return "", err
	}
	if again.Status != status {
		return "", errors.New("status changed")
	}
	return "", nil
}

func (g *Gateway) markCancel(reqCtx context.Context, taskID string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), g.cancelMark)
	defer cancel()
	return g.marks.Set(ctx, "task:"+taskID+":cancel", "1")
}

func (g *Gateway) syncCall(ctx context.Context, trace string, body []byte) error {
	if g.upstream == nil {
		return ctx.Err()
	}
	return g.upstream(ctx, body)
}

func (g *Gateway) progress(w http.ResponseWriter, r *http.Request) {
	g.progressHits.Add(1)
	<-r.Context().Done()
}

func readBody(w http.ResponseWriter, r *http.Request, max int64) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, max)
	return io.ReadAll(r.Body)
}

func decodeObject(raw []byte) (map[string]any, error) {
	var payload map[string]any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(&payload); err != nil {
		return nil, err
	}
	if payload == nil {
		return nil, errors.New("empty")
	}
	return payload, nil
}

func textOf(payload map[string]any) string {
	var b strings.Builder
	for _, v := range payload {
		if s, ok := v.(string); ok {
			b.WriteString(s)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func forkAsync(longEntry bool, agent AgentCfg, explicit bool) bool {
	return longEntry || agent.Writes || agent.MultiStep || explicit
}

func bindDrain(reqCtx, drainCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(reqCtx)
	stop := context.AfterFunc(drainCtx, func() { cancel(errDraining) })
	return ctx, func() {
		stop()
		cancel(context.Canceled)
	}
}

func (g *Gateway) Drain(srv *http.Server, waitForLB func(), drainFor, hardFor time.Duration) error {
	g.ready.Store(false)
	waitForLB()
	g.accepting.Store(false)
	soft, cancelSoft := context.WithTimeout(context.Background(), drainFor)
	defer cancelSoft()
	stop := context.AfterFunc(soft, func() { g.drainCancel(errDraining) })
	defer stop()
	hard, cancelHard := context.WithTimeout(context.Background(), hardFor)
	defer cancelHard()
	if err := srv.Shutdown(hard); err != nil {
		_ = srv.Close()
		return err
	}
	return nil
}

func logLine(trace, tenant, code string) {
	slog.Info("gateway", "trace", trace, "tenant", tenant, "code", code)
}

type Marks struct {
	mu      sync.Mutex
	keys    map[string]string
	lastErr error
}

func NewMarks() *Marks {
	return &Marks{keys: map[string]string{}}
}

func (m *Marks) Set(ctx context.Context, key, val string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastErr = ctx.Err()
	if err := ctx.Err(); err != nil {
		return err
	}
	m.keys[key] = val
	return nil
}

func (m *Marks) Has(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.keys[key]
	return ok
}

func (m *Marks) LastErr() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastErr
}
