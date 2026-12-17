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

// BuildSW compiles sw.js with version hash and precache asset list.
func (a *Assets) BuildSW(precache []string) []byte {
	all := make([]string, 0, len(precache)+2)
	all = append(all, precache...)
	all = append(all, a.IconURL("icon-192.png"), a.IconURL("apple-touch-icon.png"))

	preJSON, _ := json.Marshal(all)
	h := sha256.New()
	h.Write([]byte(swTemplate))
	h.Write(preJSON)
	ver := hex.EncodeToString(h.Sum(nil)[:6])

	out := strings.ReplaceAll(swTemplate, "__VERSION__", ver)
	out = strings.ReplaceAll(out, "__PRECACHE__", string(preJSON))
	return []byte(out)
}

// BootCSS styles the fallback splash and instant last-frame DOM snapshot overlay.
func BootCSS() string {
	return `<style id="agyhub-boot-css">` +
		`html{background:#ffffff}` +
		`@media(prefers-color-scheme:dark){html{background:#070708}}` +
		`#agyhub-splash{position:fixed;inset:0;z-index:2147483646;display:flex;align-items:center;justify-content:center;background:#ffffff;transition:opacity .15s ease;pointer-events:none}` +
		`@media(prefers-color-scheme:dark){#agyhub-splash{background:#070708}}` +
		`#agyhub-splash img{width:68px;height:68px;border-radius:16px;display:block}` +
		`#agyhub-snap{position:fixed;inset:0;z-index:2147483645;overflow:hidden;background:#ffffff;transition:opacity .14s ease;pointer-events:none}` +
		`@media(prefers-color-scheme:dark){#agyhub-snap{background:#070708}}` +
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
			`<meta name="theme-color" media="(prefers-color-scheme: light)" content="#ffffff">`+
			`<meta name="theme-color" media="(prefers-color-scheme: dark)" content="#070708">`+
			`%s`+
			`<script>window.__AGYHUB_OPTS__=%s;%s</script>`,
		a.IconURL("apple-touch-icon.png"),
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
