package httpsec

import (
	"cmp"
	"net/http"
	"net/url"
	"strings"
)

// StartedByAnotherDocument reports whether some other page caused this
// request, or can have caused it.
//
// The name states the RULE and not one of the header values it reads, because
// the rule spans two of them: "same-site" and "cross-site" both mean another
// document started this, and a caller that read a name quoting only
// "cross-site" would expect the sibling subdomain to be admitted.
//
// It reads Sec-Fetch-Site, the Fetch Metadata header a browser sets itself and
// a page cannot forge. The specification defines four values, and only two of
// them describe a request some other site caused:
//
//   - "same-origin" -- the app's own link or form. Allowed.
//   - "none" -- the user caused it directly: typed, bookmarked, or opened from
//     outside a page. Allowed, and it must be, or a bookmarked hub address
//     would stop working.
//   - "same-site" and "cross-site" -- another document started it. Refused.
//
// ABSENT is no sign of an old browser. Every current browser omits the header at
// a plain-HTTP address other than localhost, such as http://192.168.1.20:4327. So
// a request without it must prove its source with Origin or Referer. A page can
// hide its own address from both, but it cannot write the address of the Hub into
// either. A request with neither header is therefore refused:
//
//   - The Hub sends "Referrer-Policy: same-origin" with each page, so the app's own
//     links and forms carry the address.
//   - A typed address carries none. At such an address, it is refused here.
//   - A browser that never sends a Referer cannot follow such a link of the app
//     either.
//
// Host has no scheme, so this compares the host and the port only. That suffices: a
// proxy that ends TLS must work, and one port serves one of the two schemes.
//
// It answers about the INITIATOR and not about the request's mode, so it is
// true of a cross-site subresource load as well as of a navigation. That is
// the answer every caller here wants: a mux route that changes state should
// refuse both. A Connect RPC needs no such check at all -- the browser will
// not send one cross-site without a CORS preflight, and the hub grants none.
func StartedByAnotherDocument(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "same-origin", "none":
		return false
	case "":
		source, err := url.Parse(cmp.Or(r.Header.Get("Origin"), r.Header.Get("Referer")))
		return err != nil || source.Host == "" || !strings.EqualFold(source.Host, r.Host)
	default:
		return true
	}
}
