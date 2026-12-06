package zcode

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func zcodeStateTestBinding(credential string) zcodeAccountBinding {
	var rule zcodeBuiltinProviderRule
	rule.ProviderID = "account:zai-start-plan"
	rule.Config.Access.Type = zcodeAccountAccessType
	rule.Config.Access.AccountType = zcodeFamilyZAI
	rule.Config.Access.Mode = zcodeStartPlanMode
	return zcodeAccountBinding{
		rule: rule, accountID: rule.ProviderID, legacyID: "builtin:zai-start-plan",
		session: zcodeAccountSession{zcodeJWT: credential}, current: true,
	}
}

func TestZCodeAccountState_RequiresAcceptedEntitlementForChangedCredentials(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	old := zcodeStateTestBinding("old")
	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{old}}, map[string]zcodeAccountEntitlement{old.legacyID: zcodeAvailable("old-model")}, now)
	state.accepted(0, []zcodeAccountBinding{old})
	fresh := zcodeStateTestBinding("new")
	state.reconcileBindings([]zcodeAccountBinding{fresh}, now)
	_, invalidatedGeneration := state.payload("r")
	state.accepted(invalidatedGeneration, []zcodeAccountBinding{fresh})
	accepted, _ := state.credentialAccepted(fresh.legacyID, "new", false)
	assert.False(t, accepted, "publishing an unknown entitlement does not authorize a model request")
	state.completeChecks([]zcodeAccountBinding{fresh}, map[string]zcodeAccountEntitlement{fresh.legacyID: zcodeAvailable("new-model")}, now)
	accepted, _ = state.credentialAccepted(fresh.legacyID, "new", false)
	assert.False(t, accepted, "a learned entitlement must reach the app-server before authorization")
	payload, generation := state.payload("r")
	assert.Equal(t, []string{"new-model"}, payload.Providers[fresh.accountID].BuiltinModelIDs)
	state.accepted(generation, []zcodeAccountBinding{fresh})
	accepted, _ = state.credentialAccepted(fresh.legacyID, "new", false)
	assert.True(t, accepted)
}

func TestZCodeAccountState_RejectsResultsForReplacedCredentials(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	old := zcodeStateTestBinding("old")
	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{old}}, nil, now)
	fresh := zcodeStateTestBinding("new")
	state.reconcileBindings([]zcodeAccountBinding{fresh}, now)
	state.completeChecks([]zcodeAccountBinding{old}, map[string]zcodeAccountEntitlement{old.legacyID: zcodeAvailable("obsolete")}, now)
	payload, _ := state.payload("r")
	assert.False(t, payload.Providers[fresh.accountID].Access.Entitled)
	assert.Equal(t, zcodeAvailabilityUnknown, payload.States[fresh.accountID].Availability)
	require.Len(t, state.dueStartPlans(now), 1)
	state.completeChecks([]zcodeAccountBinding{fresh}, map[string]zcodeAccountEntitlement{fresh.legacyID: zcodeAvailable("current")}, now)
	payload, _ = state.payload("r")
	assert.Equal(t, []string{"current"}, payload.Providers[fresh.accountID].BuiltinModelIDs)
}

func TestZCodeAccountState_KeepsFiniteRetriesUntilTheCredentialChanges(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	binding := zcodeStateTestBinding("old")
	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}}, nil, now)
	for _, delay := range zcodeStartPlanRecheckDelays {
		assert.Empty(t, state.dueStartPlans(now))
		now = now.Add(delay)
		due := state.dueStartPlans(now)
		require.Len(t, due, 1)
		state.completeChecks(due, nil, now)
	}
	assert.Empty(t, state.dueStartPlans(now.Add(365*24*time.Hour)))
	fresh := zcodeStateTestBinding("new")
	state.reconcileBindings([]zcodeAccountBinding{fresh}, now)
	require.Len(t, state.dueStartPlans(now), 1, "a new sign-in starts a new check budget")
}

func TestZCodeAccountState_SchedulesPendingTimesWithoutOverflow(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	binding := zcodeStateTestBinding("credential")
	for _, test := range []struct {
		name      string
		effective *float64
		wantDelay time.Duration
	}{
		{name: "an absent effective time", wantDelay: zcodeAccountPollInterval},
		{name: "zero", effective: new(float64), wantDelay: zcodeAccountPollInterval},
		{name: "a negative time", effective: func() *float64 { value := -1.0; return &value }(), wantDelay: zcodeAccountPollInterval},
		{name: "a far future time", effective: func() *float64 { value := 1e300; return &value }(), wantDelay: zcodeAccountPollInterval},
		{name: "a fractional time", effective: func() *float64 { value := 0.5; return &value }(), wantDelay: 500 * time.Millisecond},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}}, map[string]zcodeAccountEntitlement{
				binding.legacyID: {Availability: zcodeAvailabilityPending, EffectiveAt: test.effective, Models: []string{}},
			}, now)
			assert.Equal(t, test.wantDelay, state.nextDelay(now))
			assert.Empty(t, state.dueStartPlans(now))
		})
	}
}

func TestZCodeAccountState_DistinguishesAbsentAndEmptyModelLists(t *testing.T) {
	t.Parallel()
	binding := zcodeStateTestBinding("credential")
	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}}, map[string]zcodeAccountEntitlement{
		binding.legacyID: {Availability: zcodeAvailabilityAvailable},
	}, time.Unix(0, 0))
	before, first := state.payload("r")
	assert.Nil(t, before.Providers[binding.accountID].BuiltinModelIDs)
	state.learnForTest(map[string]zcodeAccountEntitlement{binding.legacyID: zcodeAvailable()})
	after, second := state.payload("r")
	assert.NotNil(t, after.Providers[binding.accountID].BuiltinModelIDs)
	assert.Empty(t, after.Providers[binding.accountID].BuiltinModelIDs)
	assert.Greater(t, second, first)
	state.learnForTest(map[string]zcodeAccountEntitlement{binding.legacyID: zcodeAvailable()})
	_, same := state.payload("r")
	assert.Equal(t, second, same)
}

func TestZCodeAccountState_DoesNotRegressAcknowledgedGeneration(t *testing.T) {
	t.Parallel()
	binding := zcodeStateTestBinding("credential")
	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}}, nil, time.Unix(0, 0))
	state.learnForTest(map[string]zcodeAccountEntitlement{binding.legacyID: zcodeAvailable("one")})
	_, first := state.payload("r")
	state.learnForTest(map[string]zcodeAccountEntitlement{binding.legacyID: zcodeAvailable("two")})
	_, second := state.payload("r")
	state.accepted(second, []zcodeAccountBinding{binding})
	state.accepted(first, []zcodeAccountBinding{binding})
	assert.False(t, state.unpushed())
}

func TestZCodeAccountState_BindingReturnsOnlyAcceptedGeneration(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	old := zcodeStateTestBinding("old")
	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{old}}, nil, now)
	_, gen := state.payload("r")
	state.accepted(gen, []zcodeAccountBinding{old})

	// A pending binding must not be visible before acceptance.
	fresh := zcodeStateTestBinding("new")
	fresh.accountID = "account:zai-start-plan-2"
	state.reconcileBindings([]zcodeAccountBinding{old, fresh}, now)
	_, ok := state.binding("account:zai-start-plan-2")
	assert.False(t, ok, "a pending binding is not visible to runtime before acceptance")

	// After acceptance, the binding becomes visible.
	payload, pendingGen := state.payload("r")
	_ = payload
	state.accepted(pendingGen, []zcodeAccountBinding{old, fresh})
	_, ok = state.binding("account:zai-start-plan-2")
	assert.True(t, ok, "an accepted binding is visible to runtime")
}

func TestZCodeAccountState_AcceptedPublishesBindingsAtomically(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	binding := zcodeStateTestBinding("cred")
	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}}, nil, now)
	_, gen := state.payload("r")
	state.accepted(gen, []zcodeAccountBinding{binding})
	got, ok := state.binding(binding.accountID)
	require.True(t, ok)
	assert.Equal(t, binding.accountID, got.accountID)
}

func TestZCodeAccountState_ReconcileDetectsTeamProjectChange(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	teamA := zcodeStateTestCodingPlanBinding("cred")
	teamA.team = &zcodeTeamProject{organizationID: "org-a", projectID: "proj-a"}
	teamB := zcodeStateTestCodingPlanBinding("cred")
	teamB.team = &zcodeTeamProject{organizationID: "org-b", projectID: "proj-b"}

	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{teamA}}, nil, now)
	_, gen := state.payload("r")
	state.accepted(gen, []zcodeAccountBinding{teamA})
	assert.False(t, state.unpushed())

	state.reconcileBindings([]zcodeAccountBinding{teamB}, now)
	assert.True(t, state.unpushed(), "a team project change must publish a new snapshot even when provider ID and current do not change")
}

func TestZCodeAccountState_ReconcileDetectsEntitlementChange(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	available := zcodeStateTestCodingPlanBinding("cred")
	available.entitlement = zcodeAccountEntitlement{Availability: zcodeAvailabilityAvailable}
	unavailable := zcodeStateTestCodingPlanBinding("cred")
	unavailable.entitlement = zcodeAccountEntitlement{Availability: zcodeAvailabilityUnavailable, UnavailableReason: zcodeUnavailableNotEntitled}

	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{available}}, nil, now)
	_, gen := state.payload("r")
	state.accepted(gen, []zcodeAccountBinding{available})
	assert.False(t, state.unpushed())

	state.reconcileBindings([]zcodeAccountBinding{unavailable}, now)
	assert.True(t, state.unpushed(), "a coding-plan entitlement change must publish a new snapshot")
}

func zcodeStateTestCodingPlanBinding(credential string) zcodeAccountBinding {
	var rule zcodeBuiltinProviderRule
	rule.ProviderID = "account:zai-individual-coding-plan"
	rule.Config.Access.Type = zcodeAccountAccessType
	rule.Config.Access.AccountType = zcodeFamilyZAI
	rule.Config.Access.Mode = "individual-coding-plan"
	return zcodeAccountBinding{
		rule: rule, accountID: rule.ProviderID, legacyID: "builtin:zai-coding-plan",
		session: zcodeAccountSession{accessToken: credential}, current: true,
		entitlement: zcodeAccountEntitlement{Availability: zcodeAvailabilityAvailable},
	}
}

func TestZCodeAccountState_AdmitsModelsOnlyForUsableEntitlements(t *testing.T) {
	t.Parallel()
	binding := zcodeStateTestBinding("credential")
	for _, test := range []struct {
		name        string
		entitlement zcodeAccountEntitlement
		model       bool
	}{
		{name: "nonempty models", entitlement: zcodeAvailable("model"), model: true},
		{name: "absent override", entitlement: zcodeAccountEntitlement{Availability: zcodeAvailabilityAvailable}, model: true},
		{name: "explicit empty models", entitlement: zcodeAvailable(), model: false},
		{name: "unavailable", entitlement: zcodeNotEntitled},
		{name: "pending", entitlement: zcodePending(100)},
		{name: "unknown", entitlement: zcodeUnknownEntitlement},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}}, map[string]zcodeAccountEntitlement{binding.legacyID: test.entitlement}, time.Unix(0, 0))
			model, _ := state.credentialAccepted(binding.legacyID, "credential", false)
			usage, _ := state.credentialAccepted(binding.legacyID, "credential", true)
			assert.Equal(t, test.model, model)
			assert.True(t, usage)
		})
	}
}

func TestZCodeAccountState_InlineKeyRotationRequiresAcknowledgement(t *testing.T) {
	t.Parallel()
	old := zcodeStateTestCodingPlanBinding("")
	old.provider = &zcodeRegistryProvider{APIKey: &zcodeRegistryAPIKey{Source: zcodeAPIKeySourceInline, Value: "old"}}
	fresh := zcodeStateTestCodingPlanBinding("")
	fresh.provider = &zcodeRegistryProvider{APIKey: &zcodeRegistryAPIKey{Source: zcodeAPIKeySourceInline, Value: "new"}}
	state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{old}}, nil, time.Time{})
	_, initial := state.payload("r")
	state.accepted(initial, []zcodeAccountBinding{old})
	state.reconcileBindings([]zcodeAccountBinding{fresh}, time.Time{})
	payload, generation := state.payload("r")
	assert.Greater(t, generation, initial)
	assert.True(t, state.unpushed())
	before, ok := state.binding(old.accountID)
	require.True(t, ok)
	assert.Equal(t, "old", before.configKey())
	retry, retryGeneration := state.payload("r")
	assert.Equal(t, generation, retryGeneration)
	assert.Equal(t, payload.Revision, retry.Revision)
	state.accepted(generation, []zcodeAccountBinding{fresh})
	after, ok := state.binding(old.accountID)
	require.True(t, ok)
	assert.Equal(t, "new", after.configKey())
	state.reconcileBindings([]zcodeAccountBinding{fresh}, time.Time{})
	_, unchanged := state.payload("r")
	assert.Equal(t, generation, unchanged)
}

func TestZCodeAccountState_ReplaceReleaseStartsANewGeneration(t *testing.T) {
	t.Parallel()

	newState := func() (*zcodeAccountState, zcodeAccountBinding, []zcodeBuiltinProviderRule, map[string]string, time.Time) {
		now := time.Unix(0, 0)
		binding := zcodeStateTestBinding("cred")
		rules := []zcodeBuiltinProviderRule{binding.rule}
		canonical := map[string]string{"model": "MODEL"}
		state := newZCodeAccountState(
			zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}, release: zcodeBuiltinRelease{basedOn: "zcode-builtin:30:h"}},
			map[string]zcodeAccountEntitlement{binding.legacyID: zcodeAvailable("model")},
			now,
		)
		state.accepted(0, []zcodeAccountBinding{binding})
		return state, binding, rules, canonical, now
	}

	t.Run("a new release with the same bindings", func(t *testing.T) {
		t.Parallel()
		state, binding, rules, canonical, now := newState()
		assert.True(t, state.replaceRelease(zcodeBuiltinRelease{basedOn: "zcode-builtin:31:h", rules: rules, canonical: canonical}, now))
		payload, _ := state.payload("r")
		assert.Equal(t, "r#1", payload.Revision)
		assert.Equal(t, "zcode-builtin:31:h", payload.BasedOnZCodeBuiltinRevision)
		got := state.currentRelease()
		assert.Equal(t, "zcode-builtin:31:h", got.basedOn)
		assert.Equal(t, rules, got.rules)
		assert.Equal(t, canonical, got.canonical)
		due := state.dueStartPlans(now)
		require.Len(t, due, 1)
		assert.Equal(t, binding.accountID, due[0].accountID)
	})

	t.Run("the same release", func(t *testing.T) {
		t.Parallel()
		state, _, rules, canonical, now := newState()
		before, _ := state.payload("r")
		assert.False(t, state.replaceRelease(zcodeBuiltinRelease{basedOn: "zcode-builtin:30:h", rules: rules, canonical: canonical}, now))
		after, _ := state.payload("r")
		assert.Equal(t, before.Revision, after.Revision)
		assert.Equal(t, before.BasedOnZCodeBuiltinRevision, after.BasedOnZCodeBuiltinRevision)
		assert.Empty(t, state.dueStartPlans(now))
	})

	t.Run("resets exhausted retry budget and broadcasts on changed", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(0, 0)
		binding := zcodeStateTestBinding("cred")
		rules := []zcodeBuiltinProviderRule{binding.rule}
		canonical := map[string]string{"model": "MODEL"}
		state := newZCodeAccountState(
			zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}, release: zcodeBuiltinRelease{basedOn: "zcode-builtin:30:h"}},
			nil,
			now,
		)
		for _, delay := range zcodeStartPlanRecheckDelays {
			now = now.Add(delay)
			state.completeChecks(state.dueStartPlans(now), nil, now)
		}
		require.Empty(t, state.dueStartPlans(now.Add(24*time.Hour)))

		state.mu.Lock()
		changed := state.changed
		state.mu.Unlock()

		assert.True(t, state.replaceRelease(zcodeBuiltinRelease{basedOn: "zcode-builtin:31:h", rules: rules, canonical: canonical}, now))
		select {
		case <-changed:
		default:
			t.Fatal("replaceRelease must broadcast on state.changed")
		}
		require.Len(t, state.dueStartPlans(now), 1)
	})
}

func TestZCodeAccountState_ReplaceReleaseAndCurrentReleaseAreConcurrencySafe(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	binding := zcodeStateTestBinding("cred")
	state := newZCodeAccountState(
		zcodeAccountSnapshotInputs{
			bindings: []zcodeAccountBinding{binding},
			release: zcodeBuiltinRelease{
				basedOn:   "zcode-builtin:30:h",
				rules:     []zcodeBuiltinProviderRule{binding.rule},
				canonical: map[string]string{"model": "MODEL"},
			},
		},
		map[string]zcodeAccountEntitlement{binding.legacyID: zcodeAvailable("model")},
		now,
	)

	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 32 {
			state.replaceRelease(
				zcodeBuiltinRelease{
					basedOn:   fmt.Sprintf("zcode-builtin:%d:h", 31+i),
					rules:     []zcodeBuiltinProviderRule{binding.rule},
					canonical: map[string]string{"model": fmt.Sprintf("MODEL-%d", i)},
				},
				now.Add(time.Duration(i)*time.Second),
			)
		}
	})
	for range 4 {
		wg.Go(func() {
			for range 64 {
				release := state.currentRelease()
				assert.NotEmpty(t, release.basedOn)
				assert.Len(t, release.rules, 1)
				assert.NotEmpty(t, release.canonical)
				payload, _ := state.payload("r")
				assert.NotEmpty(t, payload.BasedOnZCodeBuiltinRevision)
			}
		})
	}
	wg.Wait()
}

func TestZCodeAccountState_KeepsALearnedEntitlementWhenARecheckFails(t *testing.T) {
	t.Parallel()

	newReplacedState := func(t *testing.T, initial zcodeAccountEntitlement) (*zcodeAccountState, zcodeAccountBinding, time.Time) {
		t.Helper()
		now := time.Unix(0, 0)
		binding := zcodeStateTestBinding("cred")
		rules := []zcodeBuiltinProviderRule{binding.rule}
		canonical := map[string]string{"model": "MODEL"}
		state := newZCodeAccountState(
			zcodeAccountSnapshotInputs{bindings: []zcodeAccountBinding{binding}, release: zcodeBuiltinRelease{basedOn: "zcode-builtin:30:h"}},
			map[string]zcodeAccountEntitlement{binding.legacyID: initial},
			now,
		)
		state.accepted(0, []zcodeAccountBinding{binding})
		require.True(t, state.replaceRelease(zcodeBuiltinRelease{basedOn: "zcode-builtin:31:h", rules: rules, canonical: canonical}, now))
		return state, binding, now
	}

	t.Run("a failed re-check", func(t *testing.T) {
		t.Parallel()
		state, binding, now := newReplacedState(t, zcodeAvailable("model"))
		state.completeChecks([]zcodeAccountBinding{binding}, map[string]zcodeAccountEntitlement{binding.legacyID: zcodeUnknownEntitlement}, now)
		payload, _ := state.payload("r")
		assert.Equal(t, "r#1", payload.Revision)
		assert.True(t, payload.Providers[binding.accountID].Access.Entitled)
		assert.Equal(t, []string{"model"}, payload.Providers[binding.accountID].BuiltinModelIDs)
		accepted, _ := state.credentialAccepted(binding.legacyID, "cred", false)
		assert.True(t, accepted)
		assert.Empty(t, state.dueStartPlans(now))
		assert.Empty(t, state.dueStartPlans(now.Add(24*time.Hour)))
	})

	t.Run("a refused credential", func(t *testing.T) {
		t.Parallel()
		state, binding, now := newReplacedState(t, zcodeAvailable("model"))
		state.completeChecks([]zcodeAccountBinding{binding}, map[string]zcodeAccountEntitlement{binding.legacyID: zcodeCredentialFailedEntitlement}, now)
		payload, _ := state.payload("r")
		assert.Equal(t, "r#2", payload.Revision)
		assert.Equal(t, zcodeAvailabilityUnavailable, payload.States[binding.accountID].Availability)
		assert.False(t, payload.Providers[binding.accountID].Access.Entitled)
	})

	t.Run("a new model list", func(t *testing.T) {
		t.Parallel()
		state, binding, now := newReplacedState(t, zcodeAvailable("model"))
		state.completeChecks([]zcodeAccountBinding{binding}, map[string]zcodeAccountEntitlement{binding.legacyID: zcodeAvailable("new-model")}, now)
		payload, _ := state.payload("r")
		assert.Equal(t, "r#2", payload.Revision)
		assert.Equal(t, []string{"new-model"}, payload.Providers[binding.accountID].BuiltinModelIDs)
	})

	t.Run("a plan that waits for its effective time", func(t *testing.T) {
		t.Parallel()
		state, binding, now := newReplacedState(t, zcodePending(86400))
		state.completeChecks([]zcodeAccountBinding{binding}, map[string]zcodeAccountEntitlement{binding.legacyID: zcodeUnknownEntitlement}, now)
		payload, _ := state.payload("r")
		assert.Equal(t, "r#1", payload.Revision)
		assert.Equal(t, zcodeAvailabilityPending, payload.States[binding.accountID].Availability)
		assert.Empty(t, state.dueStartPlans(now))
		due := state.dueStartPlans(time.Unix(86400, 0))
		require.Len(t, due, 1)
		assert.Equal(t, binding.accountID, due[0].accountID)
	})

	t.Run("an unavailable plan", func(t *testing.T) {
		t.Parallel()
		state, binding, now := newReplacedState(t, zcodeNotEntitled)
		state.completeChecks([]zcodeAccountBinding{binding}, map[string]zcodeAccountEntitlement{binding.legacyID: zcodeUnknownEntitlement}, now)
		payload, _ := state.payload("r")
		assert.Equal(t, "r#1", payload.Revision)
		assert.Equal(t, zcodeAvailabilityUnavailable, payload.States[binding.accountID].Availability)
		accepted, _ := state.credentialAccepted(binding.legacyID, "cred", false)
		assert.False(t, accepted)
		assert.Empty(t, state.dueStartPlans(now))
		assert.Empty(t, state.dueStartPlans(now.Add(24*time.Hour)))
	})

	for _, tc := range []struct {
		name        string
		entitlement zcodeAccountEntitlement
	}{
		{name: "a plan whose effective time has arrived", entitlement: zcodePending(0)},
		{name: "a plan that states no effective time", entitlement: zcodeAccountEntitlement{Availability: zcodeAvailabilityPending, Models: []string{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, binding, now := newReplacedState(t, tc.entitlement)
			state.completeChecks([]zcodeAccountBinding{binding}, map[string]zcodeAccountEntitlement{binding.legacyID: zcodeUnknownEntitlement}, now)
			payload, _ := state.payload("r")
			assert.Equal(t, "r#2", payload.Revision)
			assert.Equal(t, zcodeAvailabilityUnknown, payload.States[binding.accountID].Availability)
			due := state.dueStartPlans(now.Add(30 * time.Second))
			require.Len(t, due, 1)
			assert.Equal(t, binding.accountID, due[0].accountID)
		})
	}
}
