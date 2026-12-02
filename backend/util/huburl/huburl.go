// Package huburl canonicalizes Hub URLs and compares Hub origins across the
// backend and desktop packages.
package huburl

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"

	"github.com/leapmux/leapmux/locallisten"
)

// EffectivePort returns u's explicit port (normalized when numeric and
// non-zero), or the default port for http/ws ("80") and https/wss ("443"). It
// returns "" for a nil URL or a scheme without a default port and no explicit
// port.
func EffectivePort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return normalizePort(p)
	}
	return defaultPort(strings.ToLower(u.Scheme))
}

// Origin returns the canonical scheme://host:port origin for u. It normalizes
// IPv6 literals, strips a trailing DNS root dot, applies IDNA ASCII
// lowercasing, and always includes the effective port. It rejects a nil URL, a
// missing scheme or host, an invalid IDNA host, or a scheme with neither an
// explicit port nor a known default port.
func Origin(u *url.URL) (string, error) {
	if u == nil {
		return "", errors.New("hub URL is missing")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "" {
		return "", errors.New("hub URL is missing a scheme")
	}
	host, err := normalizeHost(u.Hostname())
	if err != nil {
		return "", err
	}
	if host == "" {
		return "", errors.New("hub URL is missing a host")
	}
	port := EffectivePort(u)
	if port == "" {
		return "", fmt.Errorf("hub URL scheme %q has no default port", u.Scheme)
	}
	return scheme + "://" + net.JoinHostPort(host, port), nil
}

// SameOrigin reports whether u and base share the same canonical origin
// (scheme, normalized host, and effective port). It returns false if either
// URL cannot produce a valid origin.
func SameOrigin(u, base *url.URL) bool {
	left, leftErr := Origin(u)
	right, rightErr := Origin(base)
	return leftErr == nil && rightErr == nil && left == right
}

// Canonical returns the normalized form of raw for storage, display, and
// comparison.
//
// Surrounding whitespace is trimmed. Local IPC URLs (unix:/npipe:) are
// returned verbatim after trimming because socket and pipe paths are case- and
// slash-sensitive. Parseable URLs with a host have their scheme lowercased,
// their hostname normalized (trailing DNS dot stripped, IPv6 normalized, IDNA
// ASCII lowercased), default ports stripped (:80 for http/ws, :443 for
// https/wss), and trailing slashes trimmed from the path while preserving path
// case and query strings. Unparseable or hostless inputs fall back to trimming
// trailing slashes.
func Canonical(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || locallisten.IsLocal(trimmed) {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return strings.TrimRight(trimmed, "/")
	}

	u.Scheme = strings.ToLower(u.Scheme)

	rawHost := u.Hostname()
	host, normErr := normalizeHost(rawHost)
	if normErr != nil {
		host = strings.ToLower(strings.TrimSuffix(rawHost, "."))
	}

	port := normalizePort(u.Port())
	if port != "" && port == defaultPort(u.Scheme) {
		port = ""
	}

	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}

	u.Path = strings.TrimRight(u.Path, "/")
	if u.RawPath != "" {
		u.RawPath = strings.TrimRight(u.RawPath, "/")
	}
	return u.String()
}

// Same reports whether a and b identify the same non-empty Hub URL after
// canonicalization.
func Same(a, b string) bool {
	ca := Canonical(a)
	cb := Canonical(b)
	return ca != "" && ca == cb
}

func defaultPort(scheme string) string {
	switch scheme {
	case "https", "wss":
		return "443"
	case "http", "ws":
		return "80"
	default:
		return ""
	}
}

func normalizePort(rawPort string) string {
	if rawPort == "" {
		return ""
	}
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err == nil && port != 0 {
		return strconv.FormatUint(port, 10)
	}
	return rawPort
}

func normalizeHost(rawHost string) (string, error) {
	host := strings.TrimSuffix(rawHost, ".")
	if ip := net.ParseIP(host); ip != nil {
		return ip.String(), nil
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil {
		return "", fmt.Errorf("normalize Hub host: %w", err)
	}
	return strings.ToLower(ascii), nil
}
