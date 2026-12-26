package cmd

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/coder/quartz"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
)

// tabFolder is what a Worker says about the folder of a tab.
type tabFolder struct {
	// repository identifies the repository. It is empty for a folder outside of Git.
	repository string
	// label is the whole name of the repository, such as "github.com/acme/api", or its folder when it has
	// no remote.
	label string
}

// folderInGit returns the folder of a checkout. A repository without a remote is known only by its
// folder, so another machine has another one.
func folderInGit(workerID, key, root string) tabFolder {
	if key == "" || repoidentity.IsLocal(key) {
		return tabFolder{repository: cmp.Or(key, workerID+":"+root), label: root}
	}
	return tabFolder{repository: key, label: key}
}

func folderOfStatus(workerID string, git *leapmuxv1.GitRepoStatus) tabFolder {
	if git.GetToplevel() == "" {
		return tabFolder{}
	}
	return folderInGit(workerID, git.GetRepositoryKey(), cmp.Or(git.GetRepoRoot(), git.GetToplevel()))
}

// The names of the groups that hold no single repository. The app shows the same ones.
const (
	groupSeveral = "Several repositories"
	groupNone    = "No repository"
	groupUnknown = "Repository not known"
)

// groupedWorkspaceRow is a workspace in "workspace list --by-repository".
type groupedWorkspaceRow struct {
	Group string `json:"group" table:"REPOSITORY"`
	workspaceRow
	// Repositories has the whole name of each repository that a tab of the workspace works in.
	Repositories []string `json:"repositories"`
}

// workspacesByRepository gives each workspace its group, and puts the rows in the order of the groups.
// It keeps the order of the rows inside of each group.
func (s *session) workspacesByRepository(rows []workspaceRow) ([]groupedWorkspaceRow, []workerWarning, int, error) {
	if len(rows) == 0 {
		return []groupedWorkspaceRow{}, nil, 0, nil
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	tabs, err := listTabsInWorkspaces(s.ctx, s.c, ids)
	if err != nil {
		return nil, nil, 0, err
	}
	plan, err := planWorkers(s)
	if err != nil {
		return nil, nil, 0, err
	}
	// A Worker without a tab in the list has nothing to say about it.
	byWorker := map[string][]*leapmuxv1.TabIdent{}
	for _, tab := range tabs {
		byWorker[tab.GetWorkerId()] = append(byWorker[tab.GetWorkerId()], tab.GetTab())
	}
	plan.workerIDs = slices.DeleteFunc(plan.workerIDs, func(id string) bool { return byWorker[id] == nil })
	plan.offlineWarn = slices.DeleteFunc(plan.offlineWarn, func(w workerWarning) bool { return byWorker[w.WorkerID] == nil })
	answers, warnings, err := collectAnswers(plan, askWorkers(s.ctx, s.c, plan.workerIDs, func(ctx context.Context, workerID string, w workerCall) (map[string]tabFolder, error) {
		return tabFoldersOfWorker(ctx, w, workerID, byWorker[workerID])
	}))
	if err != nil {
		return nil, nil, 0, err
	}
	folders := map[string]tabFolder{}
	for _, answer := range answers {
		maps.Copy(folders, answer)
	}
	ofWorkspace := map[string]*workspaceFolders{}
	for _, id := range ids {
		ofWorkspace[id] = &workspaceFolders{}
	}
	for _, tab := range tabs {
		if workspace := ofWorkspace[tab.GetWorkspaceId()]; workspace != nil {
			folder, known := folders[tab.GetTab().GetTabId()]
			workspace.add(folder, known)
		}
	}
	return groupRowsByRepository(rows, ofWorkspace, s.linkedRepositories()), warnings, len(answers), nil
}

// tabFoldersOfWorker reads the folder of each tab at its Worker. A tab that the Worker does not know any
// more has no folder in the answer.
func tabFoldersOfWorker(ctx context.Context, w workerCall, workerID string, tabs []*leapmuxv1.TabIdent) (map[string]tabFolder, error) {
	var agentIDs, terminalIDs, otherIDs []string
	for _, tab := range tabs {
		switch tab.GetTabType() {
		case leapmuxv1.TabType_TAB_TYPE_AGENT:
			agentIDs = append(agentIDs, tab.GetTabId())
		case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
			terminalIDs = append(terminalIDs, tab.GetTabId())
		default:
			otherIDs = append(otherIDs, tab.GetTabId())
		}
	}
	folders := map[string]tabFolder{}
	if len(agentIDs) > 0 {
		var resp leapmuxv1.ListAgentsResponse
		if err := w.Call(ctx, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{TabIds: agentIDs}, &resp); err != nil {
			return nil, err
		}
		for _, agent := range resp.GetAgents() {
			folders[agent.GetId()] = folderOfStatus(workerID, agent.GetGitStatus())
		}
	}
	if len(terminalIDs) > 0 {
		var resp leapmuxv1.ListTerminalsResponse
		if err := w.Call(ctx, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, &leapmuxv1.ListTerminalsRequest{TabIds: terminalIDs}, &resp); err != nil {
			return nil, err
		}
		for _, terminal := range resp.GetTerminals() {
			folders[terminal.GetTerminalId()] = folderOfStatus(workerID, terminal.GetGitStatus())
		}
	}
	maps.Copy(folders, otherTabFolders(ctx, w, workerID, otherIDs))
	return folders, nil
}

// otherTabFolders reads the folders of the files, the browsers, and the other tabs without a Git state
// of their own. One that fails is left out, because its workspace mostly has an agent in the same folder.
func otherTabFolders(ctx context.Context, w workerCall, workerID string, tabIDs []string) map[string]tabFolder {
	dirs := make([]*string, len(tabIDs))
	var g errgroup.Group
	g.SetLimit(detailFanoutLimit)
	for i, id := range tabIDs {
		g.Go(func() error {
			var resp leapmuxv1.GetTabPayloadResponse
			if err := w.Call(ctx, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, &leapmuxv1.GetTabPayloadRequest{TabId: id}, &resp); err != nil {
				slog.Debug("cannot read the folder of a tab", "worker_id", workerID, "tab_id", id, "error", err)
				return nil
			}
			dirs[i] = new(resp.GetPayload().GetWorkingDir())
			return nil
		})
	}
	_ = g.Wait()
	// Many files stand in one folder, so each folder needs one question.
	byDir := map[string]*tabFolder{"": {}}
	for _, dir := range dirs {
		if dir == nil || byDir[*dir] != nil {
			continue
		}
		var info leapmuxv1.GetGitInfoResponse
		if err := w.Call(ctx, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: *dir}, &info); err != nil {
			slog.Debug("cannot read the repository of a tab", "worker_id", workerID, "error", err)
			continue
		}
		folder := tabFolder{}
		if info.GetIsGitRepo() {
			folder = folderInGit(workerID, info.GetRepositoryKey(), cmp.Or(info.GetRepoRoot(), info.GetCheckoutRoot(), *dir))
		}
		byDir[*dir] = &folder
	}
	folders := map[string]tabFolder{}
	for i, dir := range dirs {
		if dir != nil && byDir[*dir] != nil {
			folders[tabIDs[i]] = *byDir[*dir]
		}
	}
	return folders
}

// linkedRepositories returns the repositories that the user declared to be the same ones. Without an
// answer, each repository counts for itself.
func (s *session) linkedRepositories() []*leapmuxv1.MemoryRepositoryGroup {
	machine, err := s.findMemoryMachine(quartz.NewReal())
	if err == nil {
		defer machine.close()
		var resp leapmuxv1.ListMemoryResponse
		if err = machine.channel.Call(s.ctx, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{}, &resp); err == nil {
			return resp.GetRepositoryGroups()
		}
	}
	slog.Debug("cannot read which repositories are the same", "error", err)
	return nil
}

// workspaceFolders has the folders of the tabs of one workspace.
type workspaceFolders struct {
	inGit []tabFolder
	// unknown says that the Worker of a tab did not answer for it.
	unknown bool
}

func (f *workspaceFolders) add(folder tabFolder, known bool) {
	switch {
	case !known:
		f.unknown = true
	case folder.repository != "" && !slices.Contains(f.inGit, folder):
		f.inGit = append(f.inGit, folder)
	}
}

func groupRowsByRepository(rows []workspaceRow, folders map[string]*workspaceFolders, links []*leapmuxv1.MemoryRepositoryGroup) []groupedWorkspaceRow {
	// Linked repositories count as one, under the first of their keys.
	canonical := map[string]string{}
	for _, link := range links {
		if len(link.GetRepositoryKeys()) == 0 {
			continue
		}
		first := slices.Min(link.GetRepositoryKeys())
		for _, key := range link.GetRepositoryKeys() {
			canonical[key] = first
		}
	}
	labels := map[string]string{}
	repositoriesOf := map[string][]string{}
	for _, row := range rows {
		for _, folder := range folders[row.ID].inGit {
			key := cmp.Or(canonical[folder.repository], folder.repository)
			if labels[key] == "" || key == folder.repository {
				labels[key] = folder.label
			}
			if !slices.Contains(repositoriesOf[row.ID], key) {
				repositoriesOf[row.ID] = append(repositoriesOf[row.ID], key)
			}
		}
	}
	names := shortRepositoryNames(labels)

	type placed struct {
		row  groupedWorkspaceRow
		rank int
		key  string
	}
	out := make([]placed, 0, len(rows))
	for _, row := range rows {
		keys := repositoriesOf[row.ID]
		p := placed{row: groupedWorkspaceRow{workspaceRow: row, Repositories: []string{}}}
		for _, key := range keys {
			p.row.Repositories = append(p.row.Repositories, labels[key])
		}
		slices.Sort(p.row.Repositories)
		switch {
		case len(keys) == 1:
			p.row.Group, p.key = names[keys[0]], keys[0]
		case len(keys) > 1:
			p.row.Group, p.rank = groupSeveral, 1
		case !folders[row.ID].unknown:
			p.row.Group, p.rank = groupNone, 2
		default:
			p.row.Group, p.rank = groupUnknown, 3
		}
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(a, b placed) int {
		return cmp.Or(
			cmp.Compare(a.rank, b.rank),
			strings.Compare(strings.ToLower(a.row.Group), strings.ToLower(b.row.Group)),
			strings.Compare(a.key, b.key),
		)
	})
	grouped := make([]groupedWorkspaceRow, len(out))
	for i, p := range out {
		grouped[i] = p.row
	}
	return grouped
}

// shortRepositoryNames returns the last part of each label. Two repositories with one name show their
// owner also, such as "acme/api".
func shortRepositoryNames(labels map[string]string) map[string]string {
	names := map[string]string{}
	parts := map[string][]string{}
	for key, label := range labels {
		parts[key] = strings.FieldsFunc(label, func(r rune) bool { return r == '/' || r == '\\' })
		if len(parts[key]) == 0 {
			parts[key] = []string{label}
		}
	}
	for count := 1; len(names) < len(labels); count++ {
		users := map[string][]string{}
		for key, segments := range parts {
			if names[key] == "" {
				name := path.Join(segments[max(0, len(segments)-count):]...)
				users[name] = append(users[name], key)
			}
		}
		for name, keys := range users {
			for _, key := range keys {
				if len(keys) == 1 || count >= len(parts[key]) {
					names[key] = name
				}
			}
		}
	}
	return names
}

// runWorkspaceListByRepository prints the workspaces in the groups of the sidebar.
func runWorkspaceListByRepository(inv *cli.Invocation, s *session, rows []workspaceRow) (any, error) {
	grouped, warnings, asked, err := s.workspacesByRepository(rows)
	if err != nil {
		return nil, err
	}
	result := struct {
		Workspaces     []groupedWorkspaceRow `json:"workspaces"`
		WorkerWarnings []workerWarning       `json:"worker_warnings,omitempty"`
	}{Workspaces: grouped}
	if inv.Printer.Format != cli.FormatText {
		result.WorkerWarnings = warnings
	} else if len(warnings) > 0 {
		warnOfSkippedWorkers(inv, warnings, asked)
	}
	return result, nil
}
