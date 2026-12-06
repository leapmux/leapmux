package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
)

var ErrSkillPolicyBusy = errors.New("the Worker skill policy is being updated")

// WorkerSkillPolicy describes the saved selection and whether it can refresh.
type WorkerSkillPolicy struct {
	State         skills.WorkerState
	StartupActive bool
	StartupReason string
}

// ReadWorkerSkillPolicy reads the policy and its file projection under the
// same account lock as the writer. Reading does not create an account store.
func (h *Host) ReadWorkerSkillPolicy(ctx context.Context, verified *pb.SetupPolicyBinding, projected *skills.WorkerState, read func(WorkerSkillPolicy) error) error {
	if h.config.PolicyDirectory == "" {
		state, err := skills.LoadWorkerState("")
		if err != nil {
			return err
		}
		return read(WorkerSkillPolicy{State: state})
	}
	account, err := h.config.Account(ctx)
	if err != nil {
		return err
	}
	if !checkAccount(account) {
		return errors.New("cannot identify the Worker OS account")
	}
	dir, err := filepath.EvalSymlinks(h.config.PolicyDirectory)
	if err != nil {
		return err
	}
	inspect := func() error {
		state, err := skills.LoadWorkerState(dir)
		if err != nil {
			return err
		}
		if len(state.Enabled) == 0 && state.PolicyBinding == nil {
			if err := checkPendingSkillPolicy(ctx, account, filepath.Join(dir, skills.WorkerStateFileName)); err != nil {
				return err
			}
		}
		if projected != nil {
			state = *projected
		}
		accountState, err := readAccountState(account)
		if err != nil {
			return err
		}
		active, reason := workerStartupEligibility(state, verified, accountState)
		if active && len(h.activeStartupSkillRoots(account, state)) == 0 {
			active, reason = false, "Review the selected skill directories before startup updates can run."
		}
		return read(WorkerSkillPolicy{State: state, StartupActive: active, StartupReason: reason})
	}
	return withWorkerSkillRead(ctx, account, inspect)
}

// ReadWorkerSkillFiles keeps an explicitly requested file read outside policy
// selection while still serializing it with mutations to the account's files.
func (h *Host) ReadWorkerSkillFiles(ctx context.Context, read func() error) error {
	if h.config.PolicyDirectory == "" {
		return read()
	}
	account, err := h.config.Account(ctx)
	if err != nil {
		return err
	}
	if !checkAccount(account) {
		return errors.New("cannot identify the Worker OS account")
	}
	return withWorkerSkillRead(ctx, account, read)
}

func withWorkerSkillRead(ctx context.Context, account Account, inspect func() error) error {
	withLock := func() (bool, error) {
		called := false
		err := tryExistingAccountLock(ctx, account, func() error {
			called = true
			return inspect()
		})
		return called, err
	}
	called, err := withLock()
	if !called && errors.Is(err, os.ErrNotExist) {
		if err := inspect(); err != nil {
			return err
		}
		// A first writer may have created the coordinator during inspection.
		called, err = withLock()
		if !called && errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	if errors.Is(err, errAccountLockBusy) {
		return ErrSkillPolicyBusy
	}
	return err
}

func checkPendingSkillPolicy(ctx context.Context, account Account, path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	journals, err := allAccountJournals(ctx, account)
	if err != nil {
		return err
	}
	index, err := recoverReservations(journals)
	if err != nil {
		return err
	}
	for _, journal := range journals {
		for _, step := range journal.Steps {
			if !samePath(step.Path, path) || step.BeforeObjectId == "" ||
				step.Progress < pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED ||
				step.Progress >= pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED {
				continue
			}
			id := journalUnitIdentity(journal, step.UnitId)
			if index.held[digestParts("entry", step.Path)] == id {
				return errors.Join(ErrReviewChanged, errors.New("the Worker skill policy has an interrupted replacement"))
			}
		}
	}
	return nil
}

func workerStartupEligibility(state skills.WorkerState, verified *pb.SetupPolicyBinding, accountState *pb.SetupAccountState) (bool, string) {
	switch {
	case !state.AutoSync:
		return false, ""
	case policyIsSuspended(accountState, state.PolicyBinding):
		return false, "Startup updates are suspended until you review and enable them again."
	case !sameBinding(state.PolicyBinding, verified):
		return false, "Startup updates require the Worker registration that saved this selection."
	case len(state.Enabled) == 0 || len(state.Targets) == 0:
		return false, "Select skills and directories to enable startup updates."
	default:
		return true, ""
	}
}

func (h *Host) activeStartupSkillRoots(account Account, state skills.WorkerState) map[skills.Target]skills.PinnedRoot {
	pins := map[skills.Target]skills.PinnedRoot{}
	for _, target := range state.Targets {
		saved, ok := state.ResolvedRoots[target]
		if !ok || saved.DirectoryID == "" {
			continue
		}
		path, err := skills.UserTargetDir(account.Home, target, h.config.Getenv)
		if err != nil {
			continue
		}
		resolved, err := skills.ResolveSkillRoot(path)
		if err != nil || !samePath(resolved, saved.Path) {
			continue
		}
		current, eligible, err := inspectSkillRootPin(resolved)
		if err == nil && eligible && current == saved {
			pins[target] = saved
		}
	}
	return pins
}

func (h *Host) startupSkillUnitRootEligible(account Account, policy skills.WorkerState, unitID string) bool {
	for _, root := range h.activeStartupSkillRoots(account, policy) {
		if slices.ContainsFunc(policy.Enabled, func(name string) bool { return startupSkillUnitID(root.Path, name) == unitID }) {
			return true
		}
	}
	return false
}
