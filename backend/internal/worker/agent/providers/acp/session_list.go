package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
)

// MethodSessionList lists the stored sessions of an agent that advertises
// `agentCapabilities.sessionCapabilities.list`.
const MethodSessionList = "session/list"

// ErrSessionListUnsupported refuses to list the sessions of an agent that
// advertises no session/list.
var ErrSessionListUnsupported = errors.New("the agent does not advertise session/list")

// ListedSession is one stored session that an agent's session/list reports.
type ListedSession struct {
	SessionID string          `json:"sessionId"`
	Cwd       string          `json:"cwd"`
	Title     string          `json:"title"`
	UpdatedAt string          `json:"updatedAt"`
	Meta      json.RawMessage `json:"_meta"`
}

// ListSessions starts the agent of spec, initializes it, and reads the stored
// sessions that its session/list reports for opts.WorkingDir, page by page,
// until it holds limit sessions or reads the last page. It opens no session,
// and it stops the process before it returns. env is the environment that the
// process starts from, or nil for the Worker's own.
func ListSessions[T any](ctx context.Context, opts agentapi.Options, spec StartSpec[T], env []string, limit int) ([]ListedSession, error) {
	launched, err := launchACP(ctx, opts, agentapi.NewProbeProviderServices(), spec, env)
	if err != nil {
		return nil, err
	}
	defer launched.cancel()
	b := launched.base
	initResp, err := b.initializeACP(launched.stdout, launched.stderr, launched.initParams, opts.EffectiveStartupTimeout())
	if err != nil {
		return nil, err
	}
	defer b.stopAndWait()
	if !advertisesSessionList(initResp) {
		return nil, ErrSessionListUnsupported
	}
	var sessions []ListedSession
	cursor := ""
	seen := map[string]bool{}
	for len(sessions) < limit {
		params := map[string]any{"cwd": opts.WorkingDir}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("marshal session/list: %w", err)
		}
		resp, err := b.SendRequest(MethodSessionList, raw, opts.EffectiveAPITimeout())
		if err != nil {
			return nil, fmt.Errorf("list the sessions: %w", err)
		}
		var page struct {
			Sessions   []ListedSession `json:"sessions"`
			NextCursor *string         `json:"nextCursor"`
		}
		if err := json.Unmarshal(resp, &page); err != nil {
			return nil, fmt.Errorf("read the session list: %w", err)
		}
		sessions = append(sessions, page.Sessions...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		if seen[*page.NextCursor] {
			return nil, errors.New("the agent repeated a cursor of its session list")
		}
		seen[*page.NextCursor] = true
		cursor = *page.NextCursor
	}
	if len(sessions) > limit {
		sessions = sessions[:limit]
	}
	return sessions, nil
}

// advertisesSessionList reports whether an initialize response advertises
// session/list.
func advertisesSessionList(initializeResponse []byte) bool {
	var response struct {
		AgentCapabilities struct {
			SessionCapabilities struct {
				List json.RawMessage `json:"list"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
	}
	if json.Unmarshal(initializeResponse, &response) != nil {
		return false
	}
	return hasSessionCapability(response.AgentCapabilities.SessionCapabilities.List)
}
