package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"

	"github.com/what1f/agyhub/internal/auth"
	"github.com/what1f/agyhub/internal/hub"
	"github.com/what1f/agyhub/internal/pwa"
)

type Options struct {
	HubPort   int
	Tokens    *hub.TokenProvider
	Guard     *auth.Guard
	Assets    *pwa.Assets
	Prewarmer *Prewarmer
	Prewarm   bool
	Snapshot  bool
}

type cachedAsset struct {
	ctype     string
	etag      string
	immutable bool
	raw       []byte
	gz        []byte
	br        []byte
}

type Server struct {
	hubPort   int
	tokens    *hub.TokenProvider
	guard     *auth.Guard
	assets    *pwa.Assets
	prewarmer *Prewarmer
	prewarm   bool
	snapshot  bool

	httpClient *http.Client
	revProxy   *httputil.ReverseProxy

	cacheMu    sync.RWMutex
	assetCache map[string]*cachedAsset
	indexAssets []string
}

var refererOriginRe = regexp.MustCompile(`^https?://[^/]+`)

func NewServer(opts Options) *Server {
	targetURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", opts.HubPort))
	transport := &http.Transport{
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     90 * time.Second,
	}

	s := &Server{
		hubPort:   opts.HubPort,
		tokens:    opts.Tokens,
		guard:     opts.Guard,
		assets:    opts.Assets,
		prewarmer: opts.Prewarmer,
		prewarm:   opts.Prewarm,
		snapshot:  opts.Snapshot,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   30 * time.Second,
		},
		assetCache: make(map[string]*cachedAsset),
	}

	rp := httputil.NewSingleHostReverseProxy(targetURL)
	rp.Transport = transport
	rp.FlushInterval = 20 * time.Millisecond // low latency for SSE / streaming RPCs
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		hostLocal := fmt.Sprintf("localhost:%d", s.hubPort)
		originLocal := fmt.Sprintf("http://localhost:%d", s.hubPort)
		req.Host = hostLocal
		if req.Header.Get("Origin") != "" {
			req.Header.Set("Origin", originLocal)
		}
		if ref := req.Header.Get("Referer"); ref != "" {
			req.Header.Set("Referer", refererOriginRe.ReplaceAllString(ref, originLocal))
		}
		// Transparently inject live hub CSRF token on HTTP RPC requests.
		if tok := s.tokens.Token(); tok != "" {
			if req.Header.Get("x-codeium-csrf-token") != "" || req.Method == http.MethodPost {
				req.Header.Set("x-codeium-csrf-token", tok)
			}
			if req.Header.Get("x-antigravity-csrf-token") != "" {
				req.Header.Set("x-antigravity-csrf-token", tok)
			}
		}
		req.Header.Del("Cookie") // Do not leak agyhub auth cookie to upstream hub.
	}
	s.revProxy = rp

	return s
}

// WarmStaticCache pre-fetches & Brotli-compresses versioned index assets (like 15MB main.js)
// in the background so the very first phone visit gets an instant compressed transfer.
func (s *Server) WarmStaticCache(ctx context.Context) {
	assets := s.discoverIndexAssets(ctx)
	for _, u := range assets {
		select {
		case <-ctx.Done():
			return
		default:
			_, _ = s.getOrFetchAsset(ctx, u)
		}
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path

	// 1. Public agyhub endpoints (always accessible before auth)
	// Note: /agyhub/sw.js stays public (contains no secrets) so browsers can always update
	// stale service workers and clear old cached shells after auth/token changes.
	switch {
	case p == "/agyhub/health":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = fmt.Fprintf(w, `{"ok":true,"hub_port":%d,"auth":%t,"prewarm_count":%d}`,
			s.hubPort, s.guard.Enabled(), s.prewarmerCount())
		return
	case p == "/agyhub/pair":
		s.guard.HandlePair(w, r)
		return
	case p == "/agyhub/login":
		s.guard.HandleLogin(w, r)
		return
	case strings.HasPrefix(p, "/agyhub/icons/"):
		s.serveIcon(w, r, strings.TrimPrefix(p, "/agyhub/icons/"))
		return
	case p == "/agyhub/manifest.webmanifest":
		s.serveManifest(w, r)
		return
	case p == "/agyhub/sw.js":
		s.serveSW(w, r)
		return
	}

	// 2. Enforce authentication for everything else
	if !s.guard.IsAuthenticated(r) {
		if isHTMLNavigation(r) {
			w.WriteHeader(http.StatusUnauthorized)
			s.guard.ServeLoginPage(w, r, "")
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// 4. WebSocket endpoints
	if p == "/connect-websocket" {
		s.handleConnectWebSocket(w, r)
		return
	}
	if isWebSocketUpgrade(r) {
		s.handleGenericWebSocket(w, r)
		return
	}

	// 5. Cached + Brotli-compressed static assets
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && isCacheableStatic(p) {
		if s.serveCachedStatic(w, r) {
			return
		}
	}

	// 6. HTML navigation: fetch uncompressed, inject PWA/shim/snapshot, serve compressed
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && (p == "/" || isHTMLNavigation(r)) {
		if s.serveInjectedHTML(w, r) {
			return
		}
	}

	// 7. Everything else: streaming reverse proxy (HTTP RPCs, SSE, uploads, etc.)
	s.revProxy.ServeHTTP(w, r)
}

func (s *Server) prewarmerCount() int {
	if s.prewarmer == nil {
		return 0
	}
	return s.prewarmer.Count()
}

func (s *Server) serveIcon(w http.ResponseWriter, r *http.Request, name string) {
	clean := path.Base(name)
	data, ok := s.assets.Icons[clean]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=86400")
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *Server) serveManifest(w http.ResponseWriter, r *http.Request) {
	authed := s.guard.IsAuthenticated(r)
	token := ""
	if authed && s.guard.Enabled() {
		token = s.guard.Token()
	}
	body := s.assets.BuildManifest(authed, token)
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func (s *Server) serveSW(w http.ResponseWriter, r *http.Request) {
	assets := s.discoverIndexAssets(r.Context())
	body := s.assets.BuildSW(assets)
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Service-Worker-Allowed", "/")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func (s *Server) discoverIndexAssets(ctx context.Context) []string {
	s.cacheMu.RLock()
	if len(s.indexAssets) > 0 {
		out := append([]string(nil), s.indexAssets...)
		s.cacheMu.RUnlock()
		return out
	}
	s.cacheMu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", s.hubPort), nil)
	if err != nil {
		return nil
	}
	req.Host = fmt.Sprintf("localhost:%d", s.hubPort)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil
	}
	assets := ExtractStaticAssets(body)
	if len(assets) > 0 {
		s.cacheMu.Lock()
		s.indexAssets = assets
		s.cacheMu.Unlock()
	}
	return assets
}

func (s *Server) serveInjectedHTML(w http.ResponseWriter, r *http.Request) bool {
	upURL := fmt.Sprintf("http://127.0.0.1:%d%s", s.hubPort, r.URL.RequestURI())
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, upURL, nil)
	if err != nil {
		return false
	}
	req.Host = fmt.Sprintf("localhost:%d", s.hubPort)
	req.Header.Set("Accept", "text/html,*/*")
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		http.Error(w, "upstream agy --hub unreachable", http.StatusBadGateway)
		return true
	}
	defer resp.Body.Close()

	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(ctype, "text/html") {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		http.Error(w, "failed reading upstream html", http.StatusBadGateway)
		return true
	}

	// Update discovered asset list from live index HTML.
	if assets := ExtractStaticAssets(raw); len(assets) > 0 {
		s.cacheMu.Lock()
		s.indexAssets = assets
		s.cacheMu.Unlock()
	}

	injected := InjectPage(raw, s.tokens.Token(), s.assets, s.prewarm, s.snapshot)

	// Copy safe headers & write compressed if client accepts br/gzip.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Accept-Encoding")
	writeCompressed(w, r, resp.StatusCode, injected)
	return true
}

func (s *Server) serveCachedStatic(w http.ResponseWriter, r *http.Request) bool {
	key := r.URL.RequestURI()
	entry, err := s.getOrFetchAsset(r.Context(), key)
	if err != nil || entry == nil {
		return false
	}
	if entry.etag != "" {
		w.Header().Set("ETag", entry.etag)
		if inm := r.Header.Get("If-None-Match"); inm != "" && inm == entry.etag {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
	}
	if entry.ctype != "" {
		w.Header().Set("Content-Type", entry.ctype)
	}
	if entry.immutable {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	w.Header().Set("Vary", "Accept-Encoding")

	ae := r.Header.Get("Accept-Encoding")
	var payload []byte
	switch {
	case len(entry.br) > 0 && strings.Contains(ae, "br"):
		w.Header().Set("Content-Encoding", "br")
		payload = entry.br
	case len(entry.gz) > 0 && strings.Contains(ae, "gzip"):
		w.Header().Set("Content-Encoding", "gzip")
		payload = entry.gz
	default:
		payload = entry.raw
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(payload)
	}
	return true
}

func (s *Server) getOrFetchAsset(ctx context.Context, reqURI string) (*cachedAsset, error) {
	s.cacheMu.RLock()
	if hit, ok := s.assetCache[reqURI]; ok {
		s.cacheMu.RUnlock()
		return hit, nil
	}
	s.cacheMu.RUnlock()

	upURL := fmt.Sprintf("http://127.0.0.1:%d%s", s.hubPort, reqURI)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upURL, nil)
	if err != nil {
		return nil, err
	}
	req.Host = fmt.Sprintf("localhost:%d", s.hubPort)
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream status %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 40<<20))
	if err != nil {
		return nil, err
	}

	entry := &cachedAsset{
		ctype:     resp.Header.Get("Content-Type"),
		etag:      resp.Header.Get("ETag"),
		immutable: strings.Contains(reqURI, "?v=") || strings.Contains(reqURI, "&v="),
		raw:       raw,
	}

	if shouldCompressType(entry.ctype) && len(raw) >= 1024 {
		entry.br = compressBrotli(raw)
		entry.gz = compressGzip(raw)
	}

	s.cacheMu.Lock()
	if len(s.assetCache) < 64 {
		s.assetCache[reqURI] = entry
	}
	s.cacheMu.Unlock()
	return entry, nil
}

func isHTMLNavigation(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Mode"), "navigate") {
		return true
	}
	acc := r.Header.Get("Accept")
	return strings.Contains(acc, "text/html") && !strings.Contains(r.URL.Path, ".")
}

func isCacheableStatic(p string) bool {
	if strings.HasPrefix(p, "/i18n/") && strings.HasSuffix(p, ".json") {
		return true
	}
	ext := strings.ToLower(path.Ext(p))
	switch ext {
	case ".js", ".mjs", ".css", ".woff", ".woff2", ".ttf", ".otf", ".svg", ".png", ".jpg", ".jpeg", ".webp", ".ico", ".wasm":
		return true
	}
	return false
}

func shouldCompressType(ct string) bool {
	l := strings.ToLower(ct)
	return strings.Contains(l, "javascript") ||
		strings.Contains(l, "text/") ||
		strings.Contains(l, "json") ||
		strings.Contains(l, "svg") ||
		strings.Contains(l, "wasm")
}

func compressBrotli(raw []byte) []byte {
	var buf bytes.Buffer
	bw := brotli.NewWriterLevel(&buf, 5)
	if _, err := bw.Write(raw); err != nil {
		return nil
	}
	if err := bw.Close(); err != nil {
		return nil
	}
	return buf.Bytes()
}

func compressGzip(raw []byte) []byte {
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil
	}
	if _, err := gw.Write(raw); err != nil {
		return nil
	}
	if err := gw.Close(); err != nil {
		return nil
	}
	return buf.Bytes()
}

func writeCompressed(w http.ResponseWriter, r *http.Request, status int, raw []byte) {
	ae := r.Header.Get("Accept-Encoding")
	var payload []byte
	switch {
	case len(raw) >= 512 && strings.Contains(ae, "br"):
		if br := compressBrotli(raw); len(br) > 0 {
			w.Header().Set("Content-Encoding", "br")
			payload = br
		}
	case len(raw) >= 512 && strings.Contains(ae, "gzip"):
		if gz := compressGzip(raw); len(gz) > 0 {
			w.Header().Set("Content-Encoding", "gzip")
			payload = gz
		}
	}
	if payload == nil {
		payload = raw
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(payload)
	}
}
