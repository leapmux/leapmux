package controlipc_test

import (
	"context"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/setupreply"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/tofupins"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type setupReplyDelegation struct{}

func (setupReplyDelegation) GetBearer(context.Context, userid.UserID) (string, error) { return "", nil }
func (setupReplyDelegation) DropBearer(context.Context, userid.UserID, string) error  { return nil }

const (
	setupPeerClose = iota + 1
	setupSocketClose
	setupPolicyClose
)

func TestServerRelaysOnlyASentSetupMutationReplyLoss(t *testing.T) {
	instance := solotest.Start(t)
	upstream, err := url.Parse(instance.HubURL)
	require.NoError(t, err)
	cookies := instance.HTTPClient.Jar.Cookies(upstream)
	proxy := &httputil.ReverseProxy{Rewrite: func(req *httputil.ProxyRequest) {
		req.SetURL(upstream)
		for _, cookie := range cookies {
			req.Out.AddCookie(cookie)
		}
	}}
	var closeReply atomic.Int32
	observedReply := make(chan struct{}, 1)
	relay := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != contracts.WSRouteChannel {
			proxy.ServeHTTP(w, r)
			return
		}
		client, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = client.CloseNow() }()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		target, _, err := websocket.Dial(ctx, instance.HubURL+contracts.WSRouteChannel, &websocket.DialOptions{HTTPClient: instance.HTTPClient})
		if err != nil {
			return
		}
		defer func() { _ = target.CloseNow() }()
		writerDone := make(chan struct{})
		defer func() { cancel(); <-writerDone }()
		go func() {
			defer close(writerDone)
			defer cancel()
			for {
				msg, err := channelwire.ReadChannelMessage(ctx, client)
				if err != nil || channelwire.WriteChannelMessage(ctx, target, msg) != nil {
					return
				}
			}
		}()
		for {
			msg, err := channelwire.ReadChannelMessage(ctx, target)
			if err != nil {
				return
			}
			switch closeReply.Swap(0) {
			case setupPeerClose:
				observedReply <- struct{}{}
				require.NoError(t, channelwire.WriteChannelMessage(ctx, client, channelwire.CloseNotification(msg.GetChannelId())))
				return
			case setupSocketClose:
				observedReply <- struct{}{}
				_ = client.Close(websocket.StatusGoingAway, "fixture relay closed")
				return
			case setupPolicyClose:
				observedReply <- struct{}{}
				_ = client.Close(websocket.StatusPolicyViolation, "fixture identity refused")
				return
			}
			if err := channelwire.WriteChannelMessage(ctx, client, msg); err != nil {
				return
			}
		}
	}))
	endpoint, err := hubtransport.New(relay.URL)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)
	pins, err := tofupins.Open(tofupins.Options{Path: filepath.Join(t.TempDir(), "pins.json"), DirMode: 0o700, FileMode: 0o600})
	require.NoError(t, err)
	relayClient := crossworker.New(t.Context(), endpoint, pins, setupReplyDelegation{})
	t.Cleanup(relayClient.Close)
	user := userid.MustNew(instance.UserID)
	router := &controlipc.Router{WorkerID: "spawning-worker", UserID: user, CrossWorker: relayClient}
	client := startTestServer(t, controlipc.TokenInfo{WorkerID: "spawning-worker", UserID: user}, router)

	call := func(target string) (*pb.InnerRpcResponse, error) {
		return client.CallInner(testutil.DeadlineContext(t), &pb.CallInnerRequest{
			Method: "worker." + rpc.WorkerSystemServiceApplySetupProcedure, TargetWorkerId: target,
		})
	}
	_, err = call(id.Generate())
	require.Error(t, err, "a missing Worker cannot receive the request")
	assert.False(t, setupreply.IsRelayedLoss(err))

	refusal, err := call(instance.WorkerID)
	require.NoError(t, err, "the target Worker's own refusal stays in-band")
	require.NotNil(t, refusal.GetError(), "the fixture Apply makes no valid setup request")
	closeReply.Store(setupSocketClose)
	_, err = call(instance.WorkerID)
	testutil.Receive(t, observedReply, "the target Worker's reply before dropping it")
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "fixture relay closed")
	assert.True(t, setupreply.IsRelayedLoss(err))

	refusal, err = call(instance.WorkerID)
	require.NoError(t, err)
	require.NotNil(t, refusal.GetError())
	closeReply.Store(setupPeerClose)
	_, err = call(instance.WorkerID)
	testutil.Receive(t, observedReply, "the target Worker's reply before sending the channel close")
	require.Error(t, err)
	assert.True(t, setupreply.IsRelayedLoss(err))

	refusal, err = call(instance.WorkerID)
	require.NoError(t, err)
	require.NotNil(t, refusal.GetError())
	closeReply.Store(setupPolicyClose)
	_, err = call(instance.WorkerID)
	testutil.Receive(t, observedReply, "the target Worker's reply before sending the policy close")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fixture identity refused")
	assert.False(t, setupreply.IsRelayedLoss(err))
}
