package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/coder/websocket"

	"github.com/what1f/agyhub/internal/auth"
	"github.com/what1f/agyhub/internal/config"
	"github.com/what1f/agyhub/internal/hub"
	"github.com/what1f/agyhub/internal/proxy"
	"github.com/what1f/agyhub/internal/pwa"
)

func writeDiscovery(t *testing.T, dir, csrf string, port int) string {
	t.Helper()
	p := filepath.Join(dir, "hub_discovery.json")
	body, _ := json.Marshal(hub.Discovery{
		PID:       os.Getpid(),
		HTTPPort:  port,
		CSRFToken: csrf,
	})
	if err := os.WriteFile(p, body, 0o600); err != nil {
		t.Fatalf("write discovery: %v", err)
	}
	return p
}

func startMockHub(t *testing.T, getCSRF func() string) (*httptest.Server, int, *[]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var seenProcs []string

	bigJS := strings.Repeat("/* agy main bundle chunk */\nfunction f(){return 42;}\n", 1500)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.Host, "localhost:") {
			http.Error(w, "invalid host: "+r.Host, http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><script>window.__APP_CONFIG__ = {"productName":"antigravity-cli","csrfToken":"","devMode":false};</script><link rel="stylesheet" href="/jetbox.css?v=111"></head><body><div id="root"></div><script src="/main.js?v=abc123"></script></body></html>`))
	})
	mux.HandleFunc("/main.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", `"mock-main-1"`)
		_, _ = w.Write([]byte(bigJS))
	})
	mux.HandleFunc("/jetbox.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write([]byte("body{margin:0}"))
	})
	mux.HandleFunc("/connect-websocket", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			typ, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var msg struct {
				StreamID  string              `json:"streamId"`
				Type      string              `json:"type"`
				Procedure string              `json:"procedure"`
				Stream    bool                `json:"stream"`
				Headers   map[string][]string `json:"headers"`
				Payload   json.RawMessage     `json:"payload"`
			}
			if err := json.Unmarshal(data, &msg); err != nil || msg.Type != "start" {
				continue
			}
			gotCSRF := ""
			if vals := msg.Headers["x-codeium-csrf-token"]; len(vals) > 0 {
				gotCSRF = vals[0]
			}
			expected := getCSRF()
			if gotCSRF != expected {
				endFrame, _ := json.Marshal(map[string]any{
					"streamId":   msg.StreamID,
					"type":       "end",
					"statusCode": 7,
					"error":      "csrf mismatch: got " + gotCSRF,
				})
				_ = conn.Write(r.Context(), websocket.MessageText, endFrame)
				continue
			}

			mu.Lock()
			seenProcs = append(seenProcs, msg.Procedure)
			mu.Unlock()

			dataFrame, _ := json.Marshal(map[string]any{
				"streamId": msg.StreamID,
				"type":     "data",
				"payload":  map[string]any{"ok": true, "proc": msg.Procedure, "csrf": gotCSRF},
			})
			endFrame, _ := json.Marshal(map[string]any{
				"streamId":   msg.StreamID,
				"type":       "end",
				"statusCode": 200,
			})
			_ = conn.Write(r.Context(), websocket.MessageText, dataFrame)
			_ = conn.Write(r.Context(), websocket.MessageText, endFrame)
		}
	})

	ts := httptest.NewServer(mux)
	u, _ := url.Parse(ts.URL)
	port, _ := strconv.Atoi(u.Port())
	t.Cleanup(ts.Close)
	return ts, port, &seenProcs, &mu
}

func TestAuthPairingAndStaticCacheE2E(t *testing.T) {
	tmp := t.TempDir()
	csrf := "csrf-initial-111"
	_, hubPort, _, _ := startMockHub(t, func() string { return csrf })
	discPath := writeDiscovery(t, tmp, csrf, hubPort)

	tokens := hub.NewTokenProviderFromPath(discPath)
	guard := auth.NewGuard("token", "secret-token-12345")
	assets := pwa.NewAssets(filepath.Join(tmp, "icons"))
	prewarmer := proxy.NewPrewarmer(true, hubPort, filepath.Join(tmp, "prewarm.json"), tokens)

	srv := proxy.NewServer(proxy.Options{
		HubPort:   hubPort,
		Tokens:    tokens,
		Guard:     guard,
		Assets:    assets,
		Prewarmer: prewarmer,
		Prewarm:   true,
		Snapshot:  true,
	})
	ps := httptest.NewServer(srv)
	defer ps.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Unauthenticated navigation gets 401 login page and manifest does NOT leak token.
	req, _ := http.NewRequest("GET", ps.URL+"/", nil)
	req.Header.Set("Accept", "text/html")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	mResp, err := client.Get(ps.URL + "/agyhub/manifest.webmanifest")
	if err != nil {
		t.Fatalf("GET manifest unauthed: %v", err)
	}
	mBody, _ := io.ReadAll(mResp.Body)
	_ = mResp.Body.Close()
	if strings.Contains(string(mBody), "secret-token-12345") {
		t.Fatalf("unauthenticated manifest leaked token: %s", string(mBody))
	}

	// 2. Pair via /agyhub/pair?t=... sets HttpOnly cookie and lands on injected app HTML.
	pairReq, _ := http.NewRequest("GET", ps.URL+"/agyhub/pair?t=secret-token-12345", nil)
	pairReq.Header.Set("Accept", "text/html")
	pairResp, err := client.Do(pairReq)
	if err != nil {
		t.Fatalf("GET pair: %v", err)
	}
	htmlBytes, _ := io.ReadAll(pairResp.Body)
	_ = pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after pair redirect, got %d", pairResp.StatusCode)
	}
	htmlStr := string(htmlBytes)
	for _, want := range []string{
		`"csrfToken":"csrf-initial-111"`,
		`/agyhub/manifest.webmanifest`,
		`__AGYHUB_OPTS__`,
		`__agyhubRestoreSnap`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("injected HTML missing %q", want)
		}
	}

	// 3. Authenticated manifest embeds /agyhub/pair?t=... for seamless iOS Add to Home Screen.
	mResp2, err := client.Get(ps.URL + "/agyhub/manifest.webmanifest")
	if err != nil {
		t.Fatalf("GET manifest authed: %v", err)
	}
	mBody2, _ := io.ReadAll(mResp2.Body)
	_ = mResp2.Body.Close()
	if !strings.Contains(string(mBody2), "/agyhub/pair?t=secret-token-12345") {
		t.Fatalf("authenticated manifest missing iOS pairing start_url: %s", string(mBody2))
	}

	// 4. Versioned static asset gets Brotli + immutable cache header and decompresses cleanly.
	jsReq, _ := http.NewRequest("GET", ps.URL+"/main.js?v=abc123", nil)
	jsReq.Header.Set("Accept-Encoding", "br")
	jsResp, err := client.Do(jsReq)
	if err != nil {
		t.Fatalf("GET main.js: %v", err)
	}
	defer jsResp.Body.Close()
	if got := jsResp.Header.Get("Content-Encoding"); got != "br" {
		t.Fatalf("expected br encoding, got %q", got)
	}
	if cc := jsResp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable cache-control, got %q", cc)
	}
	brRaw, _ := io.ReadAll(jsResp.Body)
	decomp, err := io.ReadAll(brotli.NewReader(bytes.NewReader(brRaw)))
	if err != nil || !strings.Contains(string(decomp), "function f(){return 42;}") {
		t.Fatalf("brotli decode failed: err=%v len=%d", err, len(decomp))
	}

	// 5. Non-upgrade GET /connect-websocket (Q7b priming fetch) short-circuits with 204.
	primeResp, err := client.Get(ps.URL + "/connect-websocket")
	if err != nil {
		t.Fatalf("GET /connect-websocket priming: %v", err)
	}
	_ = primeResp.Body.Close()
	if primeResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 priming short-circuit, got %d", primeResp.StatusCode)
	}
}

func TestWebSocketCSRFRotationAndZeroRTTPrewarmE2E(t *testing.T) {
	tmp := t.TempDir()
	var csrfMu sync.RWMutex
	currentCSRF := "csrf-v1"
	getCSRF := func() string {
		csrfMu.RLock()
		defer csrfMu.RUnlock()
		return currentCSRF
	}

	_, hubPort, _, _ := startMockHub(t, getCSRF)
	discPath := writeDiscovery(t, tmp, currentCSRF, hubPort)

	tokens := hub.NewTokenProviderFromPath(discPath)
	guard := auth.NewGuard("token", "ws-secret-token")
	assets := pwa.NewAssets(filepath.Join(tmp, "icons"))
	prewarmer := proxy.NewPrewarmer(true, hubPort, filepath.Join(tmp, "prewarm.json"), tokens)

	srv := proxy.NewServer(proxy.Options{
		HubPort:   hubPort,
		Tokens:    tokens,
		Guard:     guard,
		Assets:    assets,
		Prewarmer: prewarmer,
		Prewarm:   true,
		Snapshot:  true,
	})
	ps := httptest.NewServer(srv)
	defer ps.Close()

	wsBase := "ws" + strings.TrimPrefix(ps.URL, "http") + "/connect-websocket?agyhub_prewarm=1"
	authHdr := http.Header{"X-Agyhub-Token": []string{"ws-secret-token"}}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Boot 1: Send one read-only Get* RPC and one write Send* RPC with a stale client CSRF token.
	c1, _, err := websocket.Dial(ctx, wsBase, &websocket.DialOptions{HTTPHeader: authHdr})
	if err != nil {
		t.Fatalf("dial ws1: %v", err)
	}

	sendRPC := func(c *websocket.Conn, sid, proc string, payload map[string]any) map[string]any {
		raw, _ := json.Marshal(map[string]any{
			"streamId":  sid,
			"type":      "start",
			"procedure": proc,
			"stream":    false,
			"headers":   map[string][]string{"x-codeium-csrf-token": {"stale-client-token"}},
			"payload":   payload,
		})
		if err := c.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatalf("ws write %s: %v", proc, err)
		}
		var out map[string]any
		for {
			_, frame, err := c.Read(ctx)
			if err != nil {
				t.Fatalf("ws read %s: %v", proc, err)
			}
			var env map[string]any
			_ = json.Unmarshal(frame, &env)
			if env["streamId"] != sid {
				continue
			}
			if env["type"] == "data" {
				out, _ = env["payload"].(map[string]any)
			}
			if env["type"] == "end" {
				if code, _ := env["statusCode"].(float64); code != 200 && code != 0 {
					t.Fatalf("RPC %s failed: %v", proc, env)
				}
				return out
			}
		}
	}

	res1 := sendRPC(c1, "s1", "/exa.TestService/GetAuthStatus", map[string]any{"b": 2, "a": 1})
	if res1["csrf"] != "csrf-v1" {
		t.Fatalf("expected proxy to inject csrf-v1, got %v", res1)
	}
	_ = sendRPC(c1, "s2", "/exa.TestService/SendMessage", map[string]any{"text": "hi"})

	// Simulate hub restart rotating csrfToken without reloading client page.
	csrfMu.Lock()
	currentCSRF = "csrf-v2-rotated"
	csrfMu.Unlock()
	writeDiscovery(t, tmp, "csrf-v2-rotated", hubPort)
	// Bump mtime explicitly so TokenProvider detects change even within same filesystem tick.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(discPath, future, future)

	res2 := sendRPC(c1, "s3", "/exa.TestService/ListConversations", map[string]any{})
	if res2["csrf"] != "csrf-v2-rotated" {
		t.Fatalf("expected live rotated csrf-v2-rotated, got %v", res2)
	}
	_ = c1.Close(websocket.StatusNormalClosure, "")

	// Verify only read-only RPCs were learned (SendMessage must NOT be learned).
	if got := prewarmer.Count(); got != 2 {
		t.Fatalf("expected 2 learned read-only RPCs, got %d", got)
	}

	// Boot 2: Connect fresh WS and immediately receive 0-RTT prewarm frames without sending anything!
	c2, _, err := websocket.Dial(ctx, wsBase, &websocket.DialOptions{HTTPHeader: authHdr})
	if err != nil {
		t.Fatalf("dial ws2: %v", err)
	}
	defer c2.Close(websocket.StatusNormalClosure, "")

	received := map[string]proxy.PrewarmFrame{}
	for len(received) < 2 {
		_, frame, err := c2.Read(ctx)
		if err != nil {
			t.Fatalf("read prewarm frame: %v", err)
		}
		var pf proxy.PrewarmFrame
		if err := json.Unmarshal(frame, &pf); err != nil {
			t.Fatalf("unmarshal prewarm: %v", err)
		}
		if pf.Type != "__agyhub_prewarm" {
			t.Fatalf("unexpected frame type %q", pf.Type)
		}
		received[pf.Key] = pf
	}

	wantAuthKey := `/exa.TestService/GetAuthStatus|{"a":1,"b":2}`
	if _, ok := received[wantAuthKey]; !ok {
		t.Fatalf("missing canonical prewarm key %q; got %v", wantAuthKey, received)
	}
	wantListKey := `/exa.TestService/ListConversations|{}`
	if _, ok := received[wantListKey]; !ok {
		t.Fatalf("missing canonical prewarm key %q; got %v", wantListKey, received)
	}
}

func TestConfigPrecedenceE2E(t *testing.T) {
	tmp := t.TempDir()
	// 1. Save file config
	fileCfg := config.Default()
	fileCfg.StateDir = tmp
	fileCfg.Tunnel = "none"
	fileCfg.Auth = "none"
	fileCfg.ServePort = 19000
	if err := fileCfg.Save(); err != nil {
		t.Fatalf("save config: %v", err)
	}

	// 2. Env overrides file
	t.Setenv("AGYHUB_STATE_DIR", tmp)
	t.Setenv("AGYHUB_TUNNEL", "cloudflare")
	t.Setenv("AGYHUB_AUTH", "token")
	t.Setenv("AGYHUB_PREWARM", "false")

	// 3. CLI flag overrides env
	flagTunnel := "tailscale"
	loaded, err := config.Load(config.Overrides{Tunnel: &flagTunnel})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if loaded.Tunnel != "tailscale" {
		t.Fatalf("CLI flag should override env: got %q", loaded.Tunnel)
	}
	if loaded.Auth != "token" {
		t.Fatalf("env should override file: got %q", loaded.Auth)
	}
	if loaded.ServePort != 19000 {
		t.Fatalf("file should override default: got %d", loaded.ServePort)
	}
	if loaded.Prewarm != false {
		t.Fatalf("env AGYHUB_PREWARM=false should apply")
	}
}
