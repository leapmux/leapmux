package muse

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The built-in permission profiles of Muse that LeapMux selects. Both grant the same
// access. :ask-me leaves each approval to a person. :auto-review lets a model judge an
// approval first, and the person sees it only when the model escalates it.
const (
	museProfileAskMe      = ":ask-me"
	museProfileAutoReview = ":auto-review"
)

// museProfileCatalog holds the built-in profiles that permissionProfile/list offers in
// host context. An unread catalog offers none.
//
// A managed policy can withhold a profile, and a host that predates profiles serves no
// catalog. Neither may break a session start, so LeapMux selects only an offered profile:
//
//   - Without :auto-review, the permission group lists no Auto-review, so the Smart preset
//     is unavailable for the reason that ValidatePermissionPresetSelection states. A stored
//     Auto-review mode starts on the default mode instead, as Codex starts a mode that its
//     requirements refuse (settledPermissionMode).
//   - Without :ask-me, every other mode selects no profile, and the session keeps the
//     profile that the Muse settings select.
type museProfileCatalog map[string]bool

// musePermissionWire returns the native approval mode and profile of a LeapMux
// permission mode. Auto-review is the onRequest approval mode on :auto-review, the
// approval mode of that profile. Every other mode is the approval mode of its own name on
// :ask-me, so its approvals go to a person.
func musePermissionWire(mode string) (approval, profile string) {
	if mode == museModeAutoReview {
		return contracts.MuseApprovalModeOnRequest, museProfileAutoReview
	}
	return mode, museProfileAskMe
}

// musePermissionMode returns the LeapMux permission mode of a native approval mode and
// profile: musePermissionWire in reverse. An approval mode on another profile reads as
// that approval mode, and its next change selects :ask-me again.
func musePermissionMode(approval, profile string) string {
	if approval == contracts.MuseApprovalModeOnRequest && profile == museProfileAutoReview {
		return museModeAutoReview
	}
	return approval
}

// settledPermissionMode returns the mode that a session starts on: the requested mode,
// unless it is Auto-review and the catalog withholds its profile. The default mode then
// runs (museProfileCatalog).
func settledPermissionMode(requested string, catalog museProfileCatalog) string {
	if requested == museModeAutoReview && !catalog[museProfileAutoReview] {
		return permissionGroup().GetDefaultValue()
	}
	return requested
}

// offeredProfile returns the profile of mode when the catalog offers it, else "".
func offeredProfile(mode string, catalog museProfileCatalog) string {
	_, profile := musePermissionWire(mode)
	if !catalog[profile] {
		return ""
	}
	return profile
}

// livePermissionGroup lists Auto-review only when the catalog offers its profile, or
// when the session already runs it.
func livePermissionGroup(catalog museProfileCatalog, current string) *leapmuxv1.AvailableOptionGroup {
	group := permissionGroup()
	if !catalog[museProfileAutoReview] {
		group = providerkit.FilterGroupOptions(group, func(option *leapmuxv1.AvailableOption) bool {
			return option.GetId() != museModeAutoReview || option.GetId() == current
		})
	}
	return providerkit.LiveGroup(group, current)
}

// readProfileCatalog reads the profiles that a new session can select. A failed read
// offers none and the session starts on the profile of the Muse settings, because a
// host without the catalog cannot select a profile either.
func (a *Agent) readProfileCatalog(timeout time.Duration) museProfileCatalog {
	raw, err := a.request(methodProfileList, map[string]any{}, timeout, nil)
	if err != nil {
		slog.Warn("read the Muse permission profiles", "error", err)
		return museProfileCatalog{}
	}
	var reply struct {
		Profiles []struct {
			ProfileID string `json:"profileId"`
			Available bool   `json:"available"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		slog.Warn("read the Muse permission profiles", "error", err)
		return museProfileCatalog{}
	}
	catalog := make(museProfileCatalog)
	for _, profile := range reply.Profiles {
		if profile.Available && (profile.ProfileID == museProfileAskMe || profile.ProfileID == museProfileAutoReview) {
			catalog[profile.ProfileID] = true
		}
	}
	return catalog
}

// selectPermissionProfile commits profile for the session and keeps the profile that
// the reply states.
func (a *Agent) selectPermissionProfile(session, profile string, timeout time.Duration) error {
	raw, err := a.command(methodSetProfile, map[string]any{"sessionId": session, "profileId": profile}, timeout, nil)
	if err != nil {
		return err
	}
	var reply struct {
		PermissionState *nativePermissionState `json:"permissionState"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.PermissionState == nil || reply.PermissionState.ProfileID == nil {
		return fmt.Errorf("the Muse profile reply states no profile")
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.sessionID != session {
		return agent.ErrInputSessionChanged
	}
	a.profileID = *reply.PermissionState.ProfileID
	if a.profileID != profile {
		return fmt.Errorf("the Muse host kept the profile %q instead of %q", a.profileID, profile)
	}
	return nil
}

// reconcilePermissionProfile selects the profile of mode when the session runs another
// one and the catalog offers it. A resumed session keeps the profile that it committed
// last, which the Muse settings or another client can have chosen.
func (a *Agent) reconcilePermissionProfile(mode string, timeout time.Duration) error {
	a.stateMu.Lock()
	session, current, profile := a.sessionID, a.profileID, offeredProfile(mode, a.profiles)
	a.stateMu.Unlock()
	if profile == "" || profile == current {
		return nil
	}
	return a.selectPermissionProfile(session, profile, timeout)
}
