package agent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/redact"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/pathutil"
)

// sharedRedactVariables are common cloud secret environment variables harvested
// for exact-value redaction across every provider without appearing in the UI.
var sharedRedactVariables = []string{
	"AWS_SECRET_ACCESS_KEY",
	"AWS_SESSION_TOKEN",
	"AZURE_CLIENT_SECRET",
}

// sharedProxyVariables are inspected solely for embedded URL passwords so
// credential-free proxy hosts remain visible in diagnostic errors.
var sharedProxyVariables = []string{
	"HTTP_PROXY",
	"HTTPS_PROXY",
	"ALL_PROXY",
	"http_proxy",
	"https_proxy",
	"all_proxy",
}

// ProviderDiagnosis is the complete diagnostic result for one agent provider on
// this Worker. All text and path fields in Diagnostic and Environment are
// redacted; OptionGroups carries the raw probed catalog for the service layer
// to sanitize and persist.
type ProviderDiagnosis struct {
	Diagnostic   *leapmuxv1.AgentProviderDiagnostic
	Environment  *leapmuxv1.AgentLaunchEnvironment
	OptionGroups []*leapmuxv1.AvailableOptionGroup
	ProbeCached  bool
	ProbeOK      bool
}

// DiagnoseProvider checks one provider's launch environment, executables,
// installation, sign-in state, and non-interactive startup probe on this Worker.
// It returns a Go error only for an unknown provider, a closed Manager, or a
// canceled caller context; every other fault is reported in ProviderDiagnosis.
func (m *Manager) DiagnoseProvider(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	opts Options,
	refresh bool,
) (ProviderDiagnosis, error) {
	if err := ctx.Err(); err != nil {
		return ProviderDiagnosis{}, err
	}
	reg, ok := m.registry.Registration(provider)
	if !ok {
		return ProviderDiagnosis{}, fmt.Errorf("unknown agent provider %v", provider)
	}
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return ProviderDiagnosis{}, ErrManagerClosed
	}

	shell := opts.Shell
	if shell == "" {
		shell = terminal.ResolveDefaultShell()
	}
	apiTimeout := opts.EffectiveAPITimeout()
	candidates := reg.Locator.Candidates()
	agentName := agentlabels.DisplayName(provider)
	envProbeVars := diagnosticEnvProbeVariables(reg)

	// Step 1: Read the launch environment and look up the locator concurrently.
	step1Ctx, step1Cancel := context.WithTimeout(ctx, apiTimeout)
	var (
		env    launch.Environment
		lookup launch.Lookup
		step1  sync.WaitGroup
	)
	step1.Go(func() {
		env = launch.ReadEnvironment(step1Ctx, shell, opts.LoginShell, envProbeVars)
	})
	step1.Go(func() {
		lookup = reg.Locator.Lookup(step1Ctx, shell, opts.LoginShell)
	})
	step1.Wait()
	step1Cancel()

	if err := ctx.Err(); err != nil {
		return ProviderDiagnosis{}, err
	}

	envProto := &leapmuxv1.AgentLaunchEnvironment{
		Shell:         env.Shell,
		LoginShell:    env.LoginShell,
		Path:          append([]string(nil), env.Path...),
		PathSeparator: string(os.PathListSeparator),
	}
	if !env.Result.Settled() {
		envProto.Error = "The shell of this Worker did not answer."
	}

	variables := make([]*leapmuxv1.AgentEnvironmentVariable, 0, len(reg.CredentialVariables))
	for _, name := range reg.CredentialVariables {
		variables = append(variables, &leapmuxv1.AgentEnvironmentVariable{
			Name: name,
			Set:  env.Result.Settled() && env.Values[name] != "",
		})
	}

	var executables []*leapmuxv1.AgentExecutable
	if len(candidates) > 0 && env.Result.Settled() {
		for _, path := range launch.FindExecutables(env.Path, env.PathExt, candidates) {
			executables = append(executables, &leapmuxv1.AgentExecutable{Path: path})
		}
	}

	diag := &leapmuxv1.AgentProviderDiagnostic{
		Provider:    provider,
		Commands:    candidates,
		Executables: executables,
		Variables:   variables,
		CheckedAt:   time.Now().UTC().Format(time.RFC3339),
	}

	homeDir := opts.EffectiveHomeDir()
	redactor := buildDiagnosticRedactor(homeDir, reg.CredentialVariables, reg.RedactVariables, env.Values)

	// Step 2: Unsettled environment or non-Found lookup returns without probing.
	if !env.Result.Settled() || lookup.Resolution == launch.Unknown {
		diag.Readiness = leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_UNDETERMINED
		diag.Hint = diagnosticHint(diag.Readiness, agentName, "", diag.Executables, "")
		redactDiagnosis(redactor, diag, envProto)
		return ProviderDiagnosis{Diagnostic: diag, Environment: envProto}, nil
	}
	if lookup.Resolution == launch.Missing {
		diag.Readiness = leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND
		cmdName := ""
		if len(candidates) > 0 {
			cmdName = candidates[0]
		}
		diag.CommandOverride = lookup.Override
		diag.Hint = diagnosticHint(diag.Readiness, agentName, cmdName, diag.Executables, diag.CommandOverride)
		redactDiagnosis(redactor, diag, envProto)
		return ProviderDiagnosis{Diagnostic: diag, Environment: envProto}, nil
	}

	// Step 3: Run installation inspection, sign-in check, and catalog probe concurrently.
	var (
		inst        Installation
		signInState leapmuxv1.AgentSignInState
		signInErr   error
		probe       CatalogProbe
		probeErr    error
		step3       sync.WaitGroup
	)
	if reg.InspectInstallation != nil {
		step3.Go(func() {
			inst = reg.InspectInstallation(ctx, opts, lookup)
		})
	}
	if reg.CheckSignIn != nil {
		step3.Go(func() {
			signInState, signInErr = reg.CheckSignIn(ctx, opts)
		})
	}
	step3.Go(func() {
		probe, probeErr = m.ProbeProviderOptionCatalog(ctx, provider, opts, refresh)
	})
	step3.Wait()

	if errors.Is(probeErr, ErrManagerClosed) {
		return ProviderDiagnosis{}, ErrManagerClosed
	}
	if err := ctx.Err(); err != nil {
		return ProviderDiagnosis{}, err
	}

	// Step 4: Executable selection and shell callable reporting.
	diag.CommandOverride = lookup.Override
	diag.ShellFunction = lookup.ShellCallable
	diag.Version = inst.Version
	if inst.VersionErr != nil {
		diag.VersionError = inst.VersionErr.Error()
	}
	if len(candidates) > 0 {
		if !lookup.ShellCallable && lookup.Path != "" {
			selectExecutable(diag.Executables, lookup.Path)
		}
	} else if lookup.Path != "" {
		diag.Executables = []*leapmuxv1.AgentExecutable{{
			Path:     lookup.Path,
			Selected: !lookup.ShellCallable,
		}}
	}

	// Step 5: Sign-in state and readiness classification.
	var finalSignIn leapmuxv1.AgentSignInState
	if reg.CheckSignIn != nil {
		if signInErr != nil {
			finalSignIn = leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED
		} else {
			finalSignIn = signInState
		}
		if finalSignIn == leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT {
			// Prevent a catalog probe that succeeded while signed out from staying
			// cached for 60s and returning stale models after the user signs in.
			m.invalidateCatalogProbeCache(provider, opts)
		}
	} else {
		finalSignIn = probe.SignIn
	}
	diag.SignIn = finalSignIn
	diag.Readiness = classifyReadiness(finalSignIn, probeErr)
	if probeErr != nil {
		diag.Error = probeErr.Error()
	}

	// Step 6: Actionable hint for every non-READY state.
	cmdName := lookup.Command
	if cmdName == "" && len(candidates) > 0 {
		cmdName = candidates[0]
	}
	diag.Hint = diagnosticHint(diag.Readiness, agentName, cmdName, diag.Executables, diag.CommandOverride)

	// Step 7: Redact every text and path before returning.
	redactDiagnosis(redactor, diag, envProto)

	return ProviderDiagnosis{
		Diagnostic:   diag,
		Environment:  envProto,
		OptionGroups: probe.OptionGroups,
		ProbeCached:  probe.Cached,
		ProbeOK:      probeErr == nil,
	}, nil
}

// RedactProbeError reads the provider's launch environment and redacts secrets
// and home-directory paths from err. When the shell environment cannot be read,
// it returns a generic message so an unknown secret cannot leak.
func (m *Manager) RedactProbeError(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	opts Options,
	err error,
) string {
	if err == nil {
		return ""
	}
	reg, ok := m.registry.Registration(provider)
	homeDir := opts.EffectiveHomeDir()
	if !ok || (len(reg.CredentialVariables) == 0 && len(reg.RedactVariables) == 0) {
		return buildDiagnosticRedactor(homeDir, nil, nil, nil).Text(err.Error())
	}
	shell := opts.Shell
	if shell == "" {
		shell = terminal.ResolveDefaultShell()
	}
	envCtx, cancel := context.WithTimeout(ctx, opts.EffectiveAPITimeout())
	defer cancel()
	env := launch.ReadEnvironment(envCtx, shell, opts.LoginShell, diagnosticEnvProbeVariables(reg))
	if !env.Result.Settled() {
		return "the agent did not start"
	}
	return buildDiagnosticRedactor(homeDir, reg.CredentialVariables, reg.RedactVariables, env.Values).Text(err.Error())
}

func diagnosticEnvProbeVariables(reg Registration) []string {
	seen := make(map[string]struct{}, len(reg.CredentialVariables)+len(reg.RedactVariables)+len(sharedRedactVariables)+len(sharedProxyVariables))
	out := make([]string, 0, len(reg.CredentialVariables)+len(reg.RedactVariables)+len(sharedRedactVariables)+len(sharedProxyVariables))
	appendUnique := func(names []string) {
		for _, name := range names {
			if name == "" {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	appendUnique(reg.CredentialVariables)
	appendUnique(reg.RedactVariables)
	appendUnique(sharedRedactVariables)
	appendUnique(sharedProxyVariables)
	return out
}

func buildDiagnosticRedactor(homeDir string, credVars, redactVars []string, shellValues map[string]string) *redact.Redactor {
	secrets := make([]string, 0, len(credVars)+len(redactVars)+len(sharedRedactVariables)+len(sharedProxyVariables))
	harvestLiteral := func(names []string) {
		for _, name := range names {
			if val := shellValues[name]; val != "" {
				secrets = append(secrets, val)
			}
			if val := os.Getenv(name); val != "" {
				secrets = append(secrets, val)
			}
		}
	}
	harvestLiteral(credVars)
	harvestLiteral(redactVars)
	harvestLiteral(sharedRedactVariables)

	harvestProxyPassword := func(raw string) {
		if raw == "" {
			return
		}
		parsed, err := url.Parse(raw)
		if err != nil || parsed.User == nil {
			return
		}
		if pw, ok := parsed.User.Password(); ok && pw != "" {
			secrets = append(secrets, pw)
		}
	}
	for _, name := range sharedProxyVariables {
		harvestProxyPassword(shellValues[name])
		harvestProxyPassword(os.Getenv(name))
	}
	return redact.New(homeDir, secrets)
}

func redactDiagnosis(r *redact.Redactor, diag *leapmuxv1.AgentProviderDiagnostic, env *leapmuxv1.AgentLaunchEnvironment) {
	if env != nil {
		env.Shell = r.Path(env.Shell)
		for i, p := range env.Path {
			env.Path[i] = r.Path(p)
		}
		env.Error = r.Text(env.Error)
	}
	if diag != nil {
		diag.CommandOverride = r.Path(diag.CommandOverride)
		for _, exec := range diag.Executables {
			exec.Path = r.Path(exec.Path)
		}
		diag.Version = r.Text(diag.Version)
		diag.VersionError = r.Text(diag.VersionError)
		diag.Error = r.Text(diag.Error)
		diag.Hint = r.Text(diag.Hint)
	}
}

func selectExecutable(executables []*leapmuxv1.AgentExecutable, programPath string) {
	for _, e := range executables {
		if pathutil.SamePath(e.Path, programPath) {
			e.Selected = true
			return
		}
	}
	// Some shells (such as Nushell) expand symlinks on the resolved executable
	// path while FindExecutables records the unexpanded PATH entry.
	resolvedTarget, err := filepath.EvalSymlinks(programPath)
	if err != nil {
		return
	}
	for _, e := range executables {
		resolvedEntry, err := filepath.EvalSymlinks(e.Path)
		if err == nil && pathutil.SamePath(resolvedEntry, resolvedTarget) {
			e.Selected = true
			return
		}
	}
}

func classifyReadiness(signIn leapmuxv1.AgentSignInState, probeErr error) leapmuxv1.AgentProviderReadiness {
	switch {
	case signIn == leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT:
		return leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT
	case errors.Is(probeErr, ErrCatalogProbeControlRefused) || errors.Is(probeErr, ErrStartupCanceled):
		return leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NEEDS_APPROVAL
	case errors.Is(probeErr, context.DeadlineExceeded):
		return leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_TIMED_OUT
	case probeErr != nil:
		return leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_START_FAILED
	default:
		return leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY
	}
}

func diagnosticHint(
	readiness leapmuxv1.AgentProviderReadiness,
	agentName string,
	command string,
	executables []*leapmuxv1.AgentExecutable,
	commandOverride string,
) string {
	switch readiness {
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND:
		if commandOverride != "" {
			return fmt.Sprintf("The configured %s override (`%s`) was not found. Update or unset the override, then check again.", agentName, commandOverride)
		}
		if len(executables) > 0 {
			return fmt.Sprintf("The shell of this Worker does not find `%s`, although `%s` exists. Check the startup files of the shell.", command, executables[0].Path)
		}
		return fmt.Sprintf("Install %s on this Worker, or add its folder to the `PATH` of the login shell. Then check again.", agentName)
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT:
		if command == "" {
			return fmt.Sprintf("Open %s on this Worker, and sign in. Then check again.", agentName)
		}
		return fmt.Sprintf("Open a terminal on this Worker, run `%s`, and sign in. Then check again.", command)
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NEEDS_APPROVAL:
		return fmt.Sprintf("%s asks a question before it starts. Open a tab with %s on this Worker, and answer it.", agentName, agentName)
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_TIMED_OUT:
		if command == "" {
			return fmt.Sprintf("%s did not answer in time. Open %s on this Worker to see why.", agentName, agentName)
		}
		return fmt.Sprintf("%s did not answer in time. Run `%s` in a terminal on this Worker to see why.", agentName, command)
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_START_FAILED:
		if command == "" {
			return fmt.Sprintf("The program ended before it was ready. Open %s on this Worker to see the full error.", agentName)
		}
		return fmt.Sprintf("The program ended before it was ready. Open a terminal on this Worker, and run `%s` to see the full error.", command)
	case leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_UNDETERMINED:
		return "The shell of this Worker did not answer. Check the startup files of the shell."
	default:
		return ""
	}
}
