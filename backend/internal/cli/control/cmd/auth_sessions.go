package cmd

import (
	"context"

	"github.com/spf13/cobra"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
)

// newAuthSessions builds `auth sessions`.
//
// The sibling of `auth credentials`: the two together list everything that can
// reach the account. `credentials` lists the apps, which hold a token, and this
// lists the browsers and the desktop apps, which hold a session.
func newAuthSessions() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:   "sessions",
		Short: "List the browsers and desktop apps that are signed in to your account",
		Next:  []string{"leapmux auth revoke-session <session>"},
		Examples: []cli.Example{
			{Command: "leapmux auth sessions"},
		},
		Run: runAuthSessions,
	})
}

// newAuthRevokeSession builds `auth revoke-session`.
func newAuthRevokeSession() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:         "revoke-session <session>",
		Short:       "Sign out one browser or desktop app of your account, such as on a lost laptop",
		Args:        map[string]string{"session": `A session id or unique prefix, as "leapmux auth sessions" prints it.`},
		Mutates:     true,
		Destructive: true,
		Examples: []cli.Example{
			{Command: "leapmux auth revoke-session 4f1aC2"},
		},
		Complete: completeOwnSessions,
		Run:      runAuthRevokeSession,
	})
}

// accountSession is one browser or desktop app that is signed in to the
// account. The hub also reports which session makes the call, and this row
// leaves that out: a command holds no session, so the answer is always "none".
type accountSession struct {
	ID        string `json:"id" table:"ID,short"`
	Client    string `json:"client" table:"BROWSER OR APP"`
	UserAgent string `json:"user_agent"`
	// IPAddress is the address of the sign-in. The hub does not update it.
	IPAddress    string `json:"ip_address" table:"IP"`
	CreatedAt    string `json:"created_at,omitempty"`
	LastActiveAt string `json:"last_active_at,omitempty" table:"LAST USED,dim"`
	ExpiresAt    string `json:"expires_at,omitempty" table:"EXPIRES,dim"`
}

type accountSessionList struct {
	Sessions []accountSession `json:"sessions"`
}

func runAuthSessions(inv *cli.Invocation) (any, error) {
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	// Every page: a session that the listing never printed is one that its
	// owner cannot see to end.
	sessions, err := readAllPages(func(page *leapmuxv1.PageRequest) ([]*leapmuxv1.MySession, *leapmuxv1.PageResponse, error) {
		return listOwnSessions(s.ctx, c, "", page)
	}, (*leapmuxv1.MySession).GetId)
	if err != nil {
		return nil, err
	}
	rows := make([]accountSession, 0, len(sessions))
	for _, session := range sessions {
		rows = append(rows, accountSession{
			ID:           session.GetId(),
			Client:       session.GetClientLabel(),
			UserAgent:    session.GetUserAgent(),
			IPAddress:    session.GetIpAddress(),
			CreatedAt:    formatTime(session.GetCreatedAt()),
			LastActiveAt: formatTime(session.GetLastActiveAt()),
			ExpiresAt:    formatTime(session.GetExpiresAt()),
		})
	}
	return accountSessionList{Sessions: rows}, nil
}

func listOwnSessions(ctx context.Context, c *control.HubClient, idPrefix string, page *leapmuxv1.PageRequest) ([]*leapmuxv1.MySession, *leapmuxv1.PageResponse, error) {
	resp, err := c.UserService().ListMySessions(ctx, &leapmuxv1.ListMySessionsRequest{IdPrefix: idPrefix, Page: page})
	return resp.GetSessions(), resp.GetPage(), err
}

// revokedSession is the result of `auth revoke-session`.
type revokedSession struct {
	Revoked string `json:"revoked"`
}

func (r revokedSession) QuietLines() []string { return []string{r.Revoked} }

func runAuthRevokeSession(inv *cli.Invocation) (any, error) {
	raw, err := requireNonEmptyArg(inv, "session")
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	id, err := resolvePagedAdminID(s.ctx, "session", raw, false,
		func(ctx context.Context, idPrefix string, page *leapmuxv1.PageRequest) ([]*leapmuxv1.MySession, *leapmuxv1.PageResponse, error) {
			return listOwnSessions(ctx, c, idPrefix, page)
		},
		(*leapmuxv1.MySession).GetId,
		func(session *leapmuxv1.MySession) cli.Candidate {
			return cli.Candidate{ID: session.GetId(), Kind: "session", Title: session.GetClientLabel()}
		},
	)
	if err != nil {
		return nil, err
	}
	if _, err := c.UserService().RevokeMySession(s.ctx, &leapmuxv1.RevokeMySessionRequest{Id: id}); err != nil {
		return nil, err
	}
	return revokedSession{Revoked: id}, nil
}

func completeOwnSessions(cmd *cobra.Command, _ cli.ArgSpec, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeAdminList(cmd, toComplete,
		func(ctx context.Context, c *control.HubClient) ([]*leapmuxv1.MySession, error) {
			sessions, _, err := listOwnSessions(ctx, c, "", nil)
			return sessions, err
		},
		func(session *leapmuxv1.MySession) (string, string) { return session.GetId(), session.GetClientLabel() },
	)
}
