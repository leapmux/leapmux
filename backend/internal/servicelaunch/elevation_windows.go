//go:build windows

package servicelaunch

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	ole "github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"

	"github.com/leapmux/leapmux/lifecycle"
)

const nativeHelperPipePrefix = `\\.\pipe\leapmux-native-`
const nativeHelperFlag = "--native-service-helper"

type nativeOperation string

const (
	nativeGrantServiceRight      nativeOperation = "grant-service-right"
	nativePreparedInstallService nativeOperation = "install-prepared-service"
	nativePreparedInstallTask    nativeOperation = "install-prepared-task"
	nativeInstallService         nativeOperation = "install-service"
	nativeRemoveService          nativeOperation = "remove-service"
	nativeInstallTask            nativeOperation = "install-task"
	nativeRemoveTask             nativeOperation = "remove-task"
)

type nativeOperationRequest struct {
	Directory     windows.Handle  `json:"directory"`
	Specification string          `json:"specification"`
	Operation     nativeOperation `json:"operation"`
	Spec          LaunchSpec      `json:"spec"`
	Password      []byte          `json:"password"`
}

type nativeOperationReply struct {
	Code  uint32 `json:"code"`
	Error string `json:"error"`
}

type windowsOperationError struct {
	code    uint32
	message string
}

func (e *windowsOperationError) Error() string      { return e.message }
func (e *windowsOperationError) ErrorCode() uintptr { return uintptr(e.code) }
func (e *windowsOperationError) Unwrap() error {
	if e.code == 0 {
		return nil
	}
	return syscall.Errno(e.code)
}

// runElevatedOperation passes one request through an account/admin-restricted
// pipe. The process command line carries only the pipe name and parent process
// identity, including its PID and creation time.
func runElevatedOperation(ctx context.Context, request nativeOperationRequest) (result error) {
	helper, err := os.Executable()
	if err != nil {
		return err
	}
	return runElevatedOperationWithHelper(ctx, helper, request)
}

func runElevatedOperationWithHelper(ctx context.Context, helper string, request nativeOperationRequest) (result error) {
	op, err := prepareNativeOperation(ctx, helper, request)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, op.Close()) }()
	return op.Commit(ctx)
}

type preparedNativeOperation struct {
	directory  *os.File
	connection net.Conn
	reader     *bufio.Reader
	process    windows.Handle
	local      func(context.Context) error
	finished   bool
}

// The caller owns any password used by an in-process operation until Close.
func prepareNativeOperation(ctx context.Context, helper string, request nativeOperationRequest) (_ *preparedNativeOperation, result error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateNativeOperation(request, lifecycle.CurrentAccountID()); err != nil {
		return nil, err
	}
	p := &preparedNativeOperation{}
	defer p.closeOnFailure(&result)
	// Removal identifies the native definition by account and instance.
	// It checks the registered owner and stopped state even after a move.
	if !request.Operation.removal() {
		directory, err := holdDataDirectory(request.Spec.DataDirectory)
		if err != nil {
			return nil, err
		}
		p.directory = directory
		request.Directory = windows.Handle(directory.Fd())
	}
	request.setSpecification()
	if request.Operation.install() && (!localServicePath(request.Spec.Executable) || !localServicePath(request.Specification)) {
		return nil, errDrive
	}
	request.Spec.RuntimeArguments = nil
	request.Spec.RuntimeEnvironment = nil
	request.Spec.EnvironmentFile = nil
	if windows.GetCurrentProcessToken().IsElevated() {
		// An elevated caller runs the operation in-process instead of starting
		// helper. The installation still registers helper, as the helper
		// process would require of itself, so both paths enforce one rule.
		if request.Operation.install() && !sameWindowsFile(helper, request.Spec.Executable) {
			return nil, errors.New("the native installation request must run this LeapMux executable")
		}
		p.local = func(ctx context.Context) error { return executeNativeOperation(ctx, request) }
		return p, nil
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	pipe := nativeHelperPipePrefix + hex.EncodeToString(nonce[:])
	sid := lifecycle.CurrentAccountID()
	listener, err := winio.ListenPipe(pipe, &winio.PipeConfig{
		SecurityDescriptor: "O:" + sid + "G:" + sid + "D:P(D;;GA;;;NU)(A;;GA;;;" + sid + ")(A;;GA;;;BA)(A;;GA;;;SY)",
		InputBufferSize:    65536, OutputBufferSize: 65536,
	})
	if err != nil {
		return nil, err
	}
	defer func() { result = errors.Join(result, listener.Close()) }()
	p.process, err = launchElevatedHelper(helper, pipe, os.Getpid())
	if err != nil {
		return nil, err
	}
	expected, err := windows.GetProcessId(p.process)
	if err != nil {
		return nil, err
	}
	prepareCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(prepareCtx, func() { _ = listener.Close() })
	defer stop()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return nil, errors.Join(err, prepareCtx.Err())
		}
		peer, err := pipePeerProcess(conn, true)
		if err == nil && peer == expected {
			p.connection = conn
			break
		}
		_ = conn.Close()
		if err != nil {
			return nil, err
		}
	}
	p.reader = bufio.NewReaderSize(p.connection, 65536)
	if err := p.exchange(prepareCtx, request); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *preparedNativeOperation) closeOnFailure(result *error) {
	if *result != nil {
		*result = errors.Join(*result, p.Close())
	}
}

func (p *preparedNativeOperation) exchange(ctx context.Context, message any) error {
	conn := p.connection
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := json.NewEncoder(p.connection).Encode(message); err != nil {
		return errors.Join(err, ctx.Err())
	}
	var reply nativeOperationReply
	if err := readNativeMessage(p.reader, &reply); err != nil {
		return errors.Join(err, ctx.Err())
	}
	if reply.Error != "" || reply.Code != 0 {
		return &windowsOperationError{code: reply.Code, message: reply.Error}
	}
	return ctx.Err()
}

func (p *preparedNativeOperation) check() error {
	if p.finished {
		return errUnprepared
	}
	if p.directory != nil {
		if err := verifyDataDirectory(windows.Handle(p.directory.Fd()), p.directory.Name()); err != nil {
			return err
		}
	}
	if p.local != nil {
		return nil
	}
	state, err := windows.WaitForSingleObject(p.process, 0)
	if err != nil {
		return err
	}
	if state != uint32(windows.WAIT_TIMEOUT) {
		return errors.New("the prepared helper exited before shutdown")
	}
	peer, err := pipePeerProcess(p.connection, true)
	if err != nil {
		return err
	}
	pid, err := windows.GetProcessId(p.process)
	if err != nil || peer != pid {
		return errors.New("the prepared helper connection changed")
	}
	return nil
}

type nativeDecision struct {
	Commit bool `json:"commit"`
}

func (p *preparedNativeOperation) Commit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.check(); err != nil {
		return err
	}
	p.finished = true
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if p.local != nil {
		return p.local(ctx)
	}
	return p.exchange(ctx, nativeDecision{Commit: true})
}

func (p *preparedNativeOperation) Close() error {
	var result error
	if p.connection != nil {
		if !p.finished {
			if err := p.connection.SetWriteDeadline(time.Now().Add(5 * time.Second)); err == nil {
				result = json.NewEncoder(p.connection).Encode(nativeDecision{})
			}
		}
		result = errors.Join(result, p.connection.Close())
		p.connection = nil
	}
	if p.process != 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		result = errors.Join(result, waitNativeHelper(ctx, p.process), windows.CloseHandle(p.process))
		p.process = 0
	}
	if p.directory != nil {
		result = errors.Join(result, p.directory.Close())
		p.directory = nil
	}
	p.local = nil
	p.finished = true
	return result
}

func pipePeerProcess(connection net.Conn, client bool) (uint32, error) {
	file, ok := connection.(interface{ Fd() uintptr })
	if !ok {
		return 0, fmt.Errorf("the native pipe does not expose its authenticated handle")
	}
	var process uint32
	var err error
	if client {
		err = windows.GetNamedPipeClientProcessId(windows.Handle(file.Fd()), &process)
	} else {
		err = windows.GetNamedPipeServerProcessId(windows.Handle(file.Fd()), &process)
	}
	if err != nil {
		return 0, err
	}
	if process == 0 {
		return 0, fmt.Errorf("the native pipe peer has no process identity")
	}
	return process, nil
}

func (op nativeOperation) install() bool {
	switch op {
	case nativeInstallService, nativeInstallTask, nativePreparedInstallService, nativePreparedInstallTask:
		return true
	default:
		return false
	}
}

// The saved path belongs to the requesting account. The helper must never
// resolve it in the approving account's profile or open the file as administrator.
// managedRun verifies the private file and its exact location as the service user.
func (r *nativeOperationRequest) setSpecification() {
	if r.Operation.install() {
		r.Specification = lifecycle.PathsOf(r.Spec.DataDirectory).ServiceSpec
	}
}

func validateNativeOperation(request nativeOperationRequest, account string) error {
	if !request.Operation.removal() {
		if !localServicePath(request.Spec.DataDirectory) {
			return errDrive
		}
		canonical, err := lifecycle.CanonicalDir(request.Spec.DataDirectory)
		if err != nil || canonical != request.Spec.DataDirectory {
			return errChangedData
		}
	}
	return validateNativeIdentity(request, account)
}

func validateNativeIdentity(request nativeOperationRequest, account string) error {
	spec := request.Spec
	if err := ValidateLaunchSpec(spec); err != nil {
		return err
	}
	if filepath.Clean(spec.DataDirectory) != spec.DataDirectory || account != spec.AccountID || spec.InstanceID != lifecycle.NewInstanceID(account, spec.Mode, spec.DataDirectory).String() {
		return fmt.Errorf("the native request does not match its originating account and data directory")
	}
	if err := verifyWindowsAccount(spec); err != nil {
		return err
	}
	switch request.Operation {
	case nativeInstallService, nativePreparedInstallService, nativeGrantServiceRight, nativeRemoveService:
		if spec.Startup != lifecycle.StartupBoot {
			return fmt.Errorf("a Windows service requires boot startup")
		}
	case nativeInstallTask, nativePreparedInstallTask, nativeRemoveTask:
		if spec.Startup != lifecycle.StartupLogin {
			return fmt.Errorf("a Windows task requires login startup")
		}
	default:
		return fmt.Errorf("the native operation is not supported")
	}
	needsPassword := request.Operation.install() && spec.Startup == lifecycle.StartupBoot
	if needsPassword && len(request.Password) == 0 {
		return fmt.Errorf("service setup requires the selected account password")
	}
	if !needsPassword && len(request.Password) != 0 {
		return fmt.Errorf("this native operation does not accept a password")
	}
	return nil
}

type nativeOperationActions struct {
	grant          func(LaunchSpec, string) error
	logon          func(LaunchSpec, []byte, uint32) error
	installService func(context.Context, LaunchSpec, []byte, string) error
	removeService  func(context.Context, LaunchSpec) error
	installTask    func(context.Context, LaunchSpec, string) error
	removeTask     func(context.Context, LaunchSpec) error
}

func executeNativeOperation(ctx context.Context, request nativeOperationRequest) error {
	actions := nativeOperationActions{
		grant: grantWindowsLogonRight, logon: validateWindowsLogon,
		installService: upsertWindowsService, removeService: removeWindowsService,
		installTask: upsertWindowsTaskAt, removeTask: removeWindowsTask,
	}
	return actions.execute(ctx, request)
}

func (a nativeOperationActions) execute(ctx context.Context, request nativeOperationRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch request.Operation {
	case nativeGrantServiceRight:
		return a.grant(request.Spec, "SeServiceLogonRight")
	case nativePreparedInstallService:
		if err := a.logon(request.Spec, request.Password, 5); err != nil {
			return err
		}
		return a.installService(ctx, request.Spec, request.Password, request.Specification)
	case nativePreparedInstallTask, nativeInstallTask:
		return a.installTask(ctx, request.Spec, request.Specification)
	case nativeInstallService:
		if err := a.grant(request.Spec, "SeServiceLogonRight"); err != nil {
			return err
		}
		if err := a.logon(request.Spec, request.Password, 5); err != nil {
			return err
		}
		return a.installService(ctx, request.Spec, request.Password, request.Specification)
	case nativeRemoveService:
		return a.removeService(ctx, request.Spec)
	case nativeRemoveTask:
		return a.removeTask(ctx, request.Spec)
	default:
		return fmt.Errorf("the native operation is not supported")
	}
}

// RunNativeHelper handles only the private elevation entry. Ordinary command
// dispatch and agent helpers keep their existing entrypoints.
func RunNativeHelper(args []string) (bool, error) {
	if len(args) == 0 || args[0] != nativeHelperFlag {
		return false, nil
	}
	if len(args) != 6 || args[2] != "--parent-pid" || args[4] != "--parent-start" || !strings.HasPrefix(args[1], nativeHelperPipePrefix) {
		return true, fmt.Errorf("invalid native helper invocation")
	}
	suffix := strings.TrimPrefix(args[1], nativeHelperPipePrefix)
	if decoded, err := hex.DecodeString(suffix); err != nil || len(decoded) != 16 {
		return true, fmt.Errorf("invalid native helper pipe")
	}
	parent, err := strconv.ParseUint(args[3], 10, 32)
	if err != nil || parent == 0 {
		return true, fmt.Errorf("invalid native helper parent")
	}
	parentStart, err := strconv.ParseUint(args[5], 10, 64)
	if err != nil || parentStart == 0 {
		return true, fmt.Errorf("invalid native helper parent creation time")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	connection, err := winio.DialPipeContext(ctx, args[1])
	if err != nil {
		return true, err
	}
	defer func() { _ = connection.Close() }()
	checks := nativeHelperChecks{
		owner:   nativePipeOwner,
		peer:    func(c net.Conn) (uint32, error) { return pipePeerProcess(c, false) },
		account: nativeParentAccount, executable: sameWindowsExecutable,
	}
	return true, serveNativeHelper(ctx, connection, uint32(parent), parentStart, checks, executeNativeOperation, func() { os.Exit(1) })
}

func nativePipeOwner(connection net.Conn) (string, error) {
	file, ok := connection.(interface{ Fd() uintptr })
	if !ok {
		return "", errors.New("the native pipe has no security handle")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return "", errors.New("the native pipe has no owner")
	}
	return owner.String(), nil
}

type nativeHelperChecks struct {
	owner      func(net.Conn) (string, error)
	peer       func(net.Conn) (uint32, error)
	account    func(uint32, uint64) (string, error)
	executable func(string) bool
}

func serveNativeHelper(ctx context.Context, connection net.Conn, parent uint32, parentStart uint64, checks nativeHelperChecks, execute func(context.Context, nativeOperationRequest) error, terminate func()) error {
	peer, err := checks.peer(connection)
	if err != nil || peer != parent {
		return fmt.Errorf("the native pipe server does not match the invoking process")
	}
	account, err := checks.account(peer, parentStart)
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := connection.SetDeadline(deadline); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(connection, 16<<20)
	var request nativeOperationRequest
	defer func() { clear(request.Password) }()
	if err := readNativeMessage(reader, &request); err != nil {
		return err
	}
	if request.Spec.RuntimeArguments != nil || request.Spec.RuntimeEnvironment != nil || request.Spec.EnvironmentFile != nil {
		return errors.New("a native helper cannot accept runtime overrides")
	}
	owner, err := checks.owner(connection)
	if err != nil || owner != account || owner != request.Spec.AccountID {
		return rejectPreparation(connection, errors.New("the native pipe owner does not match the requesting account"))
	}
	if err := validateNativeIdentity(request, account); err != nil {
		return err
	}
	if request.Operation.install() {
		path := request.Specification
		if !localServicePath(path) || filepath.Base(path) != "service.yaml" || strings.ContainsAny(path, "\x00\r\n\"") {
			return rejectPreparation(connection, errStateLocation)
		}
	} else if request.Specification != "" {
		return rejectPreparation(connection, errStateLocation)
	}
	var directory windows.Handle
	if !request.Operation.removal() {
		if !localServicePath(request.Spec.DataDirectory) {
			return rejectPreparation(connection, errDrive)
		}
		directory, err = parentDirectory(peer, parentStart, request.Directory)
		if err != nil {
			return rejectPreparation(connection, errOpenData)
		}
		defer func() { _ = windows.CloseHandle(directory) }()
		if err := verifyDataDirectory(directory, request.Spec.DataDirectory); err != nil {
			return rejectPreparation(connection, errChangedData)
		}
	} else if request.Directory != 0 {
		return rejectPreparation(connection, errChangedData)
	}
	if request.Operation.install() && !checks.executable(request.Spec.Executable) {
		return errors.New("the native installation request must run this LeapMux executable")
	}
	if err := json.NewEncoder(connection).Encode(nativeOperationReply{}); err != nil {
		return err
	}
	// Other prompts and the shutdown wait can exceed the I/O deadline.
	// Only the parent holds the other endpoint. Its exit also ends this read.
	if err := connection.SetDeadline(time.Time{}); err != nil {
		return err
	}
	var decision nativeDecision
	if err := readNativeMessage(reader, &decision); err != nil {
		return errors.New("invalid native helper decision")
	}
	if !decision.Commit {
		return nil
	}
	confirmedAccount, err := checks.account(peer, parentStart)
	if err != nil {
		return err
	}
	if confirmedAccount != account {
		return errors.New("the native helper parent account changed")
	}
	if directory != 0 {
		if err := verifyDataDirectory(directory, request.Spec.DataDirectory); err != nil {
			return rejectPreparation(connection, errChangedData)
		}
	}
	execution, finish := context.WithTimeout(context.Background(), 2*time.Minute)
	defer finish()
	deadline, _ = execution.Deadline()
	if err := connection.SetWriteDeadline(deadline); err != nil {
		return err
	}
	// A configuration helper must not outlive its parent while a native call
	// blocks. Closing the private pipe ends this helper process; it never ends
	// an application service. A partially completed install remains repairable.
	var complete atomic.Bool
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		if _, err := reader.ReadByte(); err == nil || !complete.Load() {
			// Any input after commit violates the protocol. A read failure
			// during execution also means the parent can no longer receive a reply.
			finish()
			_ = connection.Close()
			terminate()
		}
	}()
	stopDeadline := context.AfterFunc(execution, func() {
		if errors.Is(execution.Err(), context.DeadlineExceeded) && !complete.Load() {
			terminate()
		}
	})
	defer stopDeadline()
	operationErr := execute(execution, request)
	complete.Store(true)
	reply := nativeOperationReply{}
	if operationErr != nil {
		reply.Code = credentialErrorCode(operationErr)
		if reply.Code == 0 {
			reply.Error = nativeFailureMessage(string(request.Operation), operationErr)
		} else {
			reply.Error = fmt.Sprintf("Windows could not complete %s (code %d): %v", request.Operation, reply.Code, syscall.Errno(reply.Code))
		}
		switch reply.Code {
		case 1326, 1330, 1907, 1331, 1385:
			reply.Error += ": " + credentialErrorClass(operationErr)
		}
	}
	writeErr := json.NewEncoder(connection).Encode(reply)
	closeErr := connection.Close()
	<-watcherDone
	return errors.Join(writeErr, closeErr)
}

// Only fixed messages cross the account boundary, never a filesystem error.
func rejectPreparation(connection net.Conn, reason error) error {
	return json.NewEncoder(connection).Encode(nativeOperationReply{Error: reason.Error()})
}

func nativeParentAccount(processID uint32, expectedStart uint64) (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, processID)
	if err != nil {
		return "", err
	}
	defer func() { _ = windows.CloseHandle(process) }()
	created, err := windowsProcessCreation(process)
	if err != nil {
		return "", err
	}
	if created != expectedStart {
		return "", fmt.Errorf("the invoking process identity changed")
	}
	// The native Manager can be hosted by the explicit integration runner.
	// Its account SID is the authority; the helper still verifies the image
	// it installs, and permits only that account's instance namespace.
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return "", err
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}

type shellExecuteInfo struct {
	Size       uint32
	Mask       uint32
	Window     windows.Handle
	Verb       *uint16
	File       *uint16
	Parameters *uint16
	Directory  *uint16
	Show       int32
	Instance   windows.Handle
	IDList     uintptr
	Class      *uint16
	ClassKey   windows.Handle
	HotKey     uint32
	Icon       windows.Handle
	Process    windows.Handle
}

func launchElevatedHelper(executable, pipe string, parent int) (windows.Handle, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	initialized := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if initialized == nil || credentialErrorCode(initialized) == 1 {
		defer ole.CoUninitialize()
	} else if credentialErrorCode(initialized) != 0x80010106 {
		return 0, initialized
	}
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return 0, err
	}
	file, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return 0, err
	}
	created, err := windowsProcessCreation(windows.CurrentProcess())
	if err != nil {
		return 0, err
	}
	arguments := []string{nativeHelperFlag, pipe, "--parent-pid", strconv.Itoa(parent), "--parent-start", strconv.FormatUint(created, 10)}
	quoted := make([]string, len(arguments))
	for index, argument := range arguments {
		quoted[index] = syscall.EscapeArg(argument)
	}
	parameters, err := windows.UTF16PtrFromString(strings.Join(quoted, " "))
	if err != nil {
		return 0, err
	}
	info := shellExecuteInfo{Mask: 0x40 | 0x100, Verb: verb, File: file, Parameters: parameters}
	info.Size = uint32(unsafe.Sizeof(info))
	execute := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")
	success, _, nativeErr := execute.Call(uintptr(unsafe.Pointer(&info)))
	if success == 0 {
		return 0, fmt.Errorf("administrator authorization failed: %w", windowsCallFailure(nativeErr))
	}
	if info.Process == 0 {
		return 0, fmt.Errorf("the Windows authorization returned no elevated helper process")
	}
	return info.Process, nil
}

func windowsProcessCreation(process windows.Handle) (uint64, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		return 0, err
	}
	return uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime), nil
}

func waitNativeHelper(ctx context.Context, process windows.Handle) error {
	for {
		state, err := windows.WaitForSingleObject(process, 100)
		if err != nil {
			return err
		}
		if state == windows.WAIT_OBJECT_0 {
			var code uint32
			if err := windows.GetExitCodeProcess(process, &code); err != nil {
				return err
			}
			if code != 0 {
				return fmt.Errorf("the native helper exited with code %d", code)
			}
			return nil
		}
		if state != uint32(windows.WAIT_TIMEOUT) {
			return fmt.Errorf("the Windows helper returned an invalid process state")
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("the native helper did not finish: %w", err)
		}
	}
}
