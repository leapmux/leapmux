import type { UseAgentSettledOpts } from './useAgentSettled'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import { createActiveClientStore } from '~/lib/presence/activeClient'
import { useAgentSettled } from './useAgentSettled'

/**
 * jsdom leaves HTMLMediaElement.play() unimplemented: it returns undefined
 * instead of a promise, so the `.catch` in the handler throws a TypeError. The
 * spy also IS the assertion -- the handler plays a module-level Audio element
 * that no caller can reach.
 */
let play: ReturnType<typeof vi.spyOn>
/** Every `leapmux:turn-end-played` the handler dispatched in one test. */
let rang: CustomEvent[]

function record(e: Event) {
  rang.push(e as CustomEvent)
}

beforeEach(() => {
  // Fake performance so monotonicNow (the cooldown clock) advances with
  // vi.advanceTimersByTime.
  vi.useFakeTimers({
    toFake: ['setTimeout', 'clearTimeout', 'performance'],
  })
  play = vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined)
  rang = []
  window.addEventListener('leapmux:turn-end-played', record)
})

afterEach(() => {
  window.removeEventListener('leapmux:turn-end-played', record)
  play.mockRestore()
  vi.useRealTimers()
})

function makeHandlers(overrides: Partial<UseAgentSettledOpts> = {}) {
  const activeClient = overrides.activeClient ?? createActiveClientStore()
  if (!overrides.activeClient)
    activeClient.update('client-a')
  return useAgentSettled({
    preferences: {
      turnEndSound: () => 'ding-dong',
      turnEndSoundVolume: () => 50,
    },
    activeClient,
    effectiveClientId: () => 'client-a',
    isPresenceConnected: () => true,
    isDocumentFocused: () => true,
    ownClientId: () => 'client-a',
    isAgentClosing: () => false,
    canNotify: () => true,
    ...overrides,
  })
}

/** The handler of a settle, for the end of a turn. */
function makeHandler(overrides: Partial<UseAgentSettledOpts> = {}) {
  const { onAgentSettled } = makeHandlers(overrides)
  return (agentId: string, numToolUses?: number) => onAgentSettled(agentId, AgentSettleCause.TURN_ENDED, numToolUses)
}

describe('useAgentSettled', () => {
  it('rings and dispatches the test hook when a root agent settles', () => {
    makeHandler()('a-1')

    expect(play).toHaveBeenCalledTimes(1)
    expect(rang).toHaveLength(1)
    expect(rang[0]?.detail).toMatchObject({
      agentId: 'a-1',
      ownClientId: 'client-a',
      effectiveClientId: 'client-a',
    })
  })

  it('takes the volume from the preference, on a 0-100 scale', () => {
    makeHandler({
      preferences: {
        turnEndSound: () => 'ding-dong',
        turnEndSoundVolume: () => 40,
      },
    })('a-1')

    expect((play.mock.instances[0] as HTMLAudioElement).volume).toBeCloseTo(0.4)
  })

  it('stays quiet when the sound preference is off', () => {
    makeHandler({
      preferences: {
        turnEndSound: () => 'none',
        turnEndSoundVolume: () => 50,
      },
    })('a-1')

    expect(play).not.toHaveBeenCalled()
    expect(rang).toHaveLength(0)
  })

  describe('attention policy eligibility', () => {
    it('stays quiet when canNotify returns false', () => {
      makeHandler({
        canNotify: (id: string) => id !== 'child-1',
      })('child-1')

      expect(play).not.toHaveBeenCalled()
      expect(rang).toHaveLength(0)
    })

    it('leaves the cooldown unspent, so an eligible tab still rings right after', () => {
      // The settle order a spawn produces: the delegated/subagent child finishes,
      // and the parent settles a moment later because that child was its last work.
      // A suppressed tab that spent the 60s cooldown would silence the settle the
      // user is actually waiting for.
      const settled = makeHandler({
        canNotify: (id: string) => !id.startsWith('child-'),
      })
      settled('child-1')
      vi.advanceTimersByTime(50)
      settled('root-1')

      expect(play).toHaveBeenCalledTimes(1)
      expect(rang.map(e => e.detail.agentId)).toEqual(['root-1'])
    })

    it('asks with the cause of the settle, so a quiet agent rings only for its prompt', () => {
      const { onAgentSettled } = makeHandlers({
        canNotify: (_, cause) => cause === AgentSettleCause.INPUT_REQUIRED,
      })
      onAgentSettled('quiet-1', AgentSettleCause.TURN_ENDED, 3)
      onAgentSettled('quiet-1', AgentSettleCause.PROCESS_EXIT)
      expect(rang).toEqual([])

      onAgentSettled('quiet-1', AgentSettleCause.INPUT_REQUIRED)
      expect(rang.map(e => e.detail.agentId)).toEqual(['quiet-1'])
    })

    it('stays quiet until the canonical tab placement arrives', () => {
      makeHandler({
        canNotify: () => false,
      })('a-1')

      expect(rang).toEqual([])
    })

    it('leaves the cooldown unspent for a tab whose placement has not arrived', () => {
      const settled = makeHandler({
        canNotify: (id: string) => id !== 'unknown-1',
      })
      settled('unknown-1')
      vi.advanceTimersByTime(50)
      settled('root-1')

      expect(rang.map(e => e.detail.agentId)).toEqual(['root-1'])
    })

    it('still rings for the root when a sibling child is suppressed', () => {
      const settled = makeHandler({
        canNotify: (id: string) => id !== 'child-1',
      })
      settled('root-1')

      expect(rang.map(e => e.detail.agentId)).toEqual(['root-1'])
    })
  })

  it('absorbs a blocked autoplay and still dispatches the test hook', async () => {
    // The handler exists to ring for a tab the user is NOT looking at, and a
    // browser rejects play() with NotAllowedError until that tab has seen a
    // user gesture. Without the `.catch` every ding logs an unhandled
    // rejection.
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => unhandled.push(reason)
    process.on('unhandledRejection', onUnhandled)
    try {
      play.mockRejectedValueOnce(new DOMException('autoplay blocked', 'NotAllowedError'))
      makeHandler()('a-1')

      expect(rang.map(e => e.detail.agentId)).toEqual(['a-1'])
      // setImmediate stays real: the fake-timer set above covers setTimeout and
      // performance only, so this lets the rejection reach a listener if one
      // ever gets it.
      await new Promise(resolve => setImmediate(resolve))
      expect(unhandled).toEqual([])
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })

  it('stays quiet for an agent whose tab is closing', () => {
    makeHandler({
      isAgentClosing: id => id === 'a-1',
    })('a-1')

    expect(play).not.toHaveBeenCalled()
  })

  describe('tool-use count', () => {
    it('suppresses a turn that used no tool', () => {
      makeHandler()('a-1', 0)

      expect(play).not.toHaveBeenCalled()
    })

    it('rings for a turn that used tools', () => {
      makeHandler()('a-1', 3)

      expect(play).toHaveBeenCalledTimes(1)
    })

    it('rings when the settle carries no count at all', () => {
      // A permission prompt and a process exit settle the agent with no turn
      // behind them, and a provider that cannot count reports none either.
      // UNDEFINED must not read as zero.
      makeHandler()('a-1', undefined)

      expect(play).toHaveBeenCalledTimes(1)
    })
  })

  describe('active-client check', () => {
    it('suppresses the ding when another client is active', () => {
      const activeClient = createActiveClientStore()
      activeClient.update('client-b')
      makeHandler({ activeClient })('a-1')

      expect(play).not.toHaveBeenCalled()
    })

    it('rings when this client is the active leader even if the OS window is unfocused', () => {
      const activeClient = createActiveClientStore()
      activeClient.update('client-a')
      makeHandler({
        activeClient,
        isDocumentFocused: () => false,
      })('a-1')

      expect(play).toHaveBeenCalledTimes(1)
    })

    it('suppresses the ding when /ws/userevents presence is disconnected', () => {
      const activeClient = createActiveClientStore()
      activeClient.update('client-a')
      makeHandler({
        activeClient,
        isPresenceConnected: () => false,
      })('a-1')

      expect(play).not.toHaveBeenCalled()
    })

    it('rings only when focused if no active client has arrived yet', () => {
      const activeClient = createActiveClientStore()
      makeHandler({
        activeClient,
        isDocumentFocused: () => false,
      })('a-1')
      expect(play).not.toHaveBeenCalled()

      makeHandler({
        activeClient,
        isDocumentFocused: () => true,
      })('a-1')
      expect(play).toHaveBeenCalledTimes(1)
    })

    it('rings only when focused if effectiveClientId is not set yet', () => {
      const activeClient = createActiveClientStore()
      activeClient.update('client-b')
      makeHandler({
        activeClient,
        effectiveClientId: () => '',
        isDocumentFocused: () => false,
      })('a-1')
      expect(play).not.toHaveBeenCalled()

      makeHandler({
        activeClient,
        effectiveClientId: () => '',
        isDocumentFocused: () => true,
      })('a-1')
      expect(play).toHaveBeenCalledTimes(1)
    })
  })

  describe('cooldown', () => {
    it('rings one time per minute', () => {
      const settled = makeHandler()
      settled('a-1')
      vi.advanceTimersByTime(59_000)
      settled('a-2')

      expect(play).toHaveBeenCalledTimes(1)
    })

    it('rings again once the minute passes', () => {
      const settled = makeHandler()
      settled('a-1')
      vi.advanceTimersByTime(60_001)
      settled('a-2')

      expect(play).toHaveBeenCalledTimes(2)
      expect(rang.map(e => e.detail.agentId)).toEqual(['a-1', 'a-2'])
    })

    it('rings the first settle after a cold load', () => {
      // performance.now() starts near zero under fake timers, which is exactly
      // the state a page load leaves. A numeric zero for "never played" would
      // swallow this one.
      makeHandler()('a-1')

      expect(play).toHaveBeenCalledTimes(1)
    })
  })

  describe('playAlertSound', () => {
    it('plays fail-open alerts directly while still honoring closing, presence, leadership, and cooldown', () => {
      const disconnected = makeHandlers({
        canNotify: () => false,
        isPresenceConnected: () => false,
      })
      disconnected.playAlertSound('delegated-1')
      expect(play).not.toHaveBeenCalled()

      const otherLeader = createActiveClientStore()
      otherLeader.update('client-b')
      const follower = makeHandlers({
        canNotify: () => false,
        activeClient: otherLeader,
      })
      follower.playAlertSound('delegated-1')
      expect(play).not.toHaveBeenCalled()

      const handlers = makeHandlers({
        canNotify: () => false,
        isAgentClosing: id => id === 'closing-1',
      })

      handlers.onAgentSettled('delegated-1', AgentSettleCause.TURN_ENDED)
      expect(play).not.toHaveBeenCalled()

      handlers.playAlertSound('closing-1')
      expect(play).not.toHaveBeenCalled()

      handlers.playAlertSound('delegated-1')
      expect(play).toHaveBeenCalledTimes(1)

      // Still shares the 60s cooldown.
      handlers.playAlertSound('delegated-2')
      expect(play).toHaveBeenCalledTimes(1)
    })
  })
})
