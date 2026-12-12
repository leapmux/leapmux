package cdp

import (
	"fmt"
	"os"
)

// Pipes are the two pipes between the Worker and one browser
// process that it starts with --remote-debugging-pipe. The browser reads
// commands from one and writes responses and events to the other.
type Pipes struct {
	// The Worker's ends.
	parentReader *os.File
	parentWriter *os.File
	// The browser's ends, which the child inherits.
	childReader *os.File
	childWriter *os.File
}

// NewPipes creates both pipes.
func NewPipes() (*Pipes, error) {
	parentWriter, childReader, err := newPipePair(false)
	if err != nil {
		return nil, fmt.Errorf("cdp: create the command pipe: %w", err)
	}
	parentReader, childWriter, err := newPipePair(true)
	if err != nil {
		_ = childReader.Close()
		_ = parentWriter.Close()
		return nil, fmt.Errorf("cdp: create the response pipe: %w", err)
	}
	return &Pipes{parentReader: parentReader, parentWriter: parentWriter, childReader: childReader, childWriter: childWriter}, nil
}

// Conn returns a connection over the Worker's ends. The connection owns them.
func (p *Pipes) Conn() *Conn { return NewConn(p.parentReader, p.parentWriter) }

// CloseChildEnds closes the browser's ends in the Worker. Call it after the
// browser started, so that the Worker's reader sees the end of the pipe when
// the browser exits.
func (p *Pipes) CloseChildEnds() {
	_ = p.childReader.Close()
	_ = p.childWriter.Close()
}

// Close closes all four ends. A start that failed calls it, before any Conn
// took the Worker's ends.
func (p *Pipes) Close() {
	p.CloseChildEnds()
	_ = p.parentReader.Close()
	_ = p.parentWriter.Close()
}
