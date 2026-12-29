package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/launch"
)

var (
	errSelectedWorktreeChanged      = errors.New("the selected Git worktree changed")
	errSelectedWorktreeUnproved     = errors.New("the Worker could not verify the selected Git worktree's filesystem identity")
	errSelectedWorktreeNotDirectory = errors.New("the selected Git path is no longer a directory")
)

// selectedWorktreeIdentity records the native checkout selected by an open.
// CloseTab retains this proof after creation clears private runtime inputs.
type selectedWorktreeIdentity struct {
	Path, CommonDir, GitDir string
	RegistrationToken       string
	RequiredBranch          string `json:",omitempty"`
}

const worktreeRegistrationMarker = "worktree-id"

func (s selectedWorktreeIdentity) paths() checkoutPaths {
	return checkoutPaths{Path: s.Path, GitDir: s.GitDir, CommonDir: s.CommonDir}
}

func captureSelectedWorktree(info *gitPathInfo) (selectedWorktreeIdentity, error) {
	if info == nil || !info.IsWorktree {
		return selectedWorktreeIdentity{}, errSelectedWorktreeChanged
	}
	selection := selectedWorktreeIdentity{Path: info.TopLevel, GitDir: info.GitDir, CommonDir: info.CommonDir}
	admin, err := selection.paths().openAdmin()
	if err != nil {
		return selectedWorktreeIdentity{}, errors.Join(errSelectedWorktreeChanged, err)
	}
	defer admin.close()
	selection.RegistrationToken, err = publishWorktreeMarker(admin, worktreeRegistrationMarker, id.Generate(), true)
	if err != nil {
		return selectedWorktreeIdentity{}, err
	}
	return selection, nil
}

func (selection selectedWorktreeIdentity) verify(info *gitPathInfo, removing bool) error {
	if info == nil || !info.IsWorktree || info.TopLevel != selection.Path || info.CommonDir != selection.CommonDir || info.GitDir != selection.GitDir {
		return errSelectedWorktreeChanged
	}
	if !removing && selection.RequiredBranch != "" && info.BranchName != selection.RequiredBranch {
		return fmt.Errorf("%w because branch %q is no longer checked out there", errSelectedWorktreeChanged, selection.RequiredBranch)
	}
	return verifyWorktreeRegistration(selection.paths(), selection.RegistrationToken)
}

func (selection selectedWorktreeIdentity) read(ctx context.Context) (*gitPathInfo, error) {
	info, err := queryGitPathInfo(ctx, selection.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSelectedWorktreeChanged, err)
	}
	if err := selection.verify(info, false); err != nil {
		return nil, err
	}
	return info, nil
}

func (selection selectedWorktreeIdentity) launchVerification() *launch.Verification {
	return &launch.Verification{
		GitCommonDir: selection.CommonDir,
		VerifyDirectories: func() error {
			return verifyWorktreeRegistration(selection.paths(), selection.RegistrationToken)
		},
		VerifyDestination: func(ctx context.Context) error {
			_, err := selection.read(ctx)
			return err
		},
	}
}

func (svc *Service) verifyTabWorktreeForLaunch(ctx context.Context, tabType leapmuxv1.TabType, tabID, workingDir string) error {
	_, err := svc.tabWorktreeForLaunch(ctx, tabType, tabID, workingDir)
	return err
}

func (svc *Service) tabWorktreeForLaunch(ctx context.Context, tabType leapmuxv1.TabType, tabID, workingDir string) (*selectedWorktreeIdentity, error) {
	selection, err := svc.readTabWorktreeSelection(ctx, tabType, tabID, svc.RegisteredBy())
	if err != nil || selection == nil {
		return nil, err
	}
	if workingDir != selection.Path {
		return nil, errSelectedWorktreeChanged
	}
	if _, err := selection.read(ctx); err != nil {
		return nil, err
	}
	return selection, nil
}

func (svc *Service) readTabWorktreeSelection(ctx context.Context, tabType leapmuxv1.TabType, tabID string, userID userid.UserID) (*selectedWorktreeIdentity, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, errCreationOwnerMissing
	}
	data, err := svc.Queries.GetTabCreationSelectedWorktree(ctx, db.GetTabCreationSelectedWorktreeParams{
		UserID: owner, WorkerID: svc.WorkerID, TabID: tabID, TabType: int64(tabType),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, nil
	}
	var selection selectedWorktreeIdentity
	if err := json.Unmarshal(data, &selection); err != nil {
		return nil, fmt.Errorf("decode the tab's selected worktree: %w", err)
	}
	if !selection.paths().valid() || !id.IsGenerated(selection.RegistrationToken) {
		return nil, errors.New("the tab's selected worktree identity is incomplete")
	}
	return &selection, nil
}

func (svc *Service) guardTabWorktreeForRestart(ctx context.Context, kind leapmuxv1.TabType, tabID, workingDir string) (*directoryGuards, error) {
	selection, err := svc.readTabWorktreeSelection(ctx, kind, tabID, svc.RegisteredBy())
	if err != nil {
		return nil, err
	}
	if selection == nil {
		g := &directoryGuards{}
		if _, err := g.hold(workingDir); err != nil {
			return nil, err
		}
		return g, nil
	}
	if workingDir != selection.Path {
		return nil, errSelectedWorktreeChanged
	}
	guards, err := guardDirectories(selection.Path, selection.GitDir, selection.CommonDir)
	if err != nil {
		return nil, errors.Join(errSelectedWorktreeChanged, err)
	}
	_, err = selection.read(ctx)
	if err == nil {
		err = guards.verify()
	}
	if err != nil {
		guards.close()
		return nil, err
	}
	return guards, nil
}
