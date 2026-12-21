package main

import (
	"bytes"
	"io"
	"os"

	"github.com/leapmux/leapmux/internal/cli"
)

// readProtectedLine accepts one secret from a pipe or file. A terminal can echo it.
func readProtectedLine(inv *cli.Invocation, flag, label string) (string, error) {
	if inv.Command.Flags().Changed(flag) {
		return "", cli.Usagef("cannot combine --%s and --%s-stdin", flag, flag)
	}
	if f, ok := inv.Stdin.(*os.File); ok && cli.IsTerminalFile(f) {
		return "", cli.Usagef("redirect standard input from a pipe or file for --%s-stdin", flag)
	}
	const maxBytes = 4096
	data, err := io.ReadAll(io.LimitReader(inv.Stdin, maxBytes+3))
	defer clear(data)
	if err != nil {
		return "", cli.Usagef("could not read the %s from standard input", label)
	}
	line := bytes.TrimSuffix(bytes.TrimSuffix(data, []byte("\n")), []byte("\r"))
	if len(line) > maxBytes || len(bytes.TrimSpace(line)) == 0 || bytes.ContainsAny(line, "\r\n\x00") {
		return "", cli.Usagef("supply one %s of at most %d bytes on standard input", label, maxBytes)
	}
	return string(line), nil
}
