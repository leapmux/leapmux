package acp

// This file is the single home for the ACP reasoning-effort axis: how an effort config option is
// recognized (by the `thought_level` category, the well-known "effort" id, or the id the running
// provider declares), how the env-effort override is mapped onto the daemon's actual axis id, and
// who chose the effort (the effort selection, below). Its values are ordered strongest-first in
// buildOptionGroup. The model-dependent catalog projection lives in
// internal/worker/agent/options.go. This file covers only the server-driven ACP config-option axis.
//
// The base writes no effort that nobody chose. A model switch that leaves the axis at none or off
// leaves it there: the server or the agent's configuration decides until the user chooses a level.

import (
	"maps"
	"slices"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// The effort selection. An effort axis carries one value, the value that the server reports
// (optionState.values). Apart from it, the base records whether someone chose that value
// (optionState.chosenEfforts):
//   - A launch chooses the stored effort that it states (applyStartupOptions), and a context
//     clear states each chosen effort again (reapplyOptions).
//   - A settings request chooses the effort that it writes (selectEffort).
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
// acpConfigOptionByCategory's category-then-id matching so the strongest-first sort
// (buildOptionGroup) and the effort selection never depend on the daemon supplying category
// when its id already identifies the axis.
// A true/false-only selector is a boolean switch, not an effort axis.
//
// The convention id is the provider's own, so ACP code names none of them. An uncategorized
// option under another provider's convention id is therefore not an effort axis here: Cursor
// or Reasonix would not sort a `thinking_effort` option as an effort, and no daemon sends one.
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
