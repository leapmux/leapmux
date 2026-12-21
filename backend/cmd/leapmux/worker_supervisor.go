package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/quartz"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/procutil"
)

const workerChildFlag = "--worker-child"
const workerFrameLimit = 1 << 20
const workerPreparationTimeout = time.Minute

var workerIDPattern = regexp.MustCompile("^[0-9a-f]{32}$")
var errWorkerProtocol = errors.New("invalid Worker supervisor message")

type workerLaunch struct {
	SSH, Ephemeral, Container bool
	RestartOperationID        string
}

func takeWorkerLaunch() workerLaunch {
	launch := workerLaunch{SSH: os.Getenv(sshworker.SshManagedEnv) == "1"}
	if launch.SSH {
		launch.Ephemeral = os.Getenv(sshworker.EphemeralSetupEnv) == "1"
		if id := os.Getenv(sshworker.RestartOperationEnv); !launch.Ephemeral && workerIDPattern.MatchString(id) {
			launch.RestartOperationID = id
		}
	} else {
		launch.Container = os.Getenv("LEAPMUX_CONTAINER_WORKER") == "1"
	}
	for _, key := range []string{sshworker.SshManagedEnv, sshworker.EphemeralSetupEnv, "LEAPMUX_CONTAINER_WORKER", sshworker.RestartOperationEnv} {
		_ = os.Unsetenv(key)
	}
	return launch
}

type workerEvent struct {
	Event       string   `json:"event"`
	Argv        []string `json:"argv,omitempty"`
	DataDir     string   `json:"data_dir,omitempty"`
	WorkerID    string   `json:"worker_id,omitempty"`
	OperationID string   `json:"operation_id,omitempty"`
	Container   bool     `json:"container,omitempty"`
	AttemptID   string   `json:"attempt_id,omitempty"`
	Action      string   `json:"action,omitempty"`
}

func (e workerEvent) encode() ([]byte, error) {
	if e.Event == "launch" {
		return json.Marshal(map[string]any{"event": e.Event, "argv": e.Argv, "data_dir": e.DataDir, "worker_id": e.WorkerID, "operation_id": e.OperationID, "container": e.Container})
	}
	return json.Marshal(e)
}

func readWorkerEvent(r *bufio.Reader) (workerEvent, error) {
	var e workerEvent
	line, err := r.ReadSlice('\n')
	if err != nil {
		if err == io.EOF && len(line) == 0 {
			return e, io.EOF
		}
		return e, errWorkerProtocol
	}
	if len(line) > workerFrameLimit || !utf8.Valid(line) {
		return e, errWorkerProtocol
	}
	d := json.NewDecoder(bytes.NewReader(line))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return e, errWorkerProtocol
	}
	values := map[string]any{"event": &e.Event, "argv": &e.Argv, "data_dir": &e.DataDir, "worker_id": &e.WorkerID, "operation_id": &e.OperationID, "container": &e.Container, "attempt_id": &e.AttemptID, "action": &e.Action}
	seen := make(map[string]bool)
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if err != nil || !ok || seen[k] || values[k] == nil {
			return e, errWorkerProtocol
		}
		seen[k] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, values[k]) != nil {
			return e, errWorkerProtocol
		}
		if k == "argv" {
			var args []*string
			if json.Unmarshal(raw, &args) != nil {
				return e, errWorkerProtocol
			}
			for _, arg := range args {
				if arg == nil {
					return e, errWorkerProtocol
				}
			}
		}
	}
	token, err = d.Token()
	if err != nil || token != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return e, errWorkerProtocol
	}
	validID := workerIDPattern.MatchString(e.OperationID)
	valid := false
	switch e.Event {
	case "launch":
		valid = len(seen) == 6 && seen["worker_id"] && seen["operation_id"] && seen["container"] && len(e.Argv) > 0 && filepath.IsAbs(e.DataDir) && (e.OperationID == "" || validID && e.WorkerID != "")
	case "prepare":
		valid = len(seen) == 3 && validID && (e.Action == "stop" || e.Action == "restart")
	case "ready":
		valid = len(seen) == 3 && e.WorkerID != "" && workerIDPattern.MatchString(e.AttemptID)
	case "commit", "abort", "finished":
		valid = len(seen) == 2 && validID
	case "run", "stop", "prepared", "reserved", "refused":
		valid = len(seen) == 1
	}
	if !valid {
		return e, errWorkerProtocol
	}
	return e, nil
}

type workerPipe struct {
	output *os.File
	mu     sync.Mutex
}

func (p *workerPipe) send(e workerEvent) error {
	b, err := e.encode()
	if err != nil || len(b) >= workerFrameLimit {
		return errWorkerProtocol
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err = p.output.Write(append(b, '\n'))
	return err
}

// workerChildPipes uses the console helper's handle inheritance mechanism.
// The two control pipes are independent of stdin and captured output.
func workerChildPipes(cmd *exec.Cmd, read, write *os.File) error {
	cmd.Args = append(cmd.Args, workerChildFlag)
	for _, file := range []*os.File{read, write} {
		arg, err := inheritConsoleFile(cmd, file)
		if err != nil {
			return err
		}
		cmd.Args = append(cmd.Args, arg)
	}
	return nil
}

type workerChildSession struct {
	lifetime     context.Context
	registration *workerconfig.State
	workerPipe
	launch    workerEvent
	run       chan struct{}
	replies   chan string
	muState   sync.Mutex
	phase     string
	operation string
}

func runWorkerChildEntry(args []string) (result error) {
	if len(args) != 3 {
		return errWorkerProtocol
	}
	r, err := strconv.ParseUint(args[1], 10, strconv.IntSize)
	if err != nil {
		return errWorkerProtocol
	}
	w, err := strconv.ParseUint(args[2], 10, strconv.IntSize)
	if err != nil || r == w || r < 3 || w < 3 {
		return errWorkerProtocol
	}
	input, output, err := openWorkerChildPipes(uintptr(r), uintptr(w))
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, input.Close())
		if output != nil {
			result = errors.Join(result, output.Close())
		}
	}()
	for _, file := range []*os.File{input, output} {
		info, err := file.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return errWorkerProtocol
		}
	}
	reader := bufio.NewReaderSize(input, workerFrameLimit)
	launch, err := readWorkerEvent(reader)
	if err != nil || launch.Event != "launch" {
		return errWorkerProtocol
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &workerChildSession{lifetime: ctx, workerPipe: workerPipe{output: output}, launch: launch, run: make(chan struct{}), replies: make(chan string, 1)}
	done := make(chan error, 1)
	go func() {
		defer cancel()
		for {
			e, err := readWorkerEvent(reader)
			if err == nil && e.Event == "stop" {
				log.Print("shutdown signal received from the Worker supervisor")
				done <- nil
				return
			}
			if err == io.EOF {
				done <- nil
				return
			}
			if err != nil || !c.receive(e) {
				done <- errWorkerProtocol
				return
			}
		}
	}()
	logging.Setup()
	runners := defaultCLIRunners()
	runners.modes.foreground = runInvocation{Context: ctx, Child: c, WorkerLaunch: workerLaunch{Container: launch.Container, RestartOperationID: launch.OperationID}}
	root := newRootCommand(runners)
	// Retain the ordinary flag parser and abbreviations, but expose only Worker run.
	branch := root
	for _, part := range []string{"daemon", "worker", "run"} {
		for _, sub := range slices.Clone(branch.Commands()) {
			if sub.Name() != part {
				branch.RemoveCommand(sub)
			}
		}
		branch = branch.Commands()[0]
	}
	err = cli.Run(ctx, root, launch.Argv, os.Stdin, os.Stdout, os.Stderr)
	procutil.SealExit()
	// Closing output tells the parent to close its writer before waiting.
	// This also releases a synchronous Windows pipe read.
	closeErr := output.Close()
	output = nil
	return errors.Join(err, closeErr, <-done)
}

func (c *workerChildSession) receive(e workerEvent) bool {
	c.muState.Lock()
	defer c.muState.Unlock()
	switch {
	case c.phase == "prepared" && e.Event == "run":
		c.phase = "running"
		close(c.run)
	case c.phase == "preparing" && (e.Event == "reserved" || e.Event == "refused"):
		c.phase = e.Event
		c.replies <- e.Event
	default:
		return false
	}
	return true
}

func (c *workerChildSession) park(ctx context.Context, dir string) error {
	if dir != c.launch.DataDir {
		return errWorkerProtocol
	}
	if err := lifecycle.ValidateDirectorySelection(lifecycle.RoleWorker, dir); err != nil {
		return err
	}
	state, err := (&workerconfig.Config{DataDir: dir}).UsableRegistration()
	if err != nil {
		return err
	}
	if c.launch.WorkerID != "" && state.WorkerID != c.launch.WorkerID {
		return errors.New("the Worker registration changed")
	}
	c.muState.Lock()
	c.phase = "prepared"
	c.muState.Unlock()
	if err := c.send(workerEvent{Event: "prepared"}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.run:
	}
	current, err := (&workerconfig.Config{DataDir: dir}).UsableRegistration()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(state, current) {
		return errors.New("the Worker registration changed before launch")
	}
	c.launch.WorkerID = state.WorkerID
	c.registration = state
	return ctx.Err()
}

func (c *workerChildSession) ready(runtime *lifecycle.Runtime) {
	c.muState.Lock()
	defer c.muState.Unlock()
	c.phase = "ready"
	if err := c.send(workerEvent{Event: "ready", AttemptID: runtime.Record().AttemptID, WorkerID: c.launch.WorkerID}); err != nil {
		runtime.RequestStop()
	}
}

func (c *workerChildSession) prepare(ctx context.Context, action v1.WorkerLifecycleAction, id string) (*lifecycle.WorkerReservation, error) {
	verb := "restart"
	if action == v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP {
		verb = "stop"
	} else if action != v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_RESTART {
		return nil, errWorkerProtocol
	}
	c.muState.Lock()
	if c.phase != "ready" {
		c.muState.Unlock()
		return nil, lifecycle.ErrOperationInUse
	}
	c.phase = "preparing"
	c.muState.Unlock()
	if err := c.send(workerEvent{Event: "prepare", Action: verb, OperationID: id}); err != nil {
		return nil, err
	}
	select {
	case reply := <-c.replies:
		if reply == "refused" {
			c.muState.Lock()
			c.phase = "ready"
			c.muState.Unlock()
			return nil, lifecycle.ErrOperationInUse
		}
	case <-ctx.Done():
		go func() {
			select {
			case reply := <-c.replies:
				if reply == "reserved" {
					_ = c.decide("abort", id)
				} else {
					c.muState.Lock()
					c.phase = "ready"
					c.muState.Unlock()
				}
			case <-c.lifetime.Done():
			}
		}()
		return nil, ctx.Err()
	}
	return &lifecycle.WorkerReservation{Commit: func() error { return c.decide("commit", id) }, Abort: func() error { return c.decide("abort", id) }}, nil
}

func (c *workerChildSession) decide(event, id string) error {
	c.muState.Lock()
	defer c.muState.Unlock()
	if c.phase != "reserved" {
		return errWorkerProtocol
	}
	c.phase = "ready"
	if event == "commit" {
		c.phase = "committed"
		c.operation = id
	}
	return c.send(workerEvent{Event: event, OperationID: id})
}

func (c *workerChildSession) finish() error {
	c.muState.Lock()
	defer c.muState.Unlock()
	if c.phase != "committed" {
		return nil
	}
	return c.send(workerEvent{Event: "finished", OperationID: c.operation})
}

type workerProcess struct {
	workerPipe
	cmd              *exec.Cmd
	events           chan workerEvent
	done             chan struct{}
	readErr, waitErr error
}

func (p *workerProcess) read(input *os.File) {
	defer close(p.events)
	defer func() { p.readErr = errors.Join(p.readErr, input.Close(), p.output.Close()) }()
	r := bufio.NewReaderSize(input, workerFrameLimit)
	for {
		event, err := readWorkerEvent(r)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				p.readErr = err
			}
			return
		}
		p.events <- event
	}
}

func (p *workerProcess) next(ctx context.Context) (workerEvent, error) {
	select {
	case <-ctx.Done():
		return workerEvent{}, ctx.Err()
	case e, ok := <-p.events:
		if !ok {
			if p.readErr != nil {
				return workerEvent{}, p.readErr
			}
			return workerEvent{}, io.EOF
		}
		return e, ctx.Err()
	}
}

func (p *workerProcess) expect(ctx context.Context, event string) (workerEvent, error) {
	e, err := p.next(ctx)
	if err != nil {
		return workerEvent{}, fmt.Errorf("waiting for Worker %s: %w", event, err)
	}
	if e.Event != event {
		return workerEvent{}, errWorkerProtocol
	}
	return e, nil
}

// join owns the only cleanup path for a started process. The application
// drains first. Only its own process handle may be killed on timeout.
func (p *workerProcess) join(stop bool, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	if stop {
		_ = p.send(workerEvent{Event: "stop"})
	}
	var err error
	exited, events := p.done, p.events
	for exited != nil || events != nil {
		select {
		case <-exited:
			exited = nil
		case _, open := <-events:
			if !open {
				events = nil
			} else if !stop {
				err = errors.Join(err, errWorkerProtocol)
			}
		case <-timer.C:
			err = errors.Join(err, errors.New("the Worker shutdown timed out"), p.cmd.Process.Kill())
		}
	}
	return errors.Join(err, p.waitErr, p.readErr)
}

type workerSupervisor struct {
	executable   string
	launch       workerEvent
	execution    lifecycle.ExecutionKind
	registration *workerconfig.State
	command      func(string) *exec.Cmd
	onReady      func()
}

func (s *workerSupervisor) checkRegistration() error {
	state, err := (&workerconfig.Config{DataDir: s.launch.DataDir}).UsableRegistration()
	if err != nil {
		return err
	}
	if s.registration != nil && !reflect.DeepEqual(state, s.registration) {
		return errors.New("the selected Worker registration changed")
	}
	s.registration = state
	return nil
}

func (s *workerSupervisor) park(ctx context.Context, operation string) (*workerProcess, error) {
	ctx, cancel := context.WithTimeout(ctx, workerPreparationTimeout)
	defer cancel()
	if err := s.checkRegistration(); err != nil {
		return nil, err
	}
	cmd := s.command(s.executable)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	in, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	reader, out, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, in.Close(), writer.Close())
	}
	if err = workerChildPipes(cmd, in, out); err == nil {
		err = cmd.Start()
	}
	closeErr := errors.Join(in.Close(), out.Close())
	if err != nil {
		return nil, errors.Join(err, closeErr, writer.Close(), reader.Close())
	}
	p := &workerProcess{cmd: cmd, workerPipe: workerPipe{output: writer}, events: make(chan workerEvent, 1), done: make(chan struct{})}
	go func() { p.waitErr = cmd.Wait(); close(p.done) }()
	go p.read(reader)
	launch := s.launch
	launch.OperationID = operation
	launch.WorkerID = s.registration.WorkerID
	sent := make(chan error, 1)
	go func() { sent <- p.send(launch) }()
	select {
	case err = <-sent:
	case <-ctx.Done():
		// A broken executable may never read a launch larger than the pipe.
		killErr := cmd.Process.Kill()
		err = errors.Join(ctx.Err(), killErr, <-sent)
	}
	if err == nil {
		_, err = p.expect(ctx, "prepared")
	}
	if err = errors.Join(err, closeErr); err != nil {
		return nil, errors.Join(err, p.join(true, workerPreparationTimeout))
	}
	return p, nil
}

func (s *workerSupervisor) start(ctx context.Context, p *workerProcess) error {
	ctx, cancel := context.WithTimeout(ctx, workerPreparationTimeout)
	defer cancel()
	if err := s.checkRegistration(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.send(workerEvent{Event: "run"}); err != nil {
		return err
	}
	ready, err := p.expect(ctx, "ready")
	if err != nil {
		return err
	}
	status, err := lifecycle.Observe(ctx, s.launch.DataDir)
	// Observe wraps an interrupted status request as an unresponsive
	// endpoint. The process join still reports independent cleanup failures.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if status.Process.PID == nil || *status.Process.PID != p.cmd.Process.Pid || status.Attempt.ID == nil || *status.Attempt.ID != ready.AttemptID ||
		status.Execution == nil || *status.Execution != s.execution || status.Registration.WorkerID == nil || *status.Registration.WorkerID != ready.WorkerID ||
		ready.WorkerID != s.registration.WorkerID || status.Registration.State != lifecycle.RegistrationRegistered ||
		status.Readiness == nil || *status.Readiness != lifecycle.ReadinessReady || status.Process.State != lifecycle.ProcessRunning {
		return errors.New("the Worker readiness response does not match the launched process")
	}
	if s.onReady != nil {
		s.onReady()
		s.onReady = nil
	}
	return nil
}

func (s *workerSupervisor) run(ctx context.Context) (result error) {
	active, err := s.park(ctx, "")
	if err != nil {
		return err
	}
	var parked *workerProcess
	var unlock func()
	release := func() {
		if unlock != nil {
			unlock()
			unlock = nil
		}
	}
	discard := func() error {
		if parked == nil {
			return nil
		}
		err := parked.join(true, workerPreparationTimeout)
		parked = nil
		return err
	}
	defer func() {
		if active != nil {
			result = errors.Join(result, active.join(true, lifecycle.ShutdownTimeout))
		}
		result = errors.Join(result, discard())
		release()
	}()
	for {
		if err := s.start(ctx, active); err != nil {
			return err
		}
		release()
		for {
			req, err := active.next(ctx)
			if errors.Is(err, io.EOF) {
				err = active.join(false, lifecycle.ShutdownTimeout)
				active = nil
				return err
			}
			if err != nil {
				return err
			}
			if req.Event != "prepare" || privilegedWorker() || s.launch.Container && req.Action == "stop" {
				return errWorkerProtocol
			}
			unlock, err = lifecycle.OperationLock(s.launch.DataDir)
			if err == nil {
				if req.Action == "restart" {
					parked, err = s.park(ctx, req.OperationID)
				} else {
					err = s.checkRegistration()
				}
			}
			if err != nil {
				release()
				if err := active.send(workerEvent{Event: "refused"}); err != nil {
					return err
				}
				continue
			}
			if err := active.send(workerEvent{Event: "reserved"}); err != nil {
				return err
			}
			decision, err := active.next(ctx)
			if err != nil {
				return err
			}
			if decision.OperationID != req.OperationID {
				return errWorkerProtocol
			}
			if decision.Event == "abort" {
				if err := discard(); err != nil {
					return err
				}
				release()
				continue
			}
			if decision.Event != "commit" {
				return errWorkerProtocol
			}
			drain, cancel := context.WithTimeout(ctx, lifecycle.ShutdownTimeout)
			finished, err := active.expect(drain, "finished")
			deadline, _ := drain.Deadline()
			cancel()
			if err != nil || finished.OperationID != req.OperationID {
				err = errors.Join(err, errWorkerProtocol, active.join(true, time.Until(deadline)))
				active = nil
				return err
			}
			err = active.join(false, time.Until(deadline))
			active = nil
			if err != nil || ctx.Err() != nil || parked == nil {
				return errors.Join(err, ctx.Err())
			}
			active, parked = parked, nil
			break
		}
	}
}

func superviseWorker(inv runInvocation, dir string, managed *lifecycle.ServiceSpec) (result error) {
	ctx, cancel := signal.NotifyContext(inv.Context, procutil.ShutdownSignals()...)
	defer cancel()
	release, err := lifecycle.AcquireWorkerSupervisor(dir)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, release()) }()
	s := workerSupervisor{
		launch:    workerEvent{Event: "launch", Argv: inv.WorkerArgs, DataDir: dir, Container: inv.WorkerLaunch.Container},
		command:   func(path string) *exec.Cmd { return exec.Command(path) },
		execution: lifecycle.ExecutionForeground, onReady: inv.OnReady,
	}
	if managed == nil {
		path, err := exec.LookPath(os.Args[0])
		if err != nil {
			return err
		}
		s.executable, err = filepath.Abs(path)
		if err != nil {
			return err
		}
	} else {
		s.executable = managed.Executable
		s.execution = lifecycle.ExecutionService
		if managed.Startup == lifecycle.StartupLogin {
			account := servicelaunch.AccountRef{ID: managed.AccountID, Name: managed.AccountName}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if err := servicelaunch.WatchLoginSessions(ctx, servicelaunch.NewSessionMonitor(), account, quartz.NewReal(), func(err error) { log.Printf("Cannot read desktop sessions: %v", err) }); err == nil {
					cancel()
				}
			}()
			defer func() { cancel(); <-done }()
		}
	}
	return foregroundResult(ctx, s.run(ctx))
}

func (inv runInvocation) workerControl(runtime *lifecycle.Runtime, managed *lifecycle.ServiceSpec) lifecycle.WorkerControl {
	launch := inv.WorkerLaunch
	control := lifecycle.WorkerControl{AttemptID: runtime.Record().AttemptID, RestartOperationID: launch.RestartOperationID, SshManaged: launch.SSH, EphemeralSetup: launch.Ephemeral}
	switch {
	case privilegedWorker():
		control.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_PRIVILEGED
	case launch.Ephemeral:
		control.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_EPHEMERAL
	case launch.SSH:
		control.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH
	case inv.Child != nil:
		control.Prepare = inv.Child.prepare
		control.RequestStop = runtime.RequestStop
		switch {
		case managed != nil && managed.Startup == lifecycle.StartupLogin:
			control.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_LOGIN
		case managed != nil:
			control.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_BOOT
		case launch.Container:
			control.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_CONTAINER
		default:
			control.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND
		}
	}
	return control
}
