// Package developertools manages reviewed CLI, shell completion and Agent Skills
// installations for one OS account.
package developertools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/skills"
)

// Account identifies the current OS login independently of the service environment.
type Account struct {
	ID, Name, Home                    string
	InstallationID                    string
	LoginShell                        string
	LocalData, RoamingData, Documents string
	ProgramFiles                      string
}

func (a Account) destinationID() string {
	return digestParts("destination-v1", a.InstallationID, a.ID)
}

func (a Account) stateRoot() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(a.LocalData, "LeapMux", "developer-tools", a.InstallationID)
	}
	return filepath.Join(a.Home, ".local", "state", "leapmux", "developer-tools", a.InstallationID)
}

// Config describes trusted launch-time inputs. Generator and CommandSource
// identify a shipped CLI. A temporary Worker package can generate completions
// without providing a persistent source for command links.
type Config struct {
	EphemeralRegistration bool
	PolicyDirectory       string
	HubURL                string
	// AdmitUnit obtains permission from the live transport before a unit enters
	// the filesystem coordinator. The caller releases it after the durable result.
	AdmitUnit func(context.Context, Principal) (func(), error)

	Generator     string
	CommandSource string
	WorkerID      string
	Account       func(context.Context) (Account, error)
	Shells        func() shelldiscovery.Inventory
	Getenv        func(string) string
	Now           func() time.Time
}

type Host struct {
	nativeEnvironment            bool
	command                      *skillCommand
	extraTargets                 []skills.Target
	localSkillRoots              map[skills.Target]string
	config                       Config
	historyPages                 *historyPages
	loadHistoryJournals          func(context.Context, Account) ([]*leapmuxv1.SetupJournal, error)
	signingKey                   [32]byte
	principal                    *Principal
	beforePublication            func(path string)
	afterPublication             func(path string)
	afterCapture                 func(path string)
	beforeInPlaceMutation        func(path string)
	afterInPlaceMutation         func(path string)
	afterInPlaceWrite            func(offset int64)
	afterPrepared                func(path string)
	afterProfileReview           func(path string)
	afterVerificationObservation func(path string)
	verifyManualLink             func(context.Context, *leapmuxv1.SetupJournal, *leapmuxv1.SetupResultItem) error
	probeProfile                 func(context.Context, Account, *shelldiscoveryProfileProbe) string
	verifySpelling               func(context.Context, *Host, Account, shellVerification, string) error
	beforeSkillComparison        func(path string)
	afterLocalPolicySuspended    func()
}

func New(config Config) *Host {
	if config.Account == nil {
		config.Account = nativeAccount
	}
	nativeEnvironment := config.Getenv == nil
	if config.Getenv == nil {
		config.Getenv = os.Getenv
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	h := &Host{
		config: config, nativeEnvironment: nativeEnvironment,
		historyPages: new(historyPages), loadHistoryJournals: allAccountJournals,
	}
	_, _ = rand.Read(h.signingKey[:])
	return h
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

// ForPrincipal binds this process's review key to the authenticated caller. An
// adapter constructs a new binding for each request from its current session.
func (h *Host) ForPrincipal(p Principal) *Host {
	bound := *h
	bound.principal = &p
	return &bound
}
