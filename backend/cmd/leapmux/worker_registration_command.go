package main

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/util/validate"
)

// The one-line descriptions of the credential commands. The worker's command
// list and each command's own --help both print them.
const (
	workerRegisterSummary   = "Register with a Hub and save the credentials (never starts the Worker)"
	workerDeregisterSummary = "Remove this Worker's registration, keeping the Worker database"
)

// defaultDeregisterTimeout limits the wait for the Hub. Deregistration
// requires a stopped worker, so it waits for no shutdown.
const defaultDeregisterTimeout = 30 * time.Second

// workerRegisterOptions holds the flags of `leapmux daemon worker register`.
//
// The Hub URL and key source require explicit flags. Neither uses configuration
// keys or environment variables. A URL from a file or the environment could
// register with a Hub that the operator never typed and use up the key there,
// and a key in worker.yaml would stay on disk next to every later command. No flag
// takes the key itself, because every local account can read the arguments of a
// process, and the shell saves them in its history.
type workerRegisterOptions struct {
	workerCredentialOptions
	hubURL string
	// registrationKey is the key from standard input. Empty means that a user approves
	// this machine in the app.
	registrationKey string
	name            string
	icon            string
	color           leapmuxv1.WorkerColor
}

// workerCredentialOptions holds what every credential command takes besides
// the worker configuration.
type workerCredentialOptions struct {
	// configFile is the absolute path of the configuration file, which the
	// commands that a credential command prints next select.
	configFile string
	timeout    time.Duration
}

// newWorkerRegisterCommand builds `leapmux daemon worker register`.
func newWorkerRegisterCommand(deps modeDependencies) *cobra.Command {
	var flags *workerRegisterFlags
	var stdin bool
	return cli.NewLeaf(cli.Leaf{
		Use:   "register",
		Short: workerRegisterSummary,
		Long: workerRegisterSummary + `.

The command prints an address and a code. Open the address in a browser, and
approve the code. The Worker then belongs to the account that approved it. The
command waits until you decide, for at most ten minutes.

A script can register without an approval: create a key with
"leapmux worker key create", and pass it with --registration-key-stdin. The Hub
can ask you to prove your identity in a browser before it creates a key.

The command saves an attempt record before it uses the key. When the command
fails or stops after that, run the same command again: it finishes a
registration that the Hub accepted. When the command stops before the approval,
the next run shows a new code.`,
		Mutates:          true,
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Comment: "Register this machine, and approve it in the browser.", Command: "leapmux daemon worker register --hub https://hub.example.com"},
			{Comment: "Register with an explicit display name.", Command: `leapmux daemon worker register --hub https://hub.example.com --name "GPU Box"`},
			{Comment: "Register an instance in a data directory of its own.", Command: "leapmux daemon worker register --hub unix:/run/leapmux/hub.sock --data-dir /srv/leapmux-worker"},
			{Comment: "Register from a script, with a key from a file.", Command: "leapmux daemon worker register --hub https://hub.example.com --registration-key-stdin < registration.key"},
		},
		Flags: func(fs *pflag.FlagSet) {
			flags = registerWorkerRegisterFlags(fs)
			fs.BoolVar(&stdin, "registration-key-stdin", false, "read one registration key from a pipe or file on standard input")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			cfg, options, err := flags.load(inv.Command.Flags())
			if err != nil {
				return nil, err
			}
			if stdin {
				options.registrationKey, err = readProtectedLine(inv, "registration-key", "registration key")
				if err != nil {
					return nil, err
				}
			}
			res, err := registerWorker(inv.Context, inv.Printer, cfg, options, deps.registrationFiles(cfg), deps.banner)
			if err != nil {
				return nil, err
			}
			if inv.Printer != nil && inv.Printer.Format != cli.FormatText {
				return res, nil
			}
			return nil, nil
		},
	})
}

// newWorkerDeregisterCommand builds `leapmux daemon worker deregister`.
func newWorkerDeregisterCommand(deps modeDependencies) *cobra.Command {
	var flags *workerCredentialFlags
	var acceptLastCopy *bool
	return cli.NewLeaf(cli.Leaf{
		Use:   "deregister",
		Short: workerDeregisterSummary,
		Long: workerDeregisterSummary + `.

The Worker must be stopped. The Hub deletes the Worker first, and only then
does the command remove the saved credentials, so a failed request leaves the
registration usable.

The command refuses the only machine that holds the workspace titles and the
shared memory. The database stays, so its copy counts again when you register
this Worker again.`,
		Mutates:          true,
		Destructive:      true,
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux daemon worker deregister"},
			{Comment: "Deregister an instance in a data directory of its own.", Command: "leapmux daemon worker deregister --data-dir /srv/leapmux-worker"},
		},
		Flags: func(fs *pflag.FlagSet) {
			flags = registerWorkerCredentialFlags(fs, defaultDeregisterTimeout)
			acceptLastCopy = cli.BindRemoveOnlyCopy(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			cfg, options, err := flags.load(inv.Command.Flags())
			if err != nil {
				return nil, err
			}
			res, err := deregisterWorker(inv.Context, inv.Printer, cfg, options, *acceptLastCopy, deps.registrationFiles(cfg), deps.banner)
			if err != nil {
				return nil, err
			}
			if inv.Printer != nil && inv.Printer.Format != cli.FormatText {
				return res, nil
			}
			return nil, nil
		},
	})
}

// workerRegisterFlags is what the registration of `leapmux daemon worker register`
// binds: the flags every credential command takes, plus the Hub URL and the
// optional Worker display name.
type workerRegisterFlags struct {
	credential *workerCredentialFlags
	hubURL     string
	name       string
	icon       string
	color      string
}

func registerWorkerRegisterFlags(fs *pflag.FlagSet) *workerRegisterFlags {
	f := &workerRegisterFlags{}
	fs.StringVar(&f.hubURL, "hub", "", "URL of the Hub to register with: http[s]://..., unix:<socket-path>, or npipe:<pipe-name>")
	cli.MarkRequired(fs, "hub")
	fs.StringVar(&f.name, "name", "", "Worker display name (default: hostname)")
	fs.StringVar(&f.icon, "icon", "", "Worker icon ID, such as os:linux, os:ubuntu, platform:docker, or lucide:rocket (default: OS icon)")
	fs.StringVar(&f.color, "icon-color", "", "Worker icon color ("+contracts.WorkerColorAcceptedTokens+"). The default is a random color except neutral.")
	f.credential = registerWorkerCredentialFlags(fs, hub.DefaultRegistrationDeadline)
	return f
}

// load validates the flags. The caller adds the key.
func (f *workerRegisterFlags) load(fs *pflag.FlagSet) (*config.Config, workerRegisterOptions, error) {
	options := workerRegisterOptions{hubURL: f.hubURL}
	if options.hubURL == "" {
		return nil, options, cli.Usagef("--hub is empty").WithHint("give the URL of the Hub that this Worker registers with")
	}
	if fs.Changed("name") {
		cleaned := validate.CleanName(f.name)
		if cleaned == "" {
			return nil, options, cli.Usagef("--name is empty").WithHint("give a non-empty Worker display name or omit --name to use the hostname")
		}
		options.name = cleaned
	}
	if fs.Changed("icon") {
		if err := workerdb.ValidateWorkerIcon(f.icon); err != nil {
			return nil, options, cli.Usagef("--icon: %v", err).WithHint("use a built-in icon such as os:ubuntu or platform:docker, or use lucide:<icon-name>")
		}
		options.icon = f.icon
	}
	if fs.Changed("icon-color") {
		parsed, err := workerdb.ParseWorkerColor(f.color)
		if err != nil {
			return nil, options, cli.Usagef("--icon-color: %v", err)
		}
		options.color = parsed
	}
	cfg, credentialOptions, err := f.credential.load(fs)
	if err != nil {
		return nil, options, err
	}
	options.workerCredentialOptions = credentialOptions
	return cfg, options, nil
}

// workerCredentialFlags is what the registration of one credential command
// binds: the worker flags that select the data directory, and --timeout.
type workerCredentialFlags struct {
	worker  *config.Flags
	timeout time.Duration
}

func registerWorkerCredentialFlags(fs *pflag.FlagSet, defaultTimeout time.Duration) *workerCredentialFlags {
	// Registration sends no runtime setting, and deregistration reads only
	// the saved registration, so neither takes a runtime flag.
	f := &workerCredentialFlags{worker: config.NewFlags(config.LoadOptions{CLIFlags: instanceSelectionFlags})}
	fs.Var(internalconfig.NewDurationFlag(&f.timeout, defaultTimeout), "timeout", "maximum wait for the Hub, "+internalconfig.FlagExample)
	f.worker.Register(fs)
	return f
}

// load reads fs, which a parse filled after registerWorkerCredentialFlags,
// and loads the worker configuration.
func (f *workerCredentialFlags) load(fs *pflag.FlagSet) (*config.Config, workerCredentialOptions, error) {
	options := workerCredentialOptions{timeout: f.timeout}
	if options.timeout <= 0 {
		return nil, options, cli.Usagef("--timeout must be positive")
	}
	cfg, err := f.worker.Load(fs)
	if err != nil {
		return nil, options, err
	}
	options.configFile, err = filepath.Abs(internalconfig.ExpandHome(fs.Lookup("config").Value.String()))
	if err != nil {
		return nil, options, fmt.Errorf("resolve the config file: %w", err)
	}
	return cfg, options, nil
}

// workerRegistrationFiles is the persistence boundary of one credential command.
// The supplied Config remains the sole authority for every path.
type workerRegistrationFiles interface {
	LoadState() (*config.State, error)
	SaveState(*config.State) error
	ClearState() error
	LoadPendingRegistration() (*config.PendingRegistration, error)
	SavePendingRegistration(*config.PendingRegistration) error
	RemovePendingRegistration() error
}

func configuredWorkerRegistrationFiles(cfg *config.Config) workerRegistrationFiles { return cfg }
