//go:build darwin || linux

package servicelaunch

// hintedError is a failure with the next steps that can resolve it. The
// command line prints each hint on a line of its own, because the type
// implements the HintProvider interface of internal/cli.
type hintedError struct {
	err   error
	hints []string
}

func withHints(err error, hints ...string) error { return &hintedError{err: err, hints: hints} }

func (e *hintedError) Error() string { return e.err.Error() }

func (e *hintedError) Unwrap() error { return e.err }

// CLIHints returns the next steps, one sentence each.
func (e *hintedError) CLIHints() []string { return e.hints }
