package grok

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"

	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

// The session picker.
//
// Grok Build 2.0 keeps each session in a database of its agent host, under
// `$GROK_HOME/agent-host/sessions/<id>`, and its ACP server lists them through
// session/list for a working directory. The picker reads that list: it starts
// `grok agent --no-leader stdio`, initializes it, lists the sessions, and
// stops it (acp.ListSessions). It opens no session. A Grok that is not
// installed lists nothing.
//
// The picker leaves out a subagent's session, because its resume alone would
// lose the conversation that started it. Grok's own list leaves it out: the
// list holds only a session that has a title, and Grok gives a title only to a
// session that a person prompts. A subagent's session never has one (probe
// gk-task: the list holds the parent "Delegate." and leaves out its child and
// a session with no turn). The picker drops an entry with no title too, so a
// Grok that listed a subagent's session would not reach the picker with it.

// grokStoredSessions is Grok's Provider.ListStoredSessions. locator, when not
// nil, replaces the locator of the registration; a locator of the query
// replaces both.
func grokStoredSessions(ctx context.Context, q agent.StoredSessionQuery, locator *launch.Locator) ([]agent.StoredSession, error) {
	workingDir := grokTrimCwd(q.WorkingDir)
	if workingDir == "" {
		return nil, nil
	}
	registration := Registration()
	if locator != nil {
		registration.Locator = *locator
	}
	if q.RuntimeLocator != nil {
		registration.Locator = *q.RuntimeLocator
	}
	opts := agent.Options{WorkingDir: q.WorkingDir, HomeDir: q.Home(), Shell: q.Shell, LoginShell: q.LoginShell}
	if opts.Shell == "" {
		// The browser lists sessions before an agent runs, so the query states
		// no shell. Use the shell that an agent of the default settings uses.
		opts.Shell = terminal.ResolveDefaultShell()
	}
	var env []string
	if q.EnvEntries != nil {
		env = q.Environ()
	}
	collector := agent.NewStoredSessionCollector(q.EffectiveLimit())
	err := acp.ListSessions(ctx, opts, grokStartSpec(registration, listConfigure), env, func(session acp.ListedSession) {
		id := strings.TrimSpace(session.SessionID)
		title := strings.TrimSpace(session.Title)
		// Grok resumes a session only under the cwd string that it stored.
		if id == "" || title == "" || !sessionstore.SameDir(grokTrimCwd(session.Cwd), workingDir) {
			return
		}
		collector.Add(agent.StoredSession{
			Handle:    id,
			Title:     sessionstore.TrimTitle(title),
			UpdatedAt: sessionstore.ParseRFC3339(session.UpdatedAt),
		})
	})
	if err != nil {
		if errors.Is(err, shellwrap.ErrNoCandidate) || errors.Is(err, launch.ErrProviderMissing) {
			return nil, nil
		}
		if collector.Len() == 0 || ctx.Err() != nil {
			return nil, err
		}
		slog.Warn("Grok Build returned an incomplete session list", "error", err)
	}
	return collector.Sessions(), nil
}

// listConfigure states the hooks of the process that lists the sessions: the
// client identity of the initialize request, and no host terminal.
func listConfigure(*Agent, agent.ProviderServices) acp.Hooks {
	return acp.Hooks{
		DisableHostTerminal: true,
		InitializeMeta: map[string]any{
			"clientType":       grokClientIdentifier,
			"clientIdentifier": grokClientIdentifier,
		},
	}
}

// grokTrimCwd drops the trailing separators that Grok trims from a cwd, and
// keeps a root directory whole. It does not clean the path any further,
// because Grok does not.
func grokTrimCwd(cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		return ""
	}
	trimmed := strings.TrimRight(cwd, string(os.PathSeparator))
	if trimmed == "" && cwd != "" {
		return cwd[:1]
	}
	return trimmed
}
