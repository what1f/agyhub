package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

const CookieName = "agyhub_auth"

type Guard struct {
	mode        string // "token" | "none"
	token       string
	cookieValue string
}

func NewGuard(mode, token string) *Guard {
	g := &Guard{
		mode:  mode,
		token: token,
	}
	if mode == "token" && token != "" {
		g.cookieValue = deriveCookie(token)
	}
	return g
}

func deriveCookie(token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("agyhub-session-v1"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (g *Guard) Enabled() bool {
	return g.mode == "token" && g.token != ""
}

func (g *Guard) Token() string {
	return g.token
}

func (g *Guard) VerifyToken(candidate string) bool {
	if !g.Enabled() {
		return true
	}
	c := strings.TrimSpace(candidate)
	if len(c) != len(g.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c), []byte(g.token)) == 1
}

func (g *Guard) IsAuthenticated(r *http.Request) bool {
	if !g.Enabled() {
		return true
	}
	if ck, err := r.Cookie(CookieName); err == nil && len(ck.Value) == len(g.cookieValue) {
		if subtle.ConstantTimeCompare([]byte(ck.Value), []byte(g.cookieValue)) == 1 {
			return true
		}
	}
	if hdr := r.Header.Get("X-Agyhub-Token"); hdr != "" && g.VerifyToken(hdr) {
		return true
	}
	if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
		if g.VerifyToken(strings.TrimPrefix(authz, "Bearer ")) {
			return true
		}
	}
	return false
}

func (g *Guard) SetSessionCookie(w http.ResponseWriter, r *http.Request) {
	if !g.Enabled() {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    g.cookieValue,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   365 * 24 * 3600,
	})
}

func (g *Guard) PairURL(baseURL string) string {
	base := strings.TrimRight(baseURL, "/")
	if !g.Enabled() {
		return base + "/"
	}
	return base + "/agyhub/pair?t=" + url.QueryEscape(g.token)
}

func (g *Guard) HandlePair(w http.ResponseWriter, r *http.Request) {
	if !g.Enabled() {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	tok := r.URL.Query().Get("t")
	if !g.VerifyToken(tok) {
		w.WriteHeader(http.StatusUnauthorized)
		g.ServeLoginPage(w, r, "Invalid token")
		return
	}
	g.SetSessionCookie(w, r)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/?_fresh=1", http.StatusFound)
}

func (g *Guard) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var tok string
	ct := r.Header.Get("Content-Type")
	if strings.Contains(ct, "application/json") {
		var body struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
		tok = body.Token
	} else {
		_ = r.ParseForm()
		tok = r.FormValue("token")
	}

	if !g.VerifyToken(tok) {
		if strings.Contains(ct, "application/json") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		g.ServeLoginPage(w, r, "Invalid token")
		return
	}

	g.SetSessionCookie(w, r)
	w.Header().Set("Cache-Control", "no-store")
	if strings.Contains(ct, "application/json") {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (g *Guard) ServeLoginPage(w http.ResponseWriter, _ *http.Request, errMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	errHTML := ""
	if errMsg != "" {
		errHTML = fmt.Sprintf(`<p class="err">%s</p>`, html.EscapeString(errMsg))
	}
	page := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover,maximum-scale=1">
<meta name="apple-mobile-web-app-capable" content="yes">
<meta name="apple-mobile-web-app-title" content="Antigravity">
<link rel="apple-touch-icon" sizes="180x180" href="/agyhub/icons/apple-touch-icon.png">
<link rel="manifest" href="/agyhub/manifest.webmanifest">
<title>Antigravity</title>
<style>
:root{--bg:#ffffff;--fg:#111113;--muted:#6e6e73;--border:rgba(0,0,0,.12);--input:#f5f5f7;--btn:#111113;--btn-fg:#ffffff;--err:#d93025}
@media(prefers-color-scheme:dark){:root{--bg:#070708;--fg:#f5f5f7;--muted:#8e8e93;--border:rgba(255,255,255,.14);--input:#141416;--btn:#f5f5f7;--btn-fg:#070708;--err:#ff6961}}
*{box-sizing:border-box}
html,body{height:100%%;margin:0;background:var(--bg);color:var(--fg);font-family:-apple-system,BlinkMacSystemFont,"SF Pro Text",system-ui,sans-serif;-webkit-font-smoothing:antialiased}
main{min-height:100%%;display:flex;align-items:center;justify-content:center;padding:24px env(safe-area-inset-right) 24px env(safe-area-inset-left)}
form{width:100%%;max-width:320px;display:flex;flex-direction:column;align-items:center;gap:18px}
img{width:64px;height:64px;border-radius:16px}
.row{width:100%%;display:flex;align-items:center;gap:8px;padding:6px 6px 6px 14px;background:var(--input);border:1px solid var(--border);border-radius:14px}
input{flex:1;min-width:0;border:0;background:transparent;color:var(--fg);font-size:15px;outline:none;font-family:ui-monospace,SFMono-Regular,Menlo,monospace}
input::placeholder{color:var(--muted);font-family:-apple-system,BlinkMacSystemFont,system-ui,sans-serif}
button{width:34px;height:34px;border:0;border-radius:10px;background:var(--btn);color:var(--btn-fg);display:flex;align-items:center;justify-content:center;cursor:pointer;flex-shrink:0}
button:active{opacity:.8}
.err{margin:0;font-size:13px;color:var(--err)}
</style>
</head>
<body>
<main>
  <form method="POST" action="/agyhub/login" autocomplete="off">
    <img src="/agyhub/icons/icon-192.png" alt="">
    <div class="row">
      <input name="token" type="password" placeholder="Token" autofocus required autocapitalize="off" autocorrect="off" spellcheck="false">
      <button type="submit" aria-label="Sign in">
        <svg width="16" height="16" viewBox="0 0 16 16" fill="none"><path d="M8 12.5V3.5M8 3.5L4 7.5M8 3.5L12 7.5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>
      </button>
    </div>
    %s
  </form>
</main>
</body>
</html>`, errHTML)
	_, _ = w.Write([]byte(page))
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
}
