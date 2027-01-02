package hub

import (
	"bytes"
	"cmp"
	"encoding/json"
	"go/ast"
	"go/token"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// TestScopeClassificationMatchesTheMountedMux cross-checks each service's
// (leapmux.v1.host) option against what NewServer actually mounts: a method is
// mounted on the Hub's Connect mux if and only if its service's host is HUB.
//
// The host option is what internal/hub/auth derives ScopeNotHubServed from, and
// what keeps procedureScopes total over the declared methods. But the option is
// only a declaration: nothing in that package can see the mux. So this is the
// other half. Mounting a WORKER or WORKER_IPC method on the Hub, or forgetting
// to mount a HUB one, turns the declaration into a test failure rather than a
// procedure that answers with a scope requirement nobody assigned it.
func TestScopeClassificationMatchesTheMountedMux(t *testing.T) {
	srv := startTestServer(t, &config.Config{})
	handler := localHandler(srv)

	// The probe signal is the ABSENCE of the SPA fallback.
	//
	// The mux serves the SPA from "/" for any unmatched path, as 200
	// text/html. A mounted Connect procedure never answers that way: it
	// refuses an empty unauthenticated POST, and WHICH refusal depends on the
	// procedure -- a unary one answers 4xx, and a STREAMING one answers 505
	// because connect-go refuses a stream over HTTP/1.1. Testing for a 4xx
	// band would call every streaming procedure unmounted, so the test asks
	// the question it actually means.
	mounted := func(path string) bool {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(nil))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		servedTheSPA := rec.Code == http.StatusOK &&
			strings.Contains(rec.Header().Get("Content-Type"), "text/html")
		return !servedTheSPA
	}

	methods := rpcaccess.All()
	require.NotEmpty(t, methods, "the descriptor index found no leapmux.v1 methods; it proved nothing")
	for _, m := range methods {
		t.Run(m.Procedure, func(t *testing.T) {
			hubHosted := m.Host == leapmuxv1.ServiceHost_SERVICE_HOST_HUB
			assert.Equalf(t, hubHosted, auth.ScopeRequirementFor(m.Procedure).IsHubServed(),
				"%q: the auth table and the host option disagree", m.Procedure)
			if hubHosted {
				assert.Truef(t, mounted(m.Procedure),
					"%q belongs to a HUB service, but NewServer mounts no handler for it -- "+
						"either mount it or change the service's host", m.Procedure)
				return
			}
			assert.Falsef(t, mounted(m.Procedure),
				"%q belongs to a %s service, but NewServer mounts it -- "+
					"the scope rung now guards a procedure whose host says it is unreachable", m.Procedure, m.Host)
		})
	}
}

// TestWellKnownMetadataIsMounted pins the two anonymous discovery documents.
//
// A client library fetches them BEFORE it holds anything, and derives every
// endpoint from what they say -- so a hub that does not serve them is one no
// conformant client can talk to at all. They are easy to lose: they hang off
// the OAuth handler's RegisterRoutes rather than off a Connect service, so no
// descriptor walk covers them.
//
// The documents hold the address that the client used, because RFC 8414 makes the client
// refuse an issuer that differs from the address of its request. A request without a
// host gets the listen address.
func TestWellKnownMetadataIsMounted(t *testing.T) {
	srv := startTestServer(t, &config.Config{Listen: []string{"127.0.0.1:0"}})
	newWiringIdentity(t, srv, "") // A Hub without an owner refuses a request without a host.
	listen := srv.PrimaryListenAddr()
	require.Regexp(t, `^127\.0\.0\.1:[1-9][0-9]*$`, listen)

	for _, path := range []string{
		"/.well-known/oauth-authorization-server",
		"/.well-known/oauth-protected-resource",
	} {
		for requestHost, want := range map[string]string{"192.168.1.20:4327": "192.168.1.20:4327", "": listen} {
			t.Run(path+" at "+want, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Host = requestHost
				rec := httptest.NewRecorder()
				srv.server.Handler.ServeHTTP(rec, req)

				require.Equalf(t, http.StatusOK, rec.Code, "%s must be served anonymously: %s", path, rec.Body.String())
				assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")
				// A DOCUMENT, not the SPA. The "/" fallback answers 200 too, so
				// the status alone proves nothing: decode the body, and parse the
				// address that a client library derives every endpoint from.
				var doc struct {
					Issuer   string `json:"issuer"`
					Resource string `json:"resource"`
				}
				require.NoErrorf(t, json.Unmarshal(rec.Body.Bytes(), &doc),
					"%s must be a JSON document, not a page: %s", path, rec.Body.String())
				// RFC 9728 has no issuer; its address-bearing field is the
				// resource itself, and it must parse just as absolutely.
				address := cmp.Or(doc.Issuer, doc.Resource)
				parsed, err := url.Parse(address)
				require.NoErrorf(t, err, "%s carries an unparseable address %q", path, address)
				assert.Equalf(t, "http", parsed.Scheme, "%s must hold an absolute address: %q", path, address)
				assert.Equal(t, want, parsed.Host)
				assert.Contains(t, rec.Body.String(), "\"scopes_supported\"")
			})
		}
	}
}

// A hub that cannot state its own address publishes NOTHING rather than a
// document with a broken one.
//
// With no public_url, no TCP listener, and a request without a host, the derived base
// is "http://" -- and
// a document built from it names every endpoint "http:/oauth/...". A
// conformant client builds exactly what the document said and fails somewhere
// unrelated, on a request it made correctly.
//
// The refusal lands at DISCOVERY, which is the first thing any client fetches,
// and it names the setting that fixes it.
func TestWellKnownMetadataRefusesWithoutAnAddress(t *testing.T) {
	srv := startTestServer(t, &config.Config{})
	newWiringIdentity(t, srv, "") // A Hub without an owner refuses a request without a host.

	for _, path := range []string{
		"/.well-known/oauth-authorization-server",
		"/.well-known/oauth-protected-resource",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Host = ""
			rec := httptest.NewRecorder()
			srv.server.Handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
			assert.Contains(t, rec.Body.String(), "public_url",
				"the refusal must name the setting an operator can act on")
			// And it publishes no endpoint at all, so nothing can be derived
			// from a partial document.
			assert.NotContains(t, rec.Body.String(), "/oauth/authorize")
		})
	}
}

type recordedRoutes map[string]bool

func (routes recordedRoutes) HandleFunc(path string, _ func(http.ResponseWriter, *http.Request)) {
	routes[path] = true
}

// handMountedRoutePaths returns the routes the Hub mounts by hand. It records
// the OAuth server's table-driven registration directly and scans the other
// registrations in the source.
//
// "By hand" is the split, and it is drawn on the shape of the first argument:
//
//   - A STRING LITERAL is a hand-written path. Every one lands here.
//   - A PACKAGE-QUALIFIED CONSTANT (service.IdPCompleteSignupPath) is one too.
//     It is spelled that way because two packages must agree on the value, and
//     it must not escape this record for being tidier than a literal.
//   - A BARE LOCAL VARIABLE is skipped here. That is not where the Connect
//     services live: they register on the connect server, and connecthttp.Mount
//     installs their procedures in one call this scan does not read. Those are
//     covered by the descriptor walk above instead.
//
// The limit that leaves: a hand-written route assigned to a local variable
// first would escape this record. Nothing does that today, and the
// reverse direction below catches its consequence -- an entry that names a
// route the scan no longer finds fails.
//
// It walks the whole module because the IdP and Worker delegation handlers
// register their own paths outside hub/server.go.
func handMountedRoutePaths(t *testing.T) []string {
	t.Helper()

	root, err := filepath.Abs("..")
	require.NoError(t, err)

	seen := make(recordedRoutes)
	// Registration constructs handlers without calling them. Recording each
	// path here covers every entry in the consent route table.
	new(service.OAuthServerHandler).RegisterRoutes(seen)
	scanned := testutil.ForEachRepoSourceFile(t, root, func(_ *token.FileSet, path string, file *ast.File) {
		ast.Inspect(file, func(n ast.Node) bool {
			if decl, ok := n.(*ast.FuncDecl); ok && filepath.Base(path) == "oauth_server_handler.go" && decl.Name.Name == "RegisterRoutes" {
				return false // The recorder already observed these registrations.
			}
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
				return true
			}
			// The receiver is one of the two muxes the hub builds: `mux` at
			// every site, and `outerMux` for the routes in front of
			// unclaimedHostGuard. A rename shows up as a missing route rather
			// than as a silent pass, because the record below is bidirectional.
			recv, ok := sel.X.(*ast.Ident)
			if !ok || (recv.Name != "mux" && recv.Name != "outerMux") {
				return true
			}
			switch arg := call.Args[0].(type) {
			case *ast.BasicLit:
				if arg.Kind != token.STRING {
					return true
				}
				path, unquoteErr := strconv.Unquote(arg.Value)
				require.NoError(t, unquoteErr)
				seen[path] = true
			case *ast.SelectorExpr:
				// pkg.Const: recorded under its source spelling, because the
				// value lives in another package and this scan does not
				// evaluate it. The record below names the same spelling.
				pkg, ok := arg.X.(*ast.Ident)
				if !ok {
					return true
				}
				seen[pkg.Name+"."+arg.Sel.Name] = true
			}
			return true
		})
	})
	require.Greater(t, scanned, 200, "the repo walk scanned suspiciously few files; the net is broken, not the code")

	out := make([]string, 0, len(seen))
	for path := range seen {
		out = append(out, path)
	}
	sort.Strings(out)
	require.NotEmpty(t, out, "the scan found no hand-mounted route; it proved nothing")
	return out
}

// routeCredentialRule says what a hand-mounted route demands of a caller.
type routeCredentialRule int

const (
	// routeNoLeapMuxBearer requires no scope on a LeapMux bearer. The route
	// can still authenticate a browser session, an OAuth grant or a credential
	// a caller presents to step up or revoke.
	routeNoLeapMuxBearer routeCredentialRule = iota
	// routeRequiresScope authenticates a leapmux bearer and states the one
	// scope that bearer must hold.
	routeRequiresScope
)

// handMountedRoutes records, for every route the Hub mounts by hand,
// either the scope it requires of a leapmux bearer or the reason it carries
// none.
//
// This is the half of the scope map that a descriptor walk cannot reach. The
// Connect interceptor's scope rung sees PROCEDURES, and procedure_scopes.go's
// own tripwire makes that set total -- but a route mounted by hand is not a
// procedure, so a new WebSocket endpoint or a new /oauth leg is outside every
// check in that package. Two of them, /ws/channel and /ws/userevents, do accept
// a scoped bearer and are the account's whole event feed and its channels to
// every machine it owns.
//
// A route with no entry FAILS, which is the polarity that makes the record
// worth having: the answer nobody wrote is the answer nobody thought about.
var handMountedRoutes = map[string]struct {
	rule   routeCredentialRule
	scope  leapmuxv1.Scope
	reason string
}{
	// --- The two long-lived sockets: the only hand-mounted routes that take
	// a scoped bearer, and each states its scope at construction. See
	// newWSAuthenticator.
	// Recorded by its CONSTANT spelling, which is how server.go mounts it:
	// the route is a wire contract owned by contracts/wire.json (the browser
	// and every dialer spell it from the same file).
	"contracts.WSRouteChannel": {routeRequiresScope, leapmuxv1.Scope_SCOPE_WORKER_READ,
		"the socket carries a Noise tunnel to a machine; each inner method then states its own scope"},
	"contracts.WSRouteChannelMedia": {routeRequiresScope, leapmuxv1.Scope_SCOPE_WORKER_READ,
		"the dedicated media relay socket carries Noise-encrypted media channels to a machine; each inner method states its own scope"},
	"contracts.WSRouteUserEvents": {routeRequiresScope, leapmuxv1.Scope_SCOPE_WORKSPACE_READ,
		"the stream is the account's layout document and every change to it"},

	"channelwire.WSRouteWorker":       {routeNoLeapMuxBearer, 0, "a worker auth_token, which the scope model does not describe; AuthenticateWorkerBearer checks it before the upgrade"},
	"service.AutomationDoorbellRoute": {routeRequiresScope, leapmuxv1.Scope_SCOPE_AUTOMATION_FIRE, "the bearer may ring the Doorbell of an owned Worker"},
	"service.AutomationMailboxRoute":  {routeRequiresScope, leapmuxv1.Scope_SCOPE_AUTOMATION_DEPOSIT, "the bearer may deposit a sealed event for an owned Worker"},
	"channelwire.WSRouteWorkerMedia":  {routeNoLeapMuxBearer, 0, "a worker auth_token for the dedicated media stream; AuthenticateWorkerBearer checks it before the upgrade"},

	// --- The authorization server. Every leg here either runs before any
	// credential exists, or authenticates with an OAuth artifact rather than
	// with a leapmux bearer.
	"/.well-known/oauth-authorization-server": {routeNoLeapMuxBearer, 0,
		"RFC 8414 discovery, fetched before a client holds anything"},
	"/.well-known/oauth-protected-resource": {routeNoLeapMuxBearer, 0,
		"RFC 9728 discovery, fetched before a client holds anything"},
	"/oauth/authorize": {routeNoLeapMuxBearer, 0,
		"an elevated browser SESSION grants the consent; an app credential has no business granting one"},
	"/oauth/consent": {routeNoLeapMuxBearer, 0, "the POST half of /oauth/authorize, on the same session rule"},
	"/oauth/device":  {routeNoLeapMuxBearer, 0, "the device-flow consent page, on the same session rule"},
	"/oauth/device-authorization": {routeNoLeapMuxBearer, 0,
		"RFC 8628 leg 1; the app has no credential yet, which is what it is asking for"},
	"/oauth/token": {routeNoLeapMuxBearer, 0,
		"authenticates an OAuth grant. A loopback step-up must also present the credential that the approved code identifies"},
	"/oauth/revoke": {routeNoLeapMuxBearer, 0,
		"the caller presents the very credential it is ending; demanding a scope would demand a permission to give up permissions"},
	"/oauth/register": {routeNoLeapMuxBearer, 0,
		"RFC 7591, anonymous by definition and behind the open_app_registration setting"},
	"/oauth/step-up": {routeNoLeapMuxBearer, 0,
		"the app presents its own credential to start the browser ceremony; the ceremony is what proves the factor"},
	"/oauth/credential": {routeNoLeapMuxBearer, 0,
		"the app presents its own credential and learns what that credential is; the username needs account:read"},
	"/oauth/apps/": {routeNoLeapMuxBearer, 0,
		"a verified app's icon, read by the consent page before any credential exists"},

	// --- Inbound sign-in providers: the hub is a CLIENT here, and the leg
	// carries a provider's state and code rather than anything of ours.
	"/auth/idp/": {routeNoLeapMuxBearer, 0, "the hub as an OAuth client of GitHub or an OIDC provider"},

	// --- The worker's own credential.
	"/worker/delegation-tokens/mint": {routeNoLeapMuxBearer, 0,
		"a worker auth_token, which the scope model does not describe"},
	"/worker/delegation-tokens/revoke": {routeNoLeapMuxBearer, 0,
		"a worker auth_token; see the mint beside it"},
	"/worker/delegation-tokens/renew": {routeNoLeapMuxBearer, 0,
		"a worker auth_token; see the mint beside it"},

	// --- The one application route under a Go subtree.
	//
	// Recorded by its CONSTANT spelling, which is how server.go mounts it: the
	// value must match the IdP callback's redirect, so it lives in one place
	// rather than as two literals that can drift.
	"service.IdPCompleteSignupPath": {routeNoLeapMuxBearer, 0,
		"the SPA page a provider sign-up lands on; the application authenticates afterwards, exactly as at \"/\""},

	// --- Operational and static.
	"/version": {routeNoLeapMuxBearer, 0, "a build stamp, deliberately anonymous"},
	"/livez":   {routeNoLeapMuxBearer, 0, "process liveness probe for orchestrators and load balancers, deliberately anonymous"},
	"/readyz":  {routeNoLeapMuxBearer, 0, "readiness probe checking startup, shutdown, and database connectivity, deliberately anonymous"},
	"/":        {routeNoLeapMuxBearer, 0, "the SPA bundle; the application it serves authenticates afterwards"},
}

// TestEveryHandMountedRouteRecordsItsCredentialRule is the bidirectional
// tripwire over the routes no descriptor walk reaches.
func TestEveryHandMountedRouteRecordsItsCredentialRule(t *testing.T) {
	mounted := handMountedRoutePaths(t)

	for _, path := range mounted {
		entry, ok := handMountedRoutes[path]
		if !assert.Truef(t, ok,
			"route %q is mounted by hand but records no credential rule; the interceptor's scope rung never sees it, so add it to handMountedRoutes with either the scope it requires or why it carries no leapmux bearer", path) {
			continue
		}
		assert.NotEmptyf(t, entry.reason, "route %q records an empty reason", path)
		if entry.rule == routeRequiresScope {
			assert.Truef(t, authscope.IsGrantable(entry.scope),
				"route %q states %s, which no account can grant", path, entry.scope)
			continue
		}
		assert.Equalf(t, leapmuxv1.Scope_SCOPE_UNSPECIFIED, entry.scope,
			"route %q carries no leapmux bearer, so it must state no scope", path)
	}

	known := make(map[string]bool, len(mounted))
	for _, path := range mounted {
		known[path] = true
	}
	for path := range handMountedRoutes {
		assert.Truef(t, known[path],
			"route %q records a credential rule but nothing mounts it any more; remove the stale entry", path)
	}
}

// TestSPACompleteSignupOutranksTheIdPSubtree pins the one place a Go subtree
// route and an application route share an address.
//
// idpHandler owns `/auth/idp/` and answers 400 for any path that is not
// `<provider>/<action>`, so `/auth/idp/complete-signup` -- the page the
// provider callback redirects a NEW user to -- is swallowed unless an exact
// pattern outranks the subtree. It shipped swallowed: every identity-provider
// sign-up ended on `invalid identity-provider path`, and nothing said so,
// because no other flow visits that address.
//
// The test asserts BOTH halves. Serving the SPA there is the fix; still
// serving the provider legs is what makes the fix a mount rather than a hole
// in the subtree.
func TestSPACompleteSignupOutranksTheIdPSubtree(t *testing.T) {
	srv := startTestServer(t, &config.Config{})
	handler := localHandler(srv)

	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	t.Run("the completion page is the application", func(t *testing.T) {
		rec := get(service.IdPCompleteSignupPath + "?token=whatever")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Header().Get("Content-Type"), "text/html",
			"the page a provider sign-up lands on must be served by the SPA, not by the IdP subtree")
		assert.NotContains(t, rec.Body.String(), "invalid identity-provider path")
	})

	t.Run("the provider legs still reach the IdP handler", func(t *testing.T) {
		// An unknown provider id, so the answer comes from the handler's own
		// lookup rather than from a configured row. What matters is that the
		// SPA fallback did NOT answer: a 200 text/html here would mean the
		// exact mount above widened into the subtree.
		rec := get("/auth/idp/no-such-provider/login")
		assert.NotEqual(t, http.StatusOK, rec.Code)
		assert.NotContains(t, rec.Header().Get("Content-Type"), "text/html")
	})

	t.Run("a stray path under the subtree is still the IdP handler's refusal", func(t *testing.T) {
		rec := get("/auth/idp/whatever-else")
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid identity-provider path")
	})
}
