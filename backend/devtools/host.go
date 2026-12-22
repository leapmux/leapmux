// Package devtools manages idempotent CLI, shell completion, and Agent
// Skills installations for one OS account.
package devtools

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/util/accountpaths"
)

var (
	// ErrInvalidArgument indicates a caller-supplied argument error such as an
	// unknown, malformed, or non-resolvable note ID.
	ErrInvalidArgument = errors.New("invalid developer tools argument")

	// ErrEphemeral indicates the destination is an ephemeral SSH Worker that
	// cannot persist developer tools.
	ErrEphemeral = errors.New("developer tools cannot be persisted on an ephemeral Worker")

	errInvalidAccount = errors.New("developer tools setup could not establish the local account and installation")
)

type admissionContextKey struct{}

// WithAdmission attaches a caller-supplied admission check (such as Desktop
// session-binding validation) that Host runs under the account lock before any
// disk mutation and before returning local inspection data.
func WithAdmission(ctx context.Context, admit func() error) context.Context {
	if admit == nil {
		return ctx
	}
	return context.WithValue(ctx, admissionContextKey{}, admit)
}

func checkAdmission(ctx context.Context) error {
	if admit, _ := ctx.Value(admissionContextKey{}).(func() error); admit != nil {
		return admit()
	}
	return nil
}

// Account identifies the current OS login independently of the service environment.
type Account struct {
	ID, Name, Home                    string
	InstallationID                    string
	LoginShell                        string
	LocalData, RoamingData, Documents string
	// DataRoot is the LeapMux data root of the account, which holds the shell
	// init scripts and on Windows the command directory. Host.resolveAccount
	// fills it when the account source leaves it empty.
	DataRoot string
	// ProcessHome is the home directory of this process when it is another one
	// than Home, or "". See foreignHome.
	ProcessHome string
	// StateRoot is the LeapMux state root of the account, which holds the
	// developer tools state, account lock, and backups. Host.resolveAccount
	// fills it when the account source leaves it empty.
	StateRoot string
}

// foreignHome returns processHome when it is another directory than the home of
// the account, or "" when both are the same. A process without a home directory
// uses the one of the account.
func foreignHome(processHome, accountHome string) string {
	if processHome == "" || sameTargetFile(processHome, accountHome) {
		return ""
	}
	return processHome
}

func (a Account) destinationID() string {
	return digestParts("destination-v1", a.InstallationID, a.ID)
}

// stateRoot is the directory of the setup history and backups, under StateRoot.
func (a Account) stateRoot() string {
	return filepath.Join(a.StateRoot, "devtools", a.InstallationID)
}

func accountEnv(a Account, getenv func(string) string) func(string) string {
	return func(name string) string {
		if getenv != nil {
			if v := getenv(name); v != "" {
				return v
			}
		}
		if runtime.GOOS == "windows" {
			switch name {
			case "LOCALAPPDATA":
				return a.LocalData
			case "APPDATA":
				return a.RoamingData
			}
		}
		return ""
	}
}

// DataRootIn returns the LeapMux data root of the account a in the environment
// getenv: XDG_DATA_HOME/leapmux when absolute, else LocalData\leapmux\data on
// Windows or ~/.local/share/leapmux elsewhere.
func DataRootIn(a Account, getenv func(string) string) string {
	return accountpaths.DataRootIn(accountEnv(a, getenv), a.Home)
}

// StateRootIn returns the LeapMux state root of the account a in the
// environment getenv: XDG_STATE_HOME/leapmux when absolute, else
// LocalData\leapmux\state on Windows or ~/.local/state/leapmux elsewhere.
func StateRootIn(a Account, getenv func(string) string) string {
	return accountpaths.StateRootIn(accountEnv(a, getenv), a.Home)
}

func checkAccount(a Account) bool {
	if a.ID == "" || a.InstallationID == "" || !filepath.IsAbs(a.Home) || !filepath.IsAbs(a.DataRoot) || !filepath.IsAbs(a.StateRoot) {
		return false
	}
	if runtime.GOOS == "windows" && !filepath.IsAbs(a.LocalData) {
		return false
	}
	return true
}

// Config describes trusted launch-time inputs. Generator and CommandSource
// identify a shipped CLI. A temporary Worker package can generate completions
// without providing a persistent source for command links.
type Config struct {
	Generator     string
	CommandSource string
	WorkerID      string
	Ephemeral     bool
	SSHManaged    bool
	Account       func(context.Context) (Account, error)
	Shells        func() shelldiscovery.Inventory
	Getenv        func(string) string
	Now           func() time.Time
}

// Host manages Developer Tools and Worker Agent Skills state for one OS account.
type Host struct {
	writeCLI          func(bin, name, source string, old ManagedCLIEntry, requireVacant bool) (cliWriteResult, error)
	saveState         func(Account, AccountState) error
	cfg               Config
	nativeEnvironment bool
}

// New creates a Host with default OS account, environment, and clock providers.
func New(cfg Config) *Host {
	if cfg.Account == nil {
		cfg.Account = nativeAccount
	}
	nativeEnvironment := cfg.Getenv == nil
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Host{
		writeCLI:          installCLIBinary,
		saveState:         saveAccountState,
		cfg:               cfg,
		nativeEnvironment: nativeEnvironment,
	}
}

func (h *Host) resolveAccount(ctx context.Context) (Account, error) {
	a, err := h.cfg.Account(ctx)
	if err != nil {
		return a, err
	}
	if a.DataRoot == "" {
		a.DataRoot = DataRootIn(a, h.cfg.Getenv)
	}
	if a.StateRoot == "" {
		a.StateRoot = StateRootIn(a, h.cfg.Getenv)
	}
	if !checkAccount(a) {
		return a, errInvalidAccount
	}
	return a, nil
}

func (h *Host) discoverShells(account Account, sp accountSearchPath) shelldiscovery.Inventory {
	if h.cfg.Shells != nil {
		return h.cfg.Shells()
	}
	return shelldiscovery.DiscoverAccount(h.cfg.Getenv, sp.discovery, account.LoginShell)
}

func tabDirectory(getenv func(string) string) string {
	if p := getenv("LEAPMUX_CONTROL_CLI"); filepath.IsAbs(p) {
		return filepath.Dir(p)
	}
	return ""
}

func digestParts(parts ...string) string {
	hash := sha256.New()
	var length [8]byte
	for _, part := range parts {
		binary.BigEndian.PutUint64(length[:], uint64(len(part)))
		hash.Write(length[:])
		hash.Write([]byte(part))
	}
	return hex.EncodeToString(hash.Sum(nil))
}
