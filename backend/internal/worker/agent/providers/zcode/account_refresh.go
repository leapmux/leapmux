package zcode

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"time"

	"github.com/leapmux/leapmux/internal/util/regularfile"
)

// Local reads detect sign-in and built-in provider release changes even when
// the app-server offers no models and therefore makes no runtime credential
// requests. They send no billing request unless a credential changes, the
// built-in provider release changes, a pending plan becomes effective, or a
// retry is due.
const zcodeAccountPollInterval = 30 * time.Second

var zcodeStartPlanRecheckDelays = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}

const zcodeStartPlanRecheckTimerTag = "zcode-start-plan-recheck"

func (a *Agent) refreshAccountSnapshot(state *zcodeAccountState) bool {
	if state.unpushed() {
		if err := a.sendAccountSnapshot(state, a.APITimeout()); err != nil {
			slog.Warn("zcode account provider update failed", "agent_id", a.AgentID(), "error", err)
			return false
		}
	}
	state.mu.Lock()
	generation, refreshed := state.pushedGeneration, state.catalogGeneration
	state.mu.Unlock()
	if generation != refreshed {
		// The generation becomes catalog-refreshed only after the registry and
		// catalog reads of one pass both succeed.
		if err := a.awaitZCodeCatalogRefresh(); err != nil {
			slog.Warn("zcode model catalog refresh failed", "agent_id", a.AgentID(), "error", err)
		} else {
			state.mu.Lock()
			state.catalogGeneration = generation
			state.mu.Unlock()
			a.refreshZCodeUsageFromSession()
		}
	}
	return true
}

// recheckStartPlans is the sole refresh owner after the initial snapshot. It
// invalidates old credentials before checking replacements and serializes every
// snapshot publication. A result for an obsolete credential never replaces a new one.
func (a *Agent) recheckStartPlans(state *zcodeAccountState) {
	trimmedPath := zcodeTrimJSString(a.builtinProviderConfigPath)
	var (
		absPath       string
		pathHashHex   string
		hasPathHash   bool
		lastRawDigest [sha256.Size]byte
		hasLastDigest bool
	)
	if trimmedPath != "" {
		if abs, err := filepath.Abs(trimmedPath); err == nil {
			absPath = abs
			sum := sha256.Sum256([]byte(filepath.Clean(abs)))
			pathHashHex = fmt.Sprintf("%x", sum)
			hasPathHash = true
		}
	}
	for a.Context().Err() == nil {
		if !hasPathHash {
			if release, basedOn, err := loadZCodeBuiltinProviderFile(a.builtinProviderConfigPath); err != nil {
				slog.Warn("zcode built-in provider configuration is unreadable; keeping the current release", "agent_id", a.AgentID(), "error", err)
			} else if basedOn != state.currentRelease().basedOn && state.replaceRelease(zcodeBuiltinRelease{
				basedOn:   basedOn,
				rules:     release.Config.ProviderConfigRules.ProviderRules,
				canonical: release.canonicalAccountModelIDs(),
			}, a.Clock().Now()) {
				slog.Info("zcode built-in provider configuration changed", "agent_id", a.AgentID(), "based_on", basedOn)
			}
		} else {
			data, err := regularfile.Read(trimmedPath, regularfile.ConfigLimit)
			if err != nil {
				slog.Warn("zcode built-in provider configuration is unreadable; keeping the current release", "agent_id", a.AgentID(), "error", err)
			} else if digest := sha256.Sum256(data); !hasLastDigest || digest != lastRawDigest {
				release, err := decodeZCodeBuiltinProviderBytes(data, absPath)
				if err != nil {
					slog.Warn("zcode built-in provider configuration is unreadable; keeping the current release", "agent_id", a.AgentID(), "error", err)
				} else {
					lastRawDigest = digest
					hasLastDigest = true
					basedOn := "zcode-builtin:" + strconv.FormatInt(*release.Revision, 10) + ":" + pathHashHex
					if basedOn != state.currentRelease().basedOn && state.replaceRelease(zcodeBuiltinRelease{
						basedOn:   basedOn,
						rules:     release.Config.ProviderConfigRules.ProviderRules,
						canonical: release.canonicalAccountModelIDs(),
					}, a.Clock().Now()) {
						slog.Info("zcode built-in provider configuration changed", "agent_id", a.AgentID(), "based_on", basedOn)
					}
				}
			}
		}
		current := state.currentRelease()
		bindings := a.readAccountBindings(current.rules)
		state.reconcileBindings(bindings, a.Clock().Now())
		if !a.refreshAccountSnapshot(state) {
			if !a.waitForAccountRefresh(state, zcodeAccountPollInterval) {
				return
			}
			continue
		}
		due := state.dueStartPlans(a.Clock().Now())
		if len(due) > 0 {
			results := a.startPlanChecker(current.canonical).start(a.Context(), zcodeStartPlanTargets(due), zcodeStartPlanCheckTimeout).wait()
			if a.Context().Err() != nil {
				return
			}
			// A sign-in can change during HTTP. Reconcile before admitting results.
			bindings = a.readAccountBindings(current.rules)
			state.reconcileBindings(bindings, a.Clock().Now())
			state.completeChecks(due, results, a.Clock().Now())
			// The next iteration publishes through the same path as invalidations
			// and retries, including the session refresh after a delayed acknowledgement.
			continue
		}
		delay := state.nextDelay(a.Clock().Now())
		if delay > 0 && !a.waitForAccountRefresh(state, delay) {
			return
		}
	}
}

func (a *Agent) waitForAccountRefresh(state *zcodeAccountState, delay time.Duration) bool {
	timer := a.Clock().NewTimer(delay, zcodeStartPlanRecheckTimerTag)
	select {
	case <-timer.C:
		return true
	case <-state.refresh:
		timer.Stop(zcodeStartPlanRecheckTimerTag)
		return true
	case <-a.Context().Done():
		timer.Stop(zcodeStartPlanRecheckTimerTag)
		return false
	}
}

func (a *Agent) startPlanRequestAuth(ctx context.Context, state *zcodeAccountState, binding zcodeAccountBinding, usage bool) (zcodeRequestAuth, error) {
	for {
		credential := binding.startPlanCredential()
		if credential == "" {
			return zcodeRequestAuth{}, zcodeMissingCredentialError(binding.accountID)
		}
		accepted, changed := state.credentialAccepted(binding.legacyID, credential, usage)
		if accepted {
			return zcodeRequestAuth{APIKey: credential}, nil
		}
		if changed == nil {
			return zcodeRequestAuth{}, fmt.Errorf("the ZCode Start Plan for provider %q is not available; check the plan in the ZCode application", binding.accountID)
		}
		state.requestRefresh()
		select {
		case <-ctx.Done():
			return zcodeRequestAuth{}, ctx.Err()
		case <-changed:
		}
		var ok bool
		binding, ok = state.binding(binding.accountID)
		if !ok {
			return zcodeRequestAuth{}, errZCodeScopeInvalidated
		}
		credentials := a.readAccountCredentialsContext(ctx)
		session, _, err := credentials.session(binding.family())
		a.warnCredentialStoreError(err)
		binding.session = session
	}
}
