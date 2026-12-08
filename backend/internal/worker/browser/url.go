package browser

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
)

// AboutBlank is the one URL outside http and https that a browser tab may
// open: the empty page of a tab that a user opened without a URL.
const AboutBlank = "about:blank"

// ErrURLNotAllowed is the error of a URL that URLAllowed refuses.
var ErrURLNotAllowed = errors.New("the URL is not allowed in a browser tab")

// URLAllowed is the one URL rule of non-offline browser tabs. It applies to
// every URL that a caller gives (a tab's payload, goto, open, page new) and to
// the URL that the Worker stores: an http or https URL that parses with a
// non-reserved host, or exactly about:blank. javascript:, file:, data:,
// chrome:, and reserved *.doc.leapmux.* hosts are refused.
func URLAllowed(raw string) error {
	return URLAllowedForMode(raw, false)
}

// parseAllowedURL checks raw against the browser URL allowlist and returns the
// parsed URL with its lowercased scheme, or a nil URL for exact about:blank.
func parseAllowedURL(raw string, allowOfflineDocuments bool) (*url.URL, string, error) {
	if raw == AboutBlank {
		return nil, "", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %q does not parse: %v", ErrURLNotAllowed, raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
	default:
		return nil, "", fmt.Errorf("%w: %q must be an http or https URL, or about:blank", ErrURLNotAllowed, raw)
	}
	if u.Opaque != "" || u.Hostname() == "" {
		return nil, "", fmt.Errorf("%w: %q has no host", ErrURLNotAllowed, raw)
	}
	if !allowOfflineDocuments && isReservedDocumentHost(u.Hostname()) {
		return nil, "", fmt.Errorf("%w: %q uses a reserved offline document host", ErrURLNotAllowed, raw)
	}
	return u, scheme, nil
}

// URLAllowedForMode applies URLAllowed and permits reserved *.doc.leapmux.*
// hosts only when allowOfflineDocuments is true.
func URLAllowedForMode(raw string, allowOfflineDocuments bool) error {
	_, _, err := parseAllowedURL(raw, allowOfflineDocuments)
	return err
}

// cdpTargetURLAllowed reports whether a Chromium target URL belongs to web
// content that a raw CDP client may observe or attach to.
//
// In addition to URLAllowedForMode, it admits:
//   - empty URLs (newly created targets before their first navigation);
//   - about:blank with optional query or fragment, and about:srcdoc (case-insensitively);
//   - data: URLs (case-insensitively);
//   - blob: URLs wrapping an opaque null/ origin or an allowed http(s) URL;
//   - filesystem: URLs wrapping an allowed http(s) URL.
func cdpTargetURLAllowed(raw string, allowOfflineDocuments bool) bool {
	if raw == "" {
		return true
	}
	if hasCaseInsensitivePrefix(raw, "data:") {
		return true
	}
	if inner, ok := cutCaseInsensitivePrefix(raw, "blob:"); ok {
		if hasCaseInsensitivePrefix(inner, "null/") {
			return true
		}
		u, _, err := parseAllowedURL(inner, allowOfflineDocuments)
		return err == nil && u != nil
	}
	if inner, ok := cutCaseInsensitivePrefix(raw, "filesystem:"); ok {
		u, _, err := parseAllowedURL(inner, allowOfflineDocuments)
		return err == nil && u != nil
	}
	if hasCaseInsensitivePrefix(raw, "about:") {
		u, err := url.Parse(raw)
		if err != nil || u.Host != "" {
			return false
		}
		return strings.EqualFold(u.Opaque, "blank") || strings.EqualFold(u.Opaque, "srcdoc")
	}
	return URLAllowedForMode(raw, allowOfflineDocuments) == nil
}

// SanitizeProvenanceURL returns a query-, fragment-, and credential-free URL
// suitable for durable artifact provenance metadata. Returns "" for empty,
// unparseable, reserved offline document, over-limit, or non-http(s) URLs
// (except exact "about:blank").
func SanitizeProvenanceURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, scheme, err := parseAllowedURL(raw, false)
	if err != nil {
		return ""
	}
	if u == nil {
		return AboutBlank
	}
	clean := url.URL{
		Scheme:  scheme,
		Host:    u.Host,
		Path:    u.Path,
		RawPath: u.RawPath,
	}
	out := clean.String()
	if utf8.RuneCountInString(out) > contracts.MaxArtifactProvenanceUrlChars {
		return ""
	}
	return out
}
