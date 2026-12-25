package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// olderRecoveryKeyNotice tells the user that the import helped only in part.
const olderRecoveryKeyNotice = "This Recovery Key is older than your current key. Titles that a newer key sealed stay locked."

func newWorkspaceRecoveryKeyCommand() *cobra.Command {
	return cli.Group("recovery-key", "Export or import the Recovery Key of your workspace titles, or start over",
		cli.NewLeaf(cli.Leaf{
			Use:   "export",
			Short: "Print the Recovery Key, which opens the titles of your workspaces",
			Long: `Print the Recovery Key of your account. The Hub stores only sealed titles, and it
cannot help when every device and every Worker that has the key is gone. Keep the
Recovery Key in a safe place, such as a password manager.

The key changes when you remove a Worker. Export it again after that.`,
			Examples: []cli.Example{
				{Comment: "Write the key to a file that only you can read.", Command: "leapmux workspace recovery-key export --output leapmux-recovery-key.txt"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.StringP("output", "o", "", "write the key to this file (mode 0600) and do not print it")
			},
			Run: runRecoveryKeyExport,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "import <file>",
			Short:   "Add the keys of a Recovery Key to this computer",
			Mutates: true,
			Long: `Add the keys of a Recovery Key to this computer, so that it opens the titles of
your workspaces. The command reads the key from a file or from standard input. A
key in the command line would stay in the history of your shell.`,
			Args: map[string]string{
				"file": `The file that holds the Recovery Key, or "-" to read standard input.`,
			},
			Examples: []cli.Example{
				{Command: "leapmux workspace recovery-key import leapmux-recovery-key.txt"},
			},
			Run: runRecoveryKeyImport,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "start-over",
			Short:            "Create a new key, when nothing holds the current key of your workspace titles",
			Mutates:          true,
			Destructive:      true,
			QuietUnsupported: true,
			Long: `Create a new key for the titles of your workspaces. Use it only when no device and
no Worker holds the current key, and you have no Recovery Key. You can then
create and rename workspaces again.

After it, you cannot read the titles of your existing workspaces, unless a Worker
that still has the old key connects again. The workspaces and their tabs stay.`,
			Examples: []cli.Example{
				{Command: "leapmux workspace recovery-key start-over --yes"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("yes", false, "confirm that you give up the titles of your existing workspaces")
			},
			Run: runRecoveryKeyStartOver,
		}),
	)
}

// recoveryKeyResult prints the key alone, so that a script can store the output.
type recoveryKeyResult struct {
	RecoveryKey string `json:"recovery_key,omitempty"`
	Output      string `json:"output,omitempty"`
}

func (r recoveryKeyResult) RenderText(w io.Writer) error {
	text := r.RecoveryKey
	if text == "" {
		text = "Wrote the Recovery Key to " + r.Output
	}
	_, err := fmt.Fprintln(w, text)
	return err
}

func (r recoveryKeyResult) QuietLines() []string {
	if r.RecoveryKey == "" {
		return []string{r.Output}
	}
	return []string{r.RecoveryKey}
}

func runRecoveryKeyExport(inv *cli.Invocation) (any, error) {
	output := strings.TrimSpace(stringFlag(inv, "output"))
	if inv.Changed("output") && output == "" {
		return nil, cli.Usagef("--output is empty")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	hub, err := accountOwnerClient(s.c, "read the Recovery Key")
	if err != nil {
		return nil, err
	}
	key, err := hub.AccountKeys().ExportRecoveryKey(s.ctx)
	if err != nil {
		return nil, err
	}
	if output == "" {
		return recoveryKeyResult{RecoveryKey: key}, nil
	}
	if err := atomicfile.WriteFile(output, []byte(key+"\n"), 0o600); err != nil {
		return nil, cli.Wrap(cli.CodeInternal, err, "write the Recovery Key")
	}
	return recoveryKeyResult{Output: output}, nil
}

type recoveryKeyImportResult struct {
	Imported bool   `json:"imported"`
	Older    bool   `json:"older"`
	Notice   string `json:"notice,omitempty"`
}

func (r recoveryKeyImportResult) RenderText(w io.Writer) error {
	text := r.Notice
	if text == "" {
		text = "Imported the Recovery Key."
	}
	_, err := fmt.Fprintln(w, text)
	return err
}

// recoveryKeyReadLimit is far above the size of a Recovery Key with hundreds of keys.
const recoveryKeyReadLimit = 1 << 20

func runRecoveryKeyImport(inv *cli.Invocation) (any, error) {
	text, err := readRecoveryKey(inv, inv.Arg("file"))
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	hub, err := accountOwnerClient(s.c, "import a Recovery Key")
	if err != nil {
		return nil, err
	}
	older, err := hub.AccountKeys().ImportRecoveryKey(s.ctx, text)
	if err != nil {
		return nil, err
	}
	result := recoveryKeyImportResult{Imported: true, Older: older}
	if older {
		result.Notice = olderRecoveryKeyNotice
	}
	return result, nil
}

func runRecoveryKeyStartOver(inv *cli.Invocation) (any, error) {
	if err := refuseInsideTab("this command does"); err != nil {
		return nil, err
	}
	if !boolFlag(inv, "yes") {
		return nil, cli.Usagef("starting over requires --yes. After it, you cannot read the titles of your existing workspaces, unless a Worker that still has the old key connects again. The workspaces and their tabs stay").
			WithHint("leapmux workspace recovery-key import")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	hub, err := accountOwnerClient(s.c, "start over with a new key")
	if err != nil {
		return nil, err
	}
	if err := hub.AccountKeys().StartOver(s.ctx); err != nil {
		return nil, err
	}
	return recoveryKeyStartOverResult{StartedOver: true}, nil
}

type recoveryKeyStartOverResult struct {
	StartedOver bool `json:"started_over"`
}

func (recoveryKeyStartOverResult) RenderText(w io.Writer) error {
	_, err := fmt.Fprintln(w, "Created a new key. Save the new Recovery Key with \"leapmux workspace recovery-key export\".")
	return err
}

func readRecoveryKey(inv *cli.Invocation, file string) (string, error) {
	in := io.Reader(inv.Stdin)
	if file != "-" {
		opened, err := os.Open(file)
		if err != nil {
			return "", cli.Wrap(cli.CodeUsage, err, "read the Recovery Key")
		}
		defer func() { _ = opened.Close() }()
		in = opened
	} else if inv.Stdin == nil {
		in = os.Stdin
	}
	data, err := io.ReadAll(io.LimitReader(in, recoveryKeyReadLimit))
	if err != nil {
		return "", cli.Wrap(cli.CodeUsage, err, "read the Recovery Key")
	}
	return string(data), nil
}
