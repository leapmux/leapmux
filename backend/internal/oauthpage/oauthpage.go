// Package oauthpage holds the shared Warm Precision document shell, stylesheet,
// security headers, and official LeapMux brand mark for Go-rendered OAuth
// pages.
//
// Both the Hub's authorization server (internal/hub/service) and the
// client-side loopback callback listener (loopbackauth) serve standalone HTML
// documents outside the SPA bundle. Sharing one shell keeps the transition from
// /oauth/authorize to the loopback callback visually continuous in both light
// and dark modes without duplicating CSS or brand artwork.
package oauthpage

import (
	"bytes"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
)

// BrandIconSVG is the inline official LeapMux mark rendered at 48x48 for
// built-in LeapMux apps on server-rendered OAuth pages. Its geometry is pinned
// to icons/leapmux-icon.svg by oauthpage_test.go.
const BrandIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="48" height="48" class="app-icon" aria-hidden="true">` +
	`<rect width="64" height="64" rx="14" fill="#0D9488"/>` +
	`<path d="M16 20 L30 32 L16 44" fill="none" stroke="#FFFFFF" stroke-width="7" stroke-linecap="round" stroke-linejoin="round"/>` +
	`<path d="M44 17 L48 28 L58 32 L48 36 L44 47 L40 36 L30 32 L40 28 Z" fill="#F59E0B"/>` +
	`</svg>`

// FaviconDataURI is the official LeapMux mark encoded as an inline data URI so
// standalone pages (including the short-lived loopback callback listener) show
// the brand icon in the browser tab without an external asset request.
const FaviconDataURI = `data:image/svg+xml,%3Csvg%20xmlns='http://www.w3.org/2000/svg'%20viewBox='0%200%2064%2064'%3E` +
	`%3Crect%20width='64'%20height='64'%20rx='14'%20fill='%230D9488'/%3E` +
	`%3Cpath%20d='M16%2020%20L30%2032%20L16%2044'%20fill='none'%20stroke='%23FFFFFF'%20stroke-width='7'%20stroke-linecap='round'%20stroke-linejoin='round'/%3E` +
	`%3Cpath%20d='M44%2017%20L48%2028%20L58%2032%20L48%2036%20L44%2047%20L40%2036%20L30%2032%20L40%2028%20Z'%20fill='%23F59E0B'/%3E` +
	`%3C/svg%3E`

// SuccessIconSVG is the crisp check mark drawn inside a success status badge.
const SuccessIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="20 6 9 17 4 12"/></svg>`

// ErrorIconSVG is the crisp cross mark drawn inside an error status badge.
const ErrorIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>`

// BaseCSS is the shared Warm Precision stylesheet spliced into every
// server-rendered OAuth document: the generated default palette (light and
// prefers-color-scheme: dark), the generated structural design tokens, and the
// shared card, typography, identity, status-badge, and alert rules.
const BaseCSS = `
` + contracts.OAuthPagePaletteCSS + `
` + contracts.OAuthPageDesignTokensCSS + `
* { box-sizing: border-box; }
body {
  margin: 0;
  min-height: 100dvh;
  display: flex;
  flex-direction: column;
  padding: 48px 16px;
  background: var(--background);
  color: var(--foreground);
  font: 14px/1.5 var(--font-sans);
}
main { width: 100%; max-width: 520px; margin: auto; }
.card {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: var(--radius-large);
  padding: 24px;
}
h1 { font-size: 20px; font-weight: 600; margin: 0 0 16px; }
p { margin: 0 0 12px; }
p:last-child { margin-bottom: 0; }
.muted { color: var(--muted-foreground); }
.alert {
  border: 1px solid var(--border);
  border-left: 3px solid var(--danger);
  background: var(--danger-subtle);
  color: var(--danger-text);
  padding: 8px 12px;
  border-radius: var(--radius-medium);
  margin: 0 0 12px;
}
.identity { display: flex; align-items: center; gap: 12px; margin: 0 0 16px; }
.identity img, .identity .app-icon, .monogram {
  width: 48px;
  height: 48px;
  border-radius: var(--radius-large);
  flex: none;
  display: block;
}
.monogram {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--muted);
  color: var(--muted-foreground);
  font-size: 24px;
}
.identity strong { font-size: 18px; }
.status-heading { display: flex; align-items: center; gap: 10px; margin: 0 0 12px; }
.status-heading h1 { margin: 0; }
.status-badge {
  width: 24px;
  height: 24px;
  border-radius: var(--radius-full);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}
.status-badge svg { width: 14px; height: 14px; display: block; }
.status-success { background: var(--success-subtle); color: var(--success-text); }
.status-danger { background: var(--danger-subtle); color: var(--danger-text); }
`

// Chrome builds the shared HTML document shell around BaseCSS and any
// caller-specific CSS rules. Callers define the "body" block and may optionally
// override "title" or "pageClass" in a subsequent Parse call (see Parse).
func Chrome(extraCSS string) string {
	return `<!doctype html><html><head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width, initial-scale=1"/>
<link rel="icon" href="` + FaviconDataURI + `" type="image/svg+xml"/>
<title>{{block "title" .}}LeapMux{{end}}</title>
<style>` + BaseCSS + extraCSS + `</style>
</head><body>
<main class="card{{block "pageClass" .}}{{end}}">
{{block "body" .}}{{end}}
</main>
</body></html>`
}

// Parse compiles one standalone OAuth page from Chrome(extraCSS) plus a
// template fragment that defines "body" and may override "title" or
// "pageClass". Parsing the fragment in a second Parse call allows it to
// redefine non-empty blocks from Chrome cleanly.
func Parse(name, extraCSS, fragment string) *template.Template {
	base := template.Must(template.New(name).Parse(Chrome(extraCSS)))
	return template.Must(base.Parse(fragment))
}

// PolicyOptions configures the per-surface Content-Security-Policy allowances.
type PolicyOptions struct {
	// AllowSelfImg permits same-origin images (img-src 'self' data:), required
	// by Hub pages that render verified third-party app icons from
	// /oauth/apps/<client_id>/icon. False restricts img-src to data:.
	AllowSelfImg bool
	// FormAction sets the CSP form-action directive (for example "'self'" or
	// "'self' http://127.0.0.1:54321"). Empty sets form-action 'none'.
	FormAction string
}

// Write renders tmpl into a buffer first and then writes the full HTML response
// with strict security headers. Buffering prevents a mid-template failure from
// sending a truncated page to the browser.
func Write(w http.ResponseWriter, status int, tmpl *template.Template, data any, opts PolicyOptions) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		slog.Error("render authorization page", "template", tmpl.Name(), "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	imgSrc := "data:"
	if opts.AllowSelfImg {
		imgSrc = "'self' data:"
	}
	formAction := "'none'"
	if opts.FormAction != "" {
		formAction = opts.FormAction
	}
	w.Header().Set("Content-Security-Policy", strings.Join([]string{
		"default-src 'none'",
		"style-src 'unsafe-inline'",
		"img-src " + imgSrc,
		"form-action " + formAction,
		"frame-ancestors 'none'",
		"base-uri 'none'",
	}, "; "))
	w.Header().Set("X-Frame-Options", "DENY")
	// Not "no-referrer": a form of such a page sends "Origin: null", and the origin
	// check of the Hub then refuses the page's own form.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// MonogramOf is the first letter of a name, upper-cased, for the neutral square
// rendered when an app has no icon. It skips non-letter prefixes (emoji,
// punctuation) and returns "?" when no letter is present.
func MonogramOf(name string) string {
	for _, r := range name {
		if unicode.IsLetter(r) {
			return strings.ToUpper(string(r))
		}
	}
	return "?"
}
