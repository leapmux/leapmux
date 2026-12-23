// Package service: the OAuth 2.1 authorization server. LeapMux is the SERVER
// here -- an app asks an account for access, and these endpoints run the
// ceremony. They live under /oauth/.
//
// The other direction, where the hub is a CLIENT of GitHub or an OIDC issuer,
// is idp_handler.go under /auth/idp/. The two prefixes state the direction, so
// neither name has to be read twice.
//
// What runs here: RFC 6749 section 4.1 authorization code with PKCE (RFC 7636),
// RFC 8628 device authorization, RFC 6749 section 6 refresh with rotation and
// reuse detection, RFC 7009 revocation, RFC 7591 dynamic registration behind an
// administrator's setting, RFC 8414 and RFC 9728 metadata, and one LeapMux
// extension: /oauth/step-up, which re-arms an app credential's elevation
// window.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/httpsec"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	// AuthorizationCodeTTL is how long a one-shot authorization code lives.
	AuthorizationCodeTTL = 10 * time.Minute
	// DeviceCodeTTL is how long a device-code grant lives before expiring.
	DeviceCodeTTL = 10 * time.Minute
	// DeviceCodePollInterval is the recommended polling cadence the client
	// honours; the hub returns slow_down to throttle pollers exceeding it.
	DeviceCodePollInterval = 5 * time.Second
	// RefreshWorkTimeout limits detached singleflight work after the request
	// that became the leader disconnects.
	RefreshWorkTimeout = 15 * time.Second
	// CredentialNoticeTimeout limits the detached "an app credential was
	// issued" mail send. The send runs outside the token response path, and
	// shutdown joins it under CredentialNoticeJoinTimeout. Its own deadline
	// prevents an unresponsive relay from keeping the send alive indefinitely.
	CredentialNoticeTimeout = 30 * time.Second
	// CredentialNoticeJoinTimeout limits how long a shutdown waits for the
	// detached notice sends: the send budget plus a margin, so one full SMTP
	// exchange fits.
	CredentialNoticeJoinTimeout = CredentialNoticeTimeout + 2*time.Second
	// elevatePath is the SPA route that runs a step-up ceremony and returns
	// the browser to where it came from.
	elevatePath = "/elevate"
	// The hub appends elevatedMarkerParam to the URL it sends the browser
	// back to after /elevate. Its ONLY effect is to stop this handler
	// redirecting a second time: a request carrying it that is still not
	// elevated gets an explanatory page instead of another bounce. It never
	// admits anything, so a hand-written one gains the caller nothing.
	elevatedMarkerParam = "elevated"
)

// OAuth 2.0 grant types accepted by /oauth/token. Values are RFC-defined wire
// identifiers, from oauthapp (the dependency-free constants home both sides
// of the wire already import):
//   - GrantTypeAuthorizationCode: RFC 6749 section 4.1.3
//   - GrantTypeDeviceCode: RFC 8628 section 3.4
//   - GrantTypeRefreshToken: RFC 6749 section 6
const (
	GrantTypeAuthorizationCode = oauthapp.GrantTypeAuthorizationCode
	GrantTypeDeviceCode        = oauthapp.GrantTypeDeviceCode
	GrantTypeRefreshToken      = oauthapp.GrantTypeRefreshToken
)

// OAuthServerDeps carries the handler's collaborators. A struct rather than a
// growing parameter list, matching AuthServiceDeps.
type OAuthServerDeps struct {
	SessionHasher auth.SecretHasher
	Store         store.Store
	Validator     *auth.TokenValidator
	Lifecycle     *auth.CredentialLifecycleEffects
	// SoloUser is the account a SOLO hub authenticates its LOCAL IPC callers
	// as. It is nil on an ordinary hub, and that nil is what keeps the rung off
	// there.
	//
	// The consent endpoints need it because the desktop app holds no browser
	// session. The app reaches its own hub over the local IPC socket and has no
	// password to present. Without this rung it could never reach a consent
	// screen and could never authorize an app. The scope model would then be
	// unreachable on the deployment that most wants it: one machine, one
	// account, an agent that should hold file:read and nothing more. A solo TCP
	// caller signs in and reaches the same screens through the cookie rung.
	//
	// The BEARER rung stays off here whatever this is set to; see
	// requireSession. An app credential must not be able to consent on its own
	// behalf, which is the whole reason the step-up endpoint exists beside these.
	SoloUser *auth.UserInfo
	// SoloGate decides which solo callers may skip credentials. Nil is safe:
	// AuthenticateHTTP builds a throwaway gate over the store, which reads the
	// same rule and only loses the shared latch.
	SoloGate *auth.SoloGate
	// Settings reports the hub's own secure_cookies setting, which decides
	// which session-cookie spelling the consent endpoints read, and
	// open_app_registration, which decides whether /oauth/register answers.
	// Nil means "this hub does not write the __Host- prefix", which is the
	// safe reading for a handler wired without it: it widens nothing, because
	// the prefixed name is still tried first.
	Settings *settings.Manager
	// HubURL builds the device-code verification URLs and the metadata
	// documents' issuer.
	HubURL func() string
	// Limiter throttles the authorization server's ANONYMOUS endpoints -- every
	// route mounted through anonymousLeg: device authorization, the token
	// exchange, revocation, dynamic registration, step-up, and the app icons.
	// Nil disables the throttle, which is what a unit test wants and what a
	// hub never has.
	Limiter *ratelimit.Manager
	// Notices owns detached issuance mail and its shutdown join. Required.
	Notices *CredentialNotices
	// ServingCtx is the hub's own lifetime, canceled only when the shutdown
	// has joined every drain and is about to close the store. Work that must
	// outlive its request, such as the refresh flight, runs on this context.
	// A client disconnect cannot end that work. The work cannot read a closed
	// store, and the context holds none of the request's values.
	// Required.
	ServingCtx context.Context
	// IssuesSession resolves the build-owned capability at authorization.
	// Nil uses oauthapp.IssuesSession. Tests may inject a mutable resolver to
	// prove that redemption follows the consented code row.
	IssuesSession func(clientID string) bool
	// DeviceAuthorizations holds short-lived RFC 8628 device grants in memory.
	// Nil defaults to a fresh MemoryDeviceAuthorizationStore.
	DeviceAuthorizations DeviceAuthorizationStore
	Broadcaster          syncbus.SyncBroadcaster
}

// OAuthServerHandler implements /oauth/* and the two metadata documents. It
// routes credential changes through lifecycle so cache, lease, and channel
// effects remain consistent.
type OAuthServerHandler struct {
	sessionHasher auth.SecretHasher
	store         store.Store
	validator     *auth.TokenValidator
	soloUser      *auth.UserInfo
	soloGate      *auth.SoloGate
	lifecycle     *auth.CredentialLifecycleEffects
	broadcaster   syncbus.SyncBroadcaster
	hubURL        func() string
	notices       *CredentialNotices
	// servingCtx is the hub's lifetime, canceled just before the store
	// closes; see OAuthServerDeps.ServingCtx.
	servingCtx    context.Context
	set           *settings.Manager
	limiter       *ratelimit.Manager
	refreshFlight singleflight.Group
	issuesSession func(clientID string) bool
	deviceAuths   DeviceAuthorizationStore

	// The clock every instant the handler mints or compares comes from:
	// grant expiry, the device-code slow_down throttle, token lifetimes,
	// and the elevation window.
	clockSeam
}

// NewOAuthServerHandler wires the handler.
func NewOAuthServerHandler(deps OAuthServerDeps) *OAuthServerHandler {
	if deps.Lifecycle == nil {
		panic("OAuth server requires credential lifecycle effects")
	}
	if deps.ServingCtx == nil {
		panic("OAuth server requires the Hub's serving context")
	}
	if deps.Notices == nil {
		panic("OAuth server requires credential notices")
	}
	if deps.Store != nil && deps.SessionHasher.IsZero() {
		panic("OAuth server requires a session secret hasher when a store is configured")
	}
	issuesSession := deps.IssuesSession
	if issuesSession == nil {
		issuesSession = oauthapp.IssuesSession
	}
	deviceAuths := deps.DeviceAuthorizations
	if deviceAuths == nil {
		deviceAuths = NewMemoryDeviceAuthorizationStore()
	}
	return &OAuthServerHandler{
		sessionHasher: deps.SessionHasher,
		store:         deps.Store,
		validator:     deps.Validator,
		soloUser:      deps.SoloUser,
		soloGate:      deps.SoloGate,
		lifecycle:     deps.Lifecycle,
		broadcaster:   deps.Broadcaster,
		hubURL:        deps.HubURL,
		notices:       deps.Notices,
		set:           deps.Settings,
		limiter:       deps.Limiter,
		issuesSession: issuesSession,
		deviceAuths:   deviceAuths,
		servingCtx:    deps.ServingCtx,
	}
}

type oauthConsentRoute struct {
	path    string
	methods []string
	handle  func(*OAuthServerHandler, http.ResponseWriter, *http.Request, *auth.UserInfo)
}

// oauthConsentRoutes defines the endpoints that require a recently proven
// factor and identifies which of them a browser can reach with a GET redirect.
var oauthConsentRoutes = [...]oauthConsentRoute{
	{path: "/oauth/authorize", methods: []string{http.MethodGet, http.MethodHead}, handle: (*OAuthServerHandler).handleAuthorize},
	{path: "/oauth/consent", methods: []string{http.MethodPost}, handle: (*OAuthServerHandler).handleConsent},
	// Keep the device path short because users type it.
	{path: "/oauth/device", methods: []string{http.MethodGet, http.MethodHead, http.MethodPost}, handle: (*OAuthServerHandler).handleDevice},
}

// isConsentRoute reports whether the callback sends the browser to a GET
// consent route.
func isConsentRoute(redirect string) bool {
	path := idpRedirectLocation(redirect)
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if strings.Contains(path, "%") {
		// ServeMux unescapes each segment separately. An escaped slash stays
		// inside its segment, so it cannot match any of these literal paths.
		segments := strings.Split(path, "/")
		for i, segment := range segments {
			decoded, err := url.PathUnescape(segment)
			if err != nil || strings.Contains(decoded, "/") {
				return false
			}
			segments[i] = decoded
		}
		path = strings.Join(segments, "/")
	}
	for _, route := range oauthConsentRoutes {
		if route.path == path && slices.Contains(route.methods, http.MethodGet) {
			return true
		}
	}
	return false
}

// RegisterRoutes mounts the authorization server on the mux.
func (h *OAuthServerHandler) RegisterRoutes(mux interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}) {
	// RFC 8414 and RFC 9728 metadata. Both are anonymous by design: a client
	// library fetches them before it holds anything.
	mux.HandleFunc("/.well-known/oauth-authorization-server", h.handleAuthorizationServerMetadata)
	mux.HandleFunc("/.well-known/oauth-protected-resource", h.handleProtectedResourceMetadata)

	for _, route := range oauthConsentRoutes {
		mux.HandleFunc(route.path, h.consentLeg(route))
	}

	mux.HandleFunc("/oauth/device-authorization", h.anonymousLeg(h.handleDeviceAuthorization))
	mux.HandleFunc("/oauth/token", h.anonymousLeg(h.handleToken))
	mux.HandleFunc("/oauth/revoke", h.anonymousLeg(h.handleRevoke))
	mux.HandleFunc("/oauth/register", h.anonymousLeg(h.handleRegister))
	// The step-up endpoint. It is NOT a consent endpoint: the caller is an app
	// credential rather than a browser, and what it asks for is the right to
	// prove a factor -- which is exactly what it does not have yet. It mounts
	// through anonymousLeg because every bearer it validates drives store
	// reads an unauthenticated caller can loop.
	mux.HandleFunc("/oauth/step-up", h.anonymousLeg(h.handleStepUpAuthorization))
	// The caller presents the credential it asks about, so the answer needs no
	// scope. It mounts through anonymousLeg for the reason step-up does: each
	// bearer it validates drives store reads.
	mux.HandleFunc("/oauth/credential", h.anonymousLeg(h.handleDescribeCredential))
	// Same-origin app icons, so the consent page's img-src stays 'self'. Each
	// request reads the app row, so this endpoint shares the anonymous budget too.
	mux.HandleFunc("/oauth/apps/", h.anonymousLeg(h.handleAppAsset))
}

// anonymousLeg mounts one endpoint an unauthenticated caller can drive against
// the store, with the shared budget applied.
//
// The budget used to be the first line of exactly three handlers -- and then a
// fourth anonymous endpoint shipped unthrottled, because nothing recorded
// whether a route carries the budget the way consentLeg records the elevation
// check. An endpoint that reaches this mux now cannot mount without the
// throttle, so the fifth anonymous endpoint is protected by construction
// rather than by the author remembering.
//
// It returns a handler that stops after the throttle writes a refusal.
// Otherwise, the handler calls leg.
func (h *OAuthServerHandler) anonymousLeg(leg http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.throttleAnonymous(w, r) {
			return
		}
		leg(w, r)
	}
}

// --- Helpers ---

func (h *OAuthServerHandler) requireSession(r *http.Request) (*auth.UserInfo, error) {
	// A session cookie, or the SOLO account -- never a bearer.
	//
	// Leaving Validator nil is what unwires the bearer rung, and it is
	// deliberate: an app credential presenting itself here would be consenting
	// on its own behalf, which is the grant deciding its own width. The step-up
	// endpoint exists beside these precisely because that is not allowed.
	//
	// SoloUser is nil on an ordinary hub, so the rung is off there. On a solo
	// hub it is the only rung that can answer for the LOCAL IPC socket, which
	// carries no cookie and has no password to present. A solo TCP caller
	// holds an ordinary session and reaches these screens through the cookie
	// rung below.
	//
	// The hub's own secure_cookies setting decides which cookie spelling the
	// handler reads; see AuthenticateHTTP for why the fallback direction is
	// asymmetric.
	return auth.AuthenticateHTTP(r.Context(), r, auth.HTTPAuthOpts{
		SessionHasher: h.sessionHasher,
		Store:         h.store,
		SoloUser:      h.soloUser,
		SoloGate:      h.soloGate,
		ReadCookie:    true,
		SecureCookies: h.secureCookies(r.Context()),
	})
}

// snapshot reads the hub's settings once. A handler wired with no manager
// reads the zero snapshot, which is the safe reading of every key this file
// consults.
//
// Package-level (settingsSnapshotOf) rather than a method on each service,
// because AppService and OAuthServerHandler answer the same question the same
// way and two copies of the nil rule could drift after an edit to one.
func (h *OAuthServerHandler) snapshot(ctx context.Context) *settings.Snapshot {
	return settingsSnapshotOf(h.set, ctx)
}

func settingsSnapshotOf(m *settings.Manager, ctx context.Context) *settings.Snapshot {
	if m == nil {
		return nil
	}
	return m.Snapshot(ctx)
}

// secureCookies reports whether this hub writes __Host- prefixed cookies.
// A handler wired with no settings manager reads false; see OAuthServerDeps.
func (h *OAuthServerHandler) secureCookies(ctx context.Context) bool {
	return settings.SecureCookiesFor(ctx, h.snapshot(ctx))
}

// gateMode says how an endpoint answers a caller that is not signed in or not
// elevated.
type gateMode int

const (
	// gateBounce sends the browser away and back again. Only a request that
	// is replayable from its URL alone may take it.
	gateBounce gateMode = iota
	// gateRefuse writes an error. A request that carries its parameters in
	// the BODY takes it -- handleConsent reads the PKCE challenge from the
	// form -- because a redirect destroys them irrecoverably. The user would
	// return to a consent page that forgot what it consented to.
	gateRefuse
)

// gateModeFor derives the mode from the request, because the method IS the
// rule. A GET (and a HEAD, which is a GET without the body) is replayable
// from its own URL; anything else carries parameters the redirect would
// destroy.
//
// DERIVED rather than passed. Each of the consent endpoints used to choose its
// own value, and every one of them chose it from its method -- so the caller
// could only ever get the parameter wrong, never vary it usefully. A new
// endpoint now cannot pick the mode that discards its own body.
func gateModeFor(r *http.Request) gateMode {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return gateBounce
	}
	return gateRefuse
}

// crossOrigin refuses a state-changing request that another origin started. It has
// no exception, and it is safe for concurrent use.
var crossOrigin = http.NewCrossOriginProtection()

// consentLeg mounts one consent endpoint: it restricts the methods the
// endpoint answers, and it demands an elevated session BEFORE the endpoint
// runs.
//
// The check used to be the first statement of each handler, and nothing made
// it so. user_procedures_internal_test.go's tripwire cannot reach here --
// these are mux routes, not Connect procedures -- so a new endpoint that
// shipped without its check would mint a credential from an unproven session
// and no suite would report it. An endpoint that needs the consenting
// identity now cannot compile onto the mux without passing through this.
//
// The METHOD check runs first, and the order is the rule: a wrong method on
// a restricted endpoint must answer 405 rather than bounce an anonymous
// caller through /elevate for a request the endpoint would refuse anyway.
//
// Elevation is required for EVERY grant, whatever the scope. Even a read-only
// grant mints a row that outlives the session by months, so the session alone
// is not enough -- the hub requires a recently proven factor, exactly as it
// does for a password change.
//
// It also SLIDES the window, on the same route-level terms. Consenting to an
// app is the most consequential thing a session can do, and it used to be the
// one restricted action that did not count as use: the hub bounced a user who
// elevated at 11:58 and consented at 11:59 through /elevate again at 12:01.
// Sliding here rather than inside each endpoint keeps the property that a new
// endpoint cannot mount without it.
//
// The slide runs BEFORE the endpoint, deliberately. An endpoint writes its own
// response -- a redirect, a consent page, a rendered form -- so there is no
// "after" on this surface that is still safe to touch, and the slide is
// best-effort anyway: it must never turn a served page into an error. What the
// ordering costs is that an endpoint which then fails still extended the
// window, which is the same answer the check already gave by admitting the
// request.
//
// The slide REPORTS nothing here, although the Connect surface reports on
// every slide (see ElevationExpiresAtHeader). Each route below renders a whole
// HTML document to a top-level navigation, so no client waits on a response
// header to read the new deadline off.
//
// A request ANOTHER DOCUMENT started slides nothing, and the reason is the
// one that guards the identity-provider re-authentication endpoint. Two of
// these endpoints answer GET, the session cookie is SameSite=Lax, and a
// top-level
// cross-site navigation carries it -- so without this an off-site page could
// point a signed-in victim's browser at /oauth/authorize and re-arm their
// elevation window for another two hours, as often as it liked, up to the
// absolute cap. "The window closes when I stop using the app" is the property
// the End now button and site/content/docs/security/authentication.md both rest on, and a third party
// must not be able to extend it.
//
// The GET endpoint still RUNS. It only reads the session and renders a page.
// What is refused is the write of the window.
//
// A POST grants access, so another origin may not start one at all. SameSite=Lax
// alone does not ensure this, because it treats every sibling subdomain as the
// same site: a page of blog.example.com could otherwise submit the consent form of
// hub.example.com. http.CrossOriginProtection reads Sec-Fetch-Site, and compares
// Origin with Host for a browser that sends no such header. That is not only an
// old browser: every browser omits the header at a plain-HTTP address other than
// localhost, such as http://192.168.1.20:4327. So a page with a form must let the
// browser state its Origin (see writePage).
//
// An app login is unaffected: the terminal or the app opens the address
// itself, which is Sec-Fetch-Site: none, and the bounce back from /elevate is
// same-origin.
func (h *OAuthServerHandler) consentLeg(route oauthConsentRoute) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(route.methods, r.Method) {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := crossOrigin.Check(r); err != nil {
			http.Error(w, "another site started this request; open LeapMux and try again", http.StatusForbidden)
			return
		}
		user := h.requireElevatedSession(w, r)
		if user == nil {
			return
		}
		if !httpsec.StartedByAnotherDocument(r) {
			slideElevation(r.Context(), h.store, user, h.now())
		}
		route.handle(h, w, r, user)
	}
}

// requireElevatedSession is the single check on the consent endpoints.
// It returns the acting user, or nil when it already wrote the response.
//
// Loop prevention is two INDEPENDENT layers, because a stale cache can defeat
// one of them and cannot defeat the other:
//
//   - /elevate returns immediately when the session is already elevated, so
//     the ordinary round trip ends after one bounce.
//   - elevatedMarkerParam turns the second bounce into an explanatory page.
//     It can only stop redirecting; it never admits, so a caller who writes
//     it by hand still elevates nothing.
func (h *OAuthServerHandler) requireElevatedSession(w http.ResponseWriter, r *http.Request) *auth.UserInfo {
	mode := gateModeFor(r)
	user, err := h.requireSession(r)
	if errors.Is(err, auth.ErrHTTPForbidden) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return nil
	}
	if err != nil && !errors.Is(err, auth.ErrHTTPUnauthenticated) {
		writeInternalError(w, "OAuth session authentication failed", err)
		return nil
	}
	if err != nil || user == nil {
		if mode == gateBounce {
			h.redirectTo(w, r, "/login", r.URL.RequestURI())
			return nil
		}
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return nil
	}
	// SOLO has no ceremony to prove a factor with, which is the same answer
	// auth.RequireElevation gives on every other restricted surface. Its synthetic
	// user carries no credential row, so Elevated is permanently false and the
	// bounce below would send it to a /elevate page that can never succeed --
	// making app authorization impossible on exactly the deployment the scope
	// model most helps, where one agent should hold file:read and nothing more.
	//
	// Authentication is not weakened by this. The exemption reads
	// SoloAuthenticated, which is the LOCAL IPC identity alone: that caller
	// presented no credential, so it has no ceremony to step up from. A solo
	// TCP caller signed in with a password, holds a real session, and meets
	// the elevation check like anybody else.
	if user.SoloAuthenticated() || user.Elevated(h.now()) {
		return user
	}
	if mode == gateRefuse || r.URL.Query().Get(elevatedMarkerParam) != "" {
		h.writeElevationRequiredPage(w, mode)
		return nil
	}
	h.redirectTo(w, r, elevatePath, markElevationAttempted(r.URL))
	return nil
}

// markElevationAttempted returns the request URI with the marker appended,
// which is what the browser comes back to after /elevate.
func markElevationAttempted(u *url.URL) string {
	next := *u
	q := next.Query()
	q.Set(elevatedMarkerParam, "1")
	next.RawQuery = q.Encode()
	return next.RequestURI()
}

// redirectTo bounces the browser to an SPA route with a return address.
//
// The return address goes through sanitizeRedirectURI, the same sink guard
// the identity-provider handler uses, because it reaches a Location header by
// way of the SPA. A value that guard refuses becomes no parameter at all, so
// the user lands on the destination page rather than somewhere else.
func (h *OAuthServerHandler) redirectTo(w http.ResponseWriter, r *http.Request, path, returnTo string) {
	dest := path
	if safe := sanitizeRedirectURI(returnTo); safe != "" {
		dest = path + "?redirect=" + url.QueryEscape(safe)
	}
	http.Redirect(w, r, dest, http.StatusFound)
}

// writeElevationRequiredPage explains the refusal. A bounced GET endpoint gets
// an HTML page, because a browser reads it; a refused POST endpoint gets plain
// text, which is what the form post shows.
//
// BOTH answer 403. The status is the machine-readable half of the same
// answer, and the two endpoints refuse for one reason, so a page that said 200
// told a proxy, a health check or a test that the consent succeeded.
func (h *OAuthServerHandler) writeElevationRequiredPage(w http.ResponseWriter, mode gateMode) {
	const explanation = "Verify your identity before you authorize an app. " +
		"Open LeapMux in this browser, verify with your password or passkey, then start the authorization again."
	if mode == gateRefuse {
		http.Error(w, explanation, http.StatusForbidden)
		return
	}
	writePage(w, http.StatusForbidden, elevationRequiredPageTmpl, explanation, "")
}

// installationNameByteLimit caps a stored installation name.
//
// The narrowest column that holds one is MySQL's VARCHAR(255), which counts
// CHARACTERS, so 128 BYTES can never overflow it in any dialect -- and the
// other two spell the column TEXT, so without a cap the same anonymous POST
// succeeded on SQLite and Postgres and failed the INSERT with a 500 on
// MySQL. 128 bytes is also far more than a label anybody reads.
const installationNameByteLimit = 128

// normalizeInstallationName cleans an installation label at the boundary where
// it ENTERS the hub.
//
// Whoever runs the app chooses the value, and on the device-code stage that
// endpoint is anonymous -- so an attacker who persuades somebody to activate
// their user code chooses this text. It then reaches the consent page, the
// activation page, the account's connected-app list, the stored row, and the
// plain-text security notice that tells an owner a credential was issued.
//
// A newline in it writes arbitrary lines into the security notice, including a
// second signature delimiter and a forged hub address, so whoever created the
// credential could also write the one signal the docs call "how you learn
// about a credential you did not create".
//
// Normalizing at INTAKE rather than in the mail renderer fixes every one of
// those readers at once, and makes the column overflow impossible as well.
// validate.CleanNameTo already strips every control and invisible-format
// character, collapses a whitespace run to one space, and cuts on a rune
// boundary; an installation label is exactly the kind of one-line visible
// label it exists for.
func normalizeInstallationName(name string) string {
	return validate.CleanNameTo(name, installationNameByteLimit)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	// A token response and a metadata document must never be cached: one
	// carries a secret, and the other is what a client re-reads after an
	// operator changes the hub.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	writeOAuthErrorBody(w, status, oauthErrorBody(code, description))
}

// writeOAuthErrorBody writes a body a caller already built. The poll guards
// RETURN their refusal rather than writing it, because one of them must
// update last_polled_at between deciding and answering.
func writeOAuthErrorBody(w http.ResponseWriter, status int, body oauthErrorResponse) {
	// RFC 6750 section 3: a 401 from a protected resource states the scheme the
	// client should retry with. Without it a conformant client library has no
	// way to tell "your token is wrong" from "this endpoint wants something
	// else entirely".
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer error="`+body.Error+`"`)
	}
	writeJSON(w, status, body)
}

type oauthErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description,omitempty"`
}

func oauthErrorBody(code, description string) oauthErrorResponse {
	return oauthErrorResponse{
		Error:            code,
		ErrorDescription: description,
	}
}

func writeInternalError(w http.ResponseWriter, operation string, err error) {
	slog.Error(operation, "error", err)
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

// throttleAnonymous applies the shared anonymous-endpoint budget, keyed by
// client address.
//
// EVERY endpoint mounted through anonymousLeg draws on it: device
// authorization, the token exchange, revocation, dynamic registration,
// step-up, the credential description, and the app icons. All of them read
// the store for a caller that carries no session, and no Connect interceptor
// sees them --
// ratelimit.NewInterceptor is a Connect interceptor, and none of these is a
// Connect procedure.
//
// It returns true when it already wrote the refusal. anonymousLeg calls it at
// mounting, so no endpoint reaches the mux without it.
func (h *OAuthServerHandler) throttleAnonymous(w http.ResponseWriter, r *http.Request) bool {
	if h.limiter == nil {
		return false
	}
	if ratelimit.AllowHTTP(r.Context(), h.limiter, ratelimit.OpOAuthAnonymous, r) {
		return false
	}
	// RFC 6749 defines no code for this, and RFC 6585 section 4 defines the
	// status. `slow_down` is the closest OAuth vocabulary and RFC 8628 already
	// gives it the meaning a client acts on: wait, then retry.
	writeOAuthError(w, http.StatusTooManyRequests, "slow_down",
		"too many requests from this address; wait and try again")
	return true
}

// --- App resolution -------------------------------------------------------

// errAppUnavailable reports a client_id that identifies no app this request
// may use: unknown, revoked, or a private app belonging to somebody else.
//
// ONE error for all three, because the caller must not disclose which. An app
// list that answers "unknown" for one id and "not yours" for another lets any
// anonymous caller enumerate the private registrations on the hub.
var errAppUnavailable = errors.New("unknown or unavailable client_id")

// appUnavailableBody is the refusal an unresolvable client_id answers with.
// The sentinel's text is the one spelling: a call site that quoted the
// sentence by hand could drift from it, and the anti-enumeration rule the
// sentinel states is only as strong as every endpoint meaning the same thing
// by it.
func appUnavailableBody() oauthErrorResponse {
	return oauthErrorBody("invalid_client", errAppUnavailable.Error())
}

// resolveApp loads the app a request identifies, and refuses one this request
// may not use.
//
// `viewer` is the account the request acts for, or the zero id on an anonymous
// endpoint. A HUB-WIDE app is available to everyone including an anonymous
// caller;
// a PRIVATE one is available only to its owner, which is the whole of the
// visibility rule and it lives here rather than at each call site.
func (h *OAuthServerHandler) resolveApp(ctx context.Context, clientID string, viewer *auth.UserInfo) (*store.OAuthClient, error) {
	if clientID == "" {
		return nil, errAppUnavailable
	}
	app, err := h.store.OAuthClients().Get(ctx, clientID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, errAppUnavailable
		}
		return nil, err
	}
	if app.RevokedAt != nil {
		return nil, errAppUnavailable
	}
	if app.IsHubWide() {
		return app, nil
	}
	if viewer == nil || !viewer.ID.Matches(app.OwnerUserID) {
		return nil, errAppUnavailable
	}
	return app, nil
}

// appAllowsGrantType reports whether an app may run one flow.
//
// The service-account registration lists NO grant type, which is what makes it
// unable to run any flow at all -- it exists so api_tokens.client_id can stay
// NOT NULL, not so an administrator can log in through it.
func appAllowsGrantType(app *store.OAuthClient, grantType string) bool {
	return slices.Contains(strings.Fields(app.GrantTypes), grantType)
}

// appScopeCeiling is the widest grant any consent for this app may produce.
//
// An unreadable ceiling is the EMPTY set, not the whole vocabulary: a
// registration whose scope string drifted must grant nothing rather than
// everything.
func appScopeCeiling(app *store.OAuthClient) authscope.ScopeSet {
	set, err := authscope.Parse(app.Scopes)
	if err != nil {
		slog.Error("app registration carries an unreadable scope ceiling",
			"client_id", app.ClientID, "err", err)
		return authscope.ScopeSet{}
	}
	return set
}

// resolveRequestedScopes decides what a consent may grant.
//
// It refuses rather than silently narrows, in each of the three ways it can
// fail, and the reason is the same one every time: a client told "you are
// authorized" and then refused on its first call has nothing to point at.
//
//   - An UNKNOWN scope token answers invalid_scope. This must happen BEFORE
//     anything renders, or `scope=read+Also+give+them+your+password` writes an
//     extra bullet into the consent list.
//   - A scope outside the app's registered ceiling answers invalid_scope.
//   - An ADMIN scope on an account that is not an administrator answers
//     access_denied. Downgrading instead would report a successful login and
//     then fail on the first admin verb.
//
// An empty or whitespace-only request uses the app's closed scope ceiling
// with the default exclusions from authscope.DefaultGrant. RFC 6749 section 3.3 permits this default.
func resolveRequestedScopes(raw string, app *store.OAuthClient, user *auth.UserInfo) (authscope.ScopeSet, *oauthErrorResponse) {
	// Closed, so the ceiling states every IMPLIED permission of the ones the
	// registration lists: a row that lists git:write carries git:read, and an
	// ask checked against the unclosed string could be closed PAST the check.
	ceiling := appScopeCeiling(app).Close()
	requested := authscope.DefaultGrant(ceiling)
	if strings.TrimSpace(raw) != "" {
		parsed, err := authscope.Parse(raw)
		if err != nil {
			body := oauthErrorBody("invalid_scope", err.Error())
			return authscope.ScopeSet{}, &body
		}
		if !ceiling.Contains(parsed) {
			body := oauthErrorBody("invalid_scope",
				"this app is not registered for every permission it asked for")
			return authscope.ScopeSet{}, &body
		}
		requested = parsed.Close()
	}
	if user != nil && !user.IsAdmin {
		if _, found := firstAdminScope(requested); found {
			body := oauthErrorBody("access_denied",
				"your account is not a hub administrator, so it cannot grant an admin permission")
			return authscope.ScopeSet{}, &body
		}
	}
	// The closure runs at the MINT, so the stored set, the consent screen and
	// the token response all show the same thing.
	return requested, nil
}

// adminScopeList is the hub-administration family, read from the one place
// that owns it. Two refusals in this package ask the same question -- a
// consent endpoint refusing a non-administrator, and the admin mint refusing
// to
// issue an admin credential for somebody else -- and a local literal would be
// a third copy of a list that must never disagree.
var adminScopeList = authscope.AdminScopes()
