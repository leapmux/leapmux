package developertools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"golang.org/x/sys/unix"
)

const (
	darwinShellVerificationFlag = "--internal-setup-shell-verification"
	maxDarwinProbeRequest       = 1 << 20
	darwinProbeShutdownTimeout  = 5 * time.Second
)

const (
	darwinProbeFailed byte = iota + 1
	darwinProbeChanged
	darwinProbeUnprovable
	darwinProbeSucceeded
)

type darwinShellProbeRequest struct {
	Probe       verificationProbe
	Executable  string
	Invocation  string
	Home        string
	Hash        string
	Environment []string
	Inputs      []darwinReviewedProbeInput
}

type darwinReviewedProbeInput struct {
	Path       string
	Revision   string
	Executable bool
}

func prepareDarwinShellImage(ctx context.Context, v shellVerification) (verificationExecutable, *os.File, darwinVerificationImage, error) {
	target, err := verificationExecutableForProbe(ctx, v)
	if err != nil {
		return target, nil, darwinVerificationImage{}, err
	}
	file, err := openVerificationExecutable(target)
	if err != nil {
		return target, nil, darwinVerificationImage{}, err
	}
	image, err := inspectDarwinVerificationImage(ctx, file, target.object.digest)
	if err != nil {
		_ = file.Close()
		return target, nil, image, err
	}
	if err := v.recheck(ctx); err != nil {
		_ = file.Close()
		return target, nil, image, err
	}
	return target, file, image, nil
}

func runProgramVerification(ctx context.Context, v shellVerification, account Account, args, env []string) ([]byte, error, error) {
	target, executable, image, err := prepareDarwinShellImage(ctx, v)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = executable.Close() }()
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = reader.Close() }()
	defer func() { _ = writer.Close() }()
	discard, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = discard.Close() }()
	argv := append([]string{v.profile.installation.Executable}, args...)
	cmd := exec.Cmd{Env: env, Dir: account.Home}
	child, err := image.start(ctx, executable, target.resolved, account.Home, argv, cmd.Environ(), []*os.File{discard, writer, discard}, true)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = child.Close()
		_ = child.Wait()
	}()
	_ = writer.Close()
	stop := context.AfterFunc(ctx, func() { _ = reader.Close() })
	defer stop()
	var output scriptOutput
	if _, err := io.Copy(&output, reader); err != nil {
		return output.buffer.Bytes(), err, nil
	}
	return output.buffer.Bytes(), child.Wait(), nil
}

type darwinShellSupervisor struct {
	wait  func() error
	close func() error
}

func (p *darwinShellSupervisor) Wait() error  { return p.wait() }
func (p *darwinShellSupervisor) Close() error { return p.close() }

func ownDarwinShellSupervisor(child *darwinVerificationProcess, request, result *os.File) *darwinShellSupervisor {
	done := make(chan struct{})
	var outcome error
	go func() {
		defer close(done)
		defer func() { _ = result.Close() }()
		waitErr := child.Wait()
		var status [1]byte
		if _, err := io.ReadFull(result, status[:]); err != nil {
			outcome = errors.Join(waitErr, err)
			return
		}
		switch status[0] {
		case darwinProbeSucceeded:
			outcome = waitErr
		case darwinProbeChanged:
			outcome = ErrReviewChanged
		case darwinProbeUnprovable:
			outcome = errVerificationImageUnprovable
		default:
			outcome = errors.Join(waitErr, errors.New("the shell verification probe failed"))
		}
	}()
	return &darwinShellSupervisor{
		wait: func() error {
			<-done
			return outcome
		},
		close: sync.OnceValue(func() error {
			// EOF lets the supervisor cancel and reap the shell before it
			// exits. Retain the process owner for an unresponsive helper.
			_ = request.Close()
			timer := time.NewTimer(darwinProbeShutdownTimeout)
			defer timer.Stop()
			select {
			case <-done:
			case <-timer.C:
			}
			return child.Close()
		}),
	}
}

func startTerminalVerification(ctx context.Context, terminal pty.Pty, v shellVerification, account Account, probe verificationProbe, _, env []string) (verificationProcess, *os.File, error) {
	unixTerminal, ok := terminal.(pty.UnixPty)
	if !ok {
		return nil, nil, errors.New("shell verification requires a Unix terminal")
	}
	target, err := verificationExecutableForProbe(ctx, v)
	if err != nil {
		return nil, nil, err
	}
	executable, err := openVerificationExecutable(target)
	if err != nil {
		return nil, nil, err
	}
	started := false
	defer func() {
		if !started {
			_ = executable.Close()
		}
	}()
	// The PTY supervisor needs to become the controlling session leader
	// before it spawns the shell. A spawn with SETSID and duplicated PTY
	// descriptors would leave /dev/tty unavailable in the shell.
	selfPath, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	self, err := os.Open(selfPath)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = self.Close() }()
	selfImage, err := inspectDarwinVerificationImage(ctx, self, "")
	if err != nil {
		return nil, nil, err
	}
	if err := selfImage.checkProcess(os.Getpid()); err != nil {
		return nil, nil, err
	}
	requestReader, requestWriter, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = requestReader.Close() }()
	defer func() {
		if !started {
			_ = requestWriter.Close()
		}
	}()
	resultReader, resultWriter, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resultWriter.Close() }()
	defer func() {
		if !started {
			_ = resultReader.Close()
		}
	}()
	if err := v.recheck(ctx); err != nil {
		return nil, nil, err
	}
	slave := unixTerminal.Slave()
	descriptors := []*os.File{slave, slave, slave, requestReader, resultWriter, executable}
	child, err := selfImage.start(context.WithoutCancel(ctx), self, selfPath, account.Home,
		[]string{selfPath, darwinShellVerificationFlag}, nil, descriptors, true)
	if err != nil {
		return nil, nil, err
	}
	request := darwinShellProbeRequest{
		Probe: probe, Executable: target.resolved, Invocation: v.profile.installation.Executable,
		Home: account.Home, Hash: target.object.digest, Environment: (&exec.Cmd{Env: env, Dir: account.Home}).Environ(),
	}
	for _, input := range v.inputs {
		request.Inputs = append(request.Inputs, darwinReviewedProbeInput{
			Path: input.path, Revision: input.revision, Executable: input.executable,
		})
	}
	owner := ownDarwinShellSupervisor(child, requestWriter, resultReader)
	stopOnCancel := context.AfterFunc(ctx, func() { _ = requestWriter.Close() })
	if err := json.NewEncoder(requestWriter).Encode(request); err != nil {
		stopOnCancel()
		_ = owner.Close()
		_ = owner.Wait()
		return nil, nil, err
	}
	started = true
	return &darwinShellSupervisor{
		wait: owner.Wait,
		close: func() error {
			stopOnCancel()
			return owner.Close()
		},
	}, executable, nil
}

// RunShellVerificationHelper handles the private, one-probe PTY entry point.
// The parent passes the reviewed shell descriptor and typed probe through
// inherited descriptors. The command line carries no executable or shell code.
func RunShellVerificationHelper(args []string) (int, bool) {
	if len(args) != 1 || args[0] != darwinShellVerificationFlag {
		return 0, false
	}
	if err := runDarwinShellVerificationHelper(); err != nil {
		return 1, true
	}
	return 0, true
}

func runDarwinShellVerificationHelper() (failure error) {
	const requestFD, resultFD, executableFD = 3, 4, 5
	// Only use inherited pipes at this early entry point. A normal CLI
	// invocation can never supply a probe in command-line arguments.
	for _, fd := range []int{requestFD, resultFD} {
		var stat unix.Stat_t
		if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFIFO {
			return errors.New("the shell verification helper requires its inherited pipes")
		}
	}
	input := os.NewFile(requestFD, "verification request")
	result := os.NewFile(resultFD, "verification result")
	file := os.NewFile(executableFD, "reviewed shell")
	defer func() { _ = input.Close() }()
	defer func() { _ = result.Close() }()
	defer func() { _ = file.Close() }()
	defer func() {
		var code byte
		switch {
		case failure == nil:
			code = darwinProbeSucceeded
		case errors.Is(failure, ErrReviewChanged):
			code = darwinProbeChanged
		case errors.Is(failure, errVerificationImageUnprovable):
			code = darwinProbeUnprovable
		default:
			code = darwinProbeFailed
		}
		_, _ = result.Write([]byte{code})
	}()
	var request darwinShellProbeRequest
	if err := json.NewDecoder(io.LimitReader(input, maxDarwinProbeRequest)).Decode(&request); err != nil {
		return err
	}
	if !filepath.IsAbs(request.Executable) || !filepath.IsAbs(request.Invocation) ||
		!filepath.IsAbs(request.Home) || len(request.Hash) != 64 ||
		(request.Probe.Spelling != "leapmux" && request.Probe.Spelling != "lmx") {
		return errors.New("the shell verification request is incomplete")
	}
	switch request.Probe.Shell {
	case pb.SetupShell_SETUP_SHELL_BASH, pb.SetupShell_SETUP_SHELL_ZSH, pb.SetupShell_SETUP_SHELL_ELVISH:
	default:
		return errors.New("the shell verification request has no interactive probe")
	}
	args, env, _, err := request.Probe.arguments(request.Environment)
	if err != nil {
		return err
	}
	if err := unix.IoctlSetInt(int(os.Stdin.Fd()), unix.TIOCSCTTY, 0); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), ShellVerificationProbeTimeout)
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, input)
		cancel()
	}()
	image, err := inspectDarwinVerificationImage(ctx, file, request.Hash)
	if err != nil {
		return err
	}
	var evidence shellVerification
	for _, input := range request.Inputs {
		evidence.inputs = append(evidence.inputs, verificationProbeInput{
			path: input.Path, revision: input.Revision, executable: input.Executable,
		})
	}
	if err := evidence.recheck(ctx); err != nil {
		return err
	}
	argv := append([]string{request.Invocation}, args...)
	cmd := exec.Cmd{Env: env, Dir: request.Home}
	child, err := image.start(ctx, file, request.Executable, request.Home, argv, cmd.Environ(),
		[]*os.File{os.Stdin, os.Stdout, os.Stderr}, false)
	if err != nil {
		return err
	}
	defer func() { _ = child.Close() }()
	return child.Wait()
}
