package solo

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	hubconfig "github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/worker/browser"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/lifecycle"
)

// PreparedConfig is a resolved launch: the loaded hub configuration and
// the canonical containing identity the data leases must agree with.
// Preparation is read-only -- it creates no directory and starts no
// component -- so a caller can inspect what a launch would use before
// it commits anything.
type PreparedConfig struct {
	hubCfg          *hubconfig.Config
	encryptionMode  leapmuxv1.EncryptionMode
	browserSettings browser.Settings
	modelCatalog    modelcatalog.Settings
	// role is the containing mode this launch runs as.
	role lifecycle.Role
	// dataDir is the canonical containing data root.
	dataDir string
	// config retains the launch options that apply after configuration loading.
	config Config
}

// DataDirectory returns the canonical containing data root.
func (p *PreparedConfig) DataDirectory() string { return p.dataDir }

// Role returns the containing mode this launch runs as.
func (p *PreparedConfig) Role() lifecycle.Role { return p.role }

// Prepare resolves the launch for cfg: the hub configuration and the
// canonical containing identity, with no filesystem writes and no
// component starts. It parses cfg.Args as the flags of the launch.
func Prepare(cfg Config) (*PreparedConfig, error) {
	opts, _ := soloLoadOptions(cfg)
	hubCfg, err := hubconfig.LoadWithOptions(cfg.Args, opts)
	if err != nil {
		return nil, fmt.Errorf("load hub config: %w", err)
	}
	return prepared(cfg, hubCfg)
}

// Flags declares the flags of the launch that cfg describes, for a command
// that parses them itself. PrepareParsed loads the configuration from the
// parsed set; cfg.Args plays no part.
func Flags(cfg Config) *hubconfig.Flags {
	opts, _ := soloLoadOptions(cfg)
	return hubconfig.NewFlags(opts)
}

// PrepareParsed is Prepare for a command that registered flags, the result of
// Flags(cfg), on fs and parsed its command line.
func PrepareParsed(cfg Config, flags *hubconfig.Flags, fs *pflag.FlagSet) (*PreparedConfig, error) {
	hubCfg, err := flags.Load(fs)
	if err != nil {
		return nil, fmt.Errorf("load hub config: %w", err)
	}
	return prepared(cfg, hubCfg)
}

// SelectParsedDataDirectory resolves an instance selector without preparing its
// Worker for launch.
func SelectParsedDataDirectory(flags *hubconfig.Flags, fs *pflag.FlagSet) (string, error) {
	dataDir, err := flags.SelectDataDirectory(fs)
	if err != nil {
		return "", fmt.Errorf("load hub config: %w", err)
	}
	return dataDir, nil
}

// SelectParsedEncryptionMode resolves only the Worker's suite for native
// preflight, before the managed service can be changed or stopped.
func SelectParsedEncryptionMode(flags *hubconfig.Flags, fs *pflag.FlagSet) (leapmuxv1.EncryptionMode, error) {
	value, err := flags.SelectExtraString(fs, "encryption_mode", workerconfig.DefaultEncryptionMode)
	if err != nil {
		return leapmuxv1.EncryptionMode_ENCRYPTION_MODE_UNSPECIFIED, fmt.Errorf("load hub config: %w", err)
	}
	return workerconfig.ParseEncryptionMode(value)
}

func soloRole(devMode bool) lifecycle.Role {
	if devMode {
		return lifecycle.RoleDev
	}
	return lifecycle.RoleSolo
}

func prepared(cfg Config, hubCfg *hubconfig.Config) (*PreparedConfig, error) {
	if _, err := logging.ParseLevel(hubCfg.LogLevel); err != nil {
		return nil, fmt.Errorf("invalid log level: %w", err)
	}
	hubCfg.DevMode = cfg.DevMode
	mode, err := workerconfig.ParseEncryptionMode(hubCfg.ExtraString("encryption_mode", ""))
	if err != nil {
		return nil, err
	}
	browserSettings, err := browserSettingsFromExtras(hubCfg)
	if err != nil {
		return nil, err
	}
	modelCatalog, err := modelCatalogSettingsFromExtras(hubCfg)
	if err != nil {
		return nil, err
	}
	canonical, err := lifecycle.CanonicalDir(hubCfg.DataDir)
	if err != nil {
		return nil, err
	}
	return &PreparedConfig{
		hubCfg:          hubCfg,
		encryptionMode:  mode,
		browserSettings: browserSettings,
		modelCatalog:    modelCatalog,
		role:            soloRole(cfg.DevMode),
		dataDir:         canonical,
		config:          cfg,
	}, nil
}

// Start launches a Hub and Worker in-process, as one combined instance
// under its own data root. It is the convenience path for the desktop
// and library callers: the same preparation, the same root-lease
// acquisition, and the same prepared startup the CLI's common runtime
// drives through StartPrepared.
func Start(ctx context.Context, cfg Config) (*Instance, error) {
	prepared, err := Prepare(cfg)
	if err != nil {
		return nil, err
	}
	owner := lifecycle.NewDirectoryOwner(prepared.role, prepared.dataDir)
	root, err := lifecycle.AcquireDirectory(owner, prepared.role, prepared.dataDir)
	if err != nil {
		return nil, fmt.Errorf("acquire the %s data directory: %w", prepared.role, err)
	}
	return StartPrepared(ctx, prepared, root)
}

// StartPrepared starts the prepared launch under the supplied root
// lease. It takes ownership of the lease at the call boundary,
// INCLUDING the rejection paths: a rejected root lease is closed here
// (idempotently when already closed) and the prepared configuration is
// left untouched.
//
// A nil prepared configuration, or a nil, closed, or mismatched root
// lease, is rejected before any component lease, state access,
// registration, or listener creation runs.
func StartPrepared(ctx context.Context, prepared *PreparedConfig, root *lifecycle.DirectoryLease) (*Instance, error) {
	return startPrepared(ctx, prepared, root, defaultDeps())
}

func startPrepared(ctx context.Context, prepared *PreparedConfig, root *lifecycle.DirectoryLease, d deps) (*Instance, error) {
	if prepared == nil {
		return nil, errors.Join(fmt.Errorf("solo: StartPrepared requires a prepared configuration"), closeDirectoryLease(root, d.closeDirectory))
	}
	if err := validateRootLease(prepared, root); err != nil {
		return nil, errors.Join(err, closeDirectoryLease(root, d.closeDirectory))
	}
	return start(ctx, prepared.config, d, prepared, root)
}

// validateRootLease states what StartPrepared accepts as its root lease.
func validateRootLease(prepared *PreparedConfig, root *lifecycle.DirectoryLease) error {
	if root == nil {
		return fmt.Errorf("solo: StartPrepared requires the root data lease")
	}
	if root.Closed() {
		return fmt.Errorf("solo: StartPrepared received a closed root lease; acquire a fresh one")
	}
	if root.Mode() != prepared.role {
		return fmt.Errorf("solo: StartPrepared requires the %s root lease, not %s", prepared.role, root.Mode())
	}
	if root.Path() != prepared.DataDirectory() {
		return fmt.Errorf("solo: the root lease holds %s, not the prepared data directory %s", root.Path(), prepared.DataDirectory())
	}
	if owner := root.Owner(); owner.AccountID != lifecycle.CurrentAccountID() || owner.Mode != prepared.role || owner.Root != prepared.DataDirectory() {
		return fmt.Errorf("solo: the root lease belongs to another instance (%s of %s)", owner.Mode, owner.Root)
	}
	return nil
}
