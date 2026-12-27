package cmd

import (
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
	Readiness       string                     `json:"readiness" table:"READINESS"`
	Version         string                     `json:"version" table:"VERSION"`
	SignIn          string                     `json:"sign_in" table:"SIGN IN"`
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
	if inv.Changed(workerFlag) {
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

	type workerResult struct {
		worker doctorProviderWorker
		rows   []doctorProviderRow
	}
	perWorker := make([]workerResult, len(workers))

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

func diagnoseWorkerProviders(
	s *session,
	wk *leapmuxv1.Worker,
	providers []leapmuxv1.AgentProvider,
	allMode bool,
	refresh bool,
) struct {
	worker doctorProviderWorker
	rows   []doctorProviderRow
} {
	type resType = struct {
		worker doctorProviderWorker
		rows   []doctorProviderRow
	}
	workerID := wk.GetId()
	workerLabel := cli.ShortID(workerID)

	if !wk.GetOnline() {
		rowProvider := ""
		var enumVal leapmuxv1.AgentProvider
		if !allMode && len(providers) == 1 {
			enumVal = providers[0]
			rowProvider = agentlabels.CLIAlias(enumVal)
		}
		return resType{
			worker: doctorProviderWorker{
				WorkerID: workerID,
				Worker:   workerLabel,
				Online:   false,
				Path:     []string{},
			},
			rows: []doctorProviderRow{{
				WorkerID:     workerID,
				Worker:       workerLabel,
				Online:       false,
				Provider:     rowProvider,
				Readiness:    "worker_offline",
				SignIn:       "unknown",
				Commands:     []string{},
				Executables:  []doctorProviderExecutable{},
				Variables:    []doctorProviderVariable{},
				providerEnum: enumVal,
			}},
		}
	}

	openSetup := s.timed()
	var (
		resolvedName = workerLabel
		workerEnv    *leapmuxv1.AgentLaunchEnvironment
		envMu        sync.Mutex
		rows         = make([]doctorProviderRow, len(providers))
	)
	openErr := withWorkerChannel(openSetup.ctx, s.c, workerID, func(w workerCall) error {
		openSetup.Close()
		untimedIPCLane(&w)

		// Best-effort read of the Worker's display name.
		infoCtx, infoCancel := context.WithTimeout(s.ctx, doctorCheckTimeout)
		var infoResp leapmuxv1.GetWorkerSystemInfoResponse
		if err := w.Call(infoCtx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &infoResp); err == nil && infoResp.GetName() != "" {
			resolvedName = infoResp.GetName()
		}
		infoCancel()

		var g errgroup.Group
		g.SetLimit(providerCheckConcurrency)
		for i, p := range providers {
			pIdx := i
			provider := p
			g.Go(func() error {
				callCtx, cancel := context.WithTimeout(s.ctx, providerCheckDeadline)
				defer cancel()
				var resp leapmuxv1.DiagnoseAgentProviderResponse
				err := w.Call(
					callCtx,
					leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure,
					&leapmuxv1.DiagnoseAgentProviderRequest{Provider: provider, Refresh: refresh},
					&resp,
				)
				if err != nil {
					rows[pIdx] = doctorProviderRow{
						WorkerID:     workerID,
						Worker:       resolvedName,
						Online:       true,
						Provider:     agentlabels.CLIAlias(provider),
						Readiness:    "check_failed",
						SignIn:       "unknown",
						Error:        err.Error(),
						Commands:     []string{},
						Executables:  []doctorProviderExecutable{},
						Variables:    []doctorProviderVariable{},
						providerEnum: provider,
					}
					return nil
				}
				if env := resp.GetEnvironment(); env != nil {
					envMu.Lock()
					if workerEnv == nil {
						workerEnv = env
					}
					envMu.Unlock()
				}
				rows[pIdx] = doctorProviderRowFromProto(workerID, resolvedName, provider, resp.GetDiagnostic())
				return nil
			})
		}
		return g.Wait()
	})
	openSetup.Close()

	if openErr != nil {
		rowProvider := ""
		var enumVal leapmuxv1.AgentProvider
		if !allMode && len(providers) == 1 {
			enumVal = providers[0]
			rowProvider = agentlabels.CLIAlias(enumVal)
		}
		return resType{
			worker: doctorProviderWorker{
				WorkerID: workerID,
				Worker:   workerLabel,
				Online:   true,
				Path:     []string{},
				Error:    openErr.Error(),
			},
			rows: []doctorProviderRow{{
				WorkerID:     workerID,
				Worker:       workerLabel,
				Online:       true,
				Provider:     rowProvider,
				Readiness:    "check_failed",
				SignIn:       "unknown",
				Error:        openErr.Error(),
				Commands:     []string{},
				Executables:  []doctorProviderExecutable{},
				Variables:    []doctorProviderVariable{},
				providerEnum: enumVal,
			}},
		}
	}

	wkReport := doctorProviderWorker{
		WorkerID: workerID,
		Worker:   resolvedName,
		Online:   true,
		Path:     []string{},
	}
	if workerEnv != nil {
		wkReport.Shell = workerEnv.GetShell()
		wkReport.LoginShell = workerEnv.GetLoginShell()
		if len(workerEnv.GetPath()) > 0 {
			wkReport.Path = append([]string(nil), workerEnv.GetPath()...)
		}
		wkReport.Error = workerEnv.GetError()
	}
	return resType{worker: wkReport, rows: rows}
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

func doctorReadinessToken(r leapmuxv1.AgentProviderReadiness) string {
	switch r {
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY:
		return "ready"
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND:
		return "not_found"
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT:
		return "signed_out"
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NEEDS_APPROVAL:
		return "needs_approval"
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_TIMED_OUT:
		return "timed_out"
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_START_FAILED:
		return "start_failed"
	default:
		return "undetermined"
	}
}

func doctorSignInToken(s leapmuxv1.AgentSignInState) string {
	switch s {
	case leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN:
		return "signed_in"
	case leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT:
		return "signed_out"
	default:
		return "unknown"
	}
}

func doctorProviderRowIsNotInstalled(row doctorProviderRow) bool {
	return row.Readiness == "not_found" && len(row.Executables) == 0
}

func doctorProviderRowIsFault(row doctorProviderRow, allMode bool) bool {
	switch row.Readiness {
	case "ready", "worker_offline":
		return false
	case "not_found":
		return !allMode || len(row.Executables) > 0
	default:
		return true
	}
}

func doctorReadinessLabel(readiness string) string {
	switch readiness {
	case "ready":
		return "ready"
	case "not_found":
		return "not found"
	case "signed_out":
		return "signed out"
	case "needs_approval":
		return "needs approval"
	case "timed_out":
		return "timed out"
	case "start_failed":
		return "cannot start"
	case "undetermined":
		return "unknown"
	case "check_failed":
		return "check failed"
	case "worker_offline":
		return "offline"
	default:
		return readiness
	}
}

func doctorSignInLabel(signIn string) string {
	switch signIn {
	case "signed_in":
		return "signed in"
	case "signed_out":
		return "signed out"
	default:
		return "unknown"
	}
}

func doctorProviderDisplayName(row doctorProviderRow) string {
	if row.providerEnum != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return agentlabels.DisplayName(row.providerEnum)
	}
	if p, ok := agentlabels.ParseProvider(row.Provider); ok {
		return agentlabels.DisplayName(p)
	}
	return row.Provider
}

func (r doctorProviderReport) RenderText(w io.Writer) error {
	rowsByWorker := make(map[string][]doctorProviderRow, len(r.Workers))
	for _, row := range r.Providers {
		rowsByWorker[row.WorkerID] = append(rowsByWorker[row.WorkerID], row)
	}

	for _, wk := range r.Workers {
		state := "offline"
		if wk.Online {
			state = "online"
		}
		if _, err := fmt.Fprintf(w, "%s (%s)\n", termsanitize.SingleLine(wk.Worker), state); err != nil {
			return err
		}
		if !wk.Online {
			if _, err := fmt.Fprintln(w, "  [warn] not checked"); err != nil {
				return err
			}
			continue
		}
		rows := rowsByWorker[wk.WorkerID]
		if r.allMode {
			var notInstalled []string
			for _, row := range rows {
				if doctorProviderRowIsNotInstalled(row) {
					notInstalled = append(notInstalled, termsanitize.SingleLine(doctorProviderDisplayName(row)))
					continue
				}
				tag := "[ok]"
				if row.Readiness != "ready" {
					tag = "[fail]"
				}
				name := termsanitize.SingleLine(doctorProviderDisplayName(row))
				detail := doctorReadinessLabel(row.Readiness)
				if row.Readiness == "ready" && row.Version != "" {
					detail = fmt.Sprintf("ready (%s)", termsanitize.SingleLine(row.Version))
				}
				if _, err := fmt.Fprintf(w, "  %-6s %-18s %s\n", tag, name, detail); err != nil {
					return err
				}
				if row.Readiness != "ready" {
					if row.Error != "" {
						if _, err := fmt.Fprintf(w, "         error: %s\n", termsanitize.SingleLine(row.Error)); err != nil {
							return err
						}
					}
					if row.Hint != "" {
						if _, err := fmt.Fprintf(w, "         fix: %s\n", termsanitize.SingleLine(row.Hint)); err != nil {
							return err
						}
					}
				}
			}
			if len(notInstalled) > 0 {
				if _, err := fmt.Fprintf(w, "  Not installed: %s\n", strings.Join(notInstalled, ", ")); err != nil {
					return err
				}
			}
			continue
		}

		for _, row := range rows {
			tag := "[ok]"
			if row.Readiness != "ready" {
				tag = "[fail]"
			}
			name := termsanitize.SingleLine(doctorProviderDisplayName(row))
			if _, err := fmt.Fprintf(w, "  %-6s %-18s %s\n", tag, name, doctorReadinessLabel(row.Readiness)); err != nil {
				return err
			}
			if cmdLine := formatDoctorCommandLine(row); cmdLine != "" {
				if _, err := fmt.Fprintf(w, "         command:  %s\n", termsanitize.SingleLine(cmdLine)); err != nil {
					return err
				}
			}
			if row.CommandOverride != "" {
				if _, err := fmt.Fprintf(w, "         override: %s\n", termsanitize.SingleLine(row.CommandOverride)); err != nil {
					return err
				}
			}
			if row.Version != "" {
				if _, err := fmt.Fprintf(w, "         version:  %s\n", termsanitize.SingleLine(row.Version)); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintf(w, "         sign-in:  %s\n", doctorSignInLabel(row.SignIn)); err != nil {
				return err
			}
			if row.Models > 0 {
				if row.DefaultModel != "" {
					if _, err := fmt.Fprintf(w, "         models:   %d (default %s)\n", row.Models, termsanitize.SingleLine(row.DefaultModel)); err != nil {
						return err
					}
				} else {
					if _, err := fmt.Fprintf(w, "         models:   %d\n", row.Models); err != nil {
						return err
					}
				}
			}
			if wk.Shell != "" {
				shellLine := termsanitize.SingleLine(wk.Shell)
				if wk.LoginShell {
					shellLine += " (login shell)"
				}
				if _, err := fmt.Fprintf(w, "         shell:    %s\n", shellLine); err != nil {
					return err
				}
			}
			if wk.Error != "" {
				if _, err := fmt.Fprintf(w, "         env err:  %s\n", termsanitize.SingleLine(wk.Error)); err != nil {
					return err
				}
			} else if len(wk.Path) > 0 {
				if _, err := fmt.Fprintf(w, "         PATH:     %s\n", termsanitize.SingleLine(strings.Join(wk.Path, ":"))); err != nil {
					return err
				}
			}
			for _, v := range row.Variables {
				status := "not set"
				if v.Set {
					status = "set"
				}
				if _, err := fmt.Fprintf(w, "         %s: %s\n", termsanitize.SingleLine(v.Name), status); err != nil {
					return err
				}
			}
			if row.Error != "" {
				if _, err := fmt.Fprintf(w, "         error: %s\n", termsanitize.SingleLine(row.Error)); err != nil {
					return err
				}
			}
			if row.Hint != "" {
				if _, err := fmt.Fprintf(w, "         fix: %s\n", termsanitize.SingleLine(row.Hint)); err != nil {
					return err
				}
			}
		}
	}
	return nil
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
