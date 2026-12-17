package gateway

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

var errBadIdem = errors.New("bad idempotency key")
var errNotFound = errors.New("not found")

type Row struct {
	ID       string
	TenantID string
	Status   string
	Payload  []byte
}

type Mem struct {
	mu       sync.Mutex
	rows     map[string]Row
	messages []map[string]string
	audit    []string
}

func NewMem() *Mem {
	return &Mem{rows: map[string]Row{}}
}

func (s *Mem) InsertQueued(ctx context.Context, taskID string, raw []byte) (Row, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if row, ok := s.rows[taskID]; ok {
		return row, false, nil
	}
	var meta struct {
		TenantID string `json:"tenant_id"`
	}
	_ = json.Unmarshal(raw, &meta)
	row := Row{ID: taskID, TenantID: meta.TenantID, Status: "queued", Payload: append([]byte(nil), raw...)}
	s.rows[taskID] = row
	return row, true, nil
}

func (s *Mem) XAdd(ctx context.Context, stream string, values map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := map[string]string{"stream": stream}
	for k, v := range values {
		cp[k] = v
	}
	s.messages = append(s.messages, cp)
	return nil
}

func (s *Mem) AuditConflict(ctx context.Context, taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit = append(s.audit, "conflict:"+taskID)
}

func (s *Mem) Get(ctx context.Context, taskID string) (Row, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[taskID]
	if !ok {
		return Row{}, errNotFound
	}
	row.Payload = append([]byte(nil), row.Payload...)
	return row, nil
}

func (s *Mem) SetStatus(taskID, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.rows[taskID]
	row.Status = status
	s.rows[taskID] = row
}

func (s *Mem) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rows)
}

func (s *Mem) XAddCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *Mem) Audits() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]string(nil), s.audit...)
	return out
}

func taskID(tenantID, idemKey string) (string, error) {
	if tenantID == "" || idemKey == "" {
		return "", errBadIdem
	}
	if strings.ContainsRune(tenantID, 0) || strings.ContainsRune(idemKey, 0) {
		return "", errBadIdem
	}
	ns, _ := hex.DecodeString("6ba7b8129dad11d180b400c04fd430c8")
	h := sha1.New()
	_, _ = h.Write(ns)
	_, _ = h.Write([]byte(tenantID + "\x00" + idemKey))
	sum := h.Sum(nil)[:16]
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	var buf [36]byte
	hex.Encode(buf[0:8], sum[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], sum[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], sum[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], sum[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], sum[10:16])
	return string(buf[:]), nil
}

func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func Enqueue(ctx context.Context, store *Mem, tenantID, idemKey string, payload map[string]any) (string, error) {
	taskID, err := taskID(tenantID, idemKey)
	if err != nil {
		return "", err
	}
	cp := make(map[string]any, len(payload)+2)
	for k, v := range payload {
		cp[k] = v
	}
	cp["task_id"] = taskID
	cp["tenant_id"] = tenantID
	raw, err := canonicalJSON(cp)
	if err != nil {
		return "", err
	}
	row, inserted, err := store.InsertQueued(ctx, taskID, raw)
	if err != nil {
		return "", err
	}
	if !inserted && !bytes.Equal(row.Payload, raw) {
		store.AuditConflict(ctx, taskID)
		return taskID, nil
	}
	if row.Status != "queued" {
		return taskID, nil
	}
	if err := store.XAdd(ctx, "agent:tasks", map[string]string{"task_id": taskID}); err != nil {
		return "", err
	}
	return taskID, nil
}
