package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	wsReadLimit      = 32 << 20 // 32 MiB
	bootLearnWindow  = 6 * time.Second
)

type trackedCall struct {
	procedure string
	payload   json.RawMessage
	respSize  int
}

func (s *Server) handleConnectWebSocket(w http.ResponseWriter, r *http.Request) {
	// Q7b in main.js sends an HTTPS priming fetch() to /connect-websocket without Upgrade.
	// Short-circuit it immediately instead of bouncing off upstream.
	if !isWebSocketUpgrade(r) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Auth is enforced by agyhub middleware before reaching here.
		CompressionMode:    websocket.CompressionContextTakeover,
	})
	if err != nil {
		return
	}
	defer clientConn.Close(websocket.StatusNormalClosure, "")
	clientConn.SetReadLimit(wsReadLimit)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Build upstream WS URL (strip our internal query param).
	upQuery := r.URL.Query()
	wantPrewarm := upQuery.Get("agyhub_prewarm") == "1"
	upQuery.Del("agyhub_prewarm")
	upPath := r.URL.Path
	if encoded := upQuery.Encode(); encoded != "" {
		upPath += "?" + encoded
	}
	upURL := fmt.Sprintf("ws://127.0.0.1:%d%s", s.hubPort, upPath)

	upHdr := http.Header{}
	upHdr.Set("Origin", fmt.Sprintf("http://localhost:%d", s.hubPort))
	if sub := r.Header.Get("Sec-WebSocket-Protocol"); sub != "" {
		upHdr.Set("Sec-WebSocket-Protocol", sub)
	}
	upConn, _, err := websocket.Dial(ctx, upURL, &websocket.DialOptions{
		Host:       fmt.Sprintf("localhost:%d", s.hubPort),
		HTTPHeader: upHdr,
	})
	if err != nil {
		_ = clientConn.Close(websocket.StatusTryAgainLater, "upstream hub unavailable")
		return
	}
	defer upConn.Close(websocket.StatusNormalClosure, "")
	upConn.SetReadLimit(wsReadLimit)

	var clientWriteMu sync.Mutex
	writeClient := func(typ websocket.MessageType, data []byte) error {
		clientWriteMu.Lock()
		defer clientWriteMu.Unlock()
		return clientConn.Write(ctx, typ, data)
	}

	// Start parallel localhost prewarming immediately while the mobile browser parses main.js.
	if wantPrewarm && s.prewarmer != nil && s.prewarmer.Enabled() {
		go s.prewarmer.RunForClient(ctx, func(frame PrewarmFrame) error {
			raw, err := json.Marshal(frame)
			if err != nil {
				return err
			}
			return writeClient(websocket.MessageText, raw)
		})
	}

	startedAt := time.Now()
	var trackMu sync.Mutex
	tracked := make(map[string]*trackedCall)

	errCh := make(chan error, 2)

	// Client -> Upstream
	go func() {
		for {
			typ, data, err := clientConn.Read(ctx)
			if err != nil {
				errCh <- err
				return
			}
			if typ == websocket.MessageText {
				rewritten, sid, proc, payload, learnable := s.rewriteConnectStart(data, time.Since(startedAt) <= bootLearnWindow)
				if learnable && sid != "" {
					trackMu.Lock()
					tracked[sid] = &trackedCall{procedure: proc, payload: payload}
					trackMu.Unlock()
				}
				data = rewritten
			}
			if err := upConn.Write(ctx, typ, data); err != nil {
				errCh <- err
				return
			}
		}
	}()

	// Upstream -> Client
	go func() {
		for {
			typ, data, err := upConn.Read(ctx)
			if err != nil {
				errCh <- err
				return
			}
			if typ == websocket.MessageText && s.prewarmer != nil && s.prewarmer.Enabled() {
				trackMu.Lock()
				hasTracked := len(tracked) > 0
				trackMu.Unlock()
				if hasTracked {
					s.observeConnectResponse(data, &trackMu, tracked)
				}
			}
			if err := writeClient(typ, data); err != nil {
				errCh <- err
				return
			}
		}
	}()

	<-errCh
	cancel()
}

// rewriteConnectStart injects the live hub csrfToken into /connect-websocket "start" frames
// and identifies read-only unary calls eligible for prewarm learning.
func (s *Server) rewriteConnectStart(raw []byte, inLearnWindow bool) ([]byte, string, string, json.RawMessage, bool) {
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return raw, "", "", nil, false
	}
	var msgType string
	if tRaw, ok := msg["type"]; !ok || json.Unmarshal(tRaw, &msgType) != nil || msgType != "start" {
		return raw, "", "", nil, false
	}

	// Inject live CSRF token into headers map so hub restarts never break client sessions.
	if tok := s.tokens.Token(); tok != "" {
		headers := make(map[string][]string)
		if hRaw, ok := msg["headers"]; ok {
			_ = json.Unmarshal(hRaw, &headers)
		}
		headers["x-codeium-csrf-token"] = []string{tok}
		if hEnc, err := json.Marshal(headers); err == nil {
			msg["headers"] = hEnc
		}
	}

	var sid, proc string
	var isStream bool
	if sRaw, ok := msg["streamId"]; ok {
		_ = json.Unmarshal(sRaw, &sid)
	}
	if pRaw, ok := msg["procedure"]; ok {
		_ = json.Unmarshal(pRaw, &proc)
	}
	if stRaw, ok := msg["stream"]; ok {
		_ = json.Unmarshal(stRaw, &isStream)
	}

	learnable := inLearnWindow && !isStream && s.prewarmer != nil && s.prewarmer.Enabled() && IsSafeReadOnlyProcedure(proc)
	payload := msg["payload"]

	out, err := json.Marshal(msg)
	if err != nil {
		return raw, sid, proc, payload, learnable
	}
	return out, sid, proc, payload, learnable
}

func (s *Server) observeConnectResponse(raw []byte, mu *sync.Mutex, tracked map[string]*trackedCall) {
	var env struct {
		StreamID   string          `json:"streamId"`
		Type       string          `json:"type"`
		Payload    json.RawMessage `json:"payload"`
		StatusCode int             `json:"statusCode"`
		Error      any             `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.StreamID == "" {
		return
	}
	mu.Lock()
	tc, ok := tracked[env.StreamID]
	if !ok {
		mu.Unlock()
		return
	}
	switch env.Type {
	case "data":
		tc.respSize += len(env.Payload)
		mu.Unlock()
	case "end":
		delete(tracked, env.StreamID)
		mu.Unlock()
		if isSuccessStatus(env.StatusCode) && env.Error == nil && tc.respSize > 0 {
			s.prewarmer.Learn(tc.procedure, tc.payload, tc.respSize)
		}
	default:
		mu.Unlock()
	}
}

func isSuccessStatus(code int) bool {
	return code == 200 || code == 0
}

// handleGenericWebSocket transparently proxies other WS paths (/voice/ws, /remote/live-browser/ws, etc.).
func (s *Server) handleGenericWebSocket(w http.ResponseWriter, r *http.Request) {
	var subprotocols []string
	if sp := r.Header.Get("Sec-WebSocket-Protocol"); sp != "" {
		for _, part := range strings.Split(sp, ",") {
			if t := strings.TrimSpace(part); t != "" {
				subprotocols = append(subprotocols, t)
			}
		}
	}
	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		Subprotocols:       subprotocols,
	})
	if err != nil {
		return
	}
	defer clientConn.Close(websocket.StatusNormalClosure, "")
	clientConn.SetReadLimit(wsReadLimit)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	upURL := fmt.Sprintf("ws://127.0.0.1:%d%s", s.hubPort, r.URL.RequestURI())
	upHdr := http.Header{}
	upHdr.Set("Origin", fmt.Sprintf("http://localhost:%d", s.hubPort))
	if tok := s.tokens.Token(); tok != "" {
		upHdr.Set("x-codeium-csrf-token", tok)
	}
	upConn, _, err := websocket.Dial(ctx, upURL, &websocket.DialOptions{
		Host:         fmt.Sprintf("localhost:%d", s.hubPort),
		HTTPHeader:   upHdr,
		Subprotocols: subprotocols,
	})
	if err != nil {
		_ = clientConn.Close(websocket.StatusTryAgainLater, "upstream unavailable")
		return
	}
	defer upConn.Close(websocket.StatusNormalClosure, "")
	upConn.SetReadLimit(wsReadLimit)

	errCh := make(chan error, 2)
	pipe := func(dst, src *websocket.Conn) {
		for {
			typ, data, err := src.Read(ctx)
			if err != nil {
				errCh <- err
				return
			}
			if err := dst.Write(ctx, typ, data); err != nil {
				errCh <- err
				return
			}
		}
	}
	go pipe(upConn, clientConn)
	go pipe(clientConn, upConn)
	<-errCh
	cancel()
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}
