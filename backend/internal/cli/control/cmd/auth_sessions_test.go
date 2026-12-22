package cmd

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

const (
	laptopSessionID = "4f1aC2aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	phoneSessionID  = "9bZz00bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// stubMySessionsService holds the sessions of one account. It serves one
// session per page, so every listing that stops early is visible.
type stubMySessionsService struct {
	leapmuxv1connect.UnimplementedUserServiceHandler

	mu       sync.Mutex
	sessions []*leapmuxv1.MySession
	revoked  []string
	refusal  error
}

func newStubMySessions() *stubMySessionsService {
	signedIn := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	return &stubMySessionsService{sessions: []*leapmuxv1.MySession{
		{
			Id: laptopSessionID, ClientLabel: "LeapMux Desktop on alice@laptop", UserAgent: "LeapMux Desktop on alice@laptop",
			IpAddress: "203.0.113.7", CreatedAt: timestamppb.New(signedIn),
			LastActiveAt: timestamppb.New(signedIn.Add(24 * time.Hour)), ExpiresAt: timestamppb.New(signedIn.Add(8 * 24 * time.Hour)),
		},
		{Id: phoneSessionID, ClientLabel: "Safari on iPhone", UserAgent: "Mozilla/5.0 (iPhone)", IpAddress: "198.51.100.4"},
	}}
}

func (s *stubMySessionsService) ListMySessions(_ context.Context, req *leapmuxv1.ListMySessionsRequest) (*leapmuxv1.ListMySessionsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refusal != nil {
		return nil, s.refusal
	}
	if req.GetIdPrefix() != "" {
		return &leapmuxv1.ListMySessionsResponse{
			Sessions: filterByPrefix(s.sessions, req.GetIdPrefix(), (*leapmuxv1.MySession).GetId),
		}, nil
	}
	if req.GetPage().GetCursor() == "" {
		return &leapmuxv1.ListMySessionsResponse{Sessions: s.sessions[:1], Page: &leapmuxv1.PageResponse{NextCursor: "rest"}}, nil
	}
	return &leapmuxv1.ListMySessionsResponse{Sessions: s.sessions[1:]}, nil
}

func (s *stubMySessionsService) RevokeMySession(_ context.Context, req *leapmuxv1.RevokeMySessionRequest) (*leapmuxv1.RevokeMySessionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, session := range s.sessions {
		if session.GetId() == req.GetId() {
			s.revoked = append(s.revoked, req.GetId())
			return &leapmuxv1.RevokeMySessionResponse{}, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "no such session")
}

func (s *stubMySessionsService) revokedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.revoked...)
}

func TestRunAuthSessions_ListsEverySession(t *testing.T) {
	hubURL := startMyTokensHub(t, newStubMySessions())

	var env struct {
		Data struct {
			Sessions []map[string]any `json:"sessions"`
		} `json:"data"`
	}
	out := runControl(t, "auth", "sessions", "--hub", hubURL).ok(t)
	require.NoError(t, json.Unmarshal(out, &env), "stdout: %s", out)
	require.Len(t, env.Data.Sessions, 2, "a session past the first page is one that its owner could not end")
	assert.Equal(t, map[string]any{
		"id":             laptopSessionID,
		"client":         "LeapMux Desktop on alice@laptop",
		"user_agent":     "LeapMux Desktop on alice@laptop",
		"ip_address":     "203.0.113.7",
		"created_at":     "2026-12-01T08:00:00.000Z",
		"last_active_at": "2026-12-02T08:00:00.000Z",
		"expires_at":     "2026-12-09T08:00:00.000Z",
	}, env.Data.Sessions[0])
	assert.NotContains(t, env.Data.Sessions[1], "last_active_at", "an unset time leaves the key out, never the Unix epoch")
}

func TestRunAuthSessions_TextAndQuiet(t *testing.T) {
	hubURL := startMyTokensHub(t, newStubMySessions())

	text := runControlText(t, "auth", "sessions", "--hub", hubURL)
	require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
	for _, want := range []string{"BROWSER OR APP", "IP", "LAST USED", "EXPIRES", "Safari on iPhone", "203.0.113.7"} {
		assert.Contains(t, text.Stdout, want)
	}

	quiet := runControlText(t, "auth", "sessions", "--hub", hubURL, "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, laptopSessionID+"\n"+phoneSessionID+"\n", quiet.Stdout, "quiet prints the ids that revoke-session takes")
}

func TestRunAuthRevokeSession(t *testing.T) {
	t.Run("resolves a prefix and reports the full id", func(t *testing.T) {
		hub := newStubMySessions()
		data := runControl(t, "auth", "revoke-session", "4f1aC2", "--hub", startMyTokensHub(t, hub)).Data(t)
		assert.Equal(t, map[string]any{"revoked": laptopSessionID}, data)
		assert.Equal(t, []string{laptopSessionID}, hub.revokedIDs())
	})

	t.Run("refuses an unknown session", func(t *testing.T) {
		hub := newStubMySessions()
		runControl(t, "auth", "revoke-session", "7777zz", "--hub", startMyTokensHub(t, hub)).requireFailure(t, cli.CodeNotFound)
		assert.Empty(t, hub.revokedIDs())
	})

	t.Run("refuses an empty session before any request", func(t *testing.T) {
		hub := newStubMySessions()
		runControl(t, "auth", "revoke-session", "", "--hub", startMyTokensHub(t, hub)).requireFailure(t, cli.CodeUsage)
		assert.Empty(t, hub.revokedIDs())
	})

	t.Run("reports the refusal of a service token", func(t *testing.T) {
		hub := newStubMySessions()
		hub.refusal = connect.NewError(connect.CodePermissionDenied, "this app cannot see or end the sessions of your account")
		f := runControl(t, "auth", "revoke-session", "4f1aC2", "--hub", startMyTokensHub(t, hub)).requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, f.Message, "cannot see or end the sessions")
		assert.Empty(t, hub.revokedIDs())
	})
}
