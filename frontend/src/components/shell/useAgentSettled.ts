import type { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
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
 * Completion sounds follow the unified `TabAttentionMode` policy (`canNotify`):
 * ordinary tabs in `NORMAL` mode (top-level or child) ring when they settle,
 * while `DELEGATED`, `MUTED`, native subagents, unresolved tabs, and the end of
 * a turn or of the program of a quiet agent do not consume the cooldown. Delegated fail-open escalations call `playAlertSound`
 * directly to share the closing, presence, leader, cooldown, and sound checks.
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
  /** Whether this tab may ring for a settle with this cause. */
  canNotify: (agentId: string, cause: AgentSettleCause) => boolean
}

export interface AgentSettledSoundHandlers {
  /** Handles an agent busy -> idle settle event, checking `canNotify` and `numToolUses`. */
  onAgentSettled: (agentId: string, cause: AgentSettleCause, numToolUses?: number) => void
  /** Plays the doorbell alert directly (e.g. delegated Tier-1 fail-open) with shared closing/presence/leader/cooldown checks. */
  playAlertSound: (agentId: string) => void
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
): AgentSettledSoundHandlers {
  if (!turnEndAudio)
    turnEndAudio = new Audio('/sounds/benkirb-electronic-doorbell-262895.mp3')

  // undefined = never played. A numeric zero would suppress the first ding
  // for ~60s after page load because performance.now() starts near 0.
  let lastSoundPlayedAt: number | undefined
  const isDocumentFocused = opts.isDocumentFocused ?? defaultIsDocumentFocused

  const playAlertSound = (agentId: string) => {
    if (opts.isAgentClosing(agentId))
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
      // Only eligible settles and fail-open alerts reach here, so suppressed
      // tabs never spend the 60s cooldown.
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

  const onAgentSettled = (agentId: string, cause: AgentSettleCause, numToolUses?: number) => {
    if (opts.isAgentClosing(agentId))
      return
    // Check attention-policy eligibility BEFORE the cooldown so a delegated,
    // muted, native-subagent, quiet, or unresolved tab cannot silence the user's own
    // tabs within the same minute.
    if (!opts.canNotify(agentId, cause))
      return
    // Skip the audible notification for a trivial single-exchange turn.
    // UNDEFINED is not zero here: a settle that no turn end caused (a permission
    // prompt, a process exit) carries no count and must still ring, as must a
    // provider that cannot report one.
    if (numToolUses !== undefined && numToolUses === 0)
      return
    playAlertSound(agentId)
  }

  return { onAgentSettled, playAlertSound }
}
