package hermes

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"golang.org/x/sys/unix"
)

type controlPeer struct {
	pid   int
	uid   uint32
	token [8]uint32
}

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
	for i, word := range command {
		command[i] = hermesShellQuote(word)
	}
	shell := "exec " + strings.Join(command, " ") + " >> " + hermesShellQuote(stdout) + " 2>> " + hermesShellQuote(stderr)
	script := "ObjC.import(\"stdlib\"); const status=$.system(" + launchAgentJSONString(shell) + "); const signal=status & 127; $.exit(status === -1 ? 1 : signal === 0 ? (status >> 8) & 255 : 128 + signal);"
	return []string{"/usr/bin/osascript", "-l", "JavaScript", "-e", script}
}

// The pinned template uses json.dumps with ASCII escapes and literal shell
// redirections. Preserve its encoding before comparing the loaded script.
func launchAgentJSONString(value string) string {
	encoded, _ := jsonv2.Marshal(value)
	var literal strings.Builder
	for _, r := range string(encoded) {
		switch {
		case r < 0x7f:
			literal.WriteRune(r)
		case r <= 0xffff:
			fmt.Fprintf(&literal, "\\u%04x", r)
		default:
			high, low := utf16.EncodeRune(r)
			fmt.Fprintf(&literal, "\\u%04x\\u%04x", high, low)
		}
	}
	return literal.String()
}

type launchAgentDefinition struct {
	Label, Program, WorkingDirectory   string
	ProgramArguments                   []string
	EnvironmentVariables               map[string]string
	KeepAlive                          map[string]*bool
	LimitLoadToSessionType             []string
	RunAtLoad                          bool
	ThrottleInterval, ExitTimeOut      int
	SoftResourceLimits                 map[string]uint64
	StandardOutPath, StandardErrorPath string
}

type loadedLaunchAgent struct {
	fields map[string]string
	blocks map[string][]string
}

// launchctl indents the job's fields by one tab. Nested blocks such as
// inherited environment cannot supply evidence for the job itself.
func parseLoadedLaunchAgent(text, target string) (loadedLaunchAgent, bool) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) < 2 || lines[0] != target+" = {" || lines[len(lines)-1] != "}" {
		return loadedLaunchAgent{}, false
	}
	job := loadedLaunchAgent{fields: make(map[string]string), blocks: make(map[string][]string)}
	for i := 1; i < len(lines)-1; i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "\t\t") {
			return loadedLaunchAgent{}, false
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "\t"), " = ")
		if !ok || key == "" {
			return loadedLaunchAgent{}, false
		}
		if _, exists := job.fields[key]; exists {
			return loadedLaunchAgent{}, false
		}
		if _, exists := job.blocks[key]; exists {
			return loadedLaunchAgent{}, false
		}
		if value != "{" {
			job.fields[key] = value
			continue
		}
		job.blocks[key] = nil
		for i++; i < len(lines)-1 && strings.HasPrefix(lines[i], "\t\t"); i++ {
			job.blocks[key] = append(job.blocks[key], strings.TrimPrefix(lines[i], "\t\t"))
		}
		if i >= len(lines)-1 || lines[i] != "\t}" {
			return loadedLaunchAgent{}, false
		}
	}
	return job, true
}

func (loaded loadedLaunchAgent) match(domain, home string, job launchAgentDefinition) (int, bool) {
	fields := loaded.fields
	if fields["state"] != "running" || fields["path"] != launchAgentPath(home) ||
		fields["program"] != "/usr/bin/osascript" || !slices.Equal(loaded.blocks["arguments"], job.ProgramArguments) ||
		!slices.Equal(loaded.blocks["keepalive"], []string{"successful exit = false"}) {
		return 0, false
	}
	domainKind, uid, _ := strings.Cut(domain, "/")
	if ownerDomain := fields["domain"]; ownerDomain != "" && ownerDomain != domain && !strings.HasPrefix(ownerDomain, domain+" [") ||
		fields["type"] != "" && fields["type"] != "LaunchAgent" ||
		fields["uid"] != "" && fields["uid"] != uid ||
		fields["username"] != "" || fields["group"] != "" || fields["root directory"] != "" ||
		domainKind != "gui" && domainKind != "user" {
		return 0, false
	}
	for field, expected := range map[string]string{
		"working directory": job.WorkingDirectory,
		"stdout path":       job.StandardOutPath, "stderr path": job.StandardErrorPath,
	} {
		if got, exists := fields[field]; exists && got != expected {
			return 0, false
		}
	}
	env := make(map[string]string)
	for _, line := range loaded.blocks["environment"] {
		key, value, ok := strings.Cut(line, " => ")
		if !ok || key == "" {
			return 0, false
		}
		if _, exists := env[key]; exists {
			return 0, false
		}
		env[key] = value
	}
	if env["HERMES_HOME"] != home || env["HERMES_SUPERVISED_CHILD"] != "1" {
		return 0, false
	}
	// launchd adds XPC_SERVICE_NAME to the job environment.
	if env["XPC_SERVICE_NAME"] == launchAgentKey {
		delete(env, "XPC_SERVICE_NAME")
	}
	if !maps.Equal(env, job.EnvironmentVariables) {
		return 0, false
	}
	pid, err := strconv.Atoi(fields["pid"])
	return pid, err == nil && pid > 1
}

type launchAgentReader struct {
	plistJSON func(context.Context, []byte) ([]byte, error)
	printJob  func(context.Context, string) ([]byte, error)
	parent    func(int, uint32) (int, error)
}

func readServiceBinding(ctx context.Context, home string, peer controlPeer) (serviceBinding, error) {
	reader := launchAgentReader{
		plistJSON: func(ctx context.Context, data []byte) ([]byte, error) {
			cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
			cmd.Stdin = bytes.NewReader(data)
			return cmd.Output()
		},
		printJob: func(ctx context.Context, target string) ([]byte, error) {
			return exec.CommandContext(ctx, "/bin/launchctl", "print", target).Output()
		},
		parent: func(pid int, uid uint32) (int, error) {
			info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
			if err != nil || int(info.Proc.P_pid) != pid || info.Eproc.Ucred.Uid != uid {
				return 0, agent.ErrGatewayUnsupported
			}
			return int(info.Eproc.Ppid), nil
		},
	}
	return reader.binding(ctx, home, peer)
}

func (r launchAgentReader) binding(ctx context.Context, home string, peer controlPeer) (serviceBinding, error) {
	invalid := agent.ErrGatewayUnsupported
	// launchctl prints each field and each argument on a separate line.
	if strings.ContainsRune(home, '\n') {
		return serviceBinding{}, invalid
	}
	data, err := readOwnedGatewayFile(launchAgentPath(home), 512<<10, 0022, 0)
	if err != nil {
		return serviceBinding{}, invalid
	}
	raw, err := r.plistJSON(ctx, data)
	var job launchAgentDefinition
	if err != nil || jsonv2.Unmarshal(raw, &job, jsonv2.RejectUnknownMembers(true)) != nil ||
		job.Label != launchAgentKey || job.WorkingDirectory != home ||
		job.EnvironmentVariables["HERMES_HOME"] != home || job.EnvironmentVariables["HERMES_SUPERVISED_CHILD"] != "1" ||
		!slices.Equal(job.ProgramArguments, stockLaunchAgent(home)) ||
		job.Program != "" && job.Program != job.ProgramArguments[0] {
		return serviceBinding{}, invalid
	}
	successfulExit := job.KeepAlive["SuccessfulExit"]
	if len(job.KeepAlive) != 1 || successfulExit == nil || *successfulExit {
		return serviceBinding{}, invalid
	}
	for limit := range job.SoftResourceLimits {
		if limit != "NumberOfFiles" {
			return serviceBinding{}, invalid
		}
	}
	// A managed Python update can replace the launcher without changing
	// the job arguments. Verify the same stock script used on Linux.
	root, err := filepath.EvalSymlinks(filepath.Join(home, "hermes-agent"))
	if err != nil {
		return serviceBinding{}, invalid
	}
	launcher := verifyGatewayLauncher(filepath.Join(root, ".hermes/bin/hermes"), gatewayDeployment{
		root: root, resolveExecutable: filepath.EvalSymlinks,
		readLauncher: func(path string) ([]byte, error) {
			return readOwnedGatewayFile(path, 64<<10, 0022, 0100)
		},
	})
	info, err := os.Stat(launcher.resolvedInterpreter)
	if !launcher.verified || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return serviceBinding{definition: launcher.path}, invalid
	}
	stat := info.Sys().(*syscall.Stat_t)
	owner := ""
	main := 0
	var configuration [32]byte
	for _, kind := range []string{"gui", "user"} {
		domain := fmt.Sprintf("%s/%d", kind, peer.uid)
		out, err := r.printJob(ctx, domain+"/"+launchAgentKey)
		if err != nil {
			continue
		}
		loaded, observed := parseLoadedLaunchAgent(string(out), domain+"/"+launchAgentKey)
		if !observed {
			return serviceBinding{}, invalid
		}
		identity := serviceBinding{definition: loaded.fields["path"]}
		config, err := gatewayConfigurationDigest(struct {
			Deployment                                             [3]string
			Device                                                 int32
			Inode                                                  uint64
			Plist                                                  launchAgentDefinition
			Arguments, Environment, KeepAlive                      []string
			Program, WorkingDirectory, MinimumRuntime, ExitTimeout string
		}{
			[3]string{root, launcher.interpreter, launcher.resolvedInterpreter}, stat.Dev, stat.Ino,
			job, loaded.blocks["arguments"], sortedCopy(loaded.blocks["environment"]), loaded.blocks["keepalive"],
			loaded.fields["program"], loaded.fields["working directory"], loaded.fields["minimum runtime"], loaded.fields["exit timeout"],
		})
		if err != nil {
			return identity, invalid
		}
		identity.configuration = config
		pid, valid := loaded.match(domain, home, job)
		if !valid || main != 0 && (pid != main || configuration != config) {
			return identity, invalid
		}
		if main == 0 {
			main, owner, configuration = pid, domain, config
		}
	}
	if main == 0 {
		return serviceBinding{}, invalid
	}
	// The installed command is osascript -> stderr_timestamp -> gateway.
	current := peer.pid
	for range 2 {
		parent, err := r.parent(current, peer.uid)
		if err != nil || parent <= 1 {
			return serviceBinding{}, invalid
		}
		current = parent
	}
	if current != main {
		return serviceBinding{}, invalid
	}
	return serviceBinding{service: launchAgent, uid: peer.uid, home: home, domain: owner, key: launchAgentKey, definition: launchAgentPath(home), configuration: configuration}, nil
}
