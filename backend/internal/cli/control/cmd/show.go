package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/mentions"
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
		URI:               canonical,
		Kind:              parsed.Kind,
		ID:                parsed.ID,
		WorkerID:          parsed.Params["worker"],
		Params:            parsed.Params,
		SuggestedCommands: suggestedCommandsForMention(parsed),
	}

	if isHubLookupMentionKind(parsed.Kind) {
		if s, dialErr := openSession(inv); dialErr == nil {
			defer s.Close()
			enrichShowResultFromSession(s, parsed, &res)
		}
	}
	return res, nil
}

func isHubLookupMentionKind(kind string) bool {
	switch kind {
	case "agent", "terminal", "browser", "tab", "worker", "workspace":
		return true
	default:
		return false
	}
}

func enrichShowResultFromSession(s *session, parsed mentions.Mention, res *showResult) {
	switch parsed.Kind {
	case "agent", "terminal", "browser", "tab":
		targetKind := resolve.KindTab
		switch parsed.Kind {
		case "agent":
			targetKind = resolve.KindAgent
		case "terminal":
			targetKind = resolve.KindTerminal
		}
		got, err := s.resolveTab(targetKind, parsed.ID, resolve.Need{Want: resolve.Wants{WorkspaceID: true, TabType: true}})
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
	case "worker":
		resolved, err := s.resolveWorkerForGet(parsed.ID)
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
	case "workspace":
		got, err := resolve.Canonical(s.ctx, s.listing(), resolve.KindWorkspace, parsed.ID)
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
	workerFlag := ""
	if w := m.Params["worker"]; w != "" {
		workerFlag = " --worker " + w
	}
	dirFlag := ""
	if d := m.Params["dir"]; d != "" {
		dirFlag = fmt.Sprintf(" --dir %q", d)
	}
	switch m.Kind {
	case "agent":
		return []string{
			fmt.Sprintf("leapmux agent get %s", m.ID),
			fmt.Sprintf("leapmux agent messages %s --tail 20", m.ID),
		}
	case "terminal":
		return []string{
			fmt.Sprintf("leapmux terminal read %s", m.ID),
			fmt.Sprintf("leapmux tab get %s", m.ID),
		}
	case "browser":
		return []string{
			fmt.Sprintf("leapmux browser snapshot -i %s", m.ID),
			fmt.Sprintf("leapmux tab get %s", m.ID),
		}
	case "tab":
		return []string{
			fmt.Sprintf("leapmux tab get %s", m.ID),
		}
	case "worker":
		return []string{
			fmt.Sprintf("leapmux worker get %s", m.ID),
		}
	case "workspace":
		return []string{
			fmt.Sprintf("leapmux tree --workspace %s", m.ID),
		}
	case "memory":
		return []string{
			fmt.Sprintf("leapmux memory get %s", m.ID),
		}
	case "role":
		return []string{
			fmt.Sprintf("leapmux role get %s", m.ID),
		}
	case "artifact":
		if rev := m.Params["rev"]; rev != "" {
			return []string{
				fmt.Sprintf("leapmux artifact get %s --revision %s%s", m.ID, rev, workerFlag),
			}
		}
		return []string{
			fmt.Sprintf("leapmux artifact get %s%s", m.ID, workerFlag),
		}
	case "artifact-group":
		return []string{
			fmt.Sprintf("leapmux artifact group get %s%s", m.ID, workerFlag),
		}
	case "automation":
		return []string{
			fmt.Sprintf("leapmux automation get %s%s", m.ID, workerFlag),
		}
	case "branch":
		return []string{
			fmt.Sprintf("leapmux git status%s%s", workerFlag, dirFlag),
			fmt.Sprintf("leapmux git log%s%s", workerFlag, dirFlag),
		}
	case "worktree":
		return []string{
			fmt.Sprintf("leapmux worktree list%s", workerFlag),
		}
	case "file":
		return []string{
			fmt.Sprintf("leapmux file read %q%s", m.ID, workerFlag),
		}
	case "dir":
		return []string{
			fmt.Sprintf("leapmux file ls %q%s", m.ID, workerFlag),
		}
	case "skill":
		return []string{
			fmt.Sprintf("leapmux skill show %s", m.ID),
		}
	default:
		return nil
	}
}
