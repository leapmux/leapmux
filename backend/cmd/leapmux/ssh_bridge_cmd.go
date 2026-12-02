package main

import (
	"github.com/spf13/cobra"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/sshworker"
)

// newSshBridgeCommand builds the hidden internal plumbing command invoked over
// SSH (`leapmux _ssh-bridge`) to manage remote Worker lifecycle and multiplex
// Hub traffic over stdio without opening any TCP ports.
func newSshBridgeCommand() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{
		Use:              "_ssh-bridge",
		Short:            "Internal SSH stdio bridge for remote Workers",
		HandlesSignals:   true,
		QuietUnsupported: true,
		Run: func(inv *cli.Invocation) (any, error) {
			return nil, sshworker.RunRemoteBridge(
				inv.Context,
				inv.Stdin,
				inv.Printer.Out,
				sshworker.RemoteBridgeOptions{},
			)
		},
	})
	cmd.Hidden = true
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", "via-worker")
	cli.MarkLocalOnly(cmd)
	return cmd
}
