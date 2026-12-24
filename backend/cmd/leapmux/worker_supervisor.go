package main

import (
	"bufio"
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

	"github.com/coder/quartz"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	"github.com/leapmux/leapmux/internal/strictjson"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/procutil"
)

const workerChildFlag = "--worker-child"
const workerFrameLimit = 1 << 20
const workerPreparationTimeout = time.Minute

var lifecycleIDPattern = regexp.MustCompile("^[0-9a-f]{32}$")
var errWorkerProtocol = errors.New("invalid Worker supervisor message")

type workerLaunch struct {
	SSH, Ephemeral, Container bool
	RestartOperationID        string
}

func takeWorkerLaunch() workerLaunch {
	launch := workerLaunch{SSH: os.Getenv(sshworker.SshManagedEnv) == "1"}
	if launch.SSH {
		launch.Ephemeral = os.Getenv(sshworker.EphemeralSetupEnv) == "1"
		if id := os.Getenv(sshworker.RestartOperationEnv); !launch.Ephemeral && lifecycleIDPattern.MatchString(id) {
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
	Event                          string
	Argv                           []string
	DataDir, WorkerID, OperationID string
	Container                      bool
	AttemptID, Action              string
}

// Each pipe frame requires exactly the fields in its record, including
// the initial launch's empty IDs and false container flag.
type workerLaunchFrame struct {
	Event       string    `json:"event"`
	Argv        []*string `json:"argv"`
	DataDir     string    `json:"data_dir"`
	WorkerID    string    `json:"worker_id"`
	OperationID string    `json:"operation_id"`
	Container   bool      `json:"container"`
}

type workerPrepareFrame struct {
	Event       string `json:"event"`
	Action      string `json:"action"`
	OperationID string `json:"operation_id"`
}

type workerReadyFrame struct {
	Event     string `json:"event"`
	AttemptID string `json:"attempt_id"`
	WorkerID  string `json:"worker_id"`
}

type workerDecisionFrame struct {
	Event       string `json:"event"`
	OperationID string `json:"operation_id"`
}

type workerSignalFrame struct {
	Event string `json:"event"`
}

func (e workerEvent) encode() ([]byte, error) {
	switch e.Event {
	case "launch":
		args := make([]*string, len(e.Argv))
		for i := range e.Argv {
			args[i] = &e.Argv[i]
		}
		return json.Marshal(workerLaunchFrame{e.Event, args, e.DataDir, e.WorkerID, e.OperationID, e.Container})
	case "prepare":
		return json.Marshal(workerPrepareFrame{e.Event, e.Action, e.OperationID})
	case "ready":
		return json.Marshal(workerReadyFrame{e.Event, e.AttemptID, e.WorkerID})
	case "refused":
		if e.OperationID == "" {
			return json.Marshal(workerSignalFrame{e.Event})
		}
		fallthrough
	case "commit", "abort", "committed", "finished":
		return json.Marshal(workerDecisionFrame{e.Event, e.OperationID})
	case "run", "stop", "prepared", "reserved":
		return json.Marshal(workerSignalFrame{e.Event})
	default:
		return nil, errWorkerProtocol
	}
}

func readWorkerEvent(r *bufio.Reader) (workerEvent, error) {
	line, err := r.ReadSlice('\n')
	if err == io.EOF && len(line) == 0 {
		return workerEvent{}, io.EOF
	}
	// The first decode selects a schema only. The strict decode rejects
	// misspelled, missing, duplicate and unexpected fields.
	var signal workerSignalFrame
	if err != nil || len(line) > workerFrameLimit || json.Unmarshal(line, &signal) != nil {
		return workerEvent{}, errWorkerProtocol
	}
	e := workerEvent{Event: signal.Event}
	switch e.Event {
	case "launch":
		var launch workerLaunchFrame
		if strictjson.Decode(line, &launch) != nil || len(launch.Argv) == 0 || !filepath.IsAbs(launch.DataDir) ||
			launch.OperationID != "" && (!lifecycleIDPattern.MatchString(launch.OperationID) || launch.WorkerID == "") {
			return workerEvent{}, errWorkerProtocol
		}
		for _, arg := range launch.Argv {
			if arg == nil {
				return workerEvent{}, errWorkerProtocol
			}
			e.Argv = append(e.Argv, *arg)
		}
		e.DataDir, e.WorkerID, e.OperationID, e.Container = launch.DataDir, launch.WorkerID, launch.OperationID, launch.Container
	case "prepare":
		var prepare workerPrepareFrame
		if strictjson.Decode(line, &prepare) != nil || !lifecycleIDPattern.MatchString(prepare.OperationID) || (prepare.Action != "stop" && prepare.Action != "restart") {
			return workerEvent{}, errWorkerProtocol
		}
		e.Action, e.OperationID = prepare.Action, prepare.OperationID
	case "ready":
		var ready workerReadyFrame
		if strictjson.Decode(line, &ready) != nil || ready.WorkerID == "" || !lifecycleIDPattern.MatchString(ready.AttemptID) {
			return workerEvent{}, errWorkerProtocol
		}
		e.WorkerID, e.AttemptID = ready.WorkerID, ready.AttemptID
	case "refused":
		// Preparation refusal has no operation ID. A commit refusal must
		// identify the reservation that the active child still holds.
		if strictjson.Decode(line, &signal) == nil {
			return e, nil
		}
		fallthrough
	case "commit", "abort", "committed", "finished":
		var decision workerDecisionFrame
		if strictjson.Decode(line, &decision) != nil || !lifecycleIDPattern.MatchString(decision.OperationID) {
			return workerEvent{}, errWorkerProtocol
		}
		e.OperationID = decision.OperationID
	case "run", "stop", "prepared", "reserved":
		if strictjson.Decode(line, &signal) != nil {
			return workerEvent{}, errWorkerProtocol
		}
	default:
		return workerEvent{}, errWorkerProtocol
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
			if errors.Is(err, io.EOF) {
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
	case c.phase == "preparing" && e.OperationID == "" && (e.Event == "reserved" || e.Event == "refused"):
		c.phase = e.Event
		c.replies <- e.Event
	case c.phase == "committing" && e.OperationID == c.operation && (e.Event == "committed" || e.Event == "refused"):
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
	c.operation = id
	c.muState.Unlock()
	if err := c.send(workerEvent{Event: "prepare", Action: verb, OperationID: id}); err != nil {
		return nil, err
	}
	select {
	case reply := <-c.replies:
		if reply == "refused" {
			c.releaseRefusal()
			return nil, lifecycle.ErrOperationInUse
		}
	case <-c.lifetime.Done():
		return nil, c.lifetime.Err()
	case <-ctx.Done():
		go func() {
			select {
			case reply := <-c.replies:
				if reply == "reserved" {
					if err := c.sendDecision("abort", id); err != nil && c.lifetime.Err() == nil {
						log.Printf("Cannot abort the Worker reservation: %v", err)
					}
				} else {
					c.releaseRefusal()
				}
			case <-c.lifetime.Done():
			}
		}()
		return nil, ctx.Err()
	}
	return &lifecycle.WorkerReservation{
		Commit: func() error { return c.commit(id) },
		Abort:  func() error { return c.sendDecision("abort", id) },
	}, nil
}

func (c *workerChildSession) releaseRefusal() {
	c.muState.Lock()
	defer c.muState.Unlock()
	c.phase, c.operation = "ready", ""
}

func (c *workerChildSession) sendDecision(event, id string) error {
	c.muState.Lock()
	defer c.muState.Unlock()
	if c.phase != "reserved" || c.operation != id {
		return errWorkerProtocol
	}
	if err := c.send(workerEvent{Event: event, OperationID: id}); err != nil {
		return err
	}
	if event == "commit" {
		c.phase = "committing"
	} else {
		c.phase, c.operation = "ready", ""
	}
	return nil
}

func (c *workerChildSession) commit(id string) error {
	if err := c.sendDecision("commit", id); err != nil {
		return err
	}
	// After sending a decision, only the supervisor can determine its outcome.
	// A caller disconnect cannot withdraw the operation.
	select {
	case reply := <-c.replies:
		if reply == "refused" {
			c.releaseRefusal()
			return lifecycle.ErrWorkerCommitRefused
		}
		return nil
	case <-c.lifetime.Done():
		return c.lifetime.Err()
	}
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

var errParkedWorkerLost = errors.New("the parked Worker exited or lost its control connection before commit")

func (p *workerProcess) next(ctx context.Context) (workerEvent, error) {
	return p.nextWhileParked(ctx, nil)
}

func (p *workerProcess) nextWhileParked(ctx context.Context, parked *workerProcess) (workerEvent, error) {
	var parkedEvents <-chan workerEvent
	var parkedDone <-chan struct{}
	if parked != nil {
		parkedEvents, parkedDone = parked.events, parked.done
	}
	select {
	case <-ctx.Done():
		return workerEvent{}, ctx.Err()
	case <-parkedEvents:
		return workerEvent{}, errParkedWorkerLost
	case <-parkedDone:
		return workerEvent{}, errParkedWorkerLost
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

func (p *workerProcess) parkedAlive() bool {
	select {
	case <-p.done:
		return false
	case <-p.events:
		return false
	default:
		return true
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
	var stopDone chan struct{}
	if stop {
		// A stalled child may leave the control pipe full. Keep draining
		// events and enforce the same deadline while the write waits.
		done := make(chan struct{})
		stopDone = done
		go func() {
			defer close(done)
			_ = p.send(workerEvent{Event: "stop"})
		}()
	}
	var err error
	exited, events := p.done, p.events
	for exited != nil || events != nil || stopDone != nil {
		select {
		case <-stopDone:
			stopDone = nil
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

// stopWorkerProcesses cancels and joins both owned children under one deadline.
func stopWorkerProcesses(active, parked *workerProcess, deadline time.Time) error {
	if parked == nil {
		if active == nil {
			return nil
		}
		return active.join(true, time.Until(deadline))
	}
	if active == nil {
		return parked.join(true, time.Until(deadline))
	}
	parkedResult := make(chan error, 1)
	go func() { parkedResult <- parked.join(true, time.Until(deadline)) }()
	return errors.Join(active.join(true, time.Until(deadline)), <-parkedResult)
}

type workerSupervisor struct {
	executable   string
	launch       workerEvent
	execution    lifecycle.ExecutionKind
	registration *workerconfig.State
	command      func(string) *exec.Cmd
	onReady      func()
	onJoin       func()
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
	// The caller must join any started process, even when preflight fails.
	return p, errors.Join(err, closeErr)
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
	instance := lifecycle.NewInstanceID(lifecycle.CurrentAccountID(), lifecycle.RoleWorker, s.launch.DataDir).String()
	if status.InstanceID == nil || *status.InstanceID != instance ||
		status.Process.PID == nil || *status.Process.PID != p.cmd.Process.Pid || status.Attempt.ID == nil || *status.Attempt.ID != ready.AttemptID ||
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

// The operation lock covers candidate cleanup or replacement readiness.
type supervisorReservation struct {
	id        string
	restart   bool
	candidate *workerProcess
	unlock    func()
}

func (s *workerSupervisor) reserve(ctx context.Context, req workerEvent) (supervisorReservation, error) {
	r := supervisorReservation{id: req.OperationID, restart: req.Action == "restart"}
	unlock, err := lifecycle.OperationLock(s.launch.DataDir)
	if err != nil {
		return r, err
	}
	r.unlock = unlock
	if r.restart {
		r.candidate, err = s.park(ctx, r.id)
	} else {
		err = s.checkRegistration()
	}
	return r, err
}

func (r *supervisorReservation) takeCandidate() *workerProcess {
	p := r.candidate
	r.candidate = nil
	return p
}

func (r *supervisorReservation) release() {
	if r.unlock != nil {
		r.unlock()
		r.unlock = nil
	}
}

func (r *supervisorReservation) withdraw() {
	defer r.release()
	if p := r.takeCandidate(); p != nil {
		if err := p.join(true, workerPreparationTimeout); err != nil {
			log.Printf("Cannot discard the Worker replacement: %v", err)
		}
	}
}

func (s *workerSupervisor) run(ctx context.Context) (result error) {
	active, err := s.park(ctx, "")
	var reservation supervisorReservation
	var shutdownDeadline time.Time
	defer func() {
		if shutdownDeadline.IsZero() {
			shutdownDeadline = time.Now().Add(lifecycle.ShutdownTimeout)
		}
		result = errors.Join(result, stopWorkerProcesses(active, reservation.takeCandidate(), shutdownDeadline))
		reservation.release()
	}()
	if err != nil {
		shutdownDeadline = time.Now().Add(workerPreparationTimeout)
		return err
	}
	for {
		if err := s.start(ctx, active); err != nil {
			return err
		}
		reservation.release()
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
			reservation, err = s.reserve(ctx, req)
			if ctx.Err() != nil {
				return errors.Join(err, ctx.Err())
			}
			if err == nil && reservation.candidate != nil && !reservation.candidate.parkedAlive() {
				err = errParkedWorkerLost
			}
			if err != nil {
				reservation.withdraw()
				if err := active.send(workerEvent{Event: "refused"}); err != nil {
					return err
				}
				continue
			}
			if err := active.send(workerEvent{Event: "reserved"}); err != nil {
				return err
			}
			decision, err := active.nextWhileParked(ctx, reservation.candidate)
			if errors.Is(err, errParkedWorkerLost) {
				reservation.withdraw()
				decision, err = active.next(ctx)
			}
			if err != nil {
				return err
			}
			if decision.OperationID != reservation.id {
				return errWorkerProtocol
			}
			if decision.Event == "abort" {
				reservation.withdraw()
				continue
			}
			if decision.Event != "commit" {
				return errWorkerProtocol
			}
			registrationErr := s.checkRegistration()
			if err := ctx.Err(); err != nil {
				return err
			}
			// The active decision and a candidate failure may both be ready.
			// Check the candidate again before authorizing active shutdown.
			if registrationErr != nil || reservation.restart && (reservation.candidate == nil || !reservation.candidate.parkedAlive()) {
				reservation.withdraw()
				if err := active.send(workerEvent{Event: "refused", OperationID: reservation.id}); err != nil {
					return err
				}
				continue
			}
			if err := active.send(workerEvent{Event: "committed", OperationID: reservation.id}); err != nil {
				return err
			}
			drain, cancel := context.WithTimeout(ctx, lifecycle.ShutdownTimeout)
			finished, err := active.expect(drain, "finished")
			shutdownDeadline, _ = drain.Deadline()
			cancel()
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				return err
			}
			if err != nil || finished.OperationID != reservation.id {
				return errors.Join(err, errWorkerProtocol)
			}
			// The active child has finished its application shutdown. Cancellation
			// still needs to stop the parked child if the old process has not exited.
			joined := make(chan error, 1)
			go func(process *workerProcess, deadline time.Time) {
				joined <- process.join(false, time.Until(deadline))
			}(active, shutdownDeadline)
			active = nil
			if s.onJoin != nil {
				s.onJoin()
			}
			select {
			case err = <-joined:
			case <-ctx.Done():
				err = errors.Join(stopWorkerProcesses(nil, reservation.takeCandidate(), shutdownDeadline), <-joined)
			}
			if err != nil || ctx.Err() != nil || reservation.candidate == nil {
				return errors.Join(err, ctx.Err())
			}
			active = reservation.takeCandidate()
			shutdownDeadline = time.Time{}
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
