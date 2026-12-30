package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
	"github.com/leapmux/leapmux/util/validate"
)

// Which levels a call means: the ones that an agent gets, and the ones that a request states. A
// request can give the path of a folder, and only this Worker can find its repository.

var (
	errNoLevel      = &memory.Refusal{Code: codes.InvalidArgument, Text: "Give a level: the user, a repository, a workspace, or a role."}
	errNoRepository = &memory.Refusal{Code: codes.InvalidArgument, Text: memory.NoRepositoryText}
	errOtherAgent   = &memory.Refusal{Code: codes.FailedPrecondition, Text: "This agent runs on another machine, and only that machine knows what the agent gets."}
	errOwnWorkspace = &memory.Refusal{Code: codes.FailedPrecondition, Text: "This machine does not know the workspace of this agent yet."}
	errForeignPath  = &memory.Refusal{Code: codes.PermissionDenied, Text: "This folder belongs to no repository of yours."}
)

// memoryLevel returns the level of a request that reads.
func (svc *Service) memoryLevel(ctx context.Context, requested *leapmuxv1.MemoryLevel) (memory.Level, error) {
	if requested.GetRepositoryPath() == "" {
		return statedLevel(requested)
	}
	folder, err := svc.memoryFolder(requested)
	if err != nil {
		return memory.Level{}, err
	}
	key, err := repoidentity.MainKey(ctx, gitutil.RepositorySource, folder)
	if err != nil {
		return memory.Level{}, repositoryRefusal(err)
	}
	if key == "" {
		return memory.Level{}, errNoRepository
	}
	return memory.Level{Kind: memory.LevelRepository, ID: key}, nil
}

// memoryLevelToStore is memoryLevel for a request that writes. A repository without a remote gets
// its ID here, before the rules accept the change. An ID without an entry does no harm.
func (svc *Service) memoryLevelToStore(ctx context.Context, requested *leapmuxv1.MemoryLevel) (memory.Level, error) {
	if requested.GetRepositoryPath() == "" {
		return statedLevel(requested)
	}
	folder, err := svc.memoryFolder(requested)
	if err != nil {
		return memory.Level{}, err
	}
	key, err := repoidentity.EnsureKey(ctx, gitutil.RepositorySource, folder)
	if err != nil {
		return memory.Level{}, repositoryRefusal(err)
	}
	return memory.Level{Kind: memory.LevelRepository, ID: key}, nil
}

// repositoryRefusal says why a change cannot use the repository of a folder. Any failure except a folder outside of
// every repository gets the words of Git, because they often say how to correct it.
func repositoryRefusal(err error) error {
	if errors.Is(err, repoidentity.ErrNoRepository) {
		return errNoRepository
	}
	return &memory.Refusal{Code: codes.Internal, Text: "LeapMux cannot use this repository: " + err.Error()}
}

func (svc *Service) memoryRepositoryToStore(ctx context.Context, requested *leapmuxv1.MemoryLevel) (string, error) {
	level, err := svc.memoryLevelToStore(ctx, requested)
	if err == nil && level.Kind != memory.LevelRepository {
		err = errNoRepository
	}
	return level.ID, err
}

func statedLevel(requested *leapmuxv1.MemoryLevel) (memory.Level, error) {
	level, ok := memory.LevelOf(requested)
	if !ok {
		return memory.Level{}, errNoLevel
	}
	if level.Kind == memory.LevelRole && memory.RepositoryRoleName(level.ID) != "" {
		return memory.Level{}, memory.ErrRepositoryRoleNoMemory
	}
	return level, nil
}

// isOwnWorkspace reports whether a request of an agent means its own workspace, without the ID.
func isOwnWorkspace(requested *leapmuxv1.MemoryLevel) bool {
	level, ok := requested.GetLevel().(*leapmuxv1.MemoryLevel_WorkspaceId)
	return ok && level.WorkspaceId == ""
}

func ownWorkspace(row db.Agent) (*leapmuxv1.MemoryLevel, error) {
	if row.WorkspaceID == "" {
		return nil, errOwnWorkspace
	}
	return memory.Level{Kind: memory.LevelWorkspace, ID: row.WorkspaceID}.Proto(), nil
}

// withOwnWorkspace fills in the workspace of the calling agent. The user states every ID.
func (svc *Service) withOwnWorkspace(ctx context.Context, caller channel.Caller, requested []*leapmuxv1.MemoryLevel) ([]*leapmuxv1.MemoryLevel, error) {
	if len(caller.Agents) == 0 || !slices.ContainsFunc(requested, isOwnWorkspace) {
		return requested, nil
	}
	row, err := svc.memoryAgent(ctx, caller.Agents[0].ID)
	if err != nil {
		return nil, err
	}
	own, err := ownWorkspace(row)
	if err != nil {
		return nil, err
	}
	levels := slices.Clone(requested)
	for i, level := range levels {
		if isOwnWorkspace(level) {
			levels[i] = own
		}
	}
	return levels, nil
}

func (svc *Service) memoryFolder(requested *leapmuxv1.MemoryLevel) (string, error) {
	folder, err := validate.ResolveLiteralPath(requested.GetRepositoryPath(), svc.HomeDir)
	if err != nil {
		return "", &memory.Refusal{Code: codes.InvalidArgument, Text: "The path of the repository: " + err.Error()}
	}
	return folder, nil
}

// statedLevels returns which levels a list asks for. Without one, it asks for every level. found has each
// requested level, with the main key of a repository in place of its path when the repository has a key.
func (svc *Service) statedLevels(ctx context.Context, m memoryView, requested []*leapmuxv1.MemoryLevel) (found []*leapmuxv1.MemoryLevel, stated func(memory.Level) bool, err error) {
	if len(requested) == 0 {
		return nil, func(memory.Level) bool { return true }, nil
	}
	var levels []memory.Level
	found = slices.Clone(requested)
	for i, r := range requested {
		if r.GetRepositoryPath() != "" {
			folder, err := svc.memoryFolder(r)
			if err != nil {
				return nil, nil, err
			}
			keys, err := repoidentity.Keys(ctx, gitutil.RepositorySource, folder)
			if err != nil {
				return nil, nil, repositoryRefusal(err)
			}
			for _, key := range keys {
				levels = append(levels, m.linkedLevels(key)...)
			}
			if len(keys) > 0 {
				found[i] = memory.Level{Kind: memory.LevelRepository, ID: keys[0]}.Proto()
			}
			continue
		}
		level, err := statedLevel(r)
		if err != nil {
			return nil, nil, err
		}
		if level.Kind == memory.LevelRepository {
			levels = append(levels, m.linkedLevels(level.ID)...)
		} else {
			levels = append(levels, level)
		}
	}
	return found, func(level memory.Level) bool { return slices.Contains(levels, level) }, nil
}

// listedLevels returns which levels a list has: the stated ones, the ones of an agent, or the ones
// that the caller gets.
func (svc *Service) listedLevels(ctx context.Context, m memoryView, caller channel.Caller, r *leapmuxv1.ListMemoryRequest, stated func(memory.Level) bool) (func(memory.Level) bool, error) {
	agentID := r.GetAgentId()
	if agentID == "" {
		if len(caller.Agents) == 0 || len(r.GetLevels()) > 0 {
			return stated, nil // An agent can read every level that it asks for.
		}
		agentID = caller.Agents[0].ID
	}
	row, err := svc.memoryAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	gets := svc.agentMemoryLevels(ctx, m, row)
	return func(level memory.Level) bool { return stated(level) && m.Gets(gets, level) }, nil
}

func (m memoryView) linkedLevels(key string) []memory.Level {
	keys := m.LinkedRepositories(key)
	levels := make([]memory.Level, len(keys))
	for i, linked := range keys {
		levels[i] = memory.Level{Kind: memory.LevelRepository, ID: linked}
	}
	return levels
}

// memoryAgent returns the row of the root agent, because a subagent has no levels of its own.
func (svc *Service) memoryAgent(ctx context.Context, agentID string) (db.Agent, error) {
	rootID, err := svc.Queries.GetRootAgentID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Agent{}, errOtherAgent
	}
	if err != nil {
		return db.Agent{}, err
	}
	row, err := svc.Queries.GetAgentByID(ctx, rootID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Agent{}, errOtherAgent
	}
	return row, err
}

// agentMemoryLevels returns which levels an agent gets besides the one of the user.
func (svc *Service) agentMemoryLevels(ctx context.Context, m memoryView, row db.Agent) memory.AgentLevels {
	levels := memory.AgentLevels{RoleID: row.RoleID, RoleInstructions: row.RepositoryRoleInstructions.String}
	if !row.WorkspaceArchived && !row.WithoutWorkspaceMemory {
		levels.WorkspaceID = row.WorkspaceID
	}
	for _, folder := range memoryFolders(row) {
		keys, err := svc.agentRepositoryKeys(ctx, m, folder)
		if err != nil {
			slog.Warn("cannot find the repository of an agent; it reads no change of its memory until this works again", "agent_id", row.ID, "error", err)
			levels.RepositoriesUnknown = true
		}
		for _, key := range keys {
			if !slices.Contains(levels.Repositories, key) {
				levels.Repositories = append(levels.Repositories, key)
			}
		}
	}
	return levels
}

// memoryFolders returns the folders of an agent, the working folder first.
func memoryFolders(row db.Agent) []string {
	dirs, err := storedAgentDirectories(row)
	if err != nil {
		slog.Warn("cannot read the additional folders of an agent; it gets the memory of its working folder only", "agent_id", row.ID, "error", err)
	}
	return append([]string{row.WorkingDir}, dirs.AdditionalDirs...)
}

// agentRepositoryKeys returns the keys of the repository that holds a folder of an agent.
func (svc *Service) agentRepositoryKeys(ctx context.Context, m memoryView, folder string) ([]string, error) {
	keys, err := repoidentity.Keys(ctx, gitutil.RepositorySource, folder)
	if err != nil || len(keys) == 0 || !m.Enabled() {
		return keys, err
	}
	settled, err := svc.settleRepository(ctx, m, folder, keys)
	if err != nil {
		slog.Warn("cannot compare the identity of a repository with the last known one", "error", err)
		return keys, nil
	}
	return settled, nil
}

// settleRepository notices when the remote of a clone changed, and returns the keys that an agent
// there gets. The memory under the key before stays out until the user decided to keep it.
func (svc *Service) settleRepository(ctx context.Context, m memoryView, folder string, keys []string) ([]string, error) {
	owner, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return keys, nil
	}
	gitDir, err := gitutil.QueryCommonGitDir(ctx, folder)
	if err != nil {
		return nil, err
	}
	previous, err := svc.Queries.GetRepositoryIdentity(ctx, db.GetRepositoryIdentityParams{OwnerUserID: owner, GitDir: gitDir})
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, err
	case previous == keys[0]:
		return keys, nil
	case slices.Contains(keys, previous) && !repoidentity.IsLocal(previous):
		// The clone got a remote "upstream", and it still has its own one. Its agents read both.
	default:
		without := slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return key == previous })
		switch m.RemoteStateOf(previous, keys[0]) {
		case memory.RemoteOpen:
			svc.askAboutRemote(ctx, &leapmuxv1.MemoryRemoteChange{WorkerId: svc.WorkerID, Folder: folder, PreviousKey: previous, PresentKey: keys[0]})
			return without, nil
		case memory.RemoteWaits:
			return without, nil
		case memory.RemoteStartsEmpty:
			if err := repoidentity.ForgetLocalID(gitDir, previous); err != nil {
				return nil, err
			}
			keys = without
		case memory.RemoteSettled:
		}
	}
	return keys, svc.Queries.PutRepositoryIdentity(ctx, db.PutRepositoryIdentityParams{OwnerUserID: owner, GitDir: gitDir, RepositoryKey: keys[0]})
}

// askAboutRemote asks in the background, because an input or a start must not wait for the Hub.
func (svc *Service) askAboutRemote(ctx context.Context, change *leapmuxv1.MemoryRemoteChange) {
	asked := change.GetFolder() + "\x00" + change.GetPresentKey()
	if _, running := svc.remoteQuestions.LoadOrStore(asked, true); running {
		return
	}
	ctx = context.WithoutCancel(ctx)
	svc.Cleanup.Add()
	go func() {
		defer svc.Cleanup.Done()
		defer svc.remoteQuestions.Delete(asked)
		_, err := svc.AccountStore.Change(ctx, id.Generate(), svc.memoryBuild(ctx, channel.Caller{}, func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
			return memory.AskAboutRemote(m.Model, change), nil
		}))
		if err != nil {
			slog.Warn("cannot ask the user about a changed remote; the next input of an agent there asks again", "error", err)
		}
	}()
}

func agentActor(row db.Agent) *leapmuxv1.AgentActor {
	return &leapmuxv1.AgentActor{AgentId: row.ID, Provider: row.AgentProvider, Title: row.Title, WorkspaceId: row.WorkspaceID}
}

// resolveAgentInstructionsLevel resolves an agent's requested instructions level and computes
// its accessible levels outside the account-store actor goroutine so Git subprocesses never stall it.
func (svc *Service) resolveAgentInstructionsLevel(ctx context.Context, m memoryView, row db.Agent, requested *leapmuxv1.MemoryLevel) (memory.Level, memory.AgentLevels, error) {
	level := proto.CloneOf(requested)
	if isOwnWorkspace(level) {
		own, err := ownWorkspace(row)
		if err != nil {
			return memory.Level{}, memory.AgentLevels{}, err
		}
		level = own
	}
	if level.GetRepositoryPath() != "" {
		if err := svc.checkAgentPath(ctx, row, level); err != nil {
			return memory.Level{}, memory.AgentLevels{}, err
		}
	}
	stored, err := svc.memoryLevelToStore(ctx, level)
	if err != nil {
		return memory.Level{}, memory.AgentLevels{}, err
	}
	return stored, svc.agentMemoryLevels(ctx, m, row), nil
}

// prepareMemoryChanges returns who changes the memory and in which checkout, and the changes with the key of
// each repository in place of its path. folder is the present directory of the command, or empty.
func (svc *Service) prepareMemoryChanges(ctx context.Context, m memoryView, caller channel.Caller, folder string, requested []*leapmuxv1.MemoryEntryChange) (memory.Actor, *originSource, []*leapmuxv1.MemoryEntryChange, error) {
	var actor memory.Actor
	var row db.Agent
	source := &originSource{svc: svc, folder: folder, found: map[memory.Level]foundOrigin{}}
	if len(caller.Agents) > 0 {
		var err error
		if row, err = svc.memoryAgent(ctx, caller.Agents[0].ID); err != nil {
			return actor, nil, nil, err
		}
		actor.Agent = agentActor(row)
	}
	changes := make([]*leapmuxv1.MemoryEntryChange, len(requested))
	for i, change := range requested {
		changes[i] = proto.CloneOf(change)
		if passage := changes[i].GetSetPassage().GetPassage(); passage != nil {
			passage.DefaultBranch = ""
			if actor.Agent != nil {
				passage.DefaultBranch = svc.defaultBranchForReport(ctx, row, passage.GetRepositoryKey())
			}
		}
		level := changes[i].GetMoveTo()
		if add := changes[i].GetAdd(); add != nil {
			level = add.GetLevel()
		}
		if actor.Agent != nil && isOwnWorkspace(level) {
			own, err := ownWorkspace(row)
			if err != nil {
				return actor, nil, nil, err
			}
			proto.Reset(level)
			proto.Merge(level, own)
		}
		if level.GetRepositoryPath() == "" {
			continue
		}
		if actor.Agent != nil {
			if err := svc.checkAgentPath(ctx, row, level); err != nil {
				return actor, nil, nil, err
			}
		}
		stored, err := svc.memoryLevelToStore(ctx, level)
		if err != nil {
			return actor, nil, nil, err
		}
		proto.Reset(level)
		proto.Merge(level, stored.Proto())
	}
	if actor.Agent != nil {
		source.agent = &row
	}
	// Both come after the paths, because a repository can have its key only since then. Git answers here, so that
	// the account store does not wait for it.
	source.origins(ctx, m, changes)
	if actor.Agent != nil {
		actor.Levels = svc.agentMemoryLevels(ctx, m, row)
	}
	return actor, source, changes, nil
}

// checkAgentPath lets an agent create an ID only in a repository that it works in.
func (svc *Service) checkAgentPath(ctx context.Context, row db.Agent, level *leapmuxv1.MemoryLevel) error {
	folder, err := svc.memoryFolder(level)
	if err != nil {
		return err
	}
	gitDir, err := gitutil.QueryCommonGitDir(ctx, folder)
	if err != nil {
		if isNoRepository(ctx, folder) {
			return errNoRepository
		}
		return repositoryRefusal(err)
	}
	var ownErr error
	for _, own := range memoryFolders(row) {
		ownDir, err := gitutil.QueryCommonGitDir(ctx, own)
		if err == nil {
			if ownDir == gitDir {
				return nil
			}
			continue
		}
		if ownErr == nil && !isNoRepository(ctx, own) {
			ownErr = err
		}
	}
	if ownErr != nil {
		return repositoryRefusal(ownErr)
	}
	return errForeignPath
}
