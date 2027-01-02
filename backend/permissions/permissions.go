// Package permissions owns the local setup steps for Desktop and the service.
package permissions

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/computer"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	queries "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/lifecycle"
)

type Pane string

const (
	Files     Pane = "files"
	Recording Pane = "recording"
	Control   Pane = "control"
)

func (p Pane) URL() (string, error) {
	var suffix string
	switch p {
	case Files:
		suffix = "Privacy_AllFiles"
	case Recording:
		suffix = "Privacy_ScreenCapture"
	case Control:
		suffix = "Privacy_Accessibility"
	default:
		return "", errors.New("unknown macOS permission")
	}
	return "x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?" + suffix, nil
}

// Asterisks mark the labels that the start screen emphasizes.
func (p Pane) Steps(service bool) []string {
	switch p {
	case Files:
		choose := "Choose *LeapMux Desktop* in Applications, and click *Add*."
		if service {
			choose = "Press ⇧⌘G, enter the path below, press Return, and click *Add*."
		}
		return []string{
			"Open *Full Disk Access* and click *+*.", choose,
			"Click *Bypass System Protections*, not Choose Folders.",
			"Click *OK* beside each warning, then click *Turn On Full Disk Access*.",
		}
	case Recording:
		return []string{"Click *Open System Settings* in the macOS dialog, and turn on *LeapMux Computer Use*.", "Choose *Quit & Reopen* if macOS asks."}
	case Control:
		return []string{"Click *+* and choose *LeapMux Computer Use*.", "Click *Override System Protections*, not Choose Apps.", "Click *OK* beside each warning, then click *Allow System & App Protection Override*."}
	}
	return nil
}

const DirectAccess = "Click Allow when macOS asks for direct access to the screen."
const Password = "Enter your Mac password and press Return."
const FilePassword = Password + " If macOS asks you to quit, click Quit Later."

// A saved off policy is an explicit decision. A missing row is not.
type Policy struct{ Chosen, Enabled bool }

func WorkerDir(role lifecycle.Role, root string) string {
	if role.Combined() {
		return filepath.Join(root, lifecycle.RoleWorker.String())
	}
	return root
}

func PolicyAt(ctx context.Context, dir string) (Policy, error) {
	path := (&config.Config{DataDir: dir}).DBPath()
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return Policy{}, nil
	} else if err != nil {
		return Policy{}, err
	}
	db, err := sqlitedb.OpenReadOnly(ctx, path)
	if err != nil {
		return Policy{}, err
	}
	defer func() { _ = db.Close() }()
	row, err := queries.New(db).GetComputerPolicy(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Policy{}, nil
	}
	if err != nil {
		return Policy{}, err
	}
	return Policy{Chosen: true, Enabled: computer.EffectivePolicy(row.LocalOptInCeiling, row.PolicyMode) != v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF}, nil
}

// SetLocal uses the same database transaction as daemon worker computer enable
// and disable. Only the local start screen calls it, before the Worker starts.
func SetLocal(ctx context.Context, dir string, enabled bool) error {
	mode := v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	if enabled {
		mode = v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_UNSPECIFIED
	}
	_, err := workerdb.SaveComputerLocalOptIn(ctx, (&config.Config{DataDir: dir}).DBPath(), mode, nil, time.Now())
	return err
}

type Grants struct {
	Screen  bool `json:"screen_recording_granted"`
	Control bool `json:"accessibility_granted"`
}
