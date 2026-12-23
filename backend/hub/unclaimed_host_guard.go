package hub

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync/atomic"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/httpsec"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/settings"
)

// unclaimedHostGuard refuses a request for a host name that the Hub does not
// know, and a request from a page of such a host, while nobody owns the Hub.
//
// The first caller of a new Hub becomes its owner: it sets the password of a
// solo Hub, or creates the first administrator. That caller must be a person at
// the Hub, and not a web page. The same-origin policy alone does not ensure it.
// A page of attacker.example can change the DNS record of its own name to
// 127.0.0.1 (DNS rebinding), and its requests then reach this Hub as requests of
// the same origin. Such a request still carries `Host: attacker.example`, and
// with each POST `Origin: http://attacker.example`. A page can change neither.
// So the guard admits only names whose address the attacker cannot choose.
//
// It reads both headers, because a reverse proxy can replace Host with the
// address of the Hub. A request without an Origin gets through: a browser sends
// none with a navigation, and only a POST can claim the Hub.
//
// It covers every route of next, and not only the two that claim the Hub, so a
// route that is added later cannot miss it.
//
// The guard stands down as soon as somebody owns the Hub. A page then gains
// nothing from the DNS trick, because the browser keeps the session cookie of
// the Hub for the Hub's own name. An administrator who opens
// https://hub.example.com before they set public_url must get through. The guard
// asks for the owner before it compares names, because that question costs a
// claimed Hub one atomic load for each request.
func unclaimedHostGuard(solo bool, claimed func(context.Context) (bool, error), known func(context.Context, string) bool, next http.Handler) http.Handler {
	// The header separates an RPC from the navigation of a browser: every client of
	// LeapMux sends it.
	rpcErrors := connecthttp.NewErrorWriter(connecthttp.WithRequireConnectProtocolHeader())
	// Only the first refusal is a warning. Anybody can cause one, and a warning for
	// each request would push every other line out of the log.
	var warned atomic.Bool
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, origin := r.Context(), r.Header.Get("Origin")
		if outsideTCP(ctx) {
			next.ServeHTTP(w, r)
			return
		}
		fromKnownHost := func() bool {
			return known(ctx, httpsec.HostnameOf(r.Host)) && (origin == "" || known(ctx, hostnameOfURL(origin)))
		}
		owned, err := claimed(ctx)
		if owned || fromKnownHost() {
			next.ServeHTTP(w, r)
			return
		}
		refusal, details := unownedHubRefusal(r, solo), []any{"host", r.Host, "origin", origin}
		if err != nil {
			refusal, details = unreadableOwnerRefusal, append(details, "error", err)
		}
		level := slog.LevelDebug
		if warned.CompareAndSwap(false, true) {
			level = slog.LevelWarn
		}
		slog.Log(ctx, level, "refused a request for an unknown host name or from an unknown origin, because "+refusal.cause+
			"; later refusals are debug messages", details...)
		refusal.write(w, r, rpcErrors)
	})
}

// hostRefusal is an answer of unclaimedHostGuard.
type hostRefusal struct {
	status int          // The HTTP status of the page.
	code   connect.Code // The code of the RPC error.
	cause  string       // The cause, for the log.
	text   string       // What the person who reads the page or the RPC error must know.
}

// unreadableOwnerRefusal is the answer while the Hub cannot read whether somebody
// owns it. The guard must not admit the request: the next read, of the procedure
// that claims the Hub, can succeed.
var unreadableOwnerRefusal = hostRefusal{
	status: http.StatusServiceUnavailable,
	code:   connect.CodeUnavailable,
	cause:  "the Hub could not read whether somebody owns it",
	text:   "This LeapMux Hub cannot read whether somebody owns it. Try again. If this message returns, read the log of the Hub.",
}

// unownedHubRefusal is the answer while nobody owns the Hub.
//
// It keeps the port of the request, because a container can publish another port
// than the one that the Hub listens on. A reverse proxy can remove that port, and
// the text then gives the port that accepted the connection.
func unownedHubRefusal(r *http.Request, solo bool) hostRefusal {
	port := portSuffix(r.Host)
	if local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		port = cmp.Or(port, portSuffix(local.String()))
	}
	text := "This LeapMux Hub has no owner yet, so it answers only at an address that it knows.\n\n" +
		"Do one of these:\n" +
		"- On the computer that runs the Hub, open http://localhost" + port + "\n" +
		"- Open the Hub at its IP address."
	// The setup page at these addresses sets the password of the one account that
	// can own a solo Hub. `recover create-admin` creates another account.
	if !solo {
		text += "\n- Create the first administrator with: leapmux recover create-admin <username>"
	}
	return hostRefusal{
		status: http.StatusMisdirectedRequest,
		code:   connect.CodePermissionDenied,
		cause:  "nobody owns this Hub yet",
		text:   text,
	}
}

// write answers an RPC with an RPC error, and every other request with a page. An RPC
// client shows only the status of a page, and it takes that status for an outage and
// repeats the request.
func (refusal hostRefusal) write(w http.ResponseWriter, r *http.Request, rpcErrors *connecthttp.ErrorWriter) {
	w.Header().Set("Cache-Control", "no-store")
	if rpcErrors.IsSupported(r) {
		_ = rpcErrors.Write(w, r, connect.NewError(refusal.code, refusal.text))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(refusal.status)
	_, _ = io.WriteString(w, refusal.text+"\n")
}

// outsideTCP reports a request that arrived over no TCP connection. A browser
// opens nothing but TCP connections, so the local socket and the in-process
// bridge of the SSH Workers are out of the reach of a web page.
//
// A request without a recorded connection counts as TCP, because the guard must
// not stand down for a mark that somebody forgot.
func outsideTCP(ctx context.Context) bool {
	if peer.IsLocalIPC(ctx) {
		return true
	}
	addr, recorded := peer.TransportAddr(ctx)
	_, tcp := addr.(*net.TCPAddr)
	return recorded && !tcp
}

// portSuffix returns the port of authority with its colon, or "" without one.
func portSuffix(authority string) string {
	_, port := httpsec.SplitBindHostPort(authority)
	return port
}

// hostnameOfURL returns the host of a URL or of an origin in the form of
// httpsec.HostnameOf. It is "" for a value without a host, such as the origin
// "null".
func hostnameOfURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return httpsec.HostnameOf(parsed.Host)
}

// knownHubHosts returns the predicate that unclaimedHostGuard asks: whether a DNS
// record of another person cannot decide where host leads.
//
//   - An IP address needs no DNS.
//   - A localhost name never leaves the machine.
//   - The operator wrote the host of public_url and of each listen address.
func knownHubHosts(set *settings.Manager, cfg *config.Config) func(context.Context, string) bool {
	listen := cfg.ConfiguredTCPListenAddresses()
	return func(ctx context.Context, host string) bool {
		if host == "" {
			return false
		}
		if net.ParseIP(host) != nil || httpsec.IsLocalhostName(host) {
			return true
		}
		if hostnameOfURL(settings.KeyPublicURL.Of(set.Snapshot(ctx))) == host {
			return true
		}
		// The extra listen addresses need no test here: each is an IP address.
		return slices.ContainsFunc(listen, func(address string) bool {
			return httpsec.HostnameOf(address) == host
		})
	}
}
