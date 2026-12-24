package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/storeopen"
	"github.com/leapmux/leapmux/internal/util/canonicalpath"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/solo"
)

// A recover command without --config opens the SQLite database in a data
// directory. The instance that owns this directory can use another database or
// key file, because its config file or a LEAPMUX_HUB_ variable selects one.
// The command would then work on files that no instance reads: create-admin
// would report an administrator that the Hub does not know, and the first
// visitor of the Hub could still become one. So the command compares its own
// selection with the one of the default instance, and stops when they differ.
//
// The command does not use the other selection by itself. --data-dir and the
// default directory belong to a mode, and only the person knows which instance
// they repair. The message gives the exact command instead.

// defaultInstance is what the default config file of a mode and the
// environment select.
type defaultInstance struct {
	configFile string
	// selected holds the storage settings of the instance. Its DataDir is the
	// directory of the Hub, so a solo or dev instance has hub/ in it.
	selected *config.Config
	// err is the failure to read configFile. selected then holds only the
	// default data directory.
	err error
}

// loadDefaultInstance reads what a start of mode without a flag selects.
func loadDefaultInstance(role lifecycle.Role) (defaultInstance, error) {
	var flags *config.Flags
	if role.Combined() {
		flags = solo.Flags(solo.Config{DevMode: role == lifecycle.RoleDev})
	} else {
		flags = config.NewFlags(config.LoadOptions{})
	}
	fs, err := internalconfig.ParseFlags("leapmux "+role.String(), nil, func(fs *pflag.FlagSet) error {
		flags.Register(fs)
		return nil
	})
	if err != nil {
		return defaultInstance{}, err
	}
	instance := defaultInstance{configFile: internalconfig.ExpandHome(fs.Lookup("config").Value.String())}
	instance.selected, instance.err = flags.SelectStorage(fs)
	if instance.err != nil {
		instance.selected = &config.Config{DataDir: internalconfig.ExpandHome(fs.Lookup("data-dir").Value.String())}
	}
	if role.Combined() {
		instance.selected.DataDir = filepath.Join(instance.selected.DataDir, lifecycle.RoleHub.String())
	}
	return instance, nil
}

// refuseAnotherDefaultSelection stops a command without --config when its
// selection, cfg, differs from the one of the default instance that it acts on:
//   - Without --data-dir, that is the default instance of the mode hub.
//   - With --data-dir, it is the default instance whose Hub keeps its files in
//     this directory. When no default instance does, the command uses the
//     directory as it is.
func (r *recoverSelection) refuseAnotherDefaultSelection(inv *cli.Invocation, cfg *config.Config) error {
	roles := []lifecycle.Role{lifecycle.RoleHub}
	if r.dataDir != "" {
		roles = append(roles, lifecycle.RoleSolo, lifecycle.RoleDev)
	}
	for _, role := range roles {
		instance, err := loadDefaultInstance(role)
		if err != nil {
			return err
		}
		if r.dataDir != "" && !samePath(instance.selected.DataDir, cfg.DataDir) {
			continue
		}
		if err := r.compareWithInstance(inv, cfg, instance); err != nil {
			return err
		}
	}
	return nil
}

// refuseDirectoryOfAnotherMode stops a command whose data directory is not the
// one of a Hub. A solo or dev instance keeps the files of its Hub in hub/, and
// a Worker has none. The command would create a database and a key file there
// that no instance reads.
func (r *recoverSelection) refuseDirectoryOfAnotherMode(inv *cli.Invocation, cfg *config.Config) error {
	mode, err := modeOfDirectory(cfg.DataDir)
	if err != nil {
		return err
	}
	switch {
	case mode.Combined():
		var options []string
		if r.configFile != "" {
			options = append(options, "--config", internalconfig.ExpandHome(r.configFile))
		}
		options = append(options, "--data-dir", filepath.Join(cfg.DataDir, lifecycle.RoleHub.String()))
		return cli.Usagef("the data directory %s belongs to a %s instance, whose Hub keeps its files in the directory %s inside it", cfg.DataDir, mode, lifecycle.RoleHub).
			WithHint("give the directory of the Hub to the command: %s", repeatRecoverCommand(inv, options))
	case mode == lifecycle.RoleWorker:
		return cli.Usagef("the data directory %s belongs to a Worker, which has no database of a Hub", cfg.DataDir).
			WithHint("give the data directory of the Hub with --data-dir")
	default:
		return nil
	}
}

// modeOfDirectory returns the mode of the instance or the component that keeps
// its files in dir. It is the mode hub when nothing says otherwise.
//
// The ownership record states the mode of a directory that an instance used. An
// instance that never ran has no record, so the default instances decide then.
// The one of the mode hub comes first: LEAPMUX_HUB_DATA_DIR gives all three
// modes the same directory, and a container image sets it for its Hub. A record
// that LeapMux cannot read decides nothing: a recover command must also work on
// a damaged instance.
func modeOfDirectory(dir string) (lifecycle.Role, error) {
	if record, err := lifecycle.VerifyOwnership(dir); err == nil {
		return record.Mode, nil
	}
	for _, role := range []lifecycle.Role{lifecycle.RoleHub, lifecycle.RoleSolo, lifecycle.RoleDev} {
		instance, err := loadDefaultInstance(role)
		if err != nil {
			return "", err
		}
		hubDir := dir
		if role.Combined() {
			hubDir = filepath.Join(dir, lifecycle.RoleHub.String())
		}
		if samePath(instance.selected.DataDir, hubDir) {
			return role, nil
		}
	}
	return lifecycle.RoleHub, nil
}

// compareWithInstance returns the error for the first part of the selection
// that differs between cfg and instance.
func (r *recoverSelection) compareWithInstance(inv *cli.Invocation, cfg *config.Config, instance defaultInstance) error {
	if instance.err != nil {
		return cli.Wrap(cli.CodeUsage, instance.err, "cannot read the config file "+instance.configFile+", which can select another database").
			WithHint("repair the file, or give another one with --config")
	}
	own, other := storeopen.DatabaseOf(cfg), storeopen.DatabaseOf(instance.selected)
	var ownText, otherText string
	switch {
	case !sameDatabase(own, other):
		ownText, otherText = own.String(), other.String()
	case !samePath(cfg.EncryptionKeyFilePath(), instance.selected.EncryptionKeyFilePath()):
		ownText, otherText = "key file "+cfg.EncryptionKeyFilePath(), "key file "+instance.selected.EncryptionKeyFilePath()
	case !samePath(cfg.DataDir, instance.selected.DataDir):
		ownText, otherText = "data directory "+cfg.DataDir, "data directory "+instance.selected.DataDir
	default:
		return nil
	}

	if _, err := os.Stat(instance.configFile); err == nil {
		options := []string{"--config", instance.configFile}
		if r.dataDir != "" {
			options = append(options, "--data-dir", cfg.DataDir)
		}
		return cli.Usagef("the config file %s selects the %s, but this command would use the %s", instance.configFile, otherText, ownText).
			WithHint("give the config file to the command: %s", repeatRecoverCommand(inv, options))
	}
	failure := cli.Usagef("the %s variables of this shell select the %s, but this command would use the %s", config.EnvironmentPrefix, otherText, ownText)
	moved := &config.Config{DataDir: instance.selected.DataDir}
	if sameDatabase(storeopen.DatabaseOf(moved), other) && samePath(moved.EncryptionKeyFilePath(), instance.selected.EncryptionKeyFilePath()) {
		return failure.WithHint("give the data directory to the command: %s", repeatRecoverCommand(inv, []string{"--data-dir", moved.DataDir}))
	}
	return failure.WithHint("write encryption_key_path into a config file, and give the file to the command with --config")
}

// repeatRecoverCommand returns the command line of inv with options in place of
// the options that select the instance. It leaves out a password: a message can
// reach a log, and the command asks for the password when it is absent.
func repeatRecoverCommand(inv *cli.Invocation, options []string) string {
	words := strings.Fields(inv.Command.CommandPath())
	args := slices.Concat(words[1:], inv.Command.Flags().Args())
	args = append(args, options...)
	inv.Command.Flags().Visit(func(flag *pflag.Flag) {
		switch flag.Name {
		case "config", "data-dir", "password":
			return
		}
		if flag.Value.Type() == "bool" {
			if flag.Value.String() == "true" {
				args = append(args, "--"+flag.Name)
			}
			return
		}
		args = append(args, "--"+flag.Name, flag.Value.String())
	})
	return shellquote.ForOS(runtime.GOOS).Command(words[0], args...)
}

// sameDatabase reports whether two descriptions select one database. Two DSNs
// can spell one server in different ways, so only the equality is certain. That
// is enough here: a command without --config always selects SQLite.
func sameDatabase(a, b storeopen.Database) bool {
	if a.Type != b.Type {
		return false
	}
	if a.Type == config.StorageTypeSQLite {
		return samePath(a.Path, b.Path)
	}
	return a == b
}

// samePath reports whether two paths lead to one file or directory, which need
// not exist. On a file system that ignores the case, only the files themselves
// prove it.
func samePath(a, b string) bool {
	infoA, statErrA := os.Stat(a)
	infoB, statErrB := os.Stat(b)
	if statErrA == nil && statErrB == nil {
		return os.SameFile(infoA, infoB)
	}
	canonicalA, errA := canonicalpath.Directory(a)
	canonicalB, errB := canonicalpath.Directory(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return canonicalA == canonicalB
}
