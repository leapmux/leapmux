package cmd

import (
	"path"
	"strings"

	"github.com/spf13/cobra"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/mentions"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/shellquote"
)

func newShowCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:   "show <address>",
		Short: "Inspect a leapmux: mention address (read-only)",
		Long: `Resolve a leapmux:<kind>/<id>[,k=v] mention URI and print its structured
details (kind, title or name, ID, state, Worker, and suggested read-only
commands). Quote addresses containing commas in PowerShell.`,
		Args: map[string]string{
			"address": `A leapmux:<kind>/<id>[,k=v] mention URI (quote commas in PowerShell).`,
		},
		Examples: []cli.Example{
			{Command: `leapmux show "leapmux:agent/ag_01HXYZ,worker=wk_1"`},
			{Command: `leapmux show "leapmux:file/src/app.ts,dir=/repo"`},
			{Command: `leapmux show "leapmux:artifact/art_123,rev=rev_7" --json`},
		},
		Run: runShowAddress,
	})
}

type showResult struct {
	URI               string            `json:"uri"`
	Kind              string            `json:"kind"`
	ID                string            `json:"id"`
	Title             string            `json:"title,omitempty"`
	State             string            `json:"state,omitempty"`
	Worker            string            `json:"worker,omitempty"`
	WorkerID          string            `json:"worker_id,omitempty"`
	Params            map[string]string `json:"params,omitempty"`
	SuggestedCommands []string          `json:"suggested_commands,omitempty"`
}

func runShowAddress(inv *cli.Invocation) (any, error) {
	raw := strings.TrimSpace(inv.Arg("address"))
	parsed, err := mentions.Parse(raw)
	if err != nil {
		return nil, cli.Usagef("invalid mention address %q: %v", raw, err)
	}
	canonical, err := mentions.Format(parsed)
	if err != nil {
		return nil, cli.Usagef("invalid mention address %q: %v", raw, err)
	}

	res := showResult{
		URI:      canonical,
		Kind:     parsed.Kind,
		ID:       parsed.ID,
		WorkerID: parsed.Params["worker"],
		Params:   parsed.Params,
	}

	if isHubLookupMentionKind(parsed.Kind) {
		if s, dialErr := openSession(inv); dialErr == nil {
			defer s.Close()
			enrichShowResultFromSession(s, parsed, &res)
		}
	}
	parsed.ID = res.ID
	res.SuggestedCommands = suggestedCommandsForMention(parsed)
	return res, nil
}

func isHubLookupMentionKind(kind string) bool {
	return mentions.IsTabKind(kind) || kind == "worker" || kind == "workspace"
}

func enrichShowResultFromSession(s *session, parsed mentions.Mention, res *showResult) {
	switch {
	case mentions.IsTabKind(parsed.Kind):
		targetKind := resolve.KindTab
		switch parsed.Kind {
		case "agent":
			targetKind = resolve.KindAgent
		case "terminal":
			targetKind = resolve.KindTerminal
		}
		got, err := s.resolveTab(targetKind, res.URI, resolve.Need{Want: resolve.Wants{WorkspaceID: true, TabType: true}})
		if err != nil || got.Row == nil {
			return
		}
		row := s.tabRows([]*leapmuxv1.WorkspaceTab{got.Row})[0]
		res.ID = row.ID
		res.Title = row.Title
		res.State = row.State
		res.Worker = row.Worker
		if row.WorkerID != "" {
			res.WorkerID = row.WorkerID
		}
	case parsed.Kind == "worker":
		resolved, err := s.resolveWorkerForGet(res.URI)
		if err != nil {
			return
		}
		res.ID = resolved.workerID
		res.WorkerID = resolved.workerID
		worker := resolved.worker
		if worker == nil {
			var resp leapmuxv1.GetWorkerResponse
			if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure, &leapmuxv1.GetWorkerRequest{WorkerId: resolved.workerID}, &resp); err == nil {
				worker = resp.GetWorker()
			}
		}
		name := resolved.name
		if worker != nil {
			if worker.GetOnline() {
				res.State = "online"
				if !resolved.nameLoaded {
					name = fetchWorkerNames(s.ctx, s.c, []string{resolved.workerID})[resolved.workerID]
				}
			} else {
				res.State = "offline"
			}
		}
		if name != "" {
			res.Title = name
			res.Worker = name
		}
	case parsed.Kind == "workspace":
		got, err := resolve.Canonical(s.ctx, s.listing(), resolve.KindWorkspace, res.URI)
		if err != nil {
			return
		}
		res.ID = got.ID
		if title := s.workspaceTitles(s.ctx).ByID[got.ID]; title != "" {
			res.Title = title
		}
	}
}

func suggestedCommandsForMention(m mentions.Mention) []string {
	var lines []string
	suggest := func(args ...string) {
		lines = append(lines, shellquote.POSIX.Command("leapmux", args...))
	}
	onWorker := func(args ...string) {
		if worker := m.Params["worker"]; worker != "" {
			args = append(args, "--worker", worker)
		}
		suggest(args...)
	}
	switch m.Kind {
	case "agent":
		suggest("agent", "get", m.ID)
		suggest("agent", "messages", m.ID, "--limit", "20")
	case "terminal":
		suggest("terminal", "read", m.ID)
		suggest("tab", "get", m.ID)
	case "browser":
		suggest("browser", "snapshot", "-i", "--tab", m.ID)
		suggest("tab", "get", m.ID)
	case "computer":
		suggest("computer", "snapshot", "--tab", m.ID)
		suggest("tab", "get", m.ID)
	case "tab", "worker", "memory", "role", "automation":
		suggest(m.Kind, "get", m.ID)
	case "workspace":
		suggest("tree", "--workspace", m.ID)
	case "artifact":
		args := []string{"artifact", "get", m.ID}
		if rev := m.Params["rev"]; rev != "" {
			args = append(args, "--revision", rev)
		}
		onWorker(args...)
	case "artifact-group":
		onWorker("artifact", "group", "get", m.ID)
	case "branch":
		if dir := m.Params["dir"]; dir != "" {
			onWorker("git", "status", "--dir", dir)
			onWorker("git", "log", "--dir", dir, "--ref", m.ID)
		}
	case "worktree":
		onWorker("worktree", "get", "path:"+m.ID)
	case "file", "dir":
		target := m.ID
		// Mention paths always use slashes, including on remote Windows Workers.
		absolute := path.IsAbs(target) || strings.HasPrefix(target, "~/") || (len(target) >= 3 && target[1:3] == ":/")
		if dir := m.Params["dir"]; dir != "" && !absolute {
			target = path.Join(dir, target)
		}
		verb := "read"
		if m.Kind == "dir" {
			verb = "list"
		}
		onWorker("file", verb, target)
	case "skill":
		if _, ok := skills.Lookup(m.ID); ok {
			suggest("skill", "show", m.ID)
		} else if source := m.Params["path"]; source != "" {
			onWorker("file", "read", source)
		}
	}
	return lines
}
