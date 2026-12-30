package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/drain"
)

// testWorkerMethod declares a test-only WORKER method that requires one scope.
func testWorkerMethod(procedure string, scope leapmuxv1.Scope, streaming bool) rpcaccess.Method {
	return rpcaccess.Method{
		Procedure:       procedure,
		Host:            leapmuxv1.ServiceHost_SERVICE_HOST_WORKER,
		Access:          &leapmuxv1.MethodAccess{Requirement: &leapmuxv1.MethodAccess_Scope{Scope: scope}},
		ServerStreaming: streaming,
	}
}

// testProcedures declares the procedures the registrar tests register. No
// proto declares them, so a registrar built with newRegistrar would panic on
// each one; testLookup supplies them and falls back to the real declarations.
var testProcedures = map[string]rpcaccess.Method{
	"ProbeAgent":           testWorkerMethod("ProbeAgent", leapmuxv1.Scope_SCOPE_WORKER_READ, false),
	"ProbeAgentID":         testWorkerMethod("ProbeAgentID", leapmuxv1.Scope_SCOPE_WORKER_READ, false),
	"ProbeTerm":            testWorkerMethod("ProbeTerm", leapmuxv1.Scope_SCOPE_WORKER_READ, false),
	"ProbeRestart":         testWorkerMethod("ProbeRestart", leapmuxv1.Scope_SCOPE_WORKER_READ, false),
	"slow-probe":           testWorkerMethod("slow-probe", leapmuxv1.Scope_SCOPE_WORKER_READ, false),
	"Dup":                  testWorkerMethod("Dup", leapmuxv1.Scope_SCOPE_WORKER_READ, false),
	"ProbeInvalid":         testWorkerMethod("ProbeInvalid", leapmuxv1.Scope_SCOPE_WORKER_READ, false),
	"ProbeInvalidStream":   testWorkerMethod("ProbeInvalidStream", leapmuxv1.Scope_SCOPE_WORKER_READ, true),
	"PayloadLogProbe":      testWorkerMethod("PayloadLogProbe", leapmuxv1.Scope_SCOPE_WORKER_READ, false),
	"ProbeAgentWrite":      testWorkerMethod("ProbeAgentWrite", leapmuxv1.Scope_SCOPE_AGENT_WRITE, false),
	"ProbeTerminalWrite":   testWorkerMethod("ProbeTerminalWrite", leapmuxv1.Scope_SCOPE_TERMINAL_WRITE, false),
	"ProbeMemoryWrite":     testWorkerMethod("ProbeMemoryWrite", leapmuxv1.Scope_SCOPE_MEMORY_WRITE, false),
	"ProbeAutomationWrite": testWorkerMethod("ProbeAutomationWrite", leapmuxv1.Scope_SCOPE_AUTOMATION_WRITE, false),
}

func testLookup(procedure string) (rpcaccess.Method, bool) {
	if m, ok := testProcedures[procedure]; ok {
		return m, true
	}
	return rpcaccess.Lookup(procedure)
}

func newTestRegistrar(d *channel.Dispatcher, svc *Service) registrar {
	return newRegistrarWithLookup(d, svc, testLookup)
}

func TestRegisterAgentGuarded_PassesLoadedRow(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	seedAgent(t, svc, "agent-1")
	d := channel.NewDispatcher()
	o := newTestRegistrar(d, svc).ownerOnly()

	var gotID, gotDir string
	registerAgentGuarded(o, "ProbeAgent",
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.RenameAgentRequest, row db.Agent, sender channel.ResponseWriter) {
			gotID = row.ID
			gotDir = row.WorkingDir
			sendProtoResponse(sender, &leapmuxv1.RenameAgentResponse{})
		})

	w := newTestWriter()
	payload, err := proto.Marshal(&leapmuxv1.RenameAgentRequest{AgentId: "agent-1", Title: "x"})
	require.NoError(t, err)
	d.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: "ProbeAgent", Payload: payload,
	}, w)

	require.Empty(t, w.errors)
	assert.Equal(t, "agent-1", gotID)
	assert.NotEmpty(t, gotDir, "the loaded row is passed through, not just its id")
}

func TestRegisterAgentGuardedByID_PassesDecodedRequest(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	seedAgent(t, svc, "agent-1")
	d := channel.NewDispatcher()
	o := newTestRegistrar(d, svc).ownerOnly()

	var gotID string
	registerAgentGuardedByID(o, "ProbeAgentID", dispatchPlain,
		func(_ context.Context, _ channel.Caller, req *leapmuxv1.InterruptAgentRequest, sender channel.ResponseWriter) {
			gotID = req.GetAgentId()
			sendProtoResponse(sender, &leapmuxv1.InterruptAgentResponse{})
		})

	w := newTestWriter()
	payload, err := proto.Marshal(&leapmuxv1.InterruptAgentRequest{AgentId: "agent-1"})
	require.NoError(t, err)
	d.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: "ProbeAgentID", Payload: payload,
	}, w)

	require.Empty(t, w.errors)
	assert.Equal(t, "agent-1", gotID)
}

func TestRegisterTerminalGuarded_PassesLoadedRow(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	seedTerminal(t, svc, "term-1")
	d := channel.NewDispatcher()
	o := newTestRegistrar(d, svc).ownerOnly()

	var gotID, gotDir string
	registerTerminalGuarded(o, "ProbeTerm",
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.RenameTerminalRequest, row terminalRecord, sender channel.ResponseWriter) {
			gotID = row.ID
			gotDir = row.WorkingDir
			sendProtoResponse(sender, &leapmuxv1.RenameTerminalResponse{})
		})

	w := newTestWriter()
	payload, err := proto.Marshal(&leapmuxv1.RenameTerminalRequest{TerminalId: "term-1", Title: "x"})
	require.NoError(t, err)
	d.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: "ProbeTerm", Payload: payload,
	}, w)

	require.Empty(t, w.errors)
	assert.Equal(t, "term-1", gotID)
	assert.NotEmpty(t, gotDir, "the loaded row is passed through, not just its id")
}

func TestRegisterTerminalForRestartGuarded_PassesRow(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	seedTerminal(t, svc, "term-1")
	d := channel.NewDispatcher()
	o := newTestRegistrar(d, svc).ownerOnly()

	var gotDir string
	registerTerminalForRestartGuarded(o, "ProbeRestart",
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.RestartTerminalRequest, row db.GetTerminalForRestartRow, sender channel.ResponseWriter) {
			gotDir = row.WorkingDir
			sendProtoResponse(sender, &leapmuxv1.RestartTerminalResponse{})
		})

	w := newTestWriter()
	payload, err := proto.Marshal(&leapmuxv1.RestartTerminalRequest{TerminalId: "term-1", Cols: 80, Rows: 25})
	require.NoError(t, err)
	d.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: "ProbeRestart", Payload: payload,
	}, w)

	require.Empty(t, w.errors)
	assert.NotEmpty(t, gotDir, "the narrow restart row is passed through")
}

// TestGuardedTrackedHelpersTrackInFlightDispatches pins that every registration
// helper that takes a dispatchMode registers a tracked dispatcher method
// (channel.Registration.Tracked) for dispatchTracked: a dispatch in flight must
// hold the BindCleanup WaitGroup open until the handler returns. A helper that silently registered untracked would let
// Shutdown tear down the DB pool under a running close flow.
func TestGuardedTrackedHelpersTrackInFlightDispatches(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		seed     func(t *testing.T, svc *Service)
		register func(o ownerOnlyRegistrar, method string, block func())
		req      proto.Message
	}{
		{
			name: "registerAgentGuardedByID+dispatchTracked",
			seed: func(t *testing.T, svc *Service) { seedAgent(t, svc, "agent-1") },
			register: func(o ownerOnlyRegistrar, method string, block func()) {
				registerAgentGuardedByID(o, method, dispatchTracked,
					func(context.Context, channel.Caller, *leapmuxv1.InterruptAgentRequest, channel.ResponseWriter) {
						block()
					})
			},
			req: &leapmuxv1.InterruptAgentRequest{AgentId: "agent-1"},
		},
		{
			name: "registerTerminalGuardedByID+dispatchTracked",
			seed: func(t *testing.T, svc *Service) { seedTerminal(t, svc, "term-1") },
			register: func(o ownerOnlyRegistrar, method string, block func()) {
				registerTerminalGuardedByID(o, method, dispatchTracked,
					func(context.Context, channel.Caller, *leapmuxv1.ResizeTerminalRequest, channel.ResponseWriter) {
						block()
					})
			},
			req: &leapmuxv1.ResizeTerminalRequest{TerminalId: "term-1"},
		},
		{
			name: "registerOwnerGuarded+dispatchTracked",
			seed: func(*testing.T, *Service) {},
			register: func(o ownerOnlyRegistrar, method string, block func()) {
				registerOwnerGuarded(o, method, dispatchTracked,
					func(context.Context, channel.Caller, *leapmuxv1.CloseTabRequest, channel.ResponseWriter) {
						block()
					})
			},
			req: &leapmuxv1.CloseTabRequest{Tab: fileTabIdent("tab-1")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			tc.seed(t, svc)
			d := channel.NewDispatcher()
			var cleanup drain.Counter
			d.BindCleanup(&cleanup)
			o := newTestRegistrar(d, svc).ownerOnly()

			release := make(chan struct{})
			handlerEntered := make(chan struct{})
			tc.register(o, "slow-probe", func() {
				close(handlerEntered)
				<-release
			})

			payload, err := proto.Marshal(tc.req)
			require.NoError(t, err)
			d.DispatchAsync(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
				Method: "slow-probe", Payload: payload,
			}, newTestWriter())

			waitReturned := make(chan struct{})
			go func() {
				<-cleanup.DoneChan()
				close(waitReturned)
			}()

			<-handlerEntered
			select {
			case <-waitReturned:
				t.Fatal("the cleanup wait returned before the handler finished")
			default:
			}

			close(release)
			<-waitReturned
		})
	}
}

// TestAccessRefusal pins the one access check that every registered handler and
// Service.DialLocalTunnel share: the scope under every gate, then the owner
// under guardOwnerOnly only.
func TestAccessRefusal(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.SetRegisteredBy(userid.MustNew("user-1"))
	const scope = leapmuxv1.Scope_SCOPE_FILE_READ
	// The other grant holds a grantable scope, so a refusal shows that the check
	// asks for this scope and not for any scope at all.
	granted := authscope.MustNew(scope)
	otherGrant := authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ)
	scopeDenial := &channelwire.RPCError{Code: codePermissionDenied, Message: authscope.NotGrantedDenial(scope)}
	ownerDenial := &channelwire.RPCError{Code: codePermissionDenied, Message: workerOwnerDenial}

	for _, tc := range []struct {
		name   string
		user   string
		grant  authscope.ScopeSet
		gate   methodGate
		expect *channelwire.RPCError
	}{
		{"admits the owner with the scope under guardOwnerOnly", "user-1", granted, guardOwnerOnly, nil},
		{"refuses the owner without the scope under guardOwnerOnly", "user-1", otherGrant, guardOwnerOnly, scopeDenial},
		{"refuses the owner without the scope under gateNone", "user-1", otherGrant, gateNone, scopeDenial},
		{"refuses a non-owner without the scope under gateNone", "user-2", otherGrant, gateNone, scopeDenial},
		{"refuses a non-owner with the scope under guardOwnerOnly", "user-2", granted, guardOwnerOnly, ownerDenial},
		{"admits a non-owner with the scope under gateNone", "user-2", granted, gateNone, nil},
		{"states the scope before the owner for a non-owner without the scope", "user-2", otherGrant, guardOwnerOnly, scopeDenial},
		{"refuses an empty grant before it checks the owner", "user-2", authscope.ScopeSet{}, guardOwnerOnly, scopeDenial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			caller := channel.NewCaller(userid.MustNew(tc.user), tc.grant)
			assert.Equal(t, tc.expect, accessRefusal(svc, caller, scope, tc.gate))
		})
	}
}

// TestWithAccessCheck pins the wrapper that register applies: a refused call
// answers the refusal of accessRefusal and never reaches the handler, and an
// admitted call reaches the handler and answers nothing itself.
func TestWithAccessCheck(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.SetRegisteredBy(userid.MustNew("user-1"))
	const scope = leapmuxv1.Scope_SCOPE_FILE_READ

	for _, tc := range []struct {
		name    string
		caller  channel.Caller
		refusal *testError
	}{
		{"admits the owner with the scope", channel.NewCaller(userid.MustNew("user-1"), authscope.MustNew(scope)), nil},
		{
			"answers the scope refusal for a grant without the scope",
			channel.NewCaller(userid.MustNew("user-1"), authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ)),
			&testError{code: codePermissionDenied, message: authscope.NotGrantedDenial(scope)},
		},
		{
			"answers the owner refusal for a non-owner",
			channel.NewCaller(userid.MustNew("user-2"), authscope.MustNew(scope)),
			&testError{code: codePermissionDenied, message: workerOwnerDenial},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reached := false
			handler := withAccessCheck(svc, scope, guardOwnerOnly,
				func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {
					reached = true
				})
			w := newTestWriter()
			handler(context.Background(), tc.caller, &leapmuxv1.InnerRpcRequest{}, w)
			if tc.refusal == nil {
				assert.True(t, reached, "an admitted call must reach the handler")
				assert.Empty(t, w.errors, "the check answers nothing for an admitted call")
				return
			}
			assert.False(t, reached, "a refused call must never reach the handler")
			require.Len(t, w.errors, 1, "the refusal is reported to the caller once")
			assert.Equal(t, tc.refusal.code, w.errors[0].code)
			assert.Equal(t, tc.refusal.message, w.errors[0].message)
		})
	}
}

func TestRegistrarPanicsOnDuplicateMethod(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	d := channel.NewDispatcher()
	r := newTestRegistrar(d, svc)

	noop := func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {}
	registerUnguarded(r, "Dup", noop)
	assert.Panics(t, func() { registerUnguarded(r, "Dup", noop) }, "the registrar refuses a second registration")
	assert.Panics(t, func() { d.Handle("Dup", channel.Registration{}, noop) }, "and so does the dispatcher, for a caller that bypasses the registrar")
}

// A procedure no proto declares cannot be served: the registrar would have no
// scope and no reply shape to apply, so it refuses to start.
func TestRegistrarPanicsOnAnUndeclaredProcedure(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	noop := func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {}
	for _, procedure := range []string{"OpenAgent", "/leapmux.v1.WorkerAgentService/NoSuchMethod", ""} {
		r := newRegistrar(channel.NewDispatcher(), svc)
		assert.Panicsf(t, func() { registerUnguarded(r, procedure, noop) }, "%q", procedure)
	}
}

// A method declared on a hub or IPC service is not the worker's to serve.
func TestRegistrarPanicsOnANonWorkerProcedure(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	noop := func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {}
	for _, procedure := range []string{
		leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure,
		leapmuxv1connect.ControlIPCServiceWhoamiProcedure,
	} {
		r := newRegistrar(channel.NewDispatcher(), svc)
		assert.Panicsf(t, func() { registerUnguarded(r, procedure, noop) }, "%s", procedure)
	}
}

// A declaration stating no grantable scope fails at boot, not in production.
//
// The three non-grantable values are the whole fail-closed construction: the
// zero is "nobody classified this", NEVER is the recorded refusal, and ALL is
// a grant a producer states rather than one a gate defaults to. Wiring a
// handler behind any of them is a category error -- a gate can only test
// membership in a grantable permission -- so the registrar refuses to start
// rather than serve a method whose gate cannot fire. A declaration with no
// requirement selected, or a public one, fails the same way.
func TestRegistrarPanicsOnAnUngrantableScope(t *testing.T) {
	t.Parallel()

	noop := func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {}
	cases := map[string]*leapmuxv1.MethodAccess{
		"absent":         nil,
		"no requirement": {},
		"public":         {Requirement: &leapmuxv1.MethodAccess_Public{Public: &leapmuxv1.PublicAccess{}}},
	}
	for _, scope := range []leapmuxv1.Scope{
		leapmuxv1.Scope_SCOPE_UNSPECIFIED,
		leapmuxv1.Scope_SCOPE_NEVER,
		leapmuxv1.Scope_SCOPE_ALL,
	} {
		cases[scope.String()] = &leapmuxv1.MethodAccess{Requirement: &leapmuxv1.MethodAccess_Scope{Scope: scope}}
	}
	for name, access := range cases {
		t.Run(name, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			lookup := func(procedure string) (rpcaccess.Method, bool) {
				if procedure != "Whatever" {
					return rpcaccess.Lookup(procedure)
				}
				return rpcaccess.Method{Procedure: procedure, Host: leapmuxv1.ServiceHost_SERVICE_HOST_WORKER, Access: access}, true
			}
			r := newRegistrarWithLookup(channel.NewDispatcher(), svc, lookup)
			assert.Panics(t, func() { registerUnguarded(r, "Whatever", noop) })
		})
	}
}

// TestRegisterOwnerGuarded_InvalidPayloadAnswersInvalidArgument restores coverage
// deleted with the workspace gate.
//
// `decodeInto` still implements the rule for every owner-gated method -- a
// payload that fails to unmarshal answers INVALID_ARGUMENT and the handler is
// never entered -- but nothing exercised it any more: every other dispatch in
// this package passes a `proto.Marshal`ed payload, so removing the guard, or
// forwarding the failed decode to the handler, would compile and pass the whole
// suite. At runtime a garbled request would then run the handler against a
// ZERO-VALUED message. That is not always harmless: ListAgents / ListTerminals /
// CleanupWorkspace have no empty-field guard of their own and would answer a
// SUCCESSFUL empty response, so the caller sees "no agents" rather than an error.
func TestRegisterOwnerGuarded_InvalidPayloadAnswersInvalidArgument(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	d := channel.NewDispatcher()
	o := newTestRegistrar(d, svc).ownerOnly()

	called := false
	registerOwnerGuarded(o, "ProbeInvalid", dispatchPlain,
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.ListAgentsRequest, _ channel.ResponseWriter) {
			called = true
		})

	w := newTestWriter()
	d.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: "ProbeInvalid", Payload: []byte("not-a-proto"),
	}, w)

	require.Len(t, w.errors, 1, "a malformed payload must be refused")
	assert.Equal(t, codeInvalidArgument, w.errors[0].code)
	assert.Equal(t, "invalid request", w.errors[0].message)
	assert.False(t, called, "the handler must never see a request that failed to decode")
	assert.Empty(t, w.responses, "and no response may be sent")
}

func TestRegisterOwnerGuarded_AppliesOnePolicyToBothPayloads(t *testing.T) {
	const method = "PayloadLogProbe"
	const requestText = "fixture-request-field"
	const responseText = "fixture-response-field"
	for _, tc := range []struct {
		name         string
		metadataOnly bool
	}{
		{name: "ordinary"},
		{name: "metadata only", metadataOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			logs := testutil.CaptureDefaultLogger(t)
			d := channel.NewDispatcher()
			o := newTestRegistrar(d, svc).ownerOnly()
			if tc.metadataOnly {
				o = o.withMetadataOnlyPayloadLogs()
			}
			registerOwnerGuarded(o, method, dispatchPlain,
				func(_ context.Context, _ channel.Caller, request *leapmuxv1.SetDevtoolsRequest, sender channel.ResponseWriter) {
					assert.Equal(t, []string{requestText}, request.GetResolveNoteIds())
					sendProtoResponse(sender, &leapmuxv1.GetDevtoolsResponse{Status: &leapmuxv1.DevtoolsStatus{Home: responseText}})
				})

			payload, err := proto.Marshal(&leapmuxv1.SetDevtoolsRequest{ResolveNoteIds: []string{requestText}})
			require.NoError(t, err)
			writer := newTestWriter()
			d.DispatchWith(t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")),
				&leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, writer)
			require.Empty(t, writer.errors)
			require.Len(t, writer.responses, 1)
			var response leapmuxv1.GetDevtoolsResponse
			require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
			assert.Equal(t, responseText, response.GetStatus().GetHome())

			logged := logs.String()
			if tc.metadataOnly {
				assert.Contains(t, logged, "request payload metadata")
				assert.NotContains(t, logged, requestText)
				assert.NotContains(t, logged, responseText)
			} else {
				assert.Contains(t, logged, requestText)
				assert.Contains(t, logged, responseText)
			}
		})
	}
}

// TestRegisterOwnerGuardedStream_InvalidPayloadAnswersStreamError is the streaming
// half, and the shape matters as much as the code: a streaming method's failures
// must arrive as stream frames so the receiver has an End to terminate on. The
// same helper serves both shapes; the declaration decides which one it answers
// in.
//
// Asserts `w.errors` is EMPTY rather than going through `rejections()`, which
// folds both shapes together and would pass either way -- the fold is exactly
// what let this distinction go unchecked.
func TestRegisterOwnerGuardedStream_InvalidPayloadAnswersStreamError(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	d := channel.NewDispatcher()
	o := newTestRegistrar(d, svc).ownerOnly()

	called := false
	registerOwnerGuarded(o, "ProbeInvalidStream", dispatchPlain,
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.WatchEventsRequest, _ channel.ResponseWriter) {
			called = true
		})

	w := newTestWriter()
	d.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: "ProbeInvalidStream", Payload: []byte("not-a-proto"),
	}, w)

	assert.Empty(t, w.errors, "a streaming method must not answer with a unary error frame")
	frames := w.streamsSnapshot()
	require.Len(t, frames, 1, "the refusal must arrive as exactly one stream frame")
	assert.NotNil(t, frames[0].GetError())
	assert.True(t, frames[0].GetEnd(), "and be terminal")
	assert.Equal(t, int32(codeInvalidArgument), frames[0].GetError().GetCode())
	assert.Equal(t, "invalid request", frames[0].GetError().GetMessage())
	assert.False(t, called, "the handler must never see a request that failed to decode")
}

func TestPrivateLocationLogs(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	svc, _, _ := setupTestService(t)
	d := channel.NewDispatcher()
	o := newRegistrar(d, svc).ownerOnly()
	const marker = "/private/location/marker"
	for _, method := range []string{leapmuxv1connect.WorkerPrivateServicePrepareCheckoutPinProcedure, leapmuxv1connect.WorkerPrivateServiceResolveSidebarLocationsProcedure, leapmuxv1connect.WorkerPrivateServiceResolveCheckoutPinsProcedure, leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure} {
		registerOwnerGuarded(o, method, dispatchPlain, func(_ context.Context, _ channel.Caller, r *leapmuxv1.PrepareCheckoutPinRequest, sender channel.ResponseWriter) {
			require.Equal(t, marker, r.Path)
			sendProtoResponse(sender, &leapmuxv1.ListScratchFoldersResponse{Folders: []*leapmuxv1.ScratchFolder{{Path: marker}}})
		})
		w := newTestWriter()
		dispatch(d, method, &leapmuxv1.PrepareCheckoutPinRequest{Path: marker}, w)
		requireNoRejection(t, w)
		require.Contains(t, string(w.responsesSnapshot()[0].GetPayload()), marker)
		require.Contains(t, logs.String(), method)
		require.NotContains(t, logs.String(), marker)
	}
}

// A procedure that can change an agent, a terminal, or the memory must state which agents may call it,
// and its registration must apply that rule. A handler that forgets either one would let
// an agent decide its own permissions, so the Worker must not start.
func TestRegisterRequiresTheRuleForAgents(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	nothing := func(context.Context, channel.Caller, *leapmuxv1.AnswerControlRequest, channel.ResponseWriter) {}
	for _, procedure := range []string{"ProbeAgentWrite", "ProbeTerminalWrite", "ProbeMemoryWrite", "ProbeAutomationWrite"} {
		o := newTestRegistrar(channel.NewDispatcher(), svc).ownerOnly()
		assert.PanicsWithValue(t, "worker method "+procedure+" needs an entry in agentRules or in userOnlyProcedures when its scope changes an agent, a terminal, the memory, or an Automation, and none in agentRules otherwise", func() {
			registerOwnerGuarded(o, procedure, dispatchPlain, nothing)
		})
	}
	for procedure := range userOnlyProcedures {
		o := newTestRegistrar(channel.NewDispatcher(), svc).ownerOnly()
		assert.PanicsWithValue(t, "worker method "+procedure+" needs registerUserOnly exactly when it stands in userOnlyProcedures", func() {
			registerOwnerGuarded(o, procedure, dispatchPlain, nothing)
		})
		assert.NotContains(t, agentRules, procedure)
	}
	for _, procedure := range []string{"ProbeAgent", "ProbeAgentWrite", leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure} {
		o := newTestRegistrar(channel.NewDispatcher(), svc).ownerOnly()
		assert.PanicsWithValue(t, "worker method "+procedure+" needs registerUserOnly exactly when it stands in userOnlyProcedures", func() {
			registerUserOnly(o, procedure, dispatchPlain, nothing)
		})
	}
	const restricted = leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure
	o := newTestRegistrar(channel.NewDispatcher(), svc).ownerOnly()
	assert.PanicsWithValue(t, "worker method "+restricted+" has an agent rule that its registration does not apply; use an agent guard", func() {
		registerOwnerGuarded(o, restricted, dispatchPlain, nothing)
	})
}
