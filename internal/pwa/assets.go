package pwa

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

//go:embed sw.js
var swTemplate string

//go:embed shim.js
var ShimJS string

type Assets struct {
	Icons      map[string][]byte
	IconHashes map[string]string
}

func NewAssets(iconsDir string) *Assets {
	icons := EnsureIcons(iconsDir)
	hashes := make(map[string]string, len(icons))
	for name, raw := range icons {
		sum := sha256.Sum256(raw)
		hashes[name] = hex.EncodeToString(sum[:5])
	}
	return &Assets{
		Icons:      icons,
		IconHashes: hashes,
	}
}

func (a *Assets) IconURL(name string) string {
	h := a.IconHashes[name]
	if h == "" {
		return "/agyhub/icons/" + name
	}
	return "/agyhub/icons/" + name + "?v=" + h
}

// BuildManifest produces manifest.webmanifest.
// When authenticated with token auth enabled, start_url embeds /agyhub/pair?t=<token>
// so iOS "Add to Home Screen" transfers auth into the isolated standalone PWA container.
// Unauthenticated callers always receive start_url: "/".
func (a *Assets) BuildManifest(authenticated bool, authToken string) []byte {
	startURL := "/"
	if authenticated && authToken != "" {
		startURL = "/agyhub/pair?t=" + url.QueryEscape(authToken)
	}
	m := map[string]any{
		"name":             "Antigravity",
		"short_name":       "Antigravity",
		"start_url":        startURL,
		"scope":            "/",
		"display":          "standalone",
		"background_color": "#ffffff",
		"theme_color":      "#ffffff",
		"icons": []map[string]any{
			{"src": a.IconURL("icon-192.png"), "sizes": "192x192", "type": "image/png", "purpose": "any"},
			{"src": a.IconURL("icon-512.png"), "sizes": "512x512", "type": "image/png", "purpose": "any maskable"},
		},
	}
	raw, _ := json.Marshal(m)
	return raw
}

// ShellVersion returns a short hash of ShimJS + BootCSS so SW detects HTML shell upgrades.
func ShellVersion() string {
	h := sha256.New()
	h.Write([]byte(ShimJS))
	h.Write([]byte(BootCSS()))
	return hex.EncodeToString(h.Sum(nil)[:6])
}

// BuildSW compiles sw.js with version hash and precache asset list.
// Hashes swTemplate + precache + ShimJS + BootCSS so any shell/shim update automatically
// rotates VERSION and purges stale SHELL_CACHE entries on all clients.
func (a *Assets) BuildSW(precache []string) []byte {
	all := make([]string, 0, len(precache)+2)
	all = append(all, precache...)
	all = append(all, a.IconURL("icon-192.png"), a.IconURL("apple-touch-icon.png"))

	preJSON, _ := json.Marshal(all)
	h := sha256.New()
	h.Write([]byte(swTemplate))
	h.Write(preJSON)
	h.Write([]byte(ShimJS))
	h.Write([]byte(BootCSS()))
	ver := hex.EncodeToString(h.Sum(nil)[:6])

	out := strings.ReplaceAll(swTemplate, "__VERSION__", ver)
	out = strings.ReplaceAll(out, "__PRECACHE__", string(preJSON))
	return []byte(out)
}

// BootCSS styles the fallback splash and instant last-frame DOM snapshot overlay.
// Overrides agy --hub's `body{background-color:transparent}` (which causes iOS PWA
// to sample a black backing window for the status bar) and compiled_tailwind.css's
// dark `:root{--background:#101010}` fallback before main.js applies Light theme tokens.
func BootCSS() string {
	return `<style id="agyhub-boot-css">` +
		`:root{--agyhub-bg:#ffffff;--background:#ffffff;--shell:#ffffff;--sidebar:#f7f7f8;--content:#ffffff;--foreground:#111113;--secondary:rgba(0,0,0,.05);--muted:rgba(0,0,0,.04);--border:rgba(0,0,0,.08)}` +
		`@media(prefers-color-scheme:dark){:root{--agyhub-bg:#070708;--background:#070708;--shell:#111114;--sidebar:#111114;--content:#070708;--foreground:#ffffff;--secondary:rgba(255,255,255,.075);--muted:rgba(255,255,255,.042);--border:rgba(255,255,255,.06)}}` +
		`html,body{background-color:var(--agyhub-bg) !important}` +
		`#agyhub-splash{position:fixed;inset:0;z-index:2147483646;display:flex;align-items:center;justify-content:center;background:var(--agyhub-bg);transition:opacity .15s ease;pointer-events:none}` +
		`#agyhub-splash img{width:68px;height:68px;border-radius:16px;display:block}` +
		`#agyhub-snap{position:fixed;inset:0;z-index:2147483645;overflow:hidden;background:var(--agyhub-bg);transition:opacity .14s ease;pointer-events:none}` +
		`</style>`
}

func (a *Assets) HeadInject(prewarm, snapshot bool) string {
	optsJSON := fmt.Sprintf(`{"prewarm":%t,"snapshot":%t}`, prewarm, snapshot)
	return fmt.Sprintf(
		`<link rel="manifest" href="/agyhub/manifest.webmanifest">`+
			`<link rel="apple-touch-icon" sizes="180x180" href="%s">`+
			`<meta name="apple-mobile-web-app-capable" content="yes">`+
			`<meta name="mobile-web-app-capable" content="yes">`+
			`<meta name="apple-mobile-web-app-title" content="Antigravity">`+
			`<meta name="apple-mobile-web-app-status-bar-style" content="default">`+
			`<meta name="agyhub-shell" content="%s">`+
			`<meta id="agyhub-theme-color" name="theme-color" content="#ffffff">`+
			`%s`+
			`<script>window.__AGYHUB_OPTS__=%s;%s</script>`,
		a.IconURL("apple-touch-icon.png"),
		ShellVersion(),
		BootCSS(),
		optsJSON,
		ShimJS,
	)
}

func (a *Assets) BodyInject() string {
	return fmt.Sprintf(
		`<div id="agyhub-splash" aria-hidden="true"><img src="%s" alt=""></div>`+
			`<script>if(window.__agyhubRestoreSnap)window.__agyhubRestoreSnap();</script>`,
		a.IconURL("icon-192.png"),
	)
}
