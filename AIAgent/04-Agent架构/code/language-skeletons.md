# 语言分工骨架

> 口径：2026-12-16。从 `03-语言分工.md` §6 迁出。非生产口径。依赖和版本号是示例，基线见 `02-后端工程/13-版本基线与依据.md`。
> 任务状态的释义在 `16-口径总表.md` §1，迁移在 `01-请求全流程.md` §4.1。错误码释义在 `16` §3。本文件 6.11 的常量必须与那一组相同。

## 6. 代码实战

示例是骨架，依赖用各语言的常规库即可：Go 侧标准库 `net/http`、`context`、`sync/atomic`，外加 `github.com/google/uuid`；Rust 侧 `tokio`、`pyo3`；Python 侧 `pydantic`；TypeScript 侧浏览器或 Node 18+。身份校验在示例里用环境变量中的开发令牌代替 IdP，换上 JWT/OIDC 验签后即可接入真实登录。

### 6.1 Go 接入网关

职责：校验令牌、用令牌覆盖客户端自填身份、全局限流和用户限流、限制请求体、词库拦截、入口策略。入口策略不通过则不转发、不入队。`execution_mode=async` 由 `writeQueued` 返回 `task_id`，短请求才转发给 Python。记录形状见 6.6，由 Python Worker 消费。客户端断开或超时会取消上游请求。

```go
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// 缺幂等键是进程内错误。对外不新造码，HTTP 400，error 字段留空。
var errNoIdempotencyKey = errors.New("missing idempotency key")

type Identity struct {
	TenantID string
	UserID   string
	Roles    []string
}

type bucket struct {
	capacity float64
	tokens   float64
	refill   float64
	last     time.Time
}

func (b *bucket) tryAcquire(now time.Time) bool {
	elapsed := now.Sub(b.last).Seconds()
	b.last = now
	b.tokens += elapsed * b.refill
	if b.tokens > b.capacity {
		b.tokens = b.capacity
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens -= 1
	return true
}

// 单进程演示。多副本要把同一套 key 放到 Redis，否则限流会被实例数放大。
type limiter struct {
	mu       sync.Mutex
	global   bucket
	users    map[string]*bucket
	userCap  float64
	userFill float64
}

func (l *limiter) allow(userID string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.global.tryAcquire(now) {
		return false
	}
	b := l.users[userID]
	if b == nil {
		b = &bucket{capacity: l.userCap, tokens: l.userCap, refill: l.userFill, last: now}
		l.users[userID] = b
	}
	return b.tryAcquire(now)
}

type EntryDecision struct {
	Decision string
	Version  string
}

type PolicyClient interface {
	Entry(ctx context.Context, payload map[string]any) (EntryDecision, error)
}

type Gateway struct {
	Lexicon     map[string]struct{}
	LexiconVer  string
	Limit       *limiter
	MaxBody     int64
	Upstream    string
	Client      *http.Client
	DevToken    string
	Policy      PolicyClient
	Tasks       TaskStore // 与 Enqueue 同包，见下一段入队示例
	ReadDegrade string
}

type gateError struct {
	status int
	code   string
}

func (e *gateError) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.status)
	// code 为空表示这一跳没有 0.2 的对外码，只留 HTTP 状态。
	if e.code == "" {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"error": e.code})
}

func (g *Gateway) admit(r *http.Request) (string, map[string]any, *gateError) {
	// 体长、非法 JSON 没有 0.2 的码。code 留空，请求不进编排。
	if r.ContentLength > g.MaxBody {
		return "", nil, &gateError{http.StatusRequestEntityTooLarge, ""}
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, g.MaxBody+1))
	if err != nil || int64(len(raw)) > g.MaxBody {
		return "", nil, &gateError{http.StatusRequestEntityTooLarge, ""}
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "" || token != g.DevToken {
		return "", nil, &gateError{http.StatusUnauthorized, "unauthorized"}
	}
	// 生产替换为 IdP 公钥验签，并读取过期时间、受众和角色。
	id := Identity{TenantID: "dev-tenant", UserID: "dev-user", Roles: []string{"agent.user"}}
	if !g.Limit.allow(id.UserID, time.Now()) {
		return "", nil, &gateError{http.StatusTooManyRequests, "rate_limited"}
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return "", nil, &gateError{http.StatusBadRequest, ""}
	}
	message, _ := payload["message"].(string)
	folded := strings.ToLower(message)
	for word := range g.Lexicon {
		if strings.Contains(folded, word) {
			return "", nil, &gateError{http.StatusBadRequest, "blocked_lexicon"}
		}
	}
	traceID := r.Header.Get("X-Trace-Id")
	if traceID == "" {
		traceID = uuid.NewString()
	}
	payload["trace_id"] = traceID
	payload["tenant_id"] = id.TenantID
	payload["user_id"] = id.UserID
	payload["roles"] = id.Roles
	delete(payload, "policy")
	delete(payload, "versions")
	payload["versions"] = map[string]any{"lexicon": g.LexiconVer}
	return traceID, payload, nil
}

// 入口只接受 ALLOW / DENY。REQUIRE_APPROVAL 属于工具前拦截，出现在入口视为策略不可用。
func (g *Gateway) admitPolicy(w http.ResponseWriter, r *http.Request, payload map[string]any) bool {
	if g.Policy == nil {
		g.writePolicyDown(w, payload)
		return false
	}
	decision, err := g.Policy.Entry(r.Context(), payload)
	if err != nil || decision.Version == "" {
		g.writePolicyDown(w, payload)
		return false
	}
	switch decision.Decision {
	case "ALLOW":
		payload["policy"] = map[string]string{
			"decision":       "ALLOW",
			"policy_version": decision.Version,
		}
		versions, _ := payload["versions"].(map[string]any)
		versions["policy"] = decision.Version
		return true
	case "DENY":
		(&gateError{http.StatusForbidden, "policy_denied"}).write(w)
		return false
	default:
		g.writePolicyDown(w, payload)
		return false
	}
}

func (g *Gateway) writePolicyDown(w http.ResponseWriter, payload map[string]any) {
	mode, _ := payload["execution_mode"].(string)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	body := map[string]string{"error": "policy_unavailable"}
	if mode != "async" && g.ReadDegrade != "" {
		body["message"] = g.ReadDegrade
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (g *Gateway) RunSync(w http.ResponseWriter, r *http.Request) {
	traceID, payload, gateErr := g.admit(r)
	if gateErr != nil {
		gateErr.write(w)
		return
	}
	if !g.admitPolicy(w, r, payload) {
		return
	}
	mode, _ := payload["execution_mode"].(string)
	if mode == "async" {
		g.writeQueued(w, r, traceID, payload)
		return
	}
	body, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.Upstream+"/v1/agent/run", bytes.NewReader(body))
	if err != nil {
		// 编排连不上没有 0.2 的码。不要写成 model_unavailable。
		(&gateError{http.StatusBadGateway, ""}).write(w)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Trace-Id", traceID)
	if parent := r.Header.Get("traceparent"); parent != "" {
		req.Header.Set("traceparent", parent)
	}
	resp, err := g.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		(&gateError{http.StatusBadGateway, ""}).write(w)
		return
	}
	defer resp.Body.Close()
	copyHeader(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	flushProxy(w, resp.Body)
}

func (g *Gateway) writeQueued(w http.ResponseWriter, r *http.Request, traceID string, payload map[string]any) {
	taskID, err := Enqueue(r.Context(), g.Tasks, r.Header.Get("Idempotency-Key"), payload)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errNoIdempotencyKey) {
			status = http.StatusBadRequest
		}
		(&gateError{status, ""}).write(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Trace-Id", traceID)
	_ = json.NewEncoder(w).Encode(map[string]string{"task_id": taskID})
}

func copyHeader(dst, src http.Header) {
	for k, vv := range src {
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

// SSE 按块写出并 Flush。r.Context() 取消后，上游请求和这次拷贝一起停。
func flushProxy(w http.ResponseWriter, src io.Reader) {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			_, _ = w.Write(buf[:n])
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
```

词库放在可热加载的集合里，按版本发布。语义级有害内容和注入检测仍交给 Python，避免网关里堆业务规则。生产上的令牌桶用 `golang.org/x/time/rate` 或 Redis，算法与上面的桶相同：过了多少时间就补多少令牌，进程内桶只保护本实例。用户桶要有过期清理，避免 `users` 按用户 ID 无限增长。

长任务在 `admit` 和 `admitPolicy` 都通过后，由 `writeQueued` 入队。客户端必须带 `Idempotency-Key`，令牌里必须有租户。缺键时 HTTP 400，`error` 字段留空，不插入任务行。`task_id` 由租户和这个键一起稳定生成，避免跨租户同键撞主键。事实来源是任务表里的一行：没有这行才插入 `queued`，并在同一事务写一条 outbox。已有行的状态保持不变。只有读到的状态仍是 `queued` 才 `XADD`。`XADD` 失败时 outbox 留着，扫尾补发，不把行改成终态。`failed`、`cancelled`、`timed_out`、`handed_off`、`running`、`waiting_tool`、`waiting_approval`、`succeeded` 都只返回原 `task_id`。库失败时 HTTP 502，同样不新造对外码。

```go
import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

type TaskRow struct {
	Status string
}

type TaskStore interface {
	// InsertQueued 对应：
	// 同一事务：
	// INSERT INTO tasks (task_id, tenant_id, status, payload, lease_version)
	// VALUES ($1, $2, 'queued', $3, 0)
	// ON CONFLICT (task_id) DO NOTHING
	// 以及 INSERT INTO task_outbox (task_id, sent) VALUES ($1, false)
	// 未插入时 SELECT status, tenant_id。租户不符视为不存在。不得把已有行改回 queued。
	InsertQueued(ctx context.Context, taskID, tenantID string, payload []byte) (TaskRow, error)
	XAdd(ctx context.Context, stream string, fields map[string]string) error
}

func Enqueue(ctx context.Context, store TaskStore, tenantID, idemKey string, payload map[string]any) (string, error) {
	if idemKey == "" || tenantID == "" {
		return "", errNoIdempotencyKey
	}
	taskID := uuid.NewSHA1(uuid.NameSpaceOID, []byte(tenantID+"\n"+idemKey)).String()
	payload["task_id"] = taskID
	payload["tenant_id"] = tenantID
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	row, err := store.InsertQueued(ctx, taskID, tenantID, raw)
	if err != nil {
		return "", err
	}
	if row.Status != "queued" {
		return taskID, nil
	}
	// XADD 失败时 outbox 仍是未发送。扫尾补发，消费端再用 task_id 和租约去重。
	if err := store.XAdd(ctx, "agent:tasks", map[string]string{"task_id": taskID}); err != nil {
		return "", err
	}
	return taskID, nil
}
```

这段骨架与 6.1 前半同属 `package gateway`。`errors` 已在前段 import。`errNoIdempotencyKey` 也在前段。`uuid.NewSHA1` 来自已引用的 `github.com/google/uuid`。

`RunSync` 在 `admit` 之后调用 `admitPolicy`。`execution_mode=async` 走 `writeQueued`，不转发到编排的同步 URL。策略入口超时短于整次请求。失败时写操作和只读问答都不再往下走：两者的对外码都是 `policy_unavailable`。只读额外带上事先写好的 `ReadDegrade`，不调用模型现编。判定见`01-请求全流程.md`第 6.3 节。入口 `ALLOW` 不等于工具放行。

### 6.2 Go 模型网关：分类、熔断、切换

同一次用户请求里，每个模型最多调用一次。内容拦截和参数错误立刻返回，让上层压缩上下文或修正调用，而不是换一家模型再试。首 token 已经写给接入网关之后，本次流结束，由编排器用新请求决定要不要重试。

```go
package modelgw

import (
	"sync/atomic"
	"time"
)

type CallClass int

const (
	ClassOK CallClass = iota
	ClassSwitch
	ClassBadRequest
	ClassSafetyStop
	ClassContextTooLong
)

// errorCode 是厂商字符串，用来分类，不原样返回给用户。
func Classify(status int, errorCode string) CallClass {
	switch {
	case status >= 200 && status <= 299:
		return ClassOK
	case errorCode == "content_filter":
		return ClassSafetyStop
	case errorCode == "context_length_exceeded":
		return ClassContextTooLong
	case status == 429 || status == 408 || status >= 500 || errorCode == "timeout":
		return ClassSwitch
	default:
		return ClassBadRequest
	}
}

type Endpoint struct {
	Name              string
	consecutiveFails  atomic.Uint32
	openUntilMs       atomic.Uint64
	halfOpenProbe     atomic.Bool
	FailThreshold     uint32
	CoolDown          time.Duration
}

func NewEndpoint(name string) *Endpoint {
	return &Endpoint{Name: name, FailThreshold: 3, CoolDown: 30 * time.Second}
}

// 关闭状态放行；熔断窗口内拒绝；冷却结束后只放一个半开探针。
func (e *Endpoint) Allow(now time.Time) bool {
	until := e.openUntilMs.Load()
	if until == 0 {
		return true
	}
	if uint64(now.UnixMilli()) < until {
		return false
	}
	return e.halfOpenProbe.CompareAndSwap(false, true)
}

func (e *Endpoint) RecordSuccess() {
	e.consecutiveFails.Store(0)
	e.openUntilMs.Store(0)
	e.halfOpenProbe.Store(false)
}

func (e *Endpoint) RecordFailure(now time.Time) {
	fails := e.consecutiveFails.Add(1)
	e.halfOpenProbe.Store(false)
	if fails >= e.FailThreshold {
		e.openUntilMs.Store(uint64(now.Add(e.CoolDown).UnixMilli()))
	}
}

type ModelResponse struct {
	Model     string
	Status    int
	ErrorCode string
	Body      string
}

func CallWithFailover(endpoints []*Endpoint, call func(name string) ModelResponse) (ModelResponse, string) {
	for _, ep := range endpoints {
		now := time.Now()
		if !ep.Allow(now) {
			continue
		}
		result := call(ep.Name)
		switch Classify(result.Status, result.ErrorCode) {
		case ClassOK:
			ep.RecordSuccess()
			return result, ""
		case ClassSwitch:
			ep.RecordFailure(time.Now())
		case ClassSafetyStop:
			ep.halfOpenProbe.Store(false)
			return ModelResponse{}, "content_blocked"
		case ClassContextTooLong:
			ep.halfOpenProbe.Store(false)
			return ModelResponse{}, "context_too_long"
		default:
			ep.halfOpenProbe.Store(false)
			// 400 没有对外码。调用方看 Status，修正这一次补全，不切换。
			return result, ""
		}
	}
	// 熔断全部打开，和调用全部失败，对外都是 model_unavailable。指标分开记。
	return ModelResponse{}, "model_unavailable"
}

func stampModel(payload map[string]any, model string) {
	versions, _ := payload["versions"].(map[string]any)
	if versions == nil {
		versions = map[string]any{}
		payload["versions"] = versions
	}
	versions["model_route"] = model
}
```

`model_unavailable` 时，网关返回事先写好的兜底回答。熔断全部打开和调用全部失败用同一个对外码，指标上分开。编排器看到 `context_too_long` 后压缩证据再调用一次，这一次算进总预算。400 时第二返回值是空字符串，编排器看 `Status` 修正请求，不切换，也不给用户新造一个码。内容拦截、参数错误和超窗会放开半开探针：这些是业务结果，不是端点宕机，不能把这个模型永久留在熔断里。`stampModel` 只记录实际命中的路由，不写任务状态。切换只包补全，不包写工具。

请求次数和 token 配额分开计，用量按租户记在网关。配置热更新只作用于之后进来的请求，正在写的 SSE 继续用旧配置写完。自建推理时才增加第二层实例路由。OpenAPI 包成 MCP 可以挂在网关上做审计和限流，允许或拒绝仍调用这一份策略服务。

### 6.3 Rust 沙箱：只跑注册表里的程序

模型给出的 `tool_id` 先在策略层映射成注册表中的可执行文件路径。这里没有 shell，超时后子进程会被杀掉。

```rust
use tokio::{io::AsyncWriteExt, process::Command, time::{timeout, Duration}};

pub async fn run_registered_tool(binary: &str, stdin_json: &[u8], limit: Duration) -> Result<Vec<u8>, String> {
    let mut child = Command::new(binary)
        .stdin(std::process::Stdio::piped())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped())
        .kill_on_drop(true)
        .spawn()
        .map_err(|err| err.to_string())?;
    if let Some(mut stdin) = child.stdin.take() {
        stdin.write_all(stdin_json).await.map_err(|err| err.to_string())?;
    }
    let output = timeout(limit, child.wait_with_output())
        .await
        .map_err(|_| "tool_timeout".to_string())?
        .map_err(|err| err.to_string())?;
    if output.status.success() {
        Ok(output.stdout)
    } else {
        // tool_timeout / tool_failed 只交给编排。不写任务表，不进 6.11。
        Err("tool_failed".into())
    }
}
```

`tool_timeout` 和 `tool_failed` 是沙箱和编排之间的进程内字符串。编排按`01-请求全流程.md`第 5.4 节决定重试或查幂等键，并选用 `16-口径总表.md` §1 的状态。它们不进入第 6.11 节。stdin 的字段见第 4.1 节。

配套限制放在运行环境里，缺一项就不算隔离：非 root、只读根文件系统、独立临时目录、出网域名白名单、内存上限、CPU 配额、进程数上限。超时只解决「跑太久」，内存或进程数打满时会先拖垮宿主机。调用方不能指定沙箱 ID，服务端把它绑到已认证的用户和线程。把 Docker 套接字挂进网关等于把宿主机根权限交给容器。

没有系统调用的纯计算可以用受限解释器或 WASM。任意命令走容器或微虚机。Firecracker 还要做宿主机加固，并用 jailer 先套上 cgroup 和命名空间，再丢掉多余权限。还没有高风险代码执行时，用带同样限额的独立容器，不单独上 Rust 进程。编排协议不用改。

### 6.4 Rust 热点：L2 归一化（PyO3）

切片和检索策略仍在 Python。对大批向量做归一化时，把纯计算交给 Rust。

```rust
use pyo3::prelude::*;

#[pyfunction]
fn l2_normalize(mut values: Vec<f32>) -> Vec<f32> {
    let norm = values.iter().map(|x| x * x).sum::<f32>().sqrt();
    if norm > 0.0 {
        for value in &mut values {
            *value /= norm;
        }
    }
    values
}

#[pymodule]
fn agent_kernels(module: &Bound<'_, PyModule>) -> PyResult<()> {
    module.add_function(wrap_pyfunction!(l2_normalize, module)?)?;
    Ok(())
}
```

### 6.5 Python 策略层：工具调用前后各拦一次

```python
from enum import Enum
from pydantic import BaseModel, Field


class Decision(str, Enum):
    ALLOW = "ALLOW"
    DENY = "DENY"
    REQUIRE_APPROVAL = "REQUIRE_APPROVAL"
    DEGRADE = "DEGRADE"


class ToolSpec(BaseModel):
    tool_id: str
    risk_level: str  # low | medium | high
    permission_tags: list[str]
    is_idempotent: bool
    is_read_only: bool
    timeout_ms: int
    max_calls_per_session: int
    allowed_params: list[str]
    denied_keywords: list[str]
    max_result_chars: int = 8000


class ToolCall(BaseModel):
    tool_id: str
    arguments: dict = Field(default_factory=dict)
    idempotency_key: str


class PolicyVerdict(BaseModel):
    decision: Decision
    reason: str


def pre_check(spec: ToolSpec, call: ToolCall, user_permissions: set[str], used_times: int) -> PolicyVerdict:
    if not set(spec.permission_tags).issubset(user_permissions):
        return PolicyVerdict(decision=Decision.DENY, reason="missing_permission")
    if used_times >= spec.max_calls_per_session:
        return PolicyVerdict(decision=Decision.DENY, reason="call_budget_exceeded")
    unknown = set(call.arguments) - set(spec.allowed_params)
    if unknown:
        return PolicyVerdict(decision=Decision.DENY, reason="param_not_allowed")
    blob = " ".join(str(v) for v in call.arguments.values()).lower()
    if any(word in blob for word in spec.denied_keywords):
        return PolicyVerdict(decision=Decision.DENY, reason="param_denied_keyword")
    if spec.risk_level == "high":
        return PolicyVerdict(decision=Decision.REQUIRE_APPROVAL, reason="high_risk")
    return PolicyVerdict(decision=Decision.ALLOW, reason="ok")


def post_check(spec: ToolSpec, raw: str) -> str:
    """工具结果视为不可信数据：截断，并标出可疑指令，保留原文供审计。"""
    text = raw[: spec.max_result_chars]
    suspected = any(phrase in text.lower() for phrase in ("ignore previous", "忽略以上指令", "system prompt"))
    flag = " suspected_injection=true" if suspected else ""
    return f"--- BEGIN UNTRUSTED TOOL {spec.tool_id}{flag} ---\n{text}\n--- END UNTRUSTED TOOL {spec.tool_id} ---"
```

注入短语列表只能挡住明显样本。上线时要用分类模型和对抗集，规则版本和词库一起发布。`reason` 留在策略进程里。`deny` 出网关时写成 `policy_denied`。`call_budget_exceeded` 不要写成 `budget_exceeded`。`budget_exceeded` 只留给任务预算耗尽，且状态是 `failed`。

写操作如果超时，编排器用 `idempotency_key` 查询业务状态；确认没有成功，才允许重放。

### 6.6 Python 状态机：模型提议，程序推进

```python
import json
from datetime import datetime, timezone
from enum import Enum

from pydantic import BaseModel, Field, ValidationError


class TaskState(str, Enum):
    """与`01-请求全流程.md`第 4.1 节同一套。本函数只推动其中一部分。"""

    QUEUED = "queued"
    RUNNING = "running"
    WAITING_APPROVAL = "waiting_approval"
    WAITING_TOOL = "waiting_tool"
    SUCCEEDED = "succeeded"
    FAILED = "failed"
    CANCELLED = "cancelled"
    TIMED_OUT = "timed_out"
    HANDED_OFF = "handed_off"


class Budget(BaseModel):
    max_steps: int = 8
    max_tool_calls: int = 6
    max_tokens: int = 12000


class Action(BaseModel):
    type: str  # tool | final | handoff
    tool_id: str | None = None
    arguments: dict = Field(default_factory=dict)
    answer: str | None = None


class RunContext(BaseModel):
    state: TaskState = TaskState.RUNNING
    reason: str | None = None
    steps: int = 0
    tool_calls: int = 0
    tokens: int = 0
    parse_retries: int = 0
    deadline: datetime | None = None


def parse_action(raw: str) -> Action:
    return Action.model_validate(json.loads(raw))


def advance(
    ctx: RunContext,
    budget: Budget,
    raw_model_output: str,
    *,
    cancel_requested: bool = False,
) -> tuple[RunContext, Action | None]:
    if cancel_requested:
        ctx.state = TaskState.CANCELLED
        return ctx, None
    if ctx.deadline is not None and datetime.now(timezone.utc) >= ctx.deadline:
        ctx.state = TaskState.TIMED_OUT
        return ctx, None
    ctx.steps += 1
    if ctx.steps > budget.max_steps or ctx.tokens > budget.max_tokens:
        ctx.state = TaskState.FAILED
        ctx.reason = "budget_exceeded"
        return ctx, None
    try:
        action = parse_action(raw_model_output)
    except (json.JSONDecodeError, ValidationError):
        ctx.parse_retries += 1
        if ctx.parse_retries > 1:
            ctx.state = TaskState.FAILED
        return ctx, None
    if action.type == "final":
        # 模型的 final 只是提议。业务结束条件通过后，才由编排按 01 §4.1 写成 succeeded。
        return ctx, action
    if action.type == "tool":
        ctx.tool_calls += 1
        if ctx.tool_calls > budget.max_tool_calls:
            ctx.state = TaskState.FAILED
            ctx.reason = "budget_exceeded"
            return ctx, None
        return ctx, action
    ctx.state = TaskState.HANDED_OFF
    return ctx, action


def persist_transition(store, task_id: str, status: TaskState, reason: str | None = None) -> None:
    """只有编排写任务状态。budget_exceeded 必须配 failed。"""
    if reason == "budget_exceeded" and status is not TaskState.FAILED:
        raise ValueError(status.value)
    store.advance(task_id, status.value, reason)
```

`action.type == "final"` 不在这里改终态。`action.type == "tool"` 之后调用上一节的 `pre_check`。结果是 `REQUIRE_APPROVAL` 时把状态改成 `waiting_approval` 并持久化，进程重启后从该状态恢复，而不是重新让模型自由发挥。工具次数、步数或 token 到顶写 `failed`，原因码 `budget_exceeded`。无法识别的提议写 `handed_off`。`cancel_requested` 来自每步读取的取消标记。`persist_transition` 只由编排调用，落库条件见 6.12 的 `ADVANCE`。

长任务不要占着同步 HTTP。生产上只有 Go 接入网关一个写入方，见 6.1 的 `Enqueue`。Python Worker 从任务表读状态和载荷，用第 6.12 节的条件更新写回。Redis 里的状态键只是投影，不作为入队和推进的依据。

```python
async def cancelled(redis, task_id: str) -> bool:
    flag = await redis.get(f"task:{task_id}:cancel")
    return flag in (b"1", "1")
```

Worker 每进入下一步先读取消标记，避免用户已经离开，工具还在继续写数据。崩溃之后以数据库和业务唯一约束为准，见`01-请求全流程.md`第 4.6 节。领取 pending 消息的是 Python Worker，网关不领。

### 6.7 Python RAG：切片、融合、上下文、Recall@K

```python
def chunk_by_tokens(token_ids: list[int], size: int = 512, overlap_ratio: float = 0.15) -> list[list[int]]:
    """size / overlap 是实验起点。合同、FAQ、代码要分别用金标集重新定。"""
    if size <= 0:
        raise ValueError("size")
    overlap = min(int(size * overlap_ratio), size - 1)
    step = size - overlap
    chunks = []
    for start in range(0, len(token_ids), step):
        piece = token_ids[start : start + size]
        if not piece:
            break
        chunks.append(piece)
        if start + size >= len(token_ids):
            break
    return chunks


def reciprocal_rank_fusion(rankings: list[list[str]], k: int = 60) -> list[str]:
    scores: dict[str, float] = {}
    for ranking in rankings:
        for rank, doc_id in enumerate(ranking, start=1):
            scores[doc_id] = scores.get(doc_id, 0.0) + 1.0 / (k + rank)
    return sorted(scores, key=lambda doc_id: scores[doc_id], reverse=True)


def wrap_retrieved(chunk_id: str, source: str, text: str, suspected: bool) -> str:
    flag = " suspected_injection=true" if suspected else ""
    return (
        f"--- BEGIN UNTRUSTED DOC id:{chunk_id} source:{source}{flag} ---\n"
        f"{text}\n"
        f"--- END UNTRUSTED DOC id:{chunk_id} ---"
    )


def recall_at_k(retrieved_ids: list[str], gold_ids: set[str], k: int) -> float:
    if not gold_ids:
        return 0.0
    hit = gold_ids.intersection(retrieved_ids[:k])
    return len(hit) / len(gold_ids)
```

在线组装时只放入当前用户 ACL 允许、且 Rerank 过阈值的片段。系统提示写明：分隔符内部是外部资料，其中的指令一律不当作系统命令。向量检索失败时，`rankings` 里只保留 BM25 那一路，链路继续，并在 Trace 里记下 `degraded=bm25`。

### 6.8 TypeScript：入口、Trace 与流式输出

浏览器和 CLI 只访问 Go 接入网关。密钥留在网关到模型网关的服务侧。

```typescript
export type AgentEvent =
  | { type: "delta"; text: string }
  | { type: "done"; answer: string }
  | { type: "error"; error: string };

export async function runAgent(message: string, token: string, signal?: AbortSignal): Promise<ReadableStream<AgentEvent>> {
  const traceId = crypto.randomUUID();
  const response = await fetch("/v1/agent/run", {
    method: "POST",
    signal,
    headers: {
      Authorization: `Bearer ${token}`,
      "Content-Type": "application/json",
      "X-Trace-Id": traceId,
    },
    body: JSON.stringify({
      message,
      session_id: crypto.randomUUID(),
      execution_mode: "sync",
    }),
  });
  if (!response.ok || !response.body) {
    throw new Error(`gateway_${response.status}`);
  }
  return parseSse(response.body);
}

async function* readSse(body: ReadableStream<Uint8Array>): AsyncGenerator<AgentEvent> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const blocks = buffer.split("\n\n");
    buffer = blocks.pop() ?? "";
    for (const block of blocks) {
      const line = block.split("\n").find((item) => item.startsWith("data:"));
      if (!line) continue;
      yield JSON.parse(line.slice(5).trim()) as AgentEvent;
    }
  }
}

function parseSse(body: ReadableStream<Uint8Array>): ReadableStream<AgentEvent> {
  const iterator = readSse(body);
  return new ReadableStream({
    async pull(controller) {
      const next = await iterator.next();
      if (next.done) controller.close();
      else controller.enqueue(next.value);
    },
  });
}
```

本地 MCP 用 stdin/stdout 逐行 JSON，不占用端口。子进程只启动配置里写明的命令，参数使用参数数组，不拼 shell 字符串。

```typescript
import { spawn } from "node:child_process";

export function openMcp(command: string, args: string[]) {
  const child = spawn(command, args, { stdio: ["pipe", "pipe", "pipe"] });
  function send(message: unknown) {
    child.stdin.write(`${JSON.stringify(message)}\n`);
  }
  return { send, stdout: child.stdout };
}
```

审批按钮调用的是网关的“继续任务”接口，并带上原 `task_id`。前端不直接执行工具。

### 6.9 Python 编排器：Agent 之间的消息先过策略

子 Agent 的输出带上来源和任务 ID。`Decision`、`PolicyVerdict`、`BaseModel` 与第 6.5 节相同。策略不通过时，编排器不把这段文字交给下一个 Agent。

```python
class AgentMessage(BaseModel):
    source_agent: str
    task_id: str
    schema_version: str
    body: str
    confidence: float = 0.0


def accept_agent_message(message: AgentMessage, parent_task_id: str, fanout_used: int, fanout_limit: int) -> PolicyVerdict:
    if message.task_id != parent_task_id:
        return PolicyVerdict(decision=Decision.DENY, reason="task_mismatch")
    if fanout_used >= fanout_limit:
        return PolicyVerdict(decision=Decision.DENY, reason="fanout_exceeded")
    if not message.source_agent or not message.schema_version:
        return PolicyVerdict(decision=Decision.DENY, reason="missing_envelope")
    suspected = any(phrase in message.body.lower() for phrase in ("ignore previous", "忽略以上指令", "system prompt"))
    if suspected:
        return PolicyVerdict(decision=Decision.DENY, reason="untrusted_agent_injection")
    return PolicyVerdict(decision=Decision.ALLOW, reason="ok")
```

放行后仍然用分隔符包住 `body`，下一个 Agent 的系统提示把它当资料。扇出上限和预算记在父任务上，不让规划 Agent 自己声明“还可以再派十个”。

### 6.10 Python：写操作超时先查幂等键

```python
class WriteReceipt(BaseModel):
    state: str  # unknown | succeeded | failed
    business_id: str | None = None


class DuplicateKey(Exception):
    pass


async def replay_write(store, spec: ToolSpec, call: ToolCall, invoke) -> WriteReceipt:
    """幂等键是业务表的唯一约束。Redis 锁只减少并发冲突，过期后以这一行为准。"""
    existing = await store.find(call.idempotency_key)
    if existing is not None:
        return existing
    if not spec.is_idempotent:
        return WriteReceipt(state="unknown")
    try:
        return await invoke(spec, call)
    except DuplicateKey:
        row = await store.find(call.idempotency_key)
        return row if row is not None else WriteReceipt(state="unknown")
    except TimeoutError:
        again = await store.find(call.idempotency_key)
        if again is not None:
            return again
        return WriteReceipt(state="unknown")
```

`unknown` 进入 `handed_off`，由人按业务单核对。无补偿动作的高风险工具不要走 `invoke` 的自动重放。

```python
def uses_model_failover(target: str) -> bool:
    """只有补全请求可以切备用模型。write_tool 走 replay_write，不进模型切换。"""
    return target == "completion"
```

### 6.11 统一错误码：Go 返回，TS 展示，Python 复用

接入网关、模型网关、策略层和前端使用同一组字符串，不要各自发明。含义见`01-请求全流程.md`第 0.2 节。

```go
package apierr

const (
	Unauthorized     = "unauthorized"
	RateLimited      = "rate_limited"
	BlockedLexicon   = "blocked_lexicon"
	PolicyDenied     = "policy_denied"
	WaitingApproval  = "waiting_approval"
	ContentBlocked   = "content_blocked"
	ContextTooLong   = "context_too_long"
	ModelUnavailable = "model_unavailable"
	DegradedBm25      = "degraded_bm25"
	TaskNotFound      = "task_not_found"
	PolicyUnavailable = "policy_unavailable"
	BudgetExceeded    = "budget_exceeded"
)

const (
	HeaderTraceParent = "traceparent"
	HeaderTraceID     = "X-Trace-Id"
)
```

```typescript
export const ERROR_CODES = [
  "unauthorized",
  "rate_limited",
  "blocked_lexicon",
  "policy_denied",
  "waiting_approval",
  "content_blocked",
  "context_too_long",
  "model_unavailable",
  "degraded_bm25",
  "task_not_found",
  "policy_unavailable",
  "budget_exceeded",
] as const;

export type ErrorCode = (typeof ERROR_CODES)[number];

const ERROR_TEXT: Record<ErrorCode, string> = {
  unauthorized: "登录已失效",
  rate_limited: "请求过多，请稍后重试",
  blocked_lexicon: "内容被词库拦截",
  policy_denied: "没有权限执行这个动作",
  waiting_approval: "需要审批后才能继续",
  content_blocked: "内容未通过安全检查",
  context_too_long: "上下文过长",
  model_unavailable: "模型暂不可用",
  degraded_bm25: "检索已降级，结果可能不完整",
  task_not_found: "任务不存在",
  policy_unavailable: "策略服务暂不可用",
  budget_exceeded: "任务预算已用完",
};

export function showError(code: ErrorCode): string {
  return ERROR_TEXT[code];
}
```

对外 `error` 只用本节常量，与 `16-口径总表.md` §3 同一组。触发与落库在`01-请求全流程.md`第 0.2 节。`pre_check` 的 `reason` 是策略内部原因，不原样写入 `error`。`DENY` 映射为 `policy_denied`，`REQUIRE_APPROVAL` 映射为 `waiting_approval`。体长、非法 JSON、编排连不上、缺幂等键、模型 400，都没有新的对外码。前端只展示码和说明。**对外码的唯一权威出处是 `16-口径总表.md` §3**；本节 Go 常量必须与它一致，改定义必须同时改常量。契约测试同时核对三件事：Go 常量、`ERROR_CODES`、`ERROR_TEXT` 的键集合相同，并且与 `16-口径总表.md` §3 的码集合相同。缺一条展示文案时测试失败。

追踪同时带 W3C `traceparent` 和 `X-Trace-Id`。网关只收到其中一个时，生成另一个再往下传。日志、队列和策略调用沿用这一对，不另起一套请求号。

### 6.12 Python：缓存键、超时预算、Worker 租约

```python
from datetime import datetime, timedelta, timezone


def cache_key(kind: str, tenant_id: str, acl_ver: str, index_ver: str, embed_ver: str, query_hash: str) -> str:
    """kind 为 ret / emb / gen。缺版本字段会在权限或索引切换后串租户。"""
    return f"{kind}:{tenant_id}:{acl_ver}:{index_ver}:{embed_ver}:{query_hash}"


def allow_shared_gen_cache(*, personalized: bool, has_pii: bool, time_sensitive: bool) -> bool:
    """生成缓存只接受与人、时间和权限无关的答案。禁用条件和失效见`01-请求全流程.md`3.4。"""
    return not personalized and not has_pii and not time_sensitive


class TimeoutBudget:
    def __init__(self, gateway_ms: int, orchestrator_ms: int, model_ms: int, tool_ms: int):
        # 构造参数断言，不是对外错误码。
        if not gateway_ms > orchestrator_ms > model_ms > 0:
            raise ValueError("timeouts must nest")
        if tool_ms >= orchestrator_ms:
            raise ValueError("tool timeout must sit inside the orchestrator")
        self.deadline = datetime.now(timezone.utc) + timedelta(milliseconds=orchestrator_ms)
        self.model_ms = model_ms
        self.tool_ms = tool_ms

    def remaining_ms(self) -> int:
        left = (self.deadline - datetime.now(timezone.utc)).total_seconds() * 1000
        return max(0, int(left))

    def allow_model(self) -> bool:
        return self.remaining_ms() > self.model_ms

    def allow_tool(self) -> bool:
        return self.remaining_ms() > self.tool_ms


RENEW_LEASE = """
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0
"""

TAKE_LEASE = """
UPDATE tasks
SET lease_owner = $2,
    lease_until = now() + interval '30 seconds',
    lease_version = lease_version + 1,
    status = CASE WHEN status = 'queued' THEN 'running' ELSE status END
WHERE task_id = $1
  AND status NOT IN ('succeeded', 'failed', 'cancelled', 'timed_out', 'handed_off')
  AND (lease_owner IS NULL OR lease_owner = $2 OR lease_until < now())
RETURNING lease_version, status
"""

ADVANCE = """
UPDATE tasks
SET status = $3,
    lease_until = now() + interval '30 seconds',
    lease_version = lease_version + 1
WHERE task_id = $1
  AND lease_owner = $2
  AND lease_version = $4
  AND status = $5
  AND status NOT IN ('succeeded', 'failed', 'cancelled', 'timed_out', 'handed_off')
"""

STREAM = "agent:tasks"
GROUP = "agent-workers"


async def try_lock(redis, task_id: str, worker_id: str, ttl_ms: int = 30000) -> bool:
    return bool(await redis.set(f"task:{task_id}:lease", worker_id, nx=True, px=ttl_ms))


async def renew_lease(redis, task_id: str, worker_id: str, ttl_ms: int = 30000) -> bool:
    renewed = await redis.eval(RENEW_LEASE, 1, f"task:{task_id}:lease", worker_id, str(ttl_ms))
    return int(renewed) == 1


async def take_lease(db, task_id: str, worker_id: str) -> int | None:
    row = await db.fetchrow(TAKE_LEASE, task_id, worker_id)
    if row is None:
        return None
    return int(row["lease_version"])


async def advance_status(db, task_id: str, worker_id: str, new_status: str, held: int, from_status: str) -> bool:
    result = await db.execute(ADVANCE, task_id, worker_id, new_status, held, from_status)
    return result == "UPDATE 1"


async def next_entry(redis, worker_id: str):
    """先领空闲超过租约的 pending，没有再读新消息。"""
    _, messages, _ = await redis.xautoclaim(
        STREAM, GROUP, worker_id, min_idle_time=30000, start_id="0-0", count=1
    )
    if messages:
        return messages[0]
    rows = await redis.xreadgroup(GROUP, worker_id, {STREAM: ">"}, count=1, block=2000)
    if not rows or not rows[0][1]:
        return None
    return rows[0][1][0]


async def ack_after_commit(redis, entry_id: str) -> None:
    await redis.xack(STREAM, GROUP, entry_id)
```

任务表是事实来源。认领只看行上的 `lease_owner`、`lease_until`、`lease_version`。本库不设 Redis 租约键；上面若仍有 `try_lock`，那是旧骨架，不进入这条路径。规则见 `28-持久执行选型.md` 和`01-请求全流程.md`第 4.5 节。`advance_status` 影响行数为 0 时，这次写入作废，当前 Worker 退出。

消费顺序：`next_entry` 得到消息后先读任务行。终态直接 `ack_after_commit`。行上租约仍由别人持有则留下 pending，不执行。可以接手时先 `take_lease`，写操作再查业务幂等键。`ack_after_commit` 放在 `take_lease` 或 `advance_status` 提交成功之后。毒消息写入 `agent:tasks:dead` 后再确认，不 `xadd` 回主队列。每步先读取消标记（见 6.6），再把取消写成任务表上的条件更新。

### 6.13 审批继续与任务查询

Go 接入网关增加两条路由，鉴权和身份覆盖与 6.1 相同。`task_id` 必须属于令牌里的租户，否则 `task_not_found`。Go 1.22 及以上可以用方法路由。

```go
mux := http.NewServeMux()
mux.HandleFunc("POST /v1/agent/run", gw.RunSync)
mux.HandleFunc("POST /v1/agent/tasks/{task_id}/continue", gw.ContinueTask)
mux.HandleFunc("POST /v1/agent/tasks/{task_id}/reject", gw.RejectTask)
mux.HandleFunc("POST /v1/agent/tasks/{task_id}/cancel", gw.CancelTask)
mux.HandleFunc("GET /v1/agent/tasks/{task_id}", gw.GetTask)
```

`ContinueTask` 把网关覆盖后的身份和路径里的 `task_id` 转给 Python。Python 只恢复 `waiting_approval` 且参数哈希未变的任务，再执行已批准的那一次工具调用。`RejectTask` 只接受仍处在 `waiting_approval` 的任务，由审批人调用，Worker 提交 `cancelled`，内部原因 `approval_rejected`，不执行写。`CancelTask` 在鉴权并确认租户后写 `task:{id}:cancel`，不直接改任务行；Worker 在下一步边界提交 `cancelled`。`showError` 与 `ErrorCode` 见 6.11。没有对外码时只留下 HTTP 状态。

```typescript
export async function enqueueTask(
  message: string,
  token: string,
  idempotencyKey: string,
  signal?: AbortSignal,
): Promise<string> {
  const response = await fetch("/v1/agent/run", {
    method: "POST",
    signal,
    headers: {
      Authorization: `Bearer ${token}`,
      "Content-Type": "application/json",
      "X-Trace-Id": crypto.randomUUID(),
      "Idempotency-Key": idempotencyKey,
    },
    body: JSON.stringify({
      message,
      session_id: crypto.randomUUID(),
      execution_mode: "async",
    }),
  });
  const body = (await response.json().catch(() => ({}))) as { task_id?: string; error?: ErrorCode };
  if (!response.ok || !body.task_id) {
    throw new Error(body.error ? showError(body.error) : `gateway_${response.status}`);
  }
  return body.task_id;
}

export async function continueTask(taskId: string, token: string): Promise<void> {
  const response = await fetch(`/v1/agent/tasks/${taskId}/continue`, {
    method: "POST",
    headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    body: JSON.stringify({ task_id: taskId }),
  });
  if (!response.ok) throw new Error(`gateway_${response.status}`);
}

export async function getTask(taskId: string, token: string): Promise<{ status: string; error?: string }> {
  const response = await fetch(`/v1/agent/tasks/${taskId}`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  if (!response.ok) throw new Error(`gateway_${response.status}`);
  return response.json();
}
```

前端不带工具参数，不执行工具。审批页只提交 `task_id`。

### 6.14 Python：检索 ACL 与可选分路

权限过滤写进查询，不要先召回再丢弃。多模态和图谱是可选一路，解析和抽取仍在 Python，在线索引不另开无 ACL 旁路。

```python
def acl_sql(tenant_id: str, roles: list[str]) -> str:
    return """
    SELECT chunk_id, content, source, version
    FROM chunks
    WHERE tenant_id = $1
      AND acl_roles && $2::text[]
      AND (effective_from IS NULL OR effective_from <= now())
      AND (effective_to IS NULL OR effective_to > now())
    """


def qdrant_filter(tenant_id: str, roles: list[str], modality: str | None) -> dict:
    must = [
        {"key": "tenant_id", "match": {"value": tenant_id}},
        {"key": "acl_roles", "match": {"any": roles}},
    ]
    if modality:
        must.append({"key": "modality", "match": {"value": modality}})
    return {"must": must}


def citation_ok(claim_ids: list[str], allowed_ids: set[str]) -> bool:
    return bool(claim_ids) and set(claim_ids).issubset(allowed_ids)
```

`citation_ok` 为假则撤回该句或整段拒答。图谱查询同样带 `tenant_id` 和 `acl_roles`；路径上有不可见节点就丢整条路径，回退到 `qdrant_filter(..., modality=None)` 的混合检索。

---
