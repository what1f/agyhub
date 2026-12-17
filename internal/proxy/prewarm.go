package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/what1f/agyhub/internal/hub"
)

const (
	maxLearnedEntries = 30
	maxPrewarmBytes   = 1536 * 1024 // 1.5 MiB cap per response
	prewarmTimeout    = 2500 * time.Millisecond
)

// LearnedRPC represents a read-only unary boot RPC automatically observed from main.js.
type LearnedRPC struct {
	Key       string          `json:"key"`
	Procedure string          `json:"procedure"`
	Payload   json.RawMessage `json:"payload"`
	SeenCount int             `json:"seen_count"`
	LastSeen  int64           `json:"last_seen"`
}

// PrewarmFrame is sent down the client WS ahead of main.js booting.
type PrewarmFrame struct {
	Type       string          `json:"type"`
	Key        string          `json:"key"`
	Procedure  string          `json:"procedure"`
	Payload    json.RawMessage `json:"payload"`
	StatusCode int             `json:"statusCode"`
}

// Prewarmer learns read-only unary boot RPCs and executes them in parallel over
// localhost (0.2ms) as soon as a mobile client opens /connect-websocket.
type Prewarmer struct {
	enabled   bool
	hubPort   int
	storePath string
	tokens    *hub.TokenProvider

	mu      sync.RWMutex
	entries map[string]*LearnedRPC
	dirty   bool
}

func NewPrewarmer(enabled bool, hubPort int, storePath string, tokens *hub.TokenProvider) *Prewarmer {
	p := &Prewarmer{
		enabled:   enabled,
		hubPort:   hubPort,
		storePath: storePath,
		tokens:    tokens,
		entries:   make(map[string]*LearnedRPC),
	}
	if enabled && storePath != "" {
		p.load()
	}
	return p
}

func (p *Prewarmer) Enabled() bool { return p.enabled }

func (p *Prewarmer) Count() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.entries)
}

// CanonicalKey produces a deterministic key matching the JS shim's stableStringify.
func CanonicalKey(procedure string, rawPayload json.RawMessage) (string, json.RawMessage) {
	if len(rawPayload) == 0 {
		return procedure + "|{}", json.RawMessage("{}")
	}
	var v any
	if err := json.Unmarshal(rawPayload, &v); err != nil {
		trimmed := strings.TrimSpace(string(rawPayload))
		if trimmed == "" {
			trimmed = "{}"
		}
		return procedure + "|" + trimmed, json.RawMessage(trimmed)
	}
	if v == nil {
		return procedure + "|{}", json.RawMessage("{}")
	}
	norm, err := json.Marshal(v)
	if err != nil {
		return procedure + "|{}", json.RawMessage("{}")
	}
	return procedure + "|" + string(norm), json.RawMessage(norm)
}

var safeReadPrefixes = []string{
	"Get", "List", "Fetch", "Read", "Describe", "Check", "Query", "Load", "Status", "Search", "Is", "Has",
}

var unsafeWriteSubstrings = []string{
	"Create", "Update", "Delete", "Remove", "Set", "Save", "Send", "Run",
	"Start", "Stop", "Cancel", "Execute", "Approve", "Reject", "Write",
	"Mutate", "Apply", "Commit", "Push", "Reset", "Acquire", "Release",
	"Upload", "Submit", "Dismiss", "Archive", "Unarchive", "Clear", "Kill",
	"Close", "Open", "Rename", "Move", "Copy", "Install", "Uninstall",
}

// IsSafeReadOnlyProcedure strictly filters to idempotent read-only RPC methods.
func IsSafeReadOnlyProcedure(procedure string) bool {
	if procedure == "" {
		return false
	}
	idx := strings.LastIndex(procedure, "/")
	method := procedure
	if idx >= 0 {
		method = procedure[idx+1:]
	}
	if method == "" {
		return false
	}
	allowed := false
	for _, pref := range safeReadPrefixes {
		if strings.HasPrefix(method, pref) {
			// Ensure camelCase boundary (e.g. "IsReady" not "Isolate")
			if len(method) == len(pref) || (method[len(pref)] >= 'A' && method[len(pref)] <= 'Z') {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		return false
	}
	for _, bad := range unsafeWriteSubstrings {
		if strings.Contains(method, bad) {
			return false
		}
	}
	return true
}

// Learn records a successful read-only unary boot RPC for future parallel prewarming.
func (p *Prewarmer) Learn(procedure string, payload json.RawMessage, respSize int) {
	if !p.enabled || respSize <= 0 || respSize > maxPrewarmBytes {
		return
	}
	if !IsSafeReadOnlyProcedure(procedure) {
		return
	}
	key, normPayload := CanonicalKey(procedure, payload)
	if len(normPayload) > 8192 {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if existing, ok := p.entries[key]; ok {
		existing.SeenCount++
		existing.LastSeen = time.Now().Unix()
		p.dirty = true
		go p.saveAsync()
		return
	}
	if len(p.entries) >= maxLearnedEntries {
		// Evict oldest entry.
		var oldestKey string
		var oldestTime int64 = 1<<62 - 1
		for k, e := range p.entries {
			if e.LastSeen < oldestTime {
				oldestTime = e.LastSeen
				oldestKey = k
			}
		}
		if oldestKey != "" {
			delete(p.entries, oldestKey)
		}
	}
	p.entries[key] = &LearnedRPC{
		Key:       key,
		Procedure: procedure,
		Payload:   normPayload,
		SeenCount: 1,
		LastSeen:  time.Now().Unix(),
	}
	p.dirty = true
	go p.saveAsync()
}

func (p *Prewarmer) snapshot() []LearnedRPC {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]LearnedRPC, 0, len(p.entries))
	for _, e := range p.entries {
		out = append(out, *e)
	}
	return out
}

// RunForClient connects over loopback (0.2ms) to agy --hub, fires all learned read-only
// boot RPCs in parallel, and streams each fresh response into pushFn immediately.
func (p *Prewarmer) RunForClient(ctx context.Context, pushFn func(PrewarmFrame) error) {
	if !p.enabled {
		return
	}
	items := p.snapshot()
	if len(items) == 0 {
		return
	}

	runCtx, cancel := context.WithTimeout(ctx, prewarmTimeout)
	defer cancel()

	wsURL := fmt.Sprintf("ws://127.0.0.1:%d/connect-websocket", p.hubPort)
	hdr := http.Header{}
	hdr.Set("Origin", fmt.Sprintf("http://127.0.0.1:%d", p.hubPort))
	upConn, _, err := websocket.Dial(runCtx, wsURL, &websocket.DialOptions{
		Host:       fmt.Sprintf("localhost:%d", p.hubPort),
		HTTPHeader: hdr,
	})
	if err != nil {
		return
	}
	defer upConn.Close(websocket.StatusNormalClosure, "")
	upConn.SetReadLimit(32 << 20)

	tok := p.tokens.Token()
	pending := make(map[string]LearnedRPC, len(items))
	dataBuf := make(map[string]json.RawMessage, len(items))

	for i, item := range items {
		sid := fmt.Sprintf("pw-%d", i+1)
		pending[sid] = item
		headers := map[string][]string{
			"Content-Type": {"application/json"},
		}
		if tok != "" {
			headers["x-codeium-csrf-token"] = []string{tok}
		}
		msg := map[string]any{
			"streamId":  sid,
			"type":      "start",
			"procedure": item.Procedure,
			"stream":    false,
			"headers":   headers,
			"payload":   item.Payload,
		}
		raw, err := json.Marshal(msg)
		if err != nil {
			delete(pending, sid)
			continue
		}
		if err := upConn.Write(runCtx, websocket.MessageText, raw); err != nil {
			return
		}
	}

	for len(pending) > 0 {
		typ, raw, err := upConn.Read(runCtx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var env struct {
			StreamID   string          `json:"streamId"`
			Type       string          `json:"type"`
			Payload    json.RawMessage `json:"payload"`
			StatusCode int             `json:"statusCode"`
			Error      any             `json:"error"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}
		item, ok := pending[env.StreamID]
		if !ok {
			continue
		}
		switch env.Type {
		case "data":
			if len(env.Payload) <= maxPrewarmBytes {
				cp := make(json.RawMessage, len(env.Payload))
				copy(cp, env.Payload)
				dataBuf[env.StreamID] = cp
			}
		case "end":
			delete(pending, env.StreamID)
			payload := dataBuf[env.StreamID]
			delete(dataBuf, env.StreamID)
			if isSuccessStatus(env.StatusCode) && env.Error == nil && len(payload) > 0 {
				if err := pushFn(PrewarmFrame{
					Type:       "__agyhub_prewarm",
					Key:        item.Key,
					Procedure:  item.Procedure,
					Payload:    payload,
					StatusCode: env.StatusCode,
				}); err != nil {
					return
				}
			}
		}
	}
}

func (p *Prewarmer) load() {
	raw, err := os.ReadFile(p.storePath)
	if err != nil {
		return
	}
	var list []LearnedRPC
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, item := range list {
		if item.Key != "" && IsSafeReadOnlyProcedure(item.Procedure) {
			cp := item
			p.entries[item.Key] = &cp
		}
	}
}

func (p *Prewarmer) saveAsync() {
	if p.storePath == "" {
		return
	}
	p.mu.Lock()
	if !p.dirty {
		p.mu.Unlock()
		return
	}
	list := make([]LearnedRPC, 0, len(p.entries))
	for _, e := range p.entries {
		list = append(list, *e)
	}
	p.dirty = false
	p.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(p.storePath), 0o700); err != nil {
		return
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	tmp := p.storePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err == nil {
		_ = os.Rename(tmp, p.storePath)
	}
}
