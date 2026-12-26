import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ControlRequest } from '~/stores/control.store'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { getAttachments, setAttachments } from '~/components/chat/attachments'
import { ControlPromptSchema, PermissionPromptSchema } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { AgentControlRequestSchema, AgentProvider, ControlResponseState } from '~/generated/proto/leapmux/v1/agent_pb'
import { controlDraftKey, createControlStore, pendingQuestionCount, requestInstanceId, shownControlRequest, shownQuestionGroup } from '~/stores/control.store'
import { testAttachment } from '~/test-support/attachments'
import { testControlRequest } from '~/test-support/controlRequests'

// claimToken defaults to a per-requestId token (so a re-add of the SAME id models a reconnect replay of
// the SAME instance); pass an explicit token to model a REISSUED instance that reused the request_id.
function makeRequest(requestId: string, agentId: string, payload: Record<string, unknown> = { data: requestId }, claimToken: string = `tok-${requestId}`): ControlRequest {
  return testControlRequest({
    requestId,
    agentId,
    payload,
    claimToken,
  })
}

describe('createControlStore', () => {
  it('retains confirmed delivery when an older request update arrives', () => {
    const store = createControlStore()
    const request = makeRequest('request', 'agent')
    store.addRequest('agent', { ...request, responseState: ControlResponseState.DELIVERED })
    for (const responseState of [ControlResponseState.READY, ControlResponseState.PENDING, ControlResponseState.UNCERTAIN]) {
      store.addRequest('agent', { ...request, responseState })
      expect(store.getRequests('agent')[0]?.responseState).toBe(ControlResponseState.DELIVERED)
    }
    store.addRequest('agent', { ...request, claimToken: 'new', responseState: ControlResponseState.READY })
    expect(store.getRequests('agent')[1]?.responseState).toBe(ControlResponseState.READY)
  })
  it('retains an owned copy of the original request bytes', () => {
    const store = createControlStore()
    const originalPayload = new TextEncoder().encode('{"n":9007199254740993}')
    store.addRequest('agent', {
      ...makeRequest('request', 'agent'),
      originalPayload,
    })
    originalPayload.fill(0)
    expect(new TextDecoder().decode(store.getRequests('agent')[0]?.originalPayload)).toBe('{"n":9007199254740993}')
  })

  it('keeps the current request when an older cancellation arrives', () => {
    const store = createControlStore()
    store.addRequest('agent-1', makeRequest('request', 'agent-1', {}, 'new-claim'))
    store.removeRequest('agent-1', 'request', 'old-claim')
    expect(store.getRequests('agent-1').map(request => request.claimToken)).toEqual(['new-claim'])
    store.removeRequest('agent-1', 'request', 'new-claim')
    expect(store.getRequests('agent-1')).toHaveLength(0)
  })

  it('keeps a new instance when an identical earlier request still awaits cancellation', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      const payload = {
        request: {
          tool_name: 'Read',
          input: { path: 'sample.txt' },
        },
      }
      store.addRequest('agent-1', makeRequest('1', 'agent-1', payload, 'first'))
      store.addRequest('agent-1', makeRequest('1', 'agent-1', payload, 'second'))
      store.addRequest('agent-1', makeRequest('1', 'agent-1', payload, 'second'))
      expect(store.getRequests('agent-1').map(request => request.claimToken)).toEqual(['first', 'second'])
      store.removeRequest('agent-1', '1', 'first')
      expect(store.getRequests('agent-1').map(request => request.claimToken)).toEqual(['second'])
      dispose()
    })
  })

  it('should initialize with empty state', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      expect(store.state.pendingByAgent).toEqual({})
      dispose()
    })
  })

  it('should create entry for new agent on addRequest', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      const req = makeRequest('r1', 'agent-1')
      store.addRequest('agent-1', req)
      expect(store.getRequests('agent-1')).toHaveLength(1)
      expect(store.getRequests('agent-1')[0]?.requestId).toBe('r1')
      dispose()
    })
  })

  it('should append to existing agent on addRequest', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('r1', 'agent-1'))
      store.addRequest('agent-1', makeRequest('r2', 'agent-1'))
      expect(store.getRequests('agent-1')).toHaveLength(2)
      expect(store.getRequests('agent-1')[0]?.requestId).toBe('r1')
      expect(store.getRequests('agent-1')[1]?.requestId).toBe('r2')
      dispose()
    })
  })

  it('should remove specific request on removeRequest', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('r1', 'agent-1'))
      store.addRequest('agent-1', makeRequest('r2', 'agent-1'))
      store.removeRequest('agent-1', 'r1', 'tok-r1')
      expect(store.getRequests('agent-1')).toHaveLength(1)
      expect(store.getRequests('agent-1')[0]?.requestId).toBe('r2')
      dispose()
    })
  })

  it('should not crash on removeRequest with non-existent agent', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      expect(() => store.removeRequest('no-agent', 'r1')).not.toThrow()
      dispose()
    })
  })

  it('should not crash on removeRequest with non-existent requestId', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('r1', 'agent-1'))
      expect(() => store.removeRequest('agent-1', 'nonexistent')).not.toThrow()
      expect(store.getRequests('agent-1')).toHaveLength(1)
      dispose()
    })
  })

  // Any per-request state that outlives its request keys on this value, so the
  // token has to reach it. Two instances of one id must not share a key, and a
  // request with no token must keep the bare id it had before the token existed.
  it('should distinguish two instances of one request id on requestInstanceId', () => {
    const first = makeRequest('r1', 'agent-1')
    const second = {
      ...makeRequest('r1', 'agent-1'),
      claimToken: 'tok-other',
    }
    expect(requestInstanceId(first)).toBe('r1:tok-r1')
    expect(requestInstanceId(second)).toBe('r1:tok-other')
    expect(requestInstanceId(first)).not.toBe(requestInstanceId(second))
    expect(requestInstanceId(testControlRequest({ requestId: 'r1', agentId: 'agent-1' }))).toBe('r1')
  })

  it('should return empty array for unknown agent on getRequests', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      expect(store.getRequests('unknown-agent')).toEqual([])
      dispose()
    })
  })

  it('should clear all requests for an agent on clearAgent', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('r1', 'agent-1'))
      store.addRequest('agent-1', makeRequest('r2', 'agent-1'))
      store.addRequest('agent-2', makeRequest('r3', 'agent-2'))
      store.clearAgent('agent-1')
      expect(store.getRequests('agent-1')).toEqual([])
      expect(store.getRequests('agent-2')).toHaveLength(1)
      dispose()
    })
  })

  it('should empty everything on clearAll', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('r1', 'agent-1'))
      store.addRequest('agent-2', makeRequest('r2', 'agent-2'))
      // The flag opens only while a question waits, so give agent-2 one.
      // Otherwise the flag stays false, and the check after clearAll proves
      // nothing.
      store.addRequest('agent-2', {
        ...makeRequest('q2', 'agent-2'),
        nonBlocking: true,
      })
      store.setQuestionsOpen('agent-2', true)
      expect(store.questionsOpen('agent-2')).toBe(true)
      store.clearAll()

      // Previously populated agents must be empty too: a store write MERGES
      // the object it is given, so `setState('pendingByAgent', {})` would
      // clear nothing.
      expect(store.getRequests('agent-1')).toEqual([])
      expect(store.getRequests('agent-2')).toEqual([])
      expect(store.questionsOpen('agent-2')).toBe(false)

      // After clearAll, new additions should work correctly
      store.addRequest('agent-3', makeRequest('r3', 'agent-3'))
      expect(store.getRequests('agent-3')).toHaveLength(1)
      expect(store.getRequests('agent-3')[0]?.requestId).toBe('r3')
      dispose()
    })
  })

  // Two Codex / ACP-family tabs commonly produce identical request_ids
  // (the JSON-RPC id space is per-subprocess and starts low). Answering
  // one tab's prompt must not silently suppress the sibling's prompt.
  it('does not suppress a sibling agent request that shares a requestId', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-A', makeRequest('1', 'agent-A'))
      store.removeRequest('agent-A', '1', 'tok-1')

      store.addRequest('agent-B', makeRequest('1', 'agent-B'))
      expect(store.getRequests('agent-B')).toHaveLength(1)
      expect(store.getRequests('agent-B')[0]?.requestId).toBe('1')
      dispose()
    })
  })

  // Stale replay protection still works within a single agent: a request
  // the user just answered must not redraw if the same row is replayed
  // before the backend's DELETE round-trip is observed by the new stream.
  it('keeps suppressing the same agent+requestId after a response', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('r1', 'agent-1'))
      store.removeRequest('agent-1', 'r1', 'tok-r1')

      // Simulate a replayed controlRequest landing during a reconnect.
      store.addRequest('agent-1', makeRequest('r1', 'agent-1'))
      expect(store.getRequests('agent-1')).toHaveLength(0)
      dispose()
    })
  })

  // Claude Code can reuse request_id for a revised ExitPlanMode prompt after
  // the user rejects a plan with feedback. That is not a stale replay: it is a
  // REISSUED instance carrying a fresh claimToken, so the next banner must be shown.
  it('does not suppress a revised request that reuses requestId within the same agent', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('r1', 'agent-1', {
        request: {
          tool_name: 'ExitPlanMode',
          input: { plan: 'first plan' },
        },
      }, 'tok-r1-first'))
      store.removeRequest('agent-1', 'r1', 'tok-r1-first')

      // The reissued prompt carries a fresh claimToken (a new PersistControlRequest instance).
      store.addRequest('agent-1', makeRequest('r1', 'agent-1', {
        request: {
          tool_name: 'ExitPlanMode',
          input: { plan: 'revised plan' },
        },
      }, 'tok-r1-revised'))
      expect(store.getRequests('agent-1')).toHaveLength(1)
      expect(store.getRequests('agent-1')[0]?.payload).toEqual({
        request: {
          tool_name: 'ExitPlanMode',
          input: { plan: 'revised plan' },
        },
      })
      dispose()
    })
  })

  // The regression this closes (the UI half of the backend claim_token fix): after the user answers a
  // request, an IDENTICAL re-ask (same request_id AND same payload) that carries a FRESH claimToken --
  // a genuinely new instance, e.g. the agent restarted and its JSON-RPC counter reset -- must be SHOWN,
  // not swallowed as a duplicate. The payload fingerprint alone would suppress it (same payload); the
  // per-instance claimToken is what tells the new instance apart.
  it('shows an identical re-ask (same payload) that carries a fresh claimToken after a prior answer', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      const payload = {
        request: {
          tool_name: 'Bash',
          input: { command: 'ls' },
        },
      }
      store.addRequest('agent-1', makeRequest('1', 'agent-1', payload, 'instA'))
      store.removeRequest('agent-1', '1', 'instA')

      // A reconnect replay of the SAME instance (same token) stays suppressed.
      store.addRequest('agent-1', makeRequest('1', 'agent-1', payload, 'instA'))
      expect(store.getRequests('agent-1')).toHaveLength(0)

      // A genuine re-ask by a NEW instance (fresh token, identical payload) is shown.
      store.addRequest('agent-1', makeRequest('1', 'agent-1', payload, 'instB'))
      expect(store.getRequests('agent-1')).toHaveLength(1)
      expect(store.getRequests('agent-1')[0]?.claimToken).toBe('instB')
      dispose()
    })
  })

  // Tokenless fallback: a synthetic / pre-token row (no claimToken) still dedups by the payload
  // fingerprint, so an identical replay is suppressed while a differing payload is shown.
  it('falls back to the payload fingerprint when a request carries no claimToken', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      const p1 = {
        request: {
          tool_name: 'Bash',
          input: { command: 'ls' },
        },
      }
      const p2 = {
        request: {
          tool_name: 'Bash',
          input: { command: 'rm -rf /' },
        },
      }
      store.addRequest('agent-1', makeRequest('1', 'agent-1', p1, ''))
      store.removeRequest('agent-1', '1', '')

      store.addRequest('agent-1', makeRequest('1', 'agent-1', p1, '')) // identical -> suppressed
      expect(store.getRequests('agent-1')).toHaveLength(0)
      store.addRequest('agent-1', makeRequest('1', 'agent-1', p2, '')) // different payload -> shown
      expect(store.getRequests('agent-1')).toHaveLength(1)
      dispose()
    })
  })

  it('keeps a revised same-id request pending when the old cancel arrives late', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      const firstPayload = {
        request: {
          tool_name: 'ExitPlanMode',
          input: { plan: 'first plan' },
        },
      }
      const revisedPayload = {
        request: {
          tool_name: 'ExitPlanMode',
          input: { plan: 'revised plan' },
        },
      }
      store.addRequest('agent-1', makeRequest('r1', 'agent-1', firstPayload, 'old-claim'))
      store.addRequest('agent-1', makeRequest('r1', 'agent-1', revisedPayload, 'new-claim'))

      store.removeRequest('agent-1', 'r1', 'old-claim')
      expect(store.getRequests('agent-1')).toHaveLength(1)
      expect(store.getRequests('agent-1')[0]?.payload).toEqual(revisedPayload)
      dispose()
    })
  })

  // The previous wipe-on-overflow behavior could let an answered prompt
  // re-add itself once 100 unrelated responses cleared the dedup set.
  // The LRU eviction must keep the most-recent entries protected even
  // after the cap is exceeded.
  it('preserves the most-recent suppressions after overflow', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('keep', 'agent-1'))
      store.removeRequest('agent-1', 'keep', 'tok-keep')

      // Answer 200 unrelated requests across other agents to force eviction.
      for (let i = 0; i < 200; i++) {
        const id = `noise-${i}`
        store.addRequest(`agent-noise-${i}`, makeRequest(id, `agent-noise-${i}`))
        store.removeRequest(`agent-noise-${i}`, id, `tok-${id}`)
      }

      // The most-recent suppressed key from the noise burst must still block.
      store.addRequest('agent-noise-199', makeRequest('noise-199', 'agent-noise-199'))
      expect(store.getRequests('agent-noise-199')).toHaveLength(0)
      dispose()
    })
  })

  // A blocking request takes the composer over, so every blocking request must
  // precede every question that waits for the reader to open it.
  it('places each blocking request before every non-blocking one', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('B1', 'agent-1'))
      store.addRequest('agent-1', {
        ...makeRequest('Q1', 'agent-1'),
        nonBlocking: true,
      })
      store.addRequest('agent-1', makeRequest('B2', 'agent-1'))
      expect(store.getRequests('agent-1').map(request => request.requestId)).toEqual(['B1', 'B2', 'Q1'])
      expect(pendingQuestionCount(store.getRequests('agent-1'))).toBe(1)
      dispose()
    })
  })

  // A reconnect can replay one request twice: once before the worker read the
  // flag and once after. The second arrival merges into the first entry and
  // moves it out of the blocking group.
  it('moves a merged request behind the blocking requests when a replay adds the non-blocking flag', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', makeRequest('Q1', 'agent-1'))
      store.addRequest('agent-1', makeRequest('B1', 'agent-1'))
      store.addRequest('agent-1', {
        ...makeRequest('Q1', 'agent-1'),
        nonBlocking: true,
      })
      const requests = store.getRequests('agent-1')
      expect(requests.map(request => request.requestId)).toEqual(['B1', 'Q1'])
      expect(requests).toHaveLength(2)
      expect(requests[1]?.nonBlocking).toBe(true)
      dispose()
    })
  })

  // A provider stop drops only the requests its agent still waits for. A
  // delivered request can still need recording, and a question belongs to the
  // conversation.
  it('keeps DELIVERED and non-blocking requests when the provider stops', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', {
        ...makeRequest('blocking', 'agent-1'),
        responseState: ControlResponseState.READY,
      })
      store.addRequest('agent-1', {
        ...makeRequest('delivered', 'agent-1'),
        responseState: ControlResponseState.DELIVERED,
      })
      store.addRequest('agent-1', {
        ...makeRequest('question', 'agent-1'),
        nonBlocking: true,
        responseState: ControlResponseState.READY,
      })
      store.clearProviderRequests('agent-1')
      expect(store.getRequests('agent-1').map(request => request.requestId)).toEqual(['delivered', 'question'])
      dispose()
    })
  })

  it('closes the questions when the last one leaves, so a later question does not open by itself', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-A', {
        ...makeRequest('Q1', 'agent-A'),
        nonBlocking: true,
      })
      store.setQuestionsOpen('agent-A', true)
      expect(store.questionsOpen('agent-A')).toBe(true)
      expect(store.shownRequest('agent-A')?.requestId).toBe('Q1')

      store.removeRequest('agent-A', 'Q1', 'tok-Q1')
      expect(store.questionsOpen('agent-A')).toBe(false)

      store.addRequest('agent-A', {
        ...makeRequest('Q2', 'agent-A'),
        nonBlocking: true,
      })
      expect(store.questionsOpen('agent-A')).toBe(false)
      expect(store.shownRequest('agent-A')).toBeNull()
      dispose()
    })
  })

  // A click on the banner can race the removal of the last question. A flag
  // that stayed set would let the next question take over the composer.
  it('ignores a call to open the questions when no question waits', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.setQuestionsOpen('agent-1', true)
      expect(store.questionsOpen('agent-1')).toBe(false)

      store.addRequest('agent-1', makeRequest('B1', 'agent-1'))
      store.setQuestionsOpen('agent-1', true)
      expect(store.questionsOpen('agent-1')).toBe(false)

      store.addRequest('agent-1', {
        ...makeRequest('Q1', 'agent-1'),
        nonBlocking: true,
      })
      expect(store.questionsOpen('agent-1')).toBe(false)
      expect(store.shownRequest('agent-1')?.requestId).toBe('B1')

      store.removeRequest('agent-1', 'B1', 'tok-B1')
      expect(store.shownRequest('agent-1')).toBeNull()
      dispose()
    })
  })

  it('opens and closes the questions while one waits', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', {
        ...makeRequest('Q1', 'agent-1'),
        nonBlocking: true,
      })
      store.setQuestionsOpen('agent-1', true)
      expect(store.questionsOpen('agent-1')).toBe(true)
      expect(store.shownRequest('agent-1')?.requestId).toBe('Q1')

      store.setQuestionsOpen('agent-1', false)
      expect(store.questionsOpen('agent-1')).toBe(false)
      expect(store.shownRequest('agent-1')).toBeNull()
      dispose()
    })
  })

  it('closes the questions on clearAgent, so a later question does not open by itself', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-A', {
        ...makeRequest('Q1', 'agent-A'),
        nonBlocking: true,
      })
      store.setQuestionsOpen('agent-A', true)
      expect(store.questionsOpen('agent-A')).toBe(true)

      store.clearAgent('agent-A')
      expect(store.questionsOpen('agent-A')).toBe(false)

      store.addRequest('agent-A', {
        ...makeRequest('Q2', 'agent-A'),
        nonBlocking: true,
      })
      expect(store.shownRequest('agent-A')).toBeNull()
      dispose()
    })
  })

  // A provider stop keeps every question, so the reader's open questions stay
  // open and the next question takes the place of the dropped blocking head.
  it('keeps the questions open when the provider stops', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-A', makeRequest('B1', 'agent-A'))
      store.addRequest('agent-A', {
        ...makeRequest('Q1', 'agent-A'),
        nonBlocking: true,
      })
      store.setQuestionsOpen('agent-A', true)
      expect(store.shownRequest('agent-A')?.requestId).toBe('B1')

      store.clearProviderRequests('agent-A')
      expect(store.questionsOpen('agent-A')).toBe(true)
      expect(store.shownRequest('agent-A')?.requestId).toBe('Q1')
      dispose()
    })
  })

  it('resets the questions-open map on clearAll', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-A', {
        ...makeRequest('Q1', 'agent-A'),
        nonBlocking: true,
      })
      store.setQuestionsOpen('agent-A', true)
      store.clearAll()
      expect(store.questionsOpen('agent-A')).toBe(false)

      store.addRequest('agent-A', {
        ...makeRequest('Q2', 'agent-A'),
        nonBlocking: true,
      })
      expect(store.shownRequest('agent-A')).toBeNull()
      dispose()
    })
  })
})

// A cancel identifies its agent through the event that carries it, not through
// the payload. Two agents can hold requests with the same id and token.
describe('createControlStore cancelRequest', () => {
  it('retains delivered cancellation state until recording completes', () => {
    const store = createControlStore()
    store.addRequest('agent-1', {
      ...makeRequest('record', 'agent-1', {}, 'record-claim'),
      responseState: ControlResponseState.READY,
    })
    store.cancelRequest('agent-1', { requestId: 'record', claimToken: 'record-claim', responseState: ControlResponseState.DELIVERED })
    expect(store.getRequests('agent-1')[0]?.responseState).toBe(ControlResponseState.DELIVERED)
    store.cancelRequest('agent-1', { requestId: 'record', claimToken: 'record-claim', responseState: ControlResponseState.COMPLETED })
    expect(store.getRequests('agent-1')).toEqual([])
  })

  it('accepts confirmed delivery after cancellation but ignores replay after completion', () => {
    const store = createControlStore()
    const request = makeRequest('record', 'agent-1', {}, 'record-claim')
    store.addRequest('agent-1', request)
    store.cancelRequest('agent-1', { requestId: 'record', claimToken: 'record-claim', responseState: ControlResponseState.CANCELED })
    store.addRequest('agent-1', { ...request, responseState: ControlResponseState.DELIVERED })
    expect(store.getRequests('agent-1')).toHaveLength(1)
    store.cancelRequest('agent-1', { requestId: 'record', claimToken: 'record-claim', responseState: ControlResponseState.COMPLETED })
    store.addRequest('agent-1', { ...request, responseState: ControlResponseState.DELIVERED })
    expect(store.getRequests('agent-1')).toEqual([])
  })

  it('cancels the request of the agent the carrier states, and leaves a sibling agent alone', () => {
    const store = createControlStore()
    store.addRequest('agent-1', makeRequest('request', 'agent-1'))
    store.addRequest('agent-2', makeRequest('request', 'agent-2'))

    store.cancelRequest('agent-1', { requestId: 'request', claimToken: 'tok-request', responseState: ControlResponseState.CANCELED })

    expect(store.getRequests('agent-1')).toEqual([])
    expect(store.getRequests('agent-2').map(request => request.requestId)).toEqual(['request'])
  })

  it('ignores a cancel for an agent that holds no request', () => {
    const store = createControlStore()
    store.addRequest('agent-1', makeRequest('request', 'agent-1'))

    store.cancelRequest('agent-unknown', { requestId: 'request', claimToken: 'tok-request', responseState: ControlResponseState.CANCELED })

    expect(store.getRequests('agent-1')).toHaveLength(1)
    expect(store.getRequests('agent-unknown')).toEqual([])
  })
})

describe('shownControlRequest', () => {
  it('returns null for an empty list', () => {
    expect(shownControlRequest([], false)).toBeNull()
    expect(shownControlRequest([], true)).toBeNull()
  })

  it('returns the blocking head whatever the questions state is', () => {
    const blocking = makeRequest('B1', 'agent-1')
    const question = {
      ...makeRequest('Q1', 'agent-1'),
      nonBlocking: true,
    }
    expect(shownControlRequest([blocking], false)?.requestId).toBe('B1')
    expect(shownControlRequest([blocking, question], true)?.requestId).toBe('B1')
  })

  it('hides a non-blocking head until the reader opens the questions', () => {
    const question = {
      ...makeRequest('Q1', 'agent-1'),
      nonBlocking: true,
    }
    expect(shownControlRequest([question], false)).toBeNull()
    expect(shownControlRequest([question], true)?.requestId).toBe('Q1')
  })
})

describe('pendingQuestionCount', () => {
  it('returns zero for an empty list', () => {
    expect(pendingQuestionCount([])).toBe(0)
  })

  it('returns zero when every request blocks', () => {
    expect(pendingQuestionCount([
      makeRequest('B1', 'agent-1'),
      makeRequest('B2', 'agent-1'),
    ])).toBe(0)
  })

  it('counts only the non-blocking requests of a mixed list', () => {
    const requests = [
      makeRequest('B1', 'agent-1'),
      {
        ...makeRequest('B2', 'agent-1'),
        nonBlocking: false,
      },
      {
        ...makeRequest('Q1', 'agent-1'),
        nonBlocking: true,
      },
      {
        ...makeRequest('Q2', 'agent-1'),
        nonBlocking: true,
      },
    ]
    expect(pendingQuestionCount(requests)).toBe(2)
  })
})

function wireControl(overrides: MessageInitShape<typeof AgentControlRequestSchema> = {}) {
  const requestId = overrides.requestId ?? 'req-1'
  return create(AgentControlRequestSchema, {
    requestId,
    claimToken: overrides.claimToken ?? `tok-${requestId}`,
    agentProvider: AgentProvider.CLAUDE_CODE,
    responseState: ControlResponseState.READY,
    payload: new TextEncoder().encode(JSON.stringify({
      request: { tool_name: 'Bash', id: requestId },
    })),
    prompt: create(ControlPromptSchema, {
      kind: {
        case: 'permission',
        value: create(PermissionPromptSchema, { title: `Run ${requestId}` }),
      },
    }),
    ...overrides,
  })
}

describe('createControlStore reconcileAgentControls', () => {
  it('preserves receivedAt and object identity for surviving requests while updating responseState and originClientId', () => {
    vi.useFakeTimers()
    try {
      vi.setSystemTime(1_000_000)
      createRoot((dispose) => {
        const store = createControlStore()
        store.reconcileAgentControls('agent-1', [
          wireControl({ requestId: 'r1', claimToken: 'tok-1', responseState: ControlResponseState.READY }),
        ])

        const first = store.getRequests('agent-1')[0]
        expect(first?.receivedAt).toBe(1_000_000)
        expect(first?.originClientId).toBeUndefined()
        const firstPromptRef = first?.prompt

        vi.setSystemTime(1_050_000)
        store.reconcileAgentControls('agent-1', [
          wireControl({
            requestId: 'r1',
            claimToken: 'tok-1',
            responseState: ControlResponseState.PENDING,
            originClientId: 'tab-b',
          }),
          wireControl({ requestId: 'r2', claimToken: 'tok-2', responseState: ControlResponseState.READY }),
        ])

        const requests = store.getRequests('agent-1')
        expect(requests).toHaveLength(2)
        // Surviving request keeps both its store proxy reference and its prompt reference.
        expect(requests[0]).toBe(first)
        expect(requests[0]?.prompt).toBe(firstPromptRef)
        expect(requests[0]?.receivedAt).toBe(1_000_000)
        expect(requests[0]?.responseState).toBe(ControlResponseState.PENDING)
        expect(requests[0]?.originClientId).toBe('tab-b')
        expect(requests[1]?.receivedAt).toBe(1_050_000)

        // Rolling back PENDING -> READY clears originClientId.
        store.reconcileAgentControls('agent-1', [
          wireControl({ requestId: 'r1', claimToken: 'tok-1', responseState: ControlResponseState.READY }),
        ])
        expect(store.getRequests('agent-1')).toHaveLength(1)
        expect(store.getRequests('agent-1')[0]).toBe(first)
        expect(store.getRequests('agent-1')[0]?.responseState).toBe(ControlResponseState.READY)
        expect(store.getRequests('agent-1')[0]?.originClientId).toBeUndefined()
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('keeps blocking requests before non-blocking requests in FIFO order', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.reconcileAgentControls('agent-1', [
        wireControl({ requestId: 'q1', nonBlocking: true }),
        wireControl({ requestId: 'b1', nonBlocking: false }),
        wireControl({ requestId: 'q2', nonBlocking: true }),
        wireControl({ requestId: 'b2', nonBlocking: false }),
      ])

      expect(store.getRequests('agent-1').map(r => r.requestId)).toEqual(['b1', 'b2', 'q1', 'q2'])

      // Surviving requests keep their established FIFO order even if wire order permutes,
      // and newly added requests append within their respective group.
      store.reconcileAgentControls('agent-1', [
        wireControl({ requestId: 'q2', nonBlocking: true }),
        wireControl({ requestId: 'b2', nonBlocking: false }),
        wireControl({ requestId: 'b3', nonBlocking: false }),
        wireControl({ requestId: 'b1', nonBlocking: false }),
        wireControl({ requestId: 'q1', nonBlocking: true }),
        wireControl({ requestId: 'q3', nonBlocking: true }),
      ])

      expect(store.getRequests('agent-1').map(r => r.requestId)).toEqual(['b1', 'b2', 'b3', 'q1', 'q2', 'q3'])
      dispose()
    })
  })

  it('preserves questionsOpenByAgent while non-blocking questions remain and closes it when none remain', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.reconcileAgentControls('agent-1', [
        wireControl({ requestId: 'q1', nonBlocking: true }),
        wireControl({ requestId: 'q2', nonBlocking: true }),
      ])
      store.setQuestionsOpen('agent-1', true)
      expect(store.questionsOpen('agent-1')).toBe(true)

      // Answering q1 on another device leaves q2 waiting -> questions stay open.
      store.reconcileAgentControls('agent-1', [
        wireControl({ requestId: 'b1', nonBlocking: false }),
        wireControl({ requestId: 'q2', nonBlocking: true }),
      ])
      expect(store.questionsOpen('agent-1')).toBe(true)

      // Answering q2 leaves only blocking b1 -> questions close automatically.
      store.reconcileAgentControls('agent-1', [
        wireControl({ requestId: 'b1', nonBlocking: false }),
      ])
      expect(store.questionsOpen('agent-1')).toBe(false)
      dispose()
    })
  })

  it('honors removedInstances except restoring DELIVERED receipts after cancellation', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      const canceledWire = wireControl({ requestId: 'r-cancel', claimToken: 'tok-cancel' })
      const completedWire = wireControl({ requestId: 'r-done', claimToken: 'tok-done' })
      store.reconcileAgentControls('agent-1', [canceledWire, completedWire])

      store.cancelRequest('agent-1', {
        requestId: 'r-cancel',
        claimToken: 'tok-cancel',
        responseState: ControlResponseState.CANCELED,
      })
      store.removeRequest('agent-1', 'r-done', 'tok-done')
      expect(store.getRequests('agent-1')).toEqual([])

      // Stale READY snapshot must not re-insert either locally removed instance.
      store.reconcileAgentControls('agent-1', [canceledWire, completedWire])
      expect(store.getRequests('agent-1')).toEqual([])

      // Worker reporting DELIVERED restores the canceled instance, never the completed one.
      store.reconcileAgentControls('agent-1', [
        wireControl({ requestId: 'r-cancel', claimToken: 'tok-cancel', responseState: ControlResponseState.DELIVERED }),
        wireControl({ requestId: 'r-done', claimToken: 'tok-done', responseState: ControlResponseState.DELIVERED }),
      ])
      expect(store.getRequests('agent-1').map(r => [r.requestId, r.responseState])).toEqual([
        ['r-cancel', ControlResponseState.DELIVERED],
      ])
      dispose()
    })
  })

  it('reconciles away absent, COMPLETED, and CANCELED requests and preserves payloadTruncated', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.reconcileAgentControls('agent-1', [
        wireControl({
          requestId: 'big',
          claimToken: 'tok-big',
          payload: new Uint8Array(),
          payloadTruncated: true,
        }),
        wireControl({ requestId: 'done', responseState: ControlResponseState.COMPLETED }),
        wireControl({ requestId: 'gone', responseState: ControlResponseState.CANCELED }),
      ])

      const requests = store.getRequests('agent-1')
      expect(requests).toHaveLength(1)
      expect(requests[0]?.requestId).toBe('big')
      expect(requests[0]?.payloadTruncated).toBe(true)
      expect(requests[0]?.originalPayload).toBeUndefined()
      expect(requests[0]?.prompt.kind).toBe('permission')

      // Empty snapshot dismisses the request automatically across devices.
      store.reconcileAgentControls('agent-1', [])
      expect(store.getRequests('agent-1')).toEqual([])
      dispose()
    })
  })

  it('retains DELIVERED and UNCERTAIN via mergeResponseState when a stale READY/PENDING snapshot arrives', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.reconcileAgentControls('agent-1', [
        wireControl({ requestId: 'r-deliv', claimToken: 'tok-deliv', responseState: ControlResponseState.DELIVERED }),
        wireControl({ requestId: 'r-unc', claimToken: 'tok-unc', responseState: ControlResponseState.UNCERTAIN }),
      ])

      store.reconcileAgentControls('agent-1', [
        wireControl({
          requestId: 'r-deliv',
          claimToken: 'tok-deliv',
          responseState: ControlResponseState.PENDING,
          originClientId: 'peer-1',
        }),
        wireControl({ requestId: 'r-unc', claimToken: 'tok-unc', responseState: ControlResponseState.READY }),
      ])

      const [deliv, unc] = store.getRequests('agent-1')
      expect(deliv?.responseState).toBe(ControlResponseState.DELIVERED)
      expect(deliv?.originClientId).toBeUndefined()
      expect(unc?.responseState).toBe(ControlResponseState.UNCERTAIN)
      dispose()
    })
  })
})

describe('createControlStore retireDeliveredRequest', () => {
  it('retires only a matching DELIVERED request with matching claimToken and prevents stale resurrection', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', {
        ...makeRequest('r1', 'agent-1', {}, 'tok-1'),
        responseState: ControlResponseState.DELIVERED,
      })
      store.addRequest('agent-1', {
        ...makeRequest('r2', 'agent-1', {}, 'tok-2'),
        responseState: ControlResponseState.READY,
      })
      store.addRequest('agent-1', {
        ...makeRequest('r3', 'agent-1', {}, 'tok-3'),
        responseState: ControlResponseState.PENDING,
      })
      store.addRequest('agent-1', {
        ...makeRequest('r4', 'agent-1', {}, 'tok-4'),
        responseState: ControlResponseState.UNCERTAIN,
      })

      // Mismatched claimToken or missing claimToken must not retire tokenized DELIVERED request.
      store.retireDeliveredRequest('agent-1', 'r1', 'tok-wrong')
      store.retireDeliveredRequest('agent-1', 'r1')
      expect(store.getRequests('agent-1').map(r => r.requestId)).toEqual(['r1', 'r2', 'r3', 'r4'])

      // Non-DELIVERED requests must never be retired.
      store.retireDeliveredRequest('agent-1', 'r2', 'tok-2')
      store.retireDeliveredRequest('agent-1', 'r3', 'tok-3')
      store.retireDeliveredRequest('agent-1', 'r4', 'tok-4')
      expect(store.getRequests('agent-1').map(r => r.requestId)).toEqual(['r1', 'r2', 'r3', 'r4'])

      // Exact matching DELIVERED request is retired.
      store.retireDeliveredRequest('agent-1', 'r1', 'tok-1')
      expect(store.getRequests('agent-1').map(r => r.requestId)).toEqual(['r2', 'r3', 'r4'])

      // A late DELIVERED snapshot for the retired instance must not resurrect it.
      store.reconcileAgentControls('agent-1', [
        wireControl({ requestId: 'r1', claimToken: 'tok-1', responseState: ControlResponseState.DELIVERED }),
        wireControl({ requestId: 'r2', claimToken: 'tok-2', responseState: ControlResponseState.READY }),
      ])
      expect(store.getRequests('agent-1').map(r => r.requestId)).toEqual(['r2'])
      dispose()
    })
  })

  it('closes questionsOpenByAgent when retiring the last non-blocking DELIVERED question', () => {
    createRoot((dispose) => {
      const store = createControlStore()
      store.addRequest('agent-1', {
        ...makeRequest('q1', 'agent-1', {}, 'tok-q1'),
        nonBlocking: true,
        responseState: ControlResponseState.DELIVERED,
      })
      store.setQuestionsOpen('agent-1', true)
      expect(store.questionsOpen('agent-1')).toBe(true)

      store.retireDeliveredRequest('agent-1', 'q1', 'tok-q1')
      expect(store.getRequests('agent-1')).toEqual([])
      expect(store.questionsOpen('agent-1')).toBe(false)
      dispose()
    })
  })
})

describe('shownQuestionGroup', () => {
  const questionRequest = (requestId: string, overrides: Partial<ControlRequest> = {}): ControlRequest => testControlRequest({
    requestId,
    agentId: 'a1',
    agentSessionId: 'session-1',
    claimToken: `tok-${requestId}`,
    nonBlocking: true,
    prompt: {
      kind: 'question',
      questions: [
        {
          question: `Question ${requestId}`,
          options: [
            { label: 'Yes' },
          ],
        },
      ],
    },
    ...overrides,
  })

  it('returns all answerable non-blocking questions of the head session when open', () => {
    const q1 = questionRequest('q1')
    const q2 = questionRequest('q2')
    const otherSession = questionRequest('q3', { agentSessionId: 'session-2' })
    const delivered = questionRequest('q4', { responseState: ControlResponseState.DELIVERED })

    expect(shownQuestionGroup([q1, q2, otherSession, delivered], false)).toEqual([])
    expect(shownQuestionGroup([q1, q2, otherSession, delivered], true)).toEqual([q1, q2])
  })

  it('returns empty when a blocking request is ahead or the head cannot be grouped', () => {
    const blocking = testControlRequest({ requestId: 'b1', agentId: 'a1' })
    const q1 = questionRequest('q1')
    const faulted = questionRequest('q-fault', { payloadFault: 'malformed' })

    expect(shownQuestionGroup([blocking, q1], true)).toEqual([])
    expect(shownQuestionGroup([faulted, q1], true)).toEqual([])
  })
})

describe('controlDraftKey', () => {
  it.each([
    { label: 'a request without a page', request: { requestId: 'r1', claimToken: 'tok' }, page: undefined, key: 'agent-1-ctrl-r1:tok' },
    // Page 0 is a page: a test of its truth value would drop the suffix.
    { label: 'page 0 of a question', request: { requestId: 'r1', claimToken: 'tok' }, page: 0, key: 'agent-1-ctrl-r1:tok-q-0' },
    { label: 'page 2 of a question', request: { requestId: 'r1', claimToken: 'tok' }, page: 2, key: 'agent-1-ctrl-r1:tok-q-2' },
    { label: 'a request without a claim token', request: { requestId: 'r1' }, page: 1, key: 'agent-1-ctrl-r1-q-1' },
  ])('gives $label its own key', ({ request, page, key }) => {
    expect(controlDraftKey('agent-1', request, page)).toBe(key)
  })
})

describe('createControlStore attached files', () => {
  const AGENT = 'agent-1'
  const file = testAttachment({ filename: 'evidence.png', mimeType: 'image/png' })
  /** Every bucket that belongs to the request `r1` or to something beside it. */
  const buckets = {
    r1: 'agent-1-ctrl-r1:tok-r1',
    r1Page: 'agent-1-ctrl-r1:tok-r1-q-0',
    // More pages than the prompt states now: the prompt of an open request can change.
    r1LatePage: 'agent-1-ctrl-r1:tok-r1-q-7',
    // The instance `r1:tok-r1` is a prefix of the instance `r1:tok-r10`.
    longerToken: 'agent-1-ctrl-r1:tok-r10',
    otherAgent: 'agent-2-ctrl-r1:tok-r1',
    chat: 'agent-1',
  }

  function storeWithRequest() {
    const store = createControlStore()
    store.addRequest(AGENT, makeRequest('r1', AGENT))
    for (const key of Object.values(buckets))
      setAttachments(key, [file])
    return store
  }

  function expectOnlyR1Forgotten() {
    for (const key of [buckets.r1, buckets.r1Page, buckets.r1LatePage])
      expect(getAttachments(key), key).toEqual([])
    for (const key of [buckets.longerToken, buckets.otherAgent, buckets.chat])
      expect(getAttachments(key), key).toEqual([file])
  }

  it.each<{ label: string, retire: (store: ReturnType<typeof createControlStore>) => void }>([
    {
      label: 'the agent cancels it',
      retire: store => store.cancelRequest(AGENT, { requestId: 'r1', claimToken: 'tok-r1', responseState: ControlResponseState.CANCELED }),
    },
    { label: 'the user answers it', retire: store => store.removeRequest(AGENT, 'r1', 'tok-r1') },
    { label: 'a snapshot of the Worker omits it', retire: store => store.reconcileAgentControls(AGENT, []) },
    { label: 'the provider stops', retire: store => store.clearProviderRequests(AGENT) },
    { label: 'the tab of the agent closes', retire: store => store.clearAgent(AGENT) },
    {
      label: 'the transcript shows its delivered answer',
      retire: (store) => {
        store.setResponseState(store.getRequests(AGENT)[0]!, ControlResponseState.DELIVERED)
        expect(getAttachments(buckets.r1)).toEqual([file])
        store.retireDeliveredRequest(AGENT, 'r1', 'tok-r1')
      },
    },
  ])('forgets the files of a request when $label', ({ retire }) => {
    const store = storeWithRequest()
    retire(store)
    expect(store.getRequests(AGENT)).toEqual([])
    expectOnlyR1Forgotten()
  })

  it('keeps the files of a request that a new snapshot of the Worker still holds', () => {
    const store = createControlStore()
    store.reconcileAgentControls(AGENT, [wireControl({ requestId: 'r1', claimToken: 'tok-r1' }), wireControl({ requestId: 'r2', claimToken: 'tok-r2' })])
    setAttachments('agent-1-ctrl-r1:tok-r1', [file])
    setAttachments('agent-1-ctrl-r2:tok-r2', [file])
    store.reconcileAgentControls(AGENT, [wireControl({ requestId: 'r1', claimToken: 'tok-r1' })])
    expect(getAttachments('agent-1-ctrl-r1:tok-r1')).toEqual([file])
    expect(getAttachments('agent-1-ctrl-r2:tok-r2')).toEqual([])
  })

  it('forgets the files of the answered instance only when the agent asks again with the same ID', () => {
    const store = createControlStore()
    store.addRequest(AGENT, makeRequest('r1', AGENT, { n: 1 }, 'first'))
    store.addRequest(AGENT, makeRequest('r1', AGENT, { n: 2 }, 'second'))
    setAttachments('agent-1-ctrl-r1:first', [file])
    setAttachments('agent-1-ctrl-r1:second', [file])
    store.removeRequest(AGENT, 'r1', 'first')
    expect(getAttachments('agent-1-ctrl-r1:first')).toEqual([])
    expect(getAttachments('agent-1-ctrl-r1:second')).toEqual([file])
  })
})
