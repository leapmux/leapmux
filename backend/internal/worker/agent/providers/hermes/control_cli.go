package hermes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/internal/util/execfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/repopaths"
)

// The `leapmux` command inside the commands of a Hermes session.
//
// Another agent inherits the remote-control context of its tab, the
// LEAPMUX_CONTROL_* variables, because the Worker starts its process. The gateway
// starts the commands of Hermes, and it passes a short list of names from the
// client, which holds PATH and no LEAPMUX name.
//
// So PATH leads to a launcher, and the launcher finds the context by itself:
//
//	<shared>/bin/leapmux           the launcher, the same for every agent
//	<shared>/sessions/<session id>.<agent>
//	                               a link to the context of an agent that shows
//	                               the session
//	<agent>/context                the context, which holds a token (mode 0600)
//
// Hermes keeps the PATH of a session from its creation, also for a session that
// LeapMux resumes or forks later. So the launcher has one stable path, and it
// finds the tab by the session id that Hermes gives each command
// (HERMES_SESSION_CHAT_ID). A subagent's commands state the id of the main
// session, so they act as the same tab.
//
// Two tabs can show one session. Its commands then act as either one of them, and
// the other one takes over when the first one closes.
//
// The context lives in the agent's private directory. It ends with the agent, and
// the Worker removes it at its next start after a crash. A link without a target
// gives no context, and the next agent removes it.

// agentDirSpec states the private directory of one agent.
func agentDirSpec() agentdir.Spec { return agentdir.Spec{Prefix: "hermes"} }

const (
	controlContextFile  = "context"
	controlSessionsDir  = "sessions"
	controlBinDir       = "bin"
	controlLauncherMode = 0o700
)

// controlLauncher runs the CLI of the tab that shows the session. Without such a
// tab it runs the next `leapmux` on PATH, which the user installed.
const controlLauncher = `#!/bin/sh
# LeapMux writes this file. It runs the leapmux CLI of the LeapMux tab that shows
# the current Hermes session.
bin=${0%/*}
session=${HERMES_SESSION_CHAT_ID:-}
case $session in
'' | *[!A-Za-z0-9_-]*) ;;
*)
	for context in "$bin/../sessions/$session".*; do
		if [ -r "$context" ]; then
			. "$context"
			exec "$LEAPMUX_CONTROL_CLI" "$@"
		fi
	done
	;;
esac
name=${0##*/}
IFS=:
for dir in $PATH; do
	if [ -x "$dir/$name" ] && ! [ "$dir/$name" -ef "$0" ]; then
		exec "$dir/$name" "$@"
	fi
done
echo "$name: no LeapMux tab shows this Hermes session. Run it from the terminal tool of Hermes, in a session that a LeapMux tab has open." >&2
exit 1
`

// controlCLI is the launcher of one agent. A nil value offers none.
type controlCLI struct {
	shared string
	dir    *agentdir.Dir
	link   string
}

// newControlCLI prepares the launcher and the context of one agent. It returns
// nil when the tab has no remote control, and on Windows, where Hermes runs its
// commands in a shell that resolves programs in another way.
func newControlCLI(ctx context.Context, opts agent.Options) (*controlCLI, error) {
	if runtime.GOOS == "windows" || opts.AgentDirs == nil || len(opts.ExtraEnv) == 0 {
		return nil, nil
	}
	shared, err := opts.AgentDirs.Shared(agentDirSpec())
	if err != nil {
		return nil, err
	}
	if !controlenv.PathEntryAllowed(shared) {
		return nil, nil
	}
	for _, name := range []string{controlBinDir, controlSessionsDir} {
		if err := os.Mkdir(filepath.Join(shared, name), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("prepare the leapmux launcher: %w", err)
		}
	}
	for _, name := range []string{"leapmux", "lmx"} {
		// Not atomicfile.WriteFile: the commands of another agent can start the
		// launcher at this moment, and that start would fail (execfile states why).
		if err := execfile.Replace(filepath.Join(shared, controlBinDir, name), controlLauncherMode, func(w io.Writer) error {
			_, err := io.WriteString(w, controlLauncher)
			return err
		}); err != nil {
			return nil, fmt.Errorf("write the leapmux launcher: %w", err)
		}
	}
	dir, err := opts.AgentDirs.New(ctx, agentDirSpec())
	if err != nil {
		return nil, err
	}
	if err := atomicfile.WriteFile(filepath.Join(dir.Path(), controlContextFile), controlContext(opts), 0o600); err != nil {
		return nil, errors.Join(fmt.Errorf("write the remote-control context: %w", err), dir.Close())
	}
	return &controlCLI{shared: shared, dir: dir}, nil
}

// controlContext is the script that sets the remote-control context.
func controlContext(opts agent.Options) []byte {
	var script strings.Builder
	for _, entry := range repopaths.ApplyDirVariable(opts.ExtraEnv, opts.WorkingDir) {
		name, value, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}
		fmt.Fprintf(&script, "export %s='%s'\n", name, strings.ReplaceAll(value, "'", `'\''`))
	}
	return []byte(script.String())
}

// binDir returns the directory that goes first on the PATH of a session, or "".
func (c *controlCLI) binDir() string {
	if c == nil {
		return ""
	}
	return filepath.Join(c.shared, controlBinDir)
}

// bind lets the commands of sessionID act as the agent's tab.
func (c *controlCLI) bind(sessionID string) error {
	if c == nil || !isSessionFileName(sessionID) {
		return nil
	}
	sessions := filepath.Join(c.shared, controlSessionsDir)
	removeDeadLinks(sessions)
	link := filepath.Join(sessions, sessionID+"."+filepath.Base(c.dir.Path()))
	if err := os.Symlink(filepath.Join(c.dir.Path(), controlContextFile), link); err != nil {
		return err
	}
	c.link = link
	return nil
}

// removeDeadLinks removes the links that a crashed Worker left.
func removeDeadLinks(sessions string) {
	entries, err := os.ReadDir(sessions)
	if err != nil {
		return
	}
	for _, entry := range entries {
		link := filepath.Join(sessions, entry.Name())
		if _, err := os.Stat(link); entry.Type()&fs.ModeSymlink != 0 && errors.Is(err, fs.ErrNotExist) {
			_ = os.Remove(link)
		}
	}
}

func isSessionFileName(sessionID string) bool {
	return sessionID != "" && strings.Trim(sessionID, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") == ""
}

// close removes the link and the context.
func (c *controlCLI) close(agentID string) {
	if c == nil {
		return
	}
	if c.link != "" {
		if err := os.Remove(c.link); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("remove the leapmux link of a Hermes session", "agent_id", agentID, "error", err)
		}
	}
	providerkit.RemoveAgentDir("hermes", agentID, c.dir)
}
