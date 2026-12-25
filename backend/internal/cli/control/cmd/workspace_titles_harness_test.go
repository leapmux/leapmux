package cmd

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/controltest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

const fakeSealPrefix = "sealed:"

// fakeSealedTitle stands for a sealed title in the harnesses of a process in a tab. That
// process never opens a title itself: it asks its Worker, and titleOpeningDispatcher is
// that Worker. A command outside a tab opens titles itself, so its fixtures need
// sealtest.WorkspaceMeta.
// accountKeyHead answers a fake Hub with the state of the account key, and replaces the key when a
// client asks for it. Without a head, the account has no key yet, so nothing needs a replacement
// after the removal of a Worker.
type accountKeyHead struct {
	leapmuxv1connect.UnimplementedAccountKeyServiceHandler

	mu   sync.Mutex
	head *leapmuxv1.AccountKeyHead
	// advances holds each request that replaced the key.
	advances []*leapmuxv1.AdvanceAccountKeyEpochRequest
}

func (h *accountKeyHead) GetAccountKeyHead(context.Context, *leapmuxv1.GetAccountKeyHeadRequest) (*leapmuxv1.GetAccountKeyHeadResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return &leapmuxv1.GetAccountKeyHeadResponse{Head: h.head}, nil
}

func (h *accountKeyHead) AdvanceAccountKeyEpoch(_ context.Context, req *leapmuxv1.AdvanceAccountKeyEpochRequest) (*leapmuxv1.AdvanceAccountKeyEpochResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if req.GetExpectedEpoch() != h.head.GetCurrentEpoch() || req.GetExpectedKeyFingerprint() != h.head.GetKeyFingerprint() {
		return nil, connect.Errorf(connect.CodeFailedPrecondition, "the account has another key")
	}
	h.advances = append(h.advances, req)
	h.head = &leapmuxv1.AccountKeyHead{CurrentEpoch: req.GetExpectedEpoch() + 1, KeyFingerprint: req.GetKeyFingerprint()}
	return &leapmuxv1.AdvanceAccountKeyEpochResponse{Head: h.head}, nil
}

// requireRotation asks for another key, as the Hub does after the removal of a Worker.
func (h *accountKeyHead) requireRotation() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.head = &leapmuxv1.AccountKeyHead{CurrentEpoch: h.head.GetCurrentEpoch(), KeyFingerprint: h.head.GetKeyFingerprint(), RotationRequired: true}
}

func fakeSealedTitle(title string) []byte { return []byte(fakeSealPrefix + title) }

// openFakeTitles opens the titles of fakeSealedTitle, by workspace ID.
func openFakeTitles(_ context.Context, workspaces []*leapmuxv1.Workspace) (map[string]string, error) {
	titles := map[string]string{}
	for _, workspace := range workspaces {
		if title, ok := strings.CutPrefix(string(workspace.GetSealedMeta()), fakeSealPrefix); ok {
			titles[workspace.GetId()] = title
		}
	}
	return titles, nil
}

// titleOpeningDispatcher answers OpenWorkspaceMeta for the titles of fakeSealedTitle, and
// it passes each other call to next.
type titleOpeningDispatcher struct{ next controlipc.LocalDispatcher }

func (d titleOpeningDispatcher) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	if req.GetMethod() != leapmuxv1connect.WorkerPrivateServiceOpenWorkspaceMetaProcedure {
		if d.next == nil {
			_ = w.SendError(int32(codes.Unimplemented), "local dispatcher not configured")
			return
		}
		d.next.DispatchWith(ctx, caller, req, w)
		return
	}
	var in leapmuxv1.OpenWorkspaceMetaRequest
	if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	resp := &leapmuxv1.OpenWorkspaceMetaResponse{}
	for _, workspace := range in.GetWorkspaces() {
		opened := &leapmuxv1.OpenedWorkspaceMeta{WorkspaceId: workspace.GetWorkspaceId()}
		if title, ok := strings.CutPrefix(string(workspace.GetSealedMeta()), fakeSealPrefix); ok {
			opened.Meta = &leapmuxv1.WorkspacePrivateMeta{Title: title}
		}
		resp.Workspaces = append(resp.Workspaces, opened)
	}
	writeProtoResponse(w, resp)
}

// storeAccountKey gives this computer the key of sealtest for the account userID of
// hubURL, as an earlier command would.
func storeAccountKey(t *testing.T, hubURL, userID string) {
	t.Helper()
	state, err := control.StateDir()
	require.NoError(t, err)
	host, err := control.HubHost(hubURL)
	require.NoError(t, err)
	controltest.StoreAccountKey(t, filepath.Join(state, "account-keys", host), userID)
}

// signInToAccountHub starts a Hub, and signs this computer in as a new user. Each later
// command runs outside a tab, as that user.
func signInToAccountHub(t *testing.T) (hub *controltest.AccountHub, userID string) {
	t.Helper()
	isolateCLIEnv(t)
	hub = controltest.NewAccountHub(t)
	userID = hub.AddUser(t, "alice")
	require.NoError(t, control.SaveCredentials(hub.URL, control.CredentialFile{
		HubURL: hub.URL, AccessToken: controltest.Token(userID), UserID: userID, Username: "alice",
	}))
	t.Setenv("LEAPMUX_HUB", hub.URL)
	return hub, userID
}
