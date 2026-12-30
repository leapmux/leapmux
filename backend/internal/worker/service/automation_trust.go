package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

// runTrust decides for the start of a program what replaces the question whether the program may trust its folder. It
// returns nil for an agent without a run, and after an input of the user, because then somebody is there to ask.
func (svc *Service) runTrust(ctx context.Context, agentID, workingDir string) (*agent.RunTrust, error) {
	run, err := runOfTab(ctx, svc.Queries, agentID)
	if err != nil || run == nil || run.UserInputAt.Valid {
		return nil, err
	}
	folder, err := svc.trustedFolderFor(ctx, run, workingDir)
	if err != nil {
		return nil, err
	}
	return &agent.RunTrust{SameAs: folder}, nil
}

// trustedFolderFor returns the top folder of the checkout that holds the folder of the Automation, when workingDir is a
// worktree that LeapMux created for the run in the same repository, or this checkout itself, and otherwise "". The user
// can trust this folder once, in a normal tab, and each new worktree of a run in that repository then counts as trusted.
//
// Nobody asks workingDir to which repository it belongs, because the folder itself decides the answer of Git: a file .git
// of an unpacked archive can point into the repository of the user. A row of the run proves it.
func (svc *Service) trustedFolderFor(ctx context.Context, run *db.AutomationRun, workingDir string) (string, error) {
	row, err := svc.Queries.GetAutomation(ctx, run.AutomationID)
	if err != nil {
		return "", fmt.Errorf("read the Automation of a run: %w", err)
	}
	spec, err := decodeAutomationSpec(row)
	if err != nil {
		return "", err
	}
	if spec.GetLaunch().GetWorkingDir() == "" {
		return "", nil // Scratch.
	}
	folder, err := validate.ResolveLiteralPath(spec.GetLaunch().GetWorkingDir(), svc.HomeDir)
	if err != nil {
		return "", nil //nolint:nilerr // The folder of the Automation is gone, so nothing says that the user trusts it.
	}
	ofAutomation, err := queryGitPathInfo(ctx, folder)
	if err != nil {
		return "", nil //nolint:nilerr // Without a repository, the run asks nobody and trusts nothing.
	}
	createdForRun := slices.ContainsFunc(run.Folders, func(created stored.Folder) bool {
		return created.Worktree != "" && created.Repository != "" &&
			pathutil.SamePath(created.Worktree, workingDir) &&
			pathutil.SamePath(created.Repository, ofAutomation.CommonDir)
	})
	if !createdForRun && !pathutil.SamePath(folder, workingDir) && !pathutil.SamePath(ofAutomation.TopLevel, workingDir) {
		return "", nil
	}
	return ofAutomation.TopLevel, nil
}

// storeUntrustedFolder writes the notice of a run whose program does not trust its folder. path is the folder that the
// program reported, and configuration has the parts of the project that it did not load. The notice gives the folder
// that the user can trust: the one of the Automation when the run works in the same repository.
//
// A program can report again, always with the same content, and the notice then has the sentence already.
func (svc *Service) storeUntrustedFolder(ctx context.Context, agentID string, provider leapmuxv1.AgentProvider, path string, configuration []string) error {
	run, err := runOfTab(ctx, svc.Queries, agentID)
	if err != nil || run == nil {
		return err
	}
	folder, err := svc.trustedFolderFor(ctx, run, path)
	if err != nil {
		return err
	}
	if folder == "" {
		folder = path
	}
	return svc.automations.addNotice(ctx, run, fmt.Sprintf("It worked without the %s of the project, because %s does not trust %s.",
		joinWithAnd(configuration), agentlabels.DisplayName(provider), shortenHome(folder, svc.HomeDir)))
}

// addNotice adds a sentence to what was different in a run (AutomationRun.notice).
func (e *AutomationEngine) addNotice(ctx context.Context, run *db.AutomationRun, sentence string) error {
	changed, err := e.svc.Queries.AddAutomationRunNotice(ctx, db.AddAutomationRunNoticeParams{ID: run.ID, Sentence: shellwrap.CleanOutput([]byte(sentence))})
	if err != nil {
		return fmt.Errorf("store the notice of a run: %w", err)
	}
	if changed > 0 {
		e.publishRuns(run.AutomationID)
	}
	return nil
}

// joinWithAnd joins words for a sentence: "a", "a and b", "a, b, and c".
func joinWithAnd(words []string) string {
	switch len(words) {
	case 0, 1:
		return strings.Join(words, "")
	case 2:
		return words[0] + " and " + words[1]
	}
	last := len(words) - 1
	return strings.Join(words[:last], ", ") + ", and " + words[last]
}

// shortenHome writes a path below the home folder with "~", as the user writes it.
func shortenHome(path, home string) string {
	if home == "" {
		return path
	}
	if pathutil.SamePath(path, home) {
		return "~"
	}
	if rest, below := strings.CutPrefix(path, strings.TrimRight(home, `/\`)); below && strings.IndexAny(rest, `/\`) == 0 {
		return "~" + rest
	}
	return path
}
