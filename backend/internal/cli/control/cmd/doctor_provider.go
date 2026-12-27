package cmd

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/util/termsanitize"
	"github.com/leapmux/leapmux/util/version"
)

// providerCheckDeadline puts an explicit deadline on each diagnostic and
// catalog-refresh call so tunnel.Channel.CallRequest does not apply its 30 s
// default while a call waits for a probe slot on the Worker.
const providerCheckDeadline = time.Hour

// providerCheckConcurrency caps concurrent diagnostic or refresh RPCs sent to
// a single Worker, because each check starts several login shells.
const providerCheckConcurrency = 4

type doctorReadiness string

const (
	doctorReadinessReady         doctorReadiness = "ready"
	doctorReadinessNotFound      doctorReadiness = "not_found"
	doctorReadinessSignedOut     doctorReadiness = "signed_out"
	doctorReadinessNeedsApproval doctorReadiness = "needs_approval"
	doctorReadinessTimedOut      doctorReadiness = "timed_out"
	doctorReadinessStartFailed   doctorReadiness = "start_failed"
	doctorReadinessUndetermined  doctorReadiness = "undetermined"
	doctorReadinessCheckFailed   doctorReadiness = "check_failed"
	doctorReadinessWorkerOffline doctorReadiness = "worker_offline"
)

func (r doctorReadiness) label() string {
	switch r {
	case doctorReadinessReady:
		return "ready"
	case doctorReadinessNotFound:
		return "not found"
	case doctorReadinessSignedOut:
		return "signed out"
	case doctorReadinessNeedsApproval:
		return "needs approval"
	case doctorReadinessTimedOut:
		return "timed out"
	case doctorReadinessStartFailed:
		return "cannot start"
	case doctorReadinessUndetermined:
		return "unknown"
	case doctorReadinessCheckFailed:
		return "check failed"
	case doctorReadinessWorkerOffline:
		return "offline"
	default:
		return string(r)
	}
}

type doctorSignIn string

const (
	doctorSignInSignedIn  doctorSignIn = "signed_in"
	doctorSignInSignedOut doctorSignIn = "signed_out"
	doctorSignInUnknown   doctorSignIn = "unknown"
)

func (s doctorSignIn) label() string {
	switch s {
	case doctorSignInSignedIn:
		return "signed in"
	case doctorSignInSignedOut:
		return "signed out"
	default:
		return "unknown"
	}
}

func completeDoctorProviderFlag(cmd *cobra.Command, args []string, word string) ([]string, cobra.ShellCompDirective) {
	matches, dir := completeProviderFlag(cmd, args, word)
	if strings.HasPrefix("all", word) {
		matches = append(matches, formatCompletionCandidate("all", "check every agent provider"))
		slices.Sort(matches)
	}
	return matches, dir
}

type doctorProviderExecutable struct {
	Path     string `json:"path"`
	Selected bool   `json:"selected"`
}

type doctorProviderVariable struct {
	Name string `json:"name"`
	Set  bool   `json:"set"`
}

type doctorProviderRow struct {
	WorkerID        string                     `json:"worker_id" table:"WORKER ID"`
	Worker          string                     `json:"worker" table:"WORKER"`
	Online          bool                       `json:"online" table:"ONLINE"`
	Provider        string                     `json:"provider" table:"PROVIDER"`
	Readiness       doctorReadiness            `json:"readiness" table:"READINESS"`
	Version         string                     `json:"version" table:"VERSION"`
	VersionError    string                     `json:"version_error,omitempty" table:"-"`
	SignIn          doctorSignIn               `json:"sign_in" table:"SIGN IN"`
	Path            string                     `json:"path" table:"PATH"`
	Models          int                        `json:"models" table:"MODELS"`
	DefaultModel    string                     `json:"default_model" table:"DEFAULT MODEL"`
	Error           string                     `json:"error" table:"ERROR"`
	Hint            string                     `json:"hint" table:"HINT"`
	Commands        []string                   `json:"commands" table:"-"`
	CommandOverride string                     `json:"command_override" table:"-"`
	ShellFunction   bool                       `json:"shell_function" table:"-"`
	Executables     []doctorProviderExecutable `json:"executables" table:"-"`
	Variables       []doctorProviderVariable   `json:"variables" table:"-"`
	CheckedAt       string                     `json:"checked_at" table:"-"`

	providerEnum leapmuxv1.AgentProvider
}

type doctorProviderWorker struct {
	WorkerID   string   `json:"worker_id"`
	Worker     string   `json:"worker"`
	Online     bool     `json:"online"`
	Shell      string   `json:"shell"`
	LoginShell bool     `json:"login_shell"`
	Path       []string `json:"path"`
	Error      string   `json:"error"`

	os string
}

type doctorWorkerResult struct {
	worker doctorProviderWorker
	rows   []doctorProviderRow
}

// doctorProviderReport is the output of `leapmux doctor --provider`.
// Providers comes first so generic table and TSV output prints the provider rows.
type doctorProviderReport struct {
	CLIVersion string                 `json:"cli_version"`
	Healthy    bool                   `json:"healthy"`
	Providers  []doctorProviderRow    `json:"providers"`
	Workers    []doctorProviderWorker `json:"workers"`

	allMode bool
}

// doctorProviderList wraps Providers alone for row-oriented formats (TSV and
// NDJSON) so primaryListField projects Providers without Workers competing.
type doctorProviderList struct {
	Providers []doctorProviderRow `json:"providers"`
}

// runWorkerProviderCalls opens one timed Worker channel, switches it to the
// untimed IPC lane, optionally runs init on that channel, and fans out items
// with providerCheckConcurrency and a per-call providerCheckDeadline.
func runWorkerProviderCalls[T any](
	s *session,
	workerID string,
	items []T,
	initFn func(w workerCall) error,
	callFn func(ctx context.Context, w workerCall, idx int, item T),
) error {
	openSetup := s.timed()
	defer openSetup.Close()
	return withWorkerChannel(openSetup.ctx, s.c, workerID, func(w workerCall) error {
		openSetup.Close()
		untimedIPCLane(&w)
		if initFn != nil {
			if err := initFn(w); err != nil {
				return err
			}
		}
		if len(items) == 0 {
			return nil
		}
		return fanOutProviderCalls(s.ctx, w, items, callFn)
	})
}

func fanOutProviderCalls[T any](
	parentCtx context.Context,
	w workerCall,
	items []T,
	callFn func(ctx context.Context, w workerCall, idx int, item T),
) error {
	var g errgroup.Group
	g.SetLimit(providerCheckConcurrency)
	for i, item := range items {
		idx := i
		val := item
		g.Go(func() error {
			callCtx, cancel := context.WithTimeout(parentCtx, providerCheckDeadline)
			defer cancel()
			callFn(callCtx, w, idx, val)
			return nil
		})
	}
	return g.Wait()
}

func runDoctorProvider(inv *cli.Invocation, providerRaw string, refresh bool) (any, error) {
	allMode := strings.EqualFold(providerRaw, "all")
	var providers []leapmuxv1.AgentProvider
	if allMode {
		providers = agentlabels.AllProviders()
	} else {
		p, err := parseProviderFlag(providerRaw)
		if err != nil {
			return nil, err
		}
		providers = []leapmuxv1.AgentProvider{p}
	}

	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	setup := s.timed()
	workers, err := listAllWorkers(setup.ctx, setup.c)
	if err != nil {
		setup.Close()
		return nil, err
	}
	if setup.hasActiveWorkerFilter() {
		workerID, resolveErr := setup.resolveFilterWorker()
		if resolveErr != nil {
			setup.Close()
			return nil, resolveErr
		}
		var selected *leapmuxv1.Worker
		for _, wk := range workers {
			if wk.GetId() == workerID {
				selected = wk
				break
			}
		}
		if selected == nil {
			setup.Close()
			return nil, cli.Newf(cli.CodeNotFound, "Worker %s not found", workerID)
		}
		if !selected.GetOnline() {
			setup.Close()
			return nil, cli.Newf(cli.CodeWorkerOffline, "Worker %s is offline", cli.ShortID(selected.GetId()))
		}
		workers = []*leapmuxv1.Worker{selected}
	}
	setup.Close()

	perWorker := make([]doctorWorkerResult, len(workers))

	var wg errgroup.Group
	wg.SetLimit(defaultWorkerProbeLimit)
	for i, wk := range workers {
		idx := i
		worker := wk
		wg.Go(func() error {
			perWorker[idx] = diagnoseWorkerProviders(s, worker, providers, allMode, refresh)
			return nil
		})
	}
	_ = wg.Wait()

	report := doctorProviderReport{
		CLIVersion: version.Format(),
		Healthy:    true,
		Providers:  make([]doctorProviderRow, 0),
		Workers:    make([]doctorProviderWorker, 0, len(perWorker)),
		allMode:    allMode,
	}
	for _, wr := range perWorker {
		report.Workers = append(report.Workers, wr.worker)
		for _, row := range wr.rows {
			if doctorProviderRowIsFault(row, allMode) {
				report.Healthy = false
			}
			report.Providers = append(report.Providers, row)
		}
	}

	var output any = report
	if inv.Printer != nil && (inv.Printer.Format == cli.FormatTSV || inv.Printer.Format == cli.FormatNDJSON) {
		output = doctorProviderList{Providers: report.Providers}
	}

	if !report.Healthy {
		if err := inv.Printer.Result(output); err != nil {
			return nil, err
		}
		return nil, &cli.ExitStatus{Code: cli.ExitFailure}
	}
	return output, nil
}

func syntheticDoctorRow(
	workerID string,
	workerName string,
	online bool,
	providerAlias string,
	providerEnum leapmuxv1.AgentProvider,
	readiness doctorReadiness,
	errMsg string,
) doctorProviderRow {
	return doctorProviderRow{
		WorkerID:     workerID,
		Worker:       workerName,
		Online:       online,
		Provider:     providerAlias,
		Readiness:    readiness,
		SignIn:       doctorSignInUnknown,
		Error:        errMsg,
		Commands:     []string{},
		Executables:  []doctorProviderExecutable{},
		Variables:    []doctorProviderVariable{},
		providerEnum: providerEnum,
	}
}

func fallbackProviderIdentity(providers []leapmuxv1.AgentProvider, allMode bool, allLabel string) (string, leapmuxv1.AgentProvider) {
	if !allMode && len(providers) == 1 {
		return agentlabels.CLIAlias(providers[0]), providers[0]
	}
	return allLabel, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
}

func diagnoseWorkerProviders(
	s *session,
	wk *leapmuxv1.Worker,
	providers []leapmuxv1.AgentProvider,
	allMode bool,
	refresh bool,
) doctorWorkerResult {
	workerID := wk.GetId()
	workerLabel := cli.ShortID(workerID)

	if !wk.GetOnline() {
		rowProvider, enumVal := fallbackProviderIdentity(providers, allMode, "")
		return doctorWorkerResult{
			worker: doctorProviderWorker{
				WorkerID: workerID,
				Worker:   workerLabel,
				Online:   false,
				Path:     []string{},
			},
			rows: []doctorProviderRow{
				syntheticDoctorRow(workerID, workerLabel, false, rowProvider, enumVal, doctorReadinessWorkerOffline, ""),
			},
		}
	}

	var (
		resolvedName = workerLabel
		workerOS     string
		workerEnv    *leapmuxv1.AgentLaunchEnvironment
		envMu        sync.Mutex
		rows         = make([]doctorProviderRow, len(providers))
	)
	openErr := runWorkerProviderCalls(s, workerID, providers, func(w workerCall) error {
		// Best-effort read of the Worker's display name and OS.
		infoCtx, infoCancel := context.WithTimeout(s.ctx, doctorCheckTimeout)
		defer infoCancel()
		var infoResp leapmuxv1.GetWorkerSystemInfoResponse
		if err := w.Call(infoCtx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &infoResp); err == nil {
			if infoResp.GetName() != "" {
				resolvedName = infoResp.GetName()
			}
			workerOS = infoResp.GetOs()
		}
		return nil
	}, func(callCtx context.Context, w workerCall, pIdx int, provider leapmuxv1.AgentProvider) {
		var resp leapmuxv1.DiagnoseAgentProviderResponse
		err := w.Call(
			callCtx,
			leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure,
			&leapmuxv1.DiagnoseAgentProviderRequest{Provider: provider, Refresh: refresh},
			&resp,
		)
		if err != nil {
			rows[pIdx] = syntheticDoctorRow(workerID, resolvedName, true, agentlabels.CLIAlias(provider), provider, doctorReadinessCheckFailed, err.Error())
			return
		}
		if env := resp.GetEnvironment(); env != nil {
			envMu.Lock()
			if workerEnv == nil || (workerEnv.GetError() != "" && env.GetError() == "") {
				workerEnv = env
			}
			envMu.Unlock()
		}
		rows[pIdx] = doctorProviderRowFromProto(workerID, resolvedName, provider, resp.GetDiagnostic())
	})

	if openErr != nil {
		rowProvider, enumVal := fallbackProviderIdentity(providers, allMode, "all")
		return doctorWorkerResult{
			worker: doctorProviderWorker{
				WorkerID: workerID,
				Worker:   workerLabel,
				Online:   true,
				Path:     []string{},
				Error:    openErr.Error(),
			},
			rows: []doctorProviderRow{
				syntheticDoctorRow(workerID, workerLabel, true, rowProvider, enumVal, doctorReadinessCheckFailed, openErr.Error()),
			},
		}
	}

	wkReport := doctorProviderWorker{
		WorkerID: workerID,
		Worker:   resolvedName,
		Online:   true,
		Path:     []string{},
		os:       workerOS,
	}
	if workerEnv != nil {
		wkReport.Shell = workerEnv.GetShell()
		wkReport.LoginShell = workerEnv.GetLoginShell()
		if len(workerEnv.GetPath()) > 0 {
			wkReport.Path = append([]string(nil), workerEnv.GetPath()...)
		}
		wkReport.Error = workerEnv.GetError()
	}
	return doctorWorkerResult{worker: wkReport, rows: rows}
}

func doctorProviderRowFromProto(
	workerID string,
	workerName string,
	provider leapmuxv1.AgentProvider,
	diag *leapmuxv1.AgentProviderDiagnostic,
) doctorProviderRow {
	execs := make([]doctorProviderExecutable, 0, len(diag.GetExecutables()))
	selectedPath := ""
	for _, e := range diag.GetExecutables() {
		execs = append(execs, doctorProviderExecutable{
			Path:     e.GetPath(),
			Selected: e.GetSelected(),
		})
		if e.GetSelected() && selectedPath == "" {
			selectedPath = e.GetPath()
		}
	}
	vars := make([]doctorProviderVariable, 0, len(diag.GetVariables()))
	for _, v := range diag.GetVariables() {
		vars = append(vars, doctorProviderVariable{
			Name: v.GetName(),
			Set:  v.GetSet(),
		})
	}
	commands := make([]string, 0, len(diag.GetCommands()))
	commands = append(commands, diag.GetCommands()...)

	modelsCount := 0
	defaultModel := ""
	if avail := diag.GetAvailable(); avail != nil {
		if mg := optionids.GroupByID(avail.GetOptionGroups(), optionids.Model); mg != nil {
			modelsCount = len(mg.GetOptions())
			defaultModel = mg.GetDefaultValue()
			if defaultModel == "" {
				defaultModel = mg.GetCurrentValue()
			}
		}
	}

	return doctorProviderRow{
		WorkerID:        workerID,
		Worker:          workerName,
		Online:          true,
		Provider:        agentlabels.CLIAlias(provider),
		Readiness:       doctorReadinessToken(diag.GetReadiness()),
		Version:         diag.GetVersion(),
		VersionError:    diag.GetVersionError(),
		SignIn:          doctorSignInToken(diag.GetSignIn()),
		Path:            selectedPath,
		Models:          modelsCount,
		DefaultModel:    defaultModel,
		Error:           diag.GetError(),
		Hint:            diag.GetHint(),
		Commands:        commands,
		CommandOverride: diag.GetCommandOverride(),
		ShellFunction:   diag.GetShellFunction(),
		Executables:     execs,
		Variables:       vars,
		CheckedAt:       diag.GetCheckedAt(),
		providerEnum:    provider,
	}
}

func doctorReadinessToken(r leapmuxv1.AgentProviderReadiness) doctorReadiness {
	return doctorReadiness(cmp.Or(enumToken(r), string(doctorReadinessUndetermined)))
}

func doctorSignInToken(s leapmuxv1.AgentSignInState) doctorSignIn {
	return doctorSignIn(cmp.Or(enumToken(s), string(doctorSignInUnknown)))
}

func doctorProviderRowIsNotInstalled(row doctorProviderRow) bool {
	return row.Readiness == doctorReadinessNotFound && len(row.Executables) == 0 && row.CommandOverride == ""
}

func doctorProviderRowIsFault(row doctorProviderRow, allMode bool) bool {
	switch row.Readiness {
	case doctorReadinessReady, doctorReadinessWorkerOffline:
		return false
	case doctorReadinessNotFound:
		return !allMode || len(row.Executables) > 0 || row.CommandOverride != ""
	default:
		return true
	}
}

func doctorProviderDisplayName(row doctorProviderRow) string {
	if row.providerEnum != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return agentlabels.DisplayName(row.providerEnum)
	}
	if row.Provider == "all" {
		return "All providers"
	}
	if p, ok := agentlabels.ParseProvider(row.Provider); ok {
		return agentlabels.DisplayName(p)
	}
	return row.Provider
}

type doctorTextWriter struct {
	w   io.Writer
	err error
}

func (tw *doctorTextWriter) printf(format string, args ...any) {
	if tw.err != nil {
		return
	}
	_, tw.err = fmt.Fprintf(tw.w, format, args...)
}

func (tw *doctorTextWriter) println(args ...any) {
	if tw.err != nil {
		return
	}
	_, tw.err = fmt.Fprintln(tw.w, args...)
}

func (tw *doctorTextWriter) writeStatusLine(row doctorProviderRow, detail string) {
	tag := "[ok]"
	if row.Readiness != doctorReadinessReady {
		tag = "[fail]"
	}
	name := termsanitize.SingleLine(doctorProviderDisplayName(row))
	tw.printf("  %-6s %-18s %s\n", tag, name, detail)
}

func (tw *doctorTextWriter) writeErrorAndHint(row doctorProviderRow) {
	if row.Error != "" {
		tw.printf("         error: %s\n", termsanitize.SingleLine(row.Error))
	}
	if row.Hint != "" {
		tw.printf("         fix: %s\n", termsanitize.SingleLine(row.Hint))
	}
}

func (r doctorProviderReport) RenderText(w io.Writer) error {
	rowsByWorker := make(map[string][]doctorProviderRow, len(r.Workers))
	for _, row := range r.Providers {
		rowsByWorker[row.WorkerID] = append(rowsByWorker[row.WorkerID], row)
	}

	tw := &doctorTextWriter{w: w}
	for _, wk := range r.Workers {
		state := "offline"
		if wk.Online {
			state = "online"
		}
		tw.printf("%s (%s)\n", termsanitize.SingleLine(wk.Worker), state)
		if !wk.Online {
			tw.println("  [warn] not checked")
			continue
		}
		rows := rowsByWorker[wk.WorkerID]
		if r.allMode {
			renderAllModeWorker(tw, rows)
		} else {
			renderSingleProviderWorker(tw, wk, rows)
		}
	}
	return tw.err
}

func renderAllModeWorker(tw *doctorTextWriter, rows []doctorProviderRow) {
	var notInstalled []string
	for _, row := range rows {
		if doctorProviderRowIsNotInstalled(row) {
			notInstalled = append(notInstalled, termsanitize.SingleLine(doctorProviderDisplayName(row)))
			continue
		}
		detail := row.Readiness.label()
		if row.Readiness == doctorReadinessReady && row.Version != "" {
			detail = fmt.Sprintf("ready (%s)", termsanitize.SingleLine(row.Version))
		}
		tw.writeStatusLine(row, detail)
		if row.Readiness != doctorReadinessReady {
			tw.writeErrorAndHint(row)
		}
	}
	if len(notInstalled) > 0 {
		tw.printf("  Not installed: %s\n", strings.Join(notInstalled, ", "))
	}
}

func renderSingleProviderWorker(tw *doctorTextWriter, wk doctorProviderWorker, rows []doctorProviderRow) {
	for _, row := range rows {
		tw.writeStatusLine(row, row.Readiness.label())
		if cmdLine := formatDoctorCommandLine(row); cmdLine != "" {
			tw.printf("         command:  %s\n", termsanitize.SingleLine(cmdLine))
		}
		if row.CommandOverride != "" {
			tw.printf("         override: %s\n", termsanitize.SingleLine(row.CommandOverride))
		}
		if row.Version != "" {
			tw.printf("         version:  %s\n", termsanitize.SingleLine(row.Version))
		} else if row.VersionError != "" {
			tw.printf("         version:  %s\n", termsanitize.SingleLine(row.VersionError))
		}
		tw.printf("         sign-in:  %s\n", row.SignIn.label())
		if row.Models > 0 {
			if row.DefaultModel != "" {
				tw.printf("         models:   %d (default %s)\n", row.Models, termsanitize.SingleLine(row.DefaultModel))
			} else {
				tw.printf("         models:   %d\n", row.Models)
			}
		}
		if wk.Shell != "" {
			shellLine := termsanitize.SingleLine(wk.Shell)
			if wk.LoginShell {
				shellLine += " (login shell)"
			}
			tw.printf("         shell:    %s\n", shellLine)
		}
		if wk.Error != "" {
			tw.printf("         env err:  %s\n", termsanitize.SingleLine(wk.Error))
		} else if len(wk.Path) > 0 {
			sep := workerPathListSeparator(wk.os, wk.Path)
			tw.printf("         PATH:     %s\n", termsanitize.SingleLine(strings.Join(wk.Path, sep)))
		}
		for _, v := range row.Variables {
			status := "not set"
			if v.Set {
				status = "set"
			}
			tw.printf("         %s: %s\n", termsanitize.SingleLine(v.Name), status)
		}
		tw.writeErrorAndHint(row)
	}
}

func workerPathListSeparator(workerOS string, entries []string) string {
	if strings.EqualFold(workerOS, "windows") {
		return ";"
	}
	for _, entry := range entries {
		if len(entry) >= 3 && entry[1] == ':' && (entry[2] == '\\' || entry[2] == '/') {
			return ";"
		}
	}
	return ":"
}

func formatDoctorCommandLine(row doctorProviderRow) string {
	var extras []string
	for _, e := range row.Executables {
		if !e.Selected {
			extras = append(extras, e.Path)
		}
	}
	if row.ShellFunction {
		if len(extras) > 0 {
			return fmt.Sprintf("alias or function of the shell (also %s)", strings.Join(extras, ", "))
		}
		return "alias or function of the shell"
	}
	if row.Path != "" {
		if len(extras) > 0 {
			return fmt.Sprintf("%s (also %s)", row.Path, strings.Join(extras, ", "))
		}
		return row.Path
	}
	if len(extras) > 0 {
		return strings.Join(extras, ", ")
	}
	return ""
}
