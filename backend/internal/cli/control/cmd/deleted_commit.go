package cmd

import (
	"errors"
	"runtime"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/shellquote"
)

// deletedCommit is the commit that a deleted branch, or the detached HEAD of a
// removed worktree, pointed at. The deletion also removes the reflog that held
// this ID, so each result of a deletion embeds it, with or without --force.
type deletedCommit struct {
	DeletedCommit string `json:"deleted_commit,omitempty"`
	// RestoreCommand gives the commit a branch again.
	RestoreCommand string `json:"restore_command,omitempty"`
}

// deletedCommitOf builds the result fields for branch, which pointed at commit.
// An empty branch is a detached HEAD, and the user then chooses the name. An
// empty commit means that the command deleted nothing.
func deletedCommitOf(branch, commit string) deletedCommit {
	if commit == "" {
		return deletedCommit{}
	}
	name := "<name>"
	if branch != "" {
		name = shellquote.ForOS(runtime.GOOS).Arg(branch)
	}
	return deletedCommit{DeletedCommit: commit, RestoreCommand: "git branch " + name + " " + commit}
}

// forceRequiredRefusal returns err as a refusal, which exits with
// cli.ExitRefused, when the Worker refused a deletion that would lose work
// without the force. It adds hints. Every other error returns unchanged.
func forceRequiredRefusal(err error, hints ...string) error {
	var refusal *channelwire.RPCError
	if !errors.As(err, &refusal) || refusal.Reason != leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_FORCE_REQUIRED {
		return err
	}
	refused := cli.FromError(err).WithExitCode(cli.ExitRefused)
	for _, hint := range hints {
		refused = refused.WithHint("%s", hint)
	}
	return refused
}
