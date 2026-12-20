package hermes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"golang.org/x/sys/unix"
)

func gatewayPeer(fd int) (controlPeer, error) {
	uid, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return controlPeer{}, err
	}
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil {
		return controlPeer{}, err
	}
	peer := controlPeer{pid: pid, uid: uid.Uid}
	size := uint32(unsafe.Sizeof(peer.token))
	_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT, uintptr(fd), unix.SOL_LOCAL, unix.LOCAL_PEERTOKEN, uintptr(unsafe.Pointer(&peer.token)), uintptr(unsafe.Pointer(&size)), 0)
	if errno != 0 || size != 32 || peer.token[1] != peer.uid || int(peer.token[5]) != pid || peer.token[7] == 0 {
		return controlPeer{}, agent.ErrGatewayUnverified
	}
	return peer, nil
}

type auditTarget struct {
	peer   controlPeer
	watch  int
	signal func(*[8]uint32, int32) int32
}

func openGatewayTarget(peer controlPeer) (signalTarget, error) {
	symbol, err := purego.Dlsym(purego.RTLD_DEFAULT, "proc_signal_with_audittoken")
	if err != nil || symbol == 0 {
		return nil, agent.ErrGatewayUnsupported
	}
	fd, err := unix.Kqueue()
	if err != nil {
		return nil, agent.ErrGatewayUnsupported
	}
	unix.CloseOnExec(fd)
	target := &auditTarget{peer: peer, watch: fd}
	purego.RegisterFunc(&target.signal, symbol)
	var event unix.Kevent_t
	unix.SetKevent(&event, peer.pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	event.Fflags = unix.NOTE_EXIT
	if _, err = unix.Kevent(fd, []unix.Kevent_t{event}, nil, nil); err != nil {
		target.close()
		return nil, agent.ErrGatewayUnverified
	}
	return target, nil
}
func (t *auditTarget) close() { _ = unix.Close(t.watch) }
func (t *auditTarget) signalRestart() error {
	if t.signal(&t.peer.token, int32(unix.SIGUSR1)) != 0 {
		return agent.ErrGatewayUnconfirmed
	}
	return nil
}
func (t *auditTarget) exited() (bool, error) {
	var events [1]unix.Kevent_t
	n, err := unix.Kevent(t.watch, nil, events[:], &unix.Timespec{})
	if err != nil || n == 0 {
		return false, err
	}
	e := events[0]
	if e.Flags&unix.EV_ERROR != 0 || e.Ident != uint64(t.peer.pid) || e.Fflags&unix.NOTE_EXIT == 0 {
		return false, agent.ErrGatewayUnconfirmed
	}
	return true, nil
}

const launchAgentKey = "ai.hermes.gateway"

func launchAgentPath(home string) string {
	return filepath.Join(filepath.Dir(home), "Library", "LaunchAgents", launchAgentKey+".plist")
}

func stockLaunchAgent(home string) []string {
	executable := filepath.Join(home, "hermes-agent", ".hermes", "bin", "hermes")
	stdout, stderr := filepath.Join(home, "logs", "gateway.log"), filepath.Join(home, "logs", "gateway.error.log")
	command := []string{executable, "--run-module", "hermes_cli.stderr_timestamp", "--error-log", stderr, "--", executable, "gateway", "run", "--external-supervisor"}
	shell := "exec " + strings.Join(command, " ") + " >> " + stdout + " 2>> " + stderr
	encoded, _ := json.Marshal(shell)
	script := "ObjC.import(\"stdlib\"); const status=$.system(" + strings.ReplaceAll(string(encoded), "\\u003e", ">") + "); const signal=status & 127; $.exit(status === -1 ? 1 : signal === 0 ? (status >> 8) & 255 : 128 + signal);"
	return []string{"/usr/bin/osascript", "-l", "JavaScript", "-e", script}
}

// Check the loaded arguments and unsuccessful-exit condition independently
// of the plist. A PID from launchctl list cannot establish the loaded policy.
func matchLaunchAgent(text, domain, home string, args []string) (int, bool) {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		lines = append(lines, strings.TrimSpace(line))
	}
	if len(lines) == 0 || strings.TrimSpace(text) == "" || !strings.HasSuffix(strings.TrimSpace(text), "\n}") || lines[0] != domain+"/"+launchAgentKey+" = {" || !slices.Equal(args, stockLaunchAgent(home)) {
		return 0, false
	}
	// Do not accept a matching field from a second definition or a
	// conflicting environment when the loaded job cannot be identified.
	required := map[string]string{
		"state = ": "running", "path = ": launchAgentPath(home),
		"program = ": "/usr/bin/osascript", "HERMES_HOME => ": home,
		"arguments = ": "{", "keepalive = ": "{", "environment = ": "{",
	}
	for prefix, want := range required {
		seen := false
		for _, line := range lines {
			if value, ok := strings.CutPrefix(line, prefix); ok {
				if seen || value != want {
					return 0, false
				}
				seen = true
			}
		}
		if !seen {
			return 0, false
		}
	}
	sections := map[string][]string{"arguments": args, "keepalive": {"successful exit = false"}}
	for name, expected := range sections {
		i := slices.Index(lines, name+" = {")
		if i < 0 || len(lines) <= i+1+len(expected) || !slices.Equal(lines[i+1:i+1+len(expected)], expected) || lines[i+1+len(expected)] != "}" {
			return 0, false
		}
	}
	pid := 0
	for _, line := range lines {
		if value, ok := strings.CutPrefix(line, "pid = "); ok {
			if pid != 0 {
				return 0, false
			}
			next, err := strconv.Atoi(value)
			if err != nil || next <= 1 {
				return 0, false
			}
			pid = next
		}
	}
	return pid, pid > 1
}

func readServiceBinding(ctx context.Context, home string, peer controlPeer) (serviceBinding, error) {
	invalid := agent.ErrGatewayUnsupported
	if strings.ContainsAny(home, " \t\n\r'\"$;&|<>\\`") {
		return serviceBinding{}, invalid
	}
	data, err := readPrivateGatewayFile(launchAgentPath(home), 512<<10)
	if err != nil {
		return serviceBinding{}, invalid
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	raw, err := cmd.Output()
	var job struct {
		Label, WorkingDirectory string
		ProgramArguments        []string
		EnvironmentVariables    map[string]string
		KeepAlive               map[string]bool
	}
	if err != nil || json.Unmarshal(raw, &job) != nil || job.Label != launchAgentKey || job.WorkingDirectory != home || job.EnvironmentVariables["HERMES_HOME"] != home || len(job.KeepAlive) != 1 {
		return serviceBinding{}, invalid
	}
	if success, exists := job.KeepAlive["SuccessfulExit"]; !exists || success {
		return serviceBinding{}, invalid
	}
	owner := ""
	main := 0
	for _, kind := range []string{"gui", "user"} {
		domain := fmt.Sprintf("%s/%d", kind, peer.uid)
		out, err := exec.CommandContext(ctx, "/bin/launchctl", "print", domain+"/"+launchAgentKey).Output()
		if err != nil {
			continue
		}
		pid, valid := matchLaunchAgent(string(out), domain, home, job.ProgramArguments)
		if !valid || main != 0 && pid != main {
			return serviceBinding{}, invalid
		}
		if main == 0 {
			main = pid
			owner = domain
		}
	}
	if main == 0 {
		return serviceBinding{}, invalid
	}
	// The installed command is osascript -> stderr_timestamp -> gateway.
	current := peer.pid
	for range 2 {
		info, err := unix.SysctlKinfoProc("kern.proc.pid", current)
		if err != nil || int(info.Proc.P_pid) != current || info.Eproc.Ucred.Uid != peer.uid {
			return serviceBinding{}, invalid
		}
		current = int(info.Eproc.Ppid)
	}
	if current != main {
		return serviceBinding{}, invalid
	}
	return serviceBinding{service: launchAgent, uid: peer.uid, home: home, domain: owner, key: launchAgentKey, definition: launchAgentPath(home), command: strings.Join(job.ProgramArguments, "\x00"), policy: "unsuccessful exit"}, nil
}
