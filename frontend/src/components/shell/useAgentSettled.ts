import type { createActiveClientStore } from '~/lib/presence/activeClient'
import { monotonicNow } from '~/lib/monotonicNow'

/**
 * Builds the debounced handler that drives:
 *   - the ding sound, which only the single user-wide active client plays,
 *   - the `leapmux:turn-end-played` test hook event.
 *
 * Called when an agent SETTLES -- the Worker's busy -> idle edge -- not when a
 * turn ends. A turn that spawns a subagent ends while the subagent keeps
 * working, and ringing there told the user their agent was done while it was
 * still running. The git-status and directory-tree refresh stays on the turn
 * boundary, because the working tree changed whether or not a subagent is still
 * going; AppShell wires that separately.
 *
 * The active-client check requires a live `/ws/userevents` presence stream and
 * distinguishes three cases for the user-wide `active_client_id` vs. our
 * hub-reported effective client identity:
 *
 *   - disconnected (`!isPresenceConnected()`) → suppress so a client with a
 *     dropped Hub socket never acts on stale presence.
 *   - active === effective → this client is the active leader → play.
 *   - active !== '' && effective !== '' && active !== effective → another
 *     client leads → suppress.
 *   - active === '' or effective === '' (brief window before the initial
 *     PresenceUpdate frame arrives) → play only if this document is currently
 *     visible and focused so hidden/unfocused clients never double-ding.
 *
 * Completion sounds require canonical placement at the top level. A child
 * tab or an agent with unresolved placement does not consume the cooldown.
 *
 * `isAgentClosing` is late-bound (the caller initializes it after
 * useTabOperations is constructed); the returned handler reads it on
 * every invocation, so a getter-style binding is fine.
 *
 * `turnEndAudio` is lazily mounted on the first construction in the
 * module — every workspace switch reuses the same Audio element.
 */
export interface UseAgentSettledOpts {
  preferences: {
    turnEndSound: () => string
    turnEndSoundVolume: () => number
  }
  activeClient: ReturnType<typeof createActiveClientStore>
  effectiveClientId: () => string
  /** Whether `/ws/userevents` is bootstrapped and delivering live presence updates. */
  isPresenceConnected: () => boolean
  /** Override for visible+focused check during the pre-PresenceUpdate window (tests). */
  isDocumentFocused?: () => boolean
  ownClientId: () => string
  isAgentClosing: (agentId: string) => boolean
  /**
   * Whether this tab is a child, or `undefined` while canonical placement is unresolved.
   */
  isSubagent: (agentId: string) => boolean | undefined
}

const TURN_END_SOUND_COOLDOWN_MS = 60_000

let turnEndAudio: HTMLAudioElement | undefined

function defaultIsDocumentFocused(): boolean {
  if (typeof document === 'undefined')
    return true
  return document.visibilityState === 'visible'
    && (typeof document.hasFocus !== 'function' || document.hasFocus())
}

export function useAgentSettled(
  opts: UseAgentSettledOpts,
): (agentId: string, numToolUses?: number, callOpts?: { bypassEligibility?: boolean }) => void {
  if (!turnEndAudio)
    turnEndAudio = new Audio('/sounds/benkirb-electronic-doorbell-262895.mp3')

  // undefined = never played. A numeric zero would suppress the first ding
  // for ~60s after page load because performance.now() starts near 0.
  let lastSoundPlayedAt: number | undefined
  const isDocumentFocused = opts.isDocumentFocused ?? defaultIsDocumentFocused

  return (agentId: string, numToolUses?: number, callOpts?: { bypassEligibility?: boolean }) => {
    if (opts.isAgentClosing(agentId))
      return
    // A delegated/muted tab or native subagent settles for its own step of the
    // parent's work. Check eligibility BEFORE the cooldown: a suppressed tab
    // that spent the cooldown would silence the user's own tab within the same
    // minute. Fail-open alerts bypass eligibility while still respecting
    // closing, presence, leader, cooldown, and turnEndSound preference.
    if (!callOpts?.bypassEligibility) {
      const subagent = opts.isSubagent(agentId)
      if (subagent !== false)
        return
    }
    // Skip the audible notification for a trivial single-exchange turn.
    // UNDEFINED is not zero here: a settle that no turn end caused (a permission
    // prompt, a process exit) carries no count and must still ring, as must a
    // provider that cannot report one.
    if (numToolUses !== undefined && numToolUses === 0)
      return
    if (!opts.isPresenceConnected())
      return
    const active = opts.activeClient.active()
    const effective = opts.effectiveClientId()
    if (active !== '' && effective !== '') {
      if (active !== effective)
        return
    }
    else if (!isDocumentFocused()) {
      return
    }
    const now = monotonicNow()
    if (lastSoundPlayedAt !== undefined && now - lastSoundPlayedAt < TURN_END_SOUND_COOLDOWN_MS)
      return
    const sound = opts.preferences.turnEndSound()
    if (sound === 'ding-dong') {
      // Only a known root reaches here (the early return above already excludes
      // children and tabs whose lineage has not arrived), so only root settles
      // spend the cooldown.
      lastSoundPlayedAt = now
      turnEndAudio!.currentTime = 0
      turnEndAudio!.volume = opts.preferences.turnEndSoundVolume() / 100
      turnEndAudio!.play().catch(() => {})
      // Test hook: dispatched whenever the active-client check actually
      // fires the ding. The E2E 151 spec listens for this event to
      // assert that ONLY the focused client plays the sound under
      // multi-context tests where the audio stack is either suppressed
      // or unobservable (jsdom-like envs).
      window.dispatchEvent(new CustomEvent('leapmux:turn-end-played', {
        detail: {
          agentId,
          ownClientId: opts.ownClientId(),
          effectiveClientId: opts.effectiveClientId(),
        },
      }))
    }
  }
}
