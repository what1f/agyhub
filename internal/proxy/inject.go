package proxy

import (
	"bytes"
	"encoding/json"
	"regexp"

	"github.com/what1f/agyhub/internal/pwa"
)

var (
	appConfigRe = regexp.MustCompile(`window\.__APP_CONFIG__\s*=\s*(\{.*?\});`)
	assetHrefRe = regexp.MustCompile(`(?:src|href)="(/[^"]+\.(?:js|css)(?:\?[^"]*)?)"`)
	mainScriptRe = regexp.MustCompile(`<script\s+src="(/main\.js(?:\?[^"]*)?)"></script>`)
)

// InjectCSRFToken populates window.__APP_CONFIG__.csrfToken with a non-empty token.
// Even if the upstream hub restarts later and rotates its CSRF token, the proxy
// transparently rewrites x-codeium-csrf-token on every HTTP & WS request so the client
// never needs to reload.
func InjectCSRFToken(html []byte, token string) []byte {
	if token == "" {
		token = "agyhub-proxy"
	}
	return appConfigRe.ReplaceAllFunc(html, func(match []byte) []byte {
		sub := appConfigRe.FindSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		var cfg map[string]any
		if err := json.Unmarshal(sub[1], &cfg); err != nil {
			return match
		}
		cfg["csrfToken"] = token
		encoded, err := json.Marshal(cfg)
		if err != nil {
			return match
		}
		return append(append([]byte("window.__APP_CONFIG__ = "), encoded...), ';')
	})
}

// ExtractStaticAssets parses versioned JS/CSS asset URLs referenced by index HTML.
func ExtractStaticAssets(html []byte) []string {
	matches := assetHrefRe.FindAllSubmatch(html, -1)
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		u := string(m[1])
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	// Defer main.js so Safari/Chrome paints the splash/snapshot on frame 1 while 4.1MB downloads over 5G.
	out = mainScriptRe.ReplaceAll(out, []byte(`<script defer src="$1"></script>`))
	return out
}

// InjectPage augments the hub HTML with CSRF token, PWA manifest/icons, T=0 WS/RPC shim,
// and instant last-frame DOM snapshot + splash fallback.
func InjectPage(html []byte, token string, assets *pwa.Assets, prewarm, snapshot bool) []byte {
	out := InjectCSRFToken(html, token)

	if !bytes.Contains(out, []byte("agyhub/manifest.webmanifest")) {
		low := bytes.ToLower(out)
		if idx := bytes.Index(low, []byte("</head>")); idx >= 0 {
			head := []byte(assets.HeadInject(prewarm, snapshot))
			buf := make([]byte, 0, len(out)+len(head))
			buf = append(buf, out[:idx]...)
			buf = append(buf, head...)
			buf = append(buf, out[idx:]...)
			out = buf
		}
	}

	if !bytes.Contains(out, []byte(`id="agyhub-splash"`)) {
		low := bytes.ToLower(out)
		if bIdx := bytes.Index(low, []byte("<body")); bIdx >= 0 {
			if end := bytes.IndexByte(low[bIdx:], '>'); end >= 0 {
				pos := bIdx + end + 1
				body := []byte(assets.BodyInject())
				buf := make([]byte, 0, len(out)+len(body))
				buf = append(buf, out[:pos]...)
				buf = append(buf, body...)
				buf = append(buf, out[pos:]...)
				out = buf
			}
		}
	}
	// Defer main.js so Safari/Chrome paints the splash/snapshot on frame 1 while 4.1MB downloads over 5G.
	out = mainScriptRe.ReplaceAll(out, []byte(`<script defer src="$1"></script>`))
	return out
}
