package hub

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/hub/httpsec"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/settings"
)

// unclaimedHostGuard refuses a request for a host name that the Hub does not
// know, while nobody owns the Hub.
//
// The first caller of a new Hub becomes its owner: it sets the password of a
// solo Hub, or creates the first administrator. That caller must be a person at
// the Hub, and not a web page. The same-origin policy alone does not ensure it.
// A page of attacker.example can change the DNS record of its own name to
// 127.0.0.1 (DNS rebinding), and its requests then reach this Hub as requests of
// the same origin. Such a request still carries `Host: attacker.example`, which
// a page cannot change. So the guard admits only names whose address the
// attacker cannot choose.
//
// It covers every route, and not only the two that claim the Hub, so a route
// that is added later cannot miss it. The health and version routes are the
// exception: they grant nothing, and an orchestrator can address them by a
// service name.
//
// The guard stands down as soon as somebody owns the Hub. A page then gains
// nothing from the DNS trick, because the browser keeps the session cookie of
// the Hub for the Hub's own name. An administrator who opens
// https://hub.example.com before they set public_url must get through.
func unclaimedHostGuard(claimed func(context.Context) bool, known func(context.Context, string) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if answersEveryHost(r) || known(r.Context(), httpsec.HostnameOf(r.Host)) || claimed(r.Context()) {
			next.ServeHTTP(w, r)
			return
		}
		slog.WarnContext(r.Context(), "refused a request for an unknown host name, because nobody owns this Hub yet", "host", r.Host)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusMisdirectedRequest)
		_, _ = fmt.Fprintf(w, "This LeapMux Hub has no owner yet, so it answers only at an address that it knows.\n\n"+
			"Do one of these:\n"+
			"- On the computer that runs the Hub, open http://localhost%s\n"+
			"- Open the Hub at its IP address.\n"+
			"- Create the first administrator with: leapmux recover create-admin <username>\n", portSuffix(r.Host))
	})
}

// answersEveryHost reports a request that no web page can use to own the Hub: one
// for a route that only reports the state of the process, and one that arrived
// over no TCP connection. A browser opens nothing but TCP connections, so the
// local socket and the in-process bridge of the SSH Workers are out of its reach.
//
// A request without a recorded connection counts as TCP, because the guard must
// not stand down for a mark that somebody forgot.
func answersEveryHost(r *http.Request) bool {
	switch r.URL.Path {
	case "/livez", "/readyz", "/version":
		return true
	}
	if peer.IsLocalIPC(r.Context()) {
		return true
	}
	addr, recorded := peer.TransportAddr(r.Context())
	_, tcp := addr.(*net.TCPAddr)
	return recorded && !tcp
}

// portSuffix returns the port of authority with its colon, or "" without one.
func portSuffix(authority string) string {
	_, port := httpsec.SplitBindHostPort(authority)
	return port
}

// knownHubHosts returns the predicate that unclaimedHostGuard asks: whether a DNS
// record of another person cannot decide where host leads.
//
//   - An IP address needs no DNS.
//   - A localhost name never leaves the machine.
//   - The operator wrote the host of public_url and of each listen address.
func knownHubHosts(set *settings.Manager, listen []string) func(context.Context, string) bool {
	return func(ctx context.Context, host string) bool {
		if host == "" {
			return false
		}
		if net.ParseIP(host) != nil || httpsec.IsLocalhostName(host) {
			return true
		}
		snapshot := set.Snapshot(ctx)
		if public, err := url.Parse(settings.KeyPublicURL.Of(snapshot)); err == nil && httpsec.HostnameOf(public.Host) == host {
			return true
		}
		// The extra listen addresses need no test here: each is an IP address.
		return slices.ContainsFunc(listen, func(address string) bool {
			return !strings.Contains(address, "/") && httpsec.HostnameOf(address) == host
		})
	}
}
