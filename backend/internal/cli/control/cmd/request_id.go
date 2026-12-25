package cmd

import (
	"fmt"

	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/id"
)

// --request-id makes a retry of `agent send` and `agent open` safe. The
// Worker already takes a repeated request as the first one when the request
// carries the same identity: EnqueueAgentInput by its input id, and OpenAgent
// by the id of the new tab. The CLI derives those ids from the request id,
// so a second run of the same command line carries the same ids and changes
// nothing, and a run with other content conflicts instead of replacing the
// first.
//
// The CLI derives the ids instead of passing the request id itself, because
// a tab id has a format and a length that a caller's text need not meet, and
// a short tab id would read as a prefix to every later command. A derived id
// has the shape of every other id.

// requestIDFlag is the flag that a retryable command takes.
const requestIDFlag = "request-id"

// The scopes of a derived id. Each request derives each of its ids in its
// own scope, so two commands that a caller gives the same request id never
// derive the same id.
const (
	// requestScopeAgentSend derives the input id of `agent send`.
	requestScopeAgentSend = "agent send"
	// requestScopeAgentOpen derives the tab id of `agent open`.
	requestScopeAgentOpen = "agent open"
	// requestScopeAgentFork derives the tab id of `agent fork`.
	requestScopeAgentFork = "agent fork"
)

// addRequestIDFlag registers --request-id.
func addRequestIDFlag(fs *pflag.FlagSet) {
	fs.String(requestIDFlag, "", "an id of your choice that makes a retry safe: a second run with the same id and the same arguments creates nothing new")
}

// requestIDHintError attaches a --request-id collision hint without converting
// the wrapped error into a *cli.Error, so callers can still inspect the
// underlying error and cli.HintProvider hints are not attached twice.
type requestIDHintError struct {
	err  error
	hint string
}

var _ cli.HintProvider = (*requestIDHintError)(nil)

func (e *requestIDHintError) Error() string      { return e.err.Error() }
func (e *requestIDHintError) Unwrap() error      { return e.err }
func (e *requestIDHintError) CLIHints() []string { return []string{e.hint} }

// withRequestIDHint adds the cause that a request id gives to a conflict: a
// request id that an earlier request with other arguments already took. It
// returns err as it is without a request id, and for any other failure.
func withRequestIDHint(err error, requestID string) error {
	if err == nil || requestID == "" {
		return err
	}
	if cli.FromError(err).Code != cli.CodeConflict {
		return err
	}
	return &requestIDHintError{
		err:  err,
		hint: fmt.Sprintf("a retry repeats the command line of the first run; when --request-id %q belongs to a request with other arguments, give this request a new id", requestID),
	}
}

// requestScopedID derives the id of one object of a request: the request
// id, the scope, and the parts that identify the target, such as the agent
// or the Worker. See id.Derive for how the parts stay apart.
//
// Without a request id, it returns a fresh random id.
func requestScopedID(requestID, scope string, parts ...string) string {
	if requestID == "" {
		return id.Generate()
	}
	return id.Derive("leapmux request id", append([]string{scope, requestID}, parts...)...)
}
