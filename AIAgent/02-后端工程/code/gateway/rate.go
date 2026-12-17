package gateway

import (
	"errors"
	"math"
	"sync"
	"time"
)

var errRedis = errors.New("redis unavailable")

// 时间只来自 Redis TIME。ARGV 是 rate、cap、ttl，没有客户端的 now。
const TokenScript = `
local t = redis.call('TIME')
local now = tonumber(t[1]) + tonumber(t[2]) / 1000000
local rate = tonumber(ARGV[1])
local cap = tonumber(ARGV[2])
local ttl = ARGV[3]
local data = redis.call('HMGET', KEYS[1], 't', 'ts')
local tokens = tonumber(data[1])
local ts = tonumber(data[2])
if tokens == nil then
  tokens = cap
  ts = now
end
local elapsed = now - ts
if elapsed < 0 then elapsed = 0 end
tokens = math.min(cap, tokens + elapsed * rate)
local ok = 0
if tokens >= 1 then
  tokens = tokens - 1
  ok = 1
end
redis.call('HSET', KEYS[1], 't', tokens, 'ts', now)
redis.call('PEXPIRE', KEYS[1], ttl)
return ok
`

func rateKey(kind, tenant, user string) string {
	return "rl:" + kind + ":" + tenant + ":" + user
}

type Script interface {
	Allow(key string, rate, cap float64) (bool, error)
}

type allowAll struct{}

func (allowAll) Allow(string, float64, float64) (bool, error) { return true, nil }

type RedisBucket struct {
	mu    sync.Mutex
	now   func() time.Time
	rate  float64
	cap   float64
	fail  bool
	state map[string]*tok
}

type tok struct {
	tokens float64
	ts     float64
}

func NewRedisBucket(now func() time.Time, rate, cap float64) *RedisBucket {
	if now == nil {
		now = time.Now
	}
	return &RedisBucket{now: now, rate: rate, cap: cap, state: map[string]*tok{}}
}

func (b *RedisBucket) SetFail(fail bool) {
	b.mu.Lock()
	b.fail = fail
	b.mu.Unlock()
}

func (b *RedisBucket) Allow(key string, rate, cap float64) (bool, error) {
	if rate == 0 {
		rate = b.rate
	}
	if cap == 0 {
		cap = b.cap
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fail {
		return false, errRedis
	}
	now := float64(b.now().UnixNano()) / 1e9
	st := b.state[key]
	if st == nil {
		st = &tok{tokens: cap, ts: now}
		b.state[key] = st
	}
	elapsed := now - st.ts
	if elapsed < 0 {
		elapsed = 0
	}
	st.tokens = math.Min(cap, st.tokens+elapsed*rate)
	st.ts = now
	if st.tokens < 1 {
		return false, nil
	}
	st.tokens--
	return true, nil
}

type LocalBucket struct {
	mu    sync.Mutex
	n     map[string]int
	limit int
}

func (b *LocalBucket) allow(user string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.n == nil {
		b.n = map[string]int{}
	}
	if b.n[user] >= b.limit {
		return false
	}
	b.n[user]++
	return true
}
