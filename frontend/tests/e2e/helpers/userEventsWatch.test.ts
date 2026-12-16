import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Page } from '@playwright/test'
import type { UserEventsState, UserEventsWatch } from './userEventsWatch'
import { Buffer } from 'node:buffer'
import { EventEmitter } from 'node:events'
import { create, toBinary } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { WS_USER_EVENTS_ROUTE } from '../../../src/generated/contracts/wire'
import { WatchUserEventSchema } from '../../../src/generated/proto/leapmux/v1/user_sync_pb'
import { frameBytes } from '../../../src/lib/channelFraming'
import { startWaitLimitForTests } from './testDeadline'
import { applyUserEvent, decodeUserEventsFrame, waitForActiveClient, waitForSubscriberClientId, watchUserEvents } from './userEventsWatch'

/** One framed `WatchUserEvent`, as the hub sends it. */
function frame(event: MessageInitShape<typeof WatchUserEventSchema>): Buffer {
  return Buffer.from(frameBytes(toBinary(WatchUserEventSchema, create(WatchUserEventSchema, event))))
}

const BOOTSTRAP = {
  event: {
    case: 'bootstrap',
    value: { subscriberClientId: 'session:a:tab-1', activeClientId: 'session:a:tab-1' },
  },
} as const
const BOOTSTRAP_B = {
  event: {
    case: 'bootstrap',
    value: { subscriberClientId: 'session:b:tab-2', activeClientId: 'session:a:tab-1' },
  },
} as const
const WORKERS_CHANGED = {
  event: {
    case: 'delta',
    value: { rev: 2n, workers: {} },
  },
} as const

function presence(activeClientId: string) {
  return {
    event: {
      case: 'presence',
      value: { activeClientId },
    },
  } as const
}

function emptyState(): UserEventsState {
  return {
    subscriberClientId: '',
    activeClientId: '',
    workersChanged: 0,
  }
}

let endWaitLimit: (() => void) | undefined
afterEach(() => {
  endWaitLimit?.()
  endWaitLimit = undefined
})

describe('decodeUserEventsFrame', () => {
  it('decodes one framed event', () => {
    expect(decodeUserEventsFrame(frame(presence('session:a:tab-1')))?.event).toEqual({
      case: 'presence',
      value: expect.objectContaining({ activeClientId: 'session:a:tab-1' }),
    })
  })

  it('decodes a frame that is a view into a larger buffer', () => {
    const framed = frame(BOOTSTRAP)
    const larger = Buffer.concat([
      Buffer.from([9, 9, 9]),
      framed,
    ])
    expect(decodeUserEventsFrame(larger.subarray(3))?.event.case).toBe('bootstrap')
  })

  it.each([
    ['a text frame', 'hello'],
    [
      'a frame shorter than its length prefix',
      Buffer.from([0, 0]),
    ],
    [
      'a frame whose length prefix states another length',
      Buffer.from([0, 0, 0, 9, 1]),
    ],
    [
      'a frame that holds no event',
      Buffer.from([0, 0, 0, 2, 0xFF, 0xFF]),
    ],
  ])('drops %s', (_name, payload) => {
    expect(decodeUserEventsFrame(payload)).toBeNull()
  })
})

describe('applyUserEvent', () => {
  it('takes the identity and initial active client from the bootstrap frame', () => {
    const state = emptyState()
    applyUserEvent(state, create(WatchUserEventSchema, BOOTSTRAP))
    expect(state.subscriberClientId).toBe('session:a:tab-1')
    expect(state.activeClientId).toBe('session:a:tab-1')
    applyUserEvent(state, create(WatchUserEventSchema, BOOTSTRAP_B))
    expect(state.subscriberClientId).toBe('session:b:tab-2')
    expect(state.activeClientId).toBe('session:a:tab-1')
  })

  it('keeps the identity when a bootstrap frame omits one', () => {
    const state = emptyState()
    applyUserEvent(state, create(WatchUserEventSchema, BOOTSTRAP))
    applyUserEvent(state, create(WatchUserEventSchema, {
      event: { case: 'bootstrap', value: {} },
    }))
    expect(state.subscriberClientId).toBe('session:a:tab-1')
    expect(state.activeClientId).toBe('')
  })

  it('keeps the newest user-wide active client and clears it when empty', () => {
    const state = emptyState()
    applyUserEvent(state, create(WatchUserEventSchema, presence('session:a:tab-1')))
    expect(state.activeClientId).toBe('session:a:tab-1')
    applyUserEvent(state, create(WatchUserEventSchema, presence('session:b:tab-2')))
    expect(state.activeClientId).toBe('session:b:tab-2')
    applyUserEvent(state, create(WatchUserEventSchema, presence('')))
    expect(state.activeClientId).toBe('')
  })

  it('counts each workers delta event', () => {
    const state = emptyState()
    applyUserEvent(state, create(WatchUserEventSchema, WORKERS_CHANGED))
    applyUserEvent(state, create(WatchUserEventSchema, WORKERS_CHANGED))
    expect(state.workersChanged).toBe(2)
    expect(state.activeClientId).toBe('')
  })

  it('ignores the other events', () => {
    const state = emptyState()
    applyUserEvent(state, create(WatchUserEventSchema, {
      event: {
        case: 'delta',
        value: { rev: 2n },
      },
    }))
    expect(state).toEqual(emptyState())
  })
})

describe('watchUserEvents', () => {
  /** A page that emits its own `websocket`, `request`, and `framenavigated` events. */
  function fakePage() {
    const emitter = new EventEmitter()
    const mainFrame = {}
    const page = Object.assign(emitter, {
      mainFrame: () => mainFrame,
    }) as unknown as Page
    const openSocket = (path: string) => {
      const socket = Object.assign(new EventEmitter(), {
        url: () => `ws://hub.test${path}?workspace_ids=ws-1`,
      })
      emitter.emit('websocket', socket)
      return (payload: string | Buffer) => socket.emit('framereceived', { payload })
    }
    /** Emit the request that a navigation of `frame` makes, as a reload or a `goto` does. */
    const requestDocument = (frame: object) => emitter.emit('request', {
      isNavigationRequest: () => true,
      frame: () => frame,
    })
    return {
      page,
      mainFrame,
      emitter,
      openSocket,
      requestDocument,
    }
  }

  it('reads the identity and the presence from the user events stream only', () => {
    const { page, openSocket } = fakePage()
    const watch = watchUserEvents(page)
    const channel = openSocket('/ws/channel')
    channel(frame(BOOTSTRAP))
    channel(frame(WORKERS_CHANGED))
    expect(watch.subscriberClientId()).toBe('')
    expect(watch.workersChangedCount()).toBe(0)
    const events = openSocket(WS_USER_EVENTS_ROUTE)
    events(frame(BOOTSTRAP))
    events('a text frame')
    events(frame(presence('session:b:tab-2')))
    events(frame(WORKERS_CHANGED))
    expect(watch.subscriberClientId()).toBe('session:a:tab-1')
    expect(watch.activeClient()).toBe('session:b:tab-2')
    expect(watch.workersChangedCount()).toBe(1)
  })

  it('starts a new state for a new document, as the app does after a reload', () => {
    const { page, mainFrame, emitter, openSocket, requestDocument } = fakePage()
    const watch = watchUserEvents(page)
    const events = openSocket(WS_USER_EVENTS_ROUTE)
    events(frame(BOOTSTRAP))
    events(frame(presence('session:a:tab-1')))
    events(frame(WORKERS_CHANGED))
    const childFrame = {}
    requestDocument(childFrame)
    emitter.emit('framenavigated', childFrame)
    expect(watch.activeClient(), 'a child frame keeps the state').toBe('session:a:tab-1')
    requestDocument(mainFrame)
    emitter.emit('framenavigated', mainFrame)
    expect(watch.subscriberClientId()).toBe('')
    expect(watch.activeClient()).toBe('')
    expect(watch.workersChangedCount()).toBe(0)
  })

  // Playwright emits `framenavigated` for a history navigation of the same document too, and the app keeps its stores
  // over one. Only a new document makes a navigation request.
  it('keeps the state over a navigation within the same document', () => {
    const { page, mainFrame, emitter, openSocket, requestDocument } = fakePage()
    const watch = watchUserEvents(page)
    const events = openSocket(WS_USER_EVENTS_ROUTE)
    events(frame(BOOTSTRAP))
    events(frame(presence('session:a:tab-1')))
    emitter.emit('framenavigated', mainFrame)
    expect(watch.subscriberClientId()).toBe('session:a:tab-1')
    expect(watch.activeClient()).toBe('session:a:tab-1')
    // A document request of a child frame starts no new state of the main document.
    requestDocument({})
    emitter.emit('framenavigated', mainFrame)
    expect(watch.activeClient()).toBe('session:a:tab-1')
  })
})

describe('waitForActiveClient', () => {
  function watching(active: string): UserEventsWatch {
    return {
      subscriberClientId: () => 'session:a:tab-1',
      activeClient: () => active,
      workersChangedCount: () => 0,
    }
  }

  it('returns once every watch received the update', async () => {
    await expect(waitForActiveClient([
      watching('session:a:tab-1'),
      watching('session:a:tab-1'),
    ], 'session:a:tab-1')).resolves.toBeUndefined()
  })

  it('reports the client that did not receive the update', async () => {
    endWaitLimit = startWaitLimitForTests(300)
    await expect(waitForActiveClient([
      watching('session:a:tab-1'),
      watching(''),
    ], 'session:a:tab-1')).rejects.toThrow('client 2 received the presence update')
  })

  it('refuses an empty client ID before it reads a watch', async () => {
    const activeClient = vi.fn(() => 'session:a:tab-1')
    await expect(waitForActiveClient([
      {
        subscriberClientId: () => '',
        activeClient,
        workersChangedCount: () => 0,
      },
    ], '')).rejects.toThrow('needs a client ID')
    expect(activeClient).not.toHaveBeenCalled()
  })
})

describe('waitForSubscriberClientId', () => {
  it('returns the identity that the hub gave the page', async () => {
    await expect(waitForSubscriberClientId({
      subscriberClientId: () => 'session:a:tab-1',
      activeClient: () => '',
      workersChangedCount: () => 0,
    })).resolves.toBe('session:a:tab-1')
  })

  it('fails when no first frame arrives', async () => {
    endWaitLimit = startWaitLimitForTests(300)
    await expect(waitForSubscriberClientId({
      subscriberClientId: () => '',
      activeClient: () => '',
      workersChangedCount: () => 0,
    })).rejects.toThrow('the hub identifies the page')
  })
})
