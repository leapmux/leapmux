package acp

// This file is the single home for the ACP reasoning-effort axis: how an effort config option is
// recognized (by the `thought_level` category, the well-known "effort" id, or the id the running
// provider declares), how its values are
// ranked and ordered strongest-first, how a "none"/"off" default is raised to a real level on a
// model switch, how the env-effort override is mapped onto the daemon's actual axis id, and who
// chose the effort (the effort selection, below). The
// model-dependent catalog projection lives in internal/worker/agent/options.go.
// This file covers only the server-driven ACP config-option axis.

import (
	"maps"
	"slices"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The effort selection. An effort axis carries one value, the value that the server reports
// (optionState.values). Apart from it, the base records whether someone chose that value
// (optionState.chosenEfforts):
//   - A launch chooses the stored effort that it states (applyStartupOptions), and a context
//     clear states each chosen effort again (reapplyOptions).
//   - A settings request chooses the effort that it writes (selectEffort).
//   - raiseEffortOffNone never chooses: the level that it writes is LeapMux's.
//
// While someone chose the effort, the base reports and persists the server's value, which can be
// the server's clamp of the choice. While nobody chose it, the base reports that value as the
// observed value of the group (observedEffortGroup), with no current value, and a settings refresh
// omits the effort, so an observed level never replaces or deletes a choice that the Worker wrote
// concurrently. Only a choice that the base ends on purpose is deleted: UpdateSettings deletes the
// level that selectEffort drops, and mergeOptionValues deletes the level of an axis that vanished.
// The next launch then states no effort, and the server's own configuration decides again.

// isEffortID reports whether the config option id is a reasoning-effort axis of the running
// provider, by its advertised template. An id with no template, which recordOptimistic can
// synthesize a group for, matches by its id alone. Caller holds the owning Base.Mu.
func (g *optionState) isEffortID(id string, axis effortAxis) bool {
	option, ok := g.templates[id]
	if !ok {
		option = ConfigOption{ID: id}
	}
	return isEffortConfigOption(option, axis.configID)
}

// effortChosen reports whether someone chose the value of the effort axis id. Caller holds the
// owning Base.Mu.
func (g *optionState) effortChosen(id string) bool {
	_, chosen := g.chosenEfforts[id]
	return chosen
}

// isUnchosenEffort reports whether id is an effort axis whose value nobody chose. The base reports
// such a value as observed, and a settings refresh omits it. Caller holds the owning Base.Mu.
func (g *optionState) isUnchosenEffort(id string, axis effortAxis) bool {
	return !g.effortChosen(id) && g.isEffortID(id, axis)
}

// chooseEffort records that someone chose the value of the effort axis id. Caller holds the
// owning Base.Mu.
func (g *optionState) chooseEffort(id string) {
	if g.chosenEfforts == nil {
		g.chosenEfforts = make(map[string]struct{})
	}
	g.chosenEfforts[id] = struct{}{}
}

// selectEffort decides the value that a settings request leaves on the effort axis id, and
// records whether someone chose it. requested is the request. held holds the selections from
// before the request (chosenValues), which UpdateSettings captures before a model write can
// replace the server's value:
//   - The requested value wins when the option list offers it.
//   - Otherwise the held selection stays when the list offers it. A request without an effort (a
//     plan sends only its own axes) or with a value that the list does not offer changes no
//     choice, and a server that reset the level on a model write gets the held level again.
//   - Otherwise no chosen level is offered, and the choice ends (D1): after a switch to a model
//     that lacks the held level, the server's own configuration decides.
//
// It returns the value to write, or "" for none, and whether it ended a choice, whose stored
// level the caller deletes. Caller holds the owning Base.Mu.
func (g *optionState) selectEffort(id string, requested, held map[string]string) (value string, ended bool) {
	for _, candidate := range []string{requested[id], held[id]} {
		if candidate != "" && g.offersValue(id, candidate) {
			g.chooseEffort(id)
			return candidate, false
		}
	}
	ended = g.effortChosen(id)
	delete(g.chosenEfforts, id)
	return "", ended
}

// chosenValues returns the selections of the config options: the requested value of each one
// (selectedValues), except an effort that nobody chose, whose value is the server's own and no
// selection. A context clear states these values again, and a settings request holds them.
// Caller holds the owning Base.Mu.
func (g *optionState) chosenValues(axis effortAxis) map[string]string {
	values := g.selectedValues()
	for id := range values {
		if g.isUnchosenEffort(id, axis) {
			delete(values, id)
		}
	}
	return values
}

// observedEffortGroup returns a copy of the group of an effort that nobody chose. The value that
// the server reports becomes the observed value, and the group holds no current value and no
// default, so no reader takes the server's level for a choice.
func observedEffortGroup(group *leapmuxv1.AvailableOptionGroup) *leapmuxv1.AvailableOptionGroup {
	observed := proto.CloneOf(group)
	observed.ObservedValue = group.GetCurrentValue()
	observed.CurrentValue = ""
	observed.DefaultValue = ""
	return observed
}

// isEffortConfigOption reports whether option is a reasoning-effort axis -- by its ACP
// `category` ("thought_level"), or, for a provider that omits category, by its id: the
// well-known "effort" (OpenCode, Kilo) or the provider-convention id the running provider
// declares as effortConfigID (Goose "thinking_effort"; "" when it declares none). Mirrors
// acpConfigOptionByCategory's category-then-id matching so the effort override
// (raiseEffortOffNone) and the strongest-first sort (buildOptionGroup) never depend on the
// daemon supplying category when its id already identifies the axis.
// A true/false-only selector is a boolean switch and never receives an effort override.
//
// The convention id is the provider's own, so ACP code names none of them. An uncategorized
// option under another provider's convention id is therefore not an effort axis here: Cursor
// or Reasonix would not sort or raise a `thinking_effort` option, and no daemon sends one.
func isEffortConfigOption(option ConfigOption, effortConfigID string) bool {
	if isBooleanConfigOption(option) {
		return false
	}
	return option.Category == acpConfigOptionCategoryThoughtLevel ||
		option.ID == agent.OptionIDEffort ||
		(effortConfigID != "" && option.ID == effortConfigID)
}

// isBooleanConfigOption distinguishes an on/off switch from an effort-level selector.
func isBooleanConfigOption(option ConfigOption) bool {
	if option.Type == configOptionTypeBoolean {
		return true
	}
	if len(option.Options) == 0 {
		return false
	}
	for _, value := range option.Options {
		if value.Value != "true" && value.Value != "false" {
			return false
		}
	}
	return true
}

// acpEffortConfigOption returns the selectable reasoning-effort axis from a configOptions
// payload, preferring a declared or canonical ID over category matching.
// It returns a zero option and false when none is present.
func acpEffortConfigOption(options []ConfigOption, effortConfigID string) (ConfigOption, bool) {
	// A declared or canonical ID identifies the axis more precisely than its category.
	for _, id := range []string{effortConfigID, agent.OptionIDEffort} {
		if id == "" {
			continue
		}
		for _, option := range options {
			if option.ID == id && isEffortConfigOption(option, effortConfigID) && isSelectableConfigOption(option) {
				return option, true
			}
		}
	}
	for _, option := range options {
		if isEffortConfigOption(option, effortConfigID) && isSelectableConfigOption(option) {
			return option, true
		}
	}
	return ConfigOption{}, false
}

// chooseDefaultEffort picks the reasoning-effort value to install when a model first
// surfaces its effort axis at the daemon's "none"/"off" default (see raiseEffortOffNone).
// A surfaced "none" leaves the strongest models reasoning-disabled, so we replace it with
// a strong, sensible level: "high" when the axis offers it, otherwise the offered level
// CLOSEST TO "high", breaking ties toward the higher (stronger) rank. ("high if offered"
// is simply the closest-to-high pick at distance 0, so one rule expresses both.)
//
// Only ranked levels above none/off are considered -- an unranked provider-specific value
// (e.g. "default") is skipped, and "none"/"off" are never chosen (that is the value we are
// replacing). Returns "" when the axis offers no such level, so the caller leaves the
// daemon's value untouched rather than inventing one.
func chooseDefaultEffort(option ConfigOption) string {
	highRank := providerkit.EffortRank["high"]
	closestValue := ""
	closestRank := -1
	for _, o := range option.Options {
		rank, ok := providerkit.EffortRankOf(o.Value)
		if !ok || rank == 0 {
			continue // skip none/off and unranked provider-specific values
		}
		if closestRank == -1 || effortCloserToHigh(rank, closestRank, highRank) {
			closestRank, closestValue = rank, o.Value
		}
	}
	return closestValue
}

// effortCloserToHigh reports whether candidate rank a is a better "closest to high" pick
// than the incumbent b: the rank nearer high wins, and an exact tie breaks toward the
// higher (stronger) rank.
func effortCloserToHigh(a, b, high int) bool {
	da, db := a-high, b-high
	if da < 0 {
		da = -da
	}
	if db < 0 {
		db = -db
	}
	if da != db {
		return da < db
	}
	return a > b // tie -> stronger level
}

// thoughtLevelConfigOptionID returns the advertised config-option id of a reasoning-effort axis a
// daemon tags with the ACP `thought_level` category under a NON-"effort" id, or "" when none is
// advertised. startupEffortConfigID uses it to map the well-known env-effort override (stored under
// "effort") onto a generic daemon's spec-categorized effort axis that no provider declares
// explicitly via effortConfigID. It matches by category ALONE -- a provider-convention id like
// reasoning_effort / thinking_effort is declared on Base instead, so a well-known effort id the
// running provider did not claim can't be mistaken for its axis and get the override double-pushed.
// Iterates templates in sorted id order so a (pathological) daemon tagging two axes thought_level
// resolves deterministically. Caller holds the owning Base.Mu.
// A canonical effort selector takes precedence and needs no remapping. Boolean switches are excluded.
func (g *optionState) thoughtLevelConfigOptionID() string {
	if option, ok := g.templates[agent.OptionIDEffort]; ok && isEffortConfigOption(option, "") {
		return ""
	}
	for _, id := range slices.Sorted(maps.Keys(g.templates)) {
		if id != agent.OptionIDEffort && g.templates[id].Category == acpConfigOptionCategoryThoughtLevel && isEffortConfigOption(g.templates[id], "") {
			return id
		}
	}
	return ""
}

// startupEffortConfigID resolves the daemon config-option id the env-effort override (stored
// under the well-known "effort") maps onto: the provider's declared effortConfigID, or -- for a
// generic daemon no provider wires explicitly -- a thought_level-categorized axis discovered from
// the live option set. It deliberately does NOT match by well-known effort id: a well-known id the
// provider did not declare is not authoritatively its effort axis (it may be a coincidental second
// axis), and mapping the override onto it would double-push. Returns "" when the axis is "effort"
// (mapped directly in applyStartupOptions's loop) or absent. The declared id is immutable, so the
// common case takes no lock; only the generic-daemon fallback reads templates under b.Mu.
func (b *Base) startupEffortConfigID() string {
	if b.hooks.EffortConfigID != "" {
		return b.hooks.EffortConfigID
	}
	b.Mu.Lock()
	defer b.Mu.Unlock()
	return b.options.thoughtLevelConfigOptionID()
}

// raiseEffortOffNone replaces a reasoning-effort axis sitting at the daemon's "none"/"off"
// default with a strong, sensible level (chooseDefaultEffort), pushing the choice through
// session/set_config_option so the running session and the surfaced group agree -- a
// display-only rewrite would leave the daemon reasoning-disabled while the UI claimed
// otherwise. options is the configOptions payload just folded by the model write; the
// effort axis is matched by its ACP `category` ("thought_level"), the well-known "effort" id,
// or the provider's declared effortConfigID (isEffortConfigOption), the signal shared by every
// provider that has one (OpenCode and Kilo "effort", Goose "thinking_effort").
//
// Scope: only the model-write path (SetModelViaConfigOption) calls this, so the override
// fires when a model SWITCH surfaces or resets the axis -- never on an explicit effort edit
// (those go through setConfigOption), so a user deliberately selecting "none" is honored. On
// a ClearContext reapply the model is re-pushed first (raising "none" here), then
// reapplyOptions re-pushes the stored selection on top, so a persisted choice still wins.
// A no-op unless the axis surfaced at a known rank-0 value ("none"/"off"); an empty or any
// real level is left untouched.
//
// The raised level is LeapMux's, not a choice: the write goes through the generic writer, which
// chooses nothing. While nobody chose the effort, the group reports the raised level as observed,
// and no settings refresh persists it (see the effort selection above).
func (b *Base) raiseEffortOffNone(options []ConfigOption) {
	option, ok := acpEffortConfigOption(options, b.hooks.EffortConfigID)
	if !ok || option.ID == "" {
		return
	}
	// The target is a pure function of the just-folded payload (the axis's offered levels), so
	// compute it before taking any lock; an axis offering no real level above none/off yields "".
	target := chooseDefaultEffort(option)
	if target == "" {
		return
	}
	// Serialize the effort push against the option-write batches (applyOptionUpdates /
	// reapplyOptions / applyStartupOptions): without optionWriteMu a concurrent batch's write
	// to this same axis could interleave with the check-write below and leave the daemon
	// on the loser's value. optionWriteMu orders before b.Mu (the documented lock order); the
	// RPC inside applyConfigOptionGuarded re-locks b.Mu per call, so b.Mu is released before the
	// push. No caller holds optionWriteMu when reaching the model write (UpdateSettings/reapply run
	// the model write before their own batch), so this never self-deadlocks.
	b.optionWriteMu.Lock()
	defer b.optionWriteMu.Unlock()
	// Re-check the rank-0 "none"/"off" precondition under the WRITE's OWN b.Mu acquisition (inside
	// setConfigOptionGuarded, right before the send) rather than a separate earlier read -- this is
	// the latest point we can evaluate it without holding b.Mu across the RPC. A server-initiated
	// config_option_update (handleACPConfigOptionUpdate takes b.Mu) that folds a real level either
	// lands before this precondition runs (so it skips the raise and respects the daemon's level) or
	// after the send (the daemon's own ordering resolves the two writes). providerkit.EffortRankOf reports
	// (0, true) for none/off and (0, false) for an empty/unsurfaced or unranked current, so the
	// rank-0 test matches none/off exactly and leaves every real level (or an unsurfaced axis)
	// alone; target==current short-circuits an already-correct axis. The async RPC send itself
	// remains an irreducible window we deliberately do not close by holding b.Mu across it.
	//
	// Best-effort, like the other startup/reapply config-option writes: a rejected write is
	// logged and the session keeps the daemon's value rather than aborting the model switch.
	b.applyConfigOptionGuarded(option.ID, target, func() bool {
		current := b.options.values[option.ID] // caller holds b.Mu
		if current == target {
			return false
		}
		rank, ok := providerkit.EffortRankOf(current)
		return ok && rank == 0
	})
}
