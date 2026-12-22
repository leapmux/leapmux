package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/storeopen"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// newRecoverCommand builds `leapmux recover`, the ONLY command tree that
// opens the database directly. Every other administration task runs online,
// authenticated, through `leapmux admin ...` against the
// Admin*Service RPC surface. These four commands and groups are the pieces
// that must work when the hub is stopped or locked out: first-admin
// bootstrap, password reset, schema migration, and encryption-key surgery.
func newRecoverCommand() *cobra.Command {
	group := cli.Group("recover", "Repair a Hub without signing in (opens its database directly)")
	group.Long = `Repair a Hub without signing in (opens its database directly).

Each command works on the database and the encryption key file of a Hub, solo or
dev instance. It needs no running Hub, no network and no sign-in. Run it on the
computer that holds these files. --data-dir selects the instance. --config reads
the storage settings of a Hub on PostgreSQL or MySQL. Without --config, a command
stops when the default config file of the instance selects another database or key
file. While the Hub runs and an administrator can sign in, use "leapmux admin"
instead.`
	group.AddCommand(
		newBootstrapCreateAdminCommand(),
		newPasswordResetCommand(),
		cli.Group("encryption-key", "Manage encryption keys",
			newEncryptionKeyRotateCommand(),
			newEncryptionKeyRemoveCommand(),
			newEncryptionKeyReencryptCommand(),
			newEncryptionKeyRotatePepperCommand()),
		cli.Group("db", "Database utilities",
			newDBPathCommand(),
			newDBMigrateCommand(),
			newDBVersionCommand()),
	)
	return group
}

// recoverSpec declares one recover command: its leaf, without Run, and the
// check of its command line.
type recoverSpec struct {
	cli.Leaf
	// BeforeOpen runs after the parse and BEFORE the command reads the
	// configuration or opens the database. Put every check of an argument or
	// a flag here: opening the database creates the data directory and the
	// database file, and a usage error must change nothing on disk.
	BeforeOpen func(inv *cli.Invocation) error
}

// recoverConfigLeaf builds a recover command that reads the configuration of
// the instance and opens no database. The command takes --config and
// --data-dir after its own flags.
func recoverConfigLeaf(spec recoverSpec, run func(inv *cli.Invocation, cfg *config.Config) (any, error)) *cobra.Command {
	var selection recoverSelection
	leaf := spec.Leaf
	leaf.QuietUnsupported = true
	own := leaf.Flags
	leaf.Flags = func(fs *pflag.FlagSet) {
		if own != nil {
			own(fs)
		}
		selection.register(fs)
	}
	leaf.Run = func(inv *cli.Invocation) (any, error) {
		if spec.BeforeOpen != nil {
			if err := spec.BeforeOpen(inv); err != nil {
				return nil, err
			}
		}
		cfg, err := selection.load(inv)
		if err != nil {
			return nil, err
		}
		return run(inv, cfg)
	}
	return cli.NewLeaf(leaf)
}

// recoverSelection binds the flags that select the database of a recover
// command.
//
// A recover command serves a Hub, a solo and a dev instance alike, and each
// mode has a default configuration file of its own. So the command uses a
// configuration file only when --config gives one: the default file of one
// mode would select the wrong database for the data directory of another.
// Without --config, it reads the default file of the selected instance only to
// refuse a database that the instance does not use (see
// refuseAnotherDefaultSelection).
type recoverSelection struct {
	configFile string
	dataDir    string
}

func (r *recoverSelection) register(fs *pflag.FlagSet) {
	fs.StringVar(&r.dataDir, "data-dir", "", "data directory of the Hub; for a solo or dev instance, this is the directory hub/ inside its data directory (default: the data_dir of --config, or "+config.DefaultHubDataDirHelp()+" without --config)")
	fs.StringVar(&r.configFile, "config", "", "config file whose storage settings select the database, for a Hub on PostgreSQL or MySQL; without it, the command opens the SQLite database in --data-dir, and stops when the default config file selects another one")
}

// load builds the configuration that the selection gives. With --config, it
// reads that file and the LEAPMUX_HUB_ variables, as the Hub does, and
// --data-dir still replaces the data directory of the file. Without --config,
// it selects the SQLite database in the data directory, and refuses this
// selection when the default instance uses another one. With and without
// --config, it refuses a data directory that is not the one of a Hub.
func (r *recoverSelection) load(inv *cli.Invocation) (*config.Config, error) {
	if r.configFile == "" {
		dataDir := internalconfig.ExpandHome(r.dataDir)
		if dataDir == "" {
			dataDir = config.DefaultHubDataDir()
		}
		cfg := &config.Config{DataDir: dataDir}
		if err := r.refuseDirectoryOfAnotherMode(inv, cfg); err != nil {
			return nil, err
		}
		if err := r.refuseAnotherDefaultSelection(inv, cfg); err != nil {
			return nil, err
		}
		return cfg, nil
	}
	configFile := internalconfig.ExpandHome(r.configFile)
	// The loader skips an absent file without a word, which is right for a
	// default path and wrong for a path that the operator typed: a typo would
	// open the SQLite database of the data directory instead.
	if _, err := os.Stat(configFile); err != nil {
		return nil, cli.Usagef("cannot read the config file %s: %v", configFile, err)
	}
	cfg, err := config.LoadWithOptions([]string{"--config", configFile}, config.LoadOptions{})
	if err != nil {
		return nil, fmt.Errorf("load config from %s: %w", configFile, err)
	}
	if r.dataDir != "" {
		cfg.DataDir = internalconfig.ExpandHome(r.dataDir)
	}
	if err := r.refuseDirectoryOfAnotherMode(inv, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// loadExistingKeystore loads an existing encryption.key file, reporting a
// clear operator-facing hint when the file is missing while preserving parse
// and permission errors verbatim.
func loadExistingKeystore(keyPath string) (*keystore.Keystore, error) {
	ks, err := keystore.LoadFromFile(keyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, cli.Wrap(cli.CodeNotFound, err, fmt.Sprintf("no encryption key file at %s", keyPath)).
				WithHint("start the Hub once to generate it, or select the Hub with --data-dir or --config")
		}
		return nil, fmt.Errorf("load encryption key from %s: %w", keyPath, err)
	}
	return ks, nil
}

// recoverStoreLeaf builds a recover command that loads encryption.key, or
// generates it for a database without encrypted data, opens and migrates the
// database (with built-in seeding), and calls run. Use this solely for
// first-run bootstrap (`recover create-admin`).
func recoverStoreLeaf(spec recoverSpec, run func(inv *cli.Invocation, cfg *config.Config, st store.Store) (any, error)) *cobra.Command {
	return recoverConfigLeaf(spec, func(inv *cli.Invocation, cfg *config.Config) (any, error) {
		// The hub creates the data dir at startup; recover commands run
		// before (or instead of) it, so create it here for the same
		// out-of-the-box behavior (Validate is MkdirAll + storage checks,
		// exactly what NewServer runs).
		if err := cfg.Validate(); err != nil {
			return nil, fmt.Errorf("validate config: %w", err)
		}
		ks, err := storeopen.LoadOrInitKeystore(inv.Context, cfg)
		if err != nil {
			return nil, fmt.Errorf("load encryption keystore: %w", err)
		}
		st, err := storeopen.Open(inv.Context, cfg, ks)
		if err != nil {
			return nil, err
		}
		defer func() { _ = st.Close() }()
		return run(inv, cfg, st)
	})
}

// recoverExistingStoreLeaf builds a recover command that opens an existing Hub
// store without running migrations or seeding built-in rows, and loads
// encryption.key via loadExistingKeystore so a missing key file fails loudly
// instead of generating a new key that cannot decrypt existing rows.
func recoverExistingStoreLeaf(spec recoverSpec, run func(inv *cli.Invocation, cfg *config.Config, st store.Store, ks *keystore.Keystore) (any, error)) *cobra.Command {
	return recoverConfigLeaf(spec, func(inv *cli.Invocation, cfg *config.Config) (any, error) {
		if err := cfg.Validate(); err != nil {
			return nil, fmt.Errorf("validate config: %w", err)
		}
		ks, err := loadExistingKeystore(cfg.EncryptionKeyFilePath())
		if err != nil {
			return nil, err
		}
		st, err := storeopen.OpenWithoutMigrate(inv.Context, cfg, ks)
		if err != nil {
			return nil, err
		}
		defer func() { _ = st.Close() }()
		return run(inv, cfg, st, ks)
	})
}

// resolveUser returns the user that sel selects. The selector RULE lives in
// service.ResolveUserSelector, shared with the online admin RPCs, so the two
// surfaces cannot disagree about what a selector selects. The WORDING stays
// here: it speaks to a person at a terminal and repeats the <user> that the
// person typed.
func resolveUser(ctx context.Context, st store.Store, sel *leapmuxv1.UserSelector, typed string) (*store.User, error) {
	user, err := service.ResolveUserSelector(ctx, st, sel)
	switch {
	case err == nil:
		return user, nil
	case errors.Is(err, store.ErrNotFound):
		return nil, cli.Newf(cli.CodeNotFound, "no user %q", typed)
	default:
		return nil, fmt.Errorf("look up the user %q: %w", typed, err)
	}
}

// mintResolvedUserID mints the typed id of a user row resolveUser returned.
//
// The id is a COLUMN, not a literal, so it cannot go through userid.MustNew.
// A blank one is corrupt data in the users table. `recover reset-password`
// hands the typed id to an owner-scoped bulk revocation of sessions, API
// tokens, and delegation tokens. An unminted id unwraps to "" there, which
// MATCHES every blank-owner row instead of none, so the command would touch
// the wrong rows or report success having revoked nothing. One refusal, one
// wording, for every recover command that resolves a <user>.
func mintResolvedUserID(user *store.User) (userid.UserID, error) {
	uid, ok := userid.New(user.ID)
	if !ok {
		return userid.UserID{}, fmt.Errorf("user %q has a blank id", user.Username)
	}
	return uid, nil
}
