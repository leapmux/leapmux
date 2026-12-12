//go:build !windows

package cdp

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// Configure hands the browser its ends as file descriptors 3 (the browser
// reads) and 4 (the browser writes), which --remote-debugging-pipe expects,
// and returns the arguments that the browser needs.
func (p *Pipes) Configure(cmd *exec.Cmd) ([]string, error) {
	if len(cmd.ExtraFiles) != 0 {
		return nil, errors.New("cdp: the command already passes extra files; the pipes must be descriptors 3 and 4")
	}
	cmd.ExtraFiles = []*os.File{p.childReader, p.childWriter}
	return []string{"--remote-debugging-pipe"}, nil
}

func newPipePair(parentReads bool) (parent, child *os.File, err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	if parentReads {
		return r, w, nil
	}
	return w, r, nil
}

func isPeerPipeClosed(err error) bool {
	return errors.Is(err, syscall.EPIPE)
}
