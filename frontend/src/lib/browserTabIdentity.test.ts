import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { KEY_BROWSER_TAB_ID, sessionStorageClearForTests, sessionStorageGet, sessionStorageSet } from '~/lib/browserStorage'
import { createBrowserTabIdentity } from './browserTabIdentity'

/**
 * A BroadcastChannel in memory that queues every message and delivers in order, as the real one
 * does. A fake that delivers inside `postMessage` finishes each handshake before the next tab loads,
 * so no test could hold three tabs with one ID.
 */
class FakeBroadcastChannel {
  static open: FakeBroadcastChannel[] = []
  static queue: { to: FakeBroadcastChannel, data: unknown }[] = []
  onmessage: ((event: MessageEvent<unknown>) => void) | null = null

  constructor(readonly name: string) {
    FakeBroadcastChannel.open.push(this)
  }

  postMessage(data: unknown): void {
    for (const to of FakeBroadcastChannel.open) {
      if (to !== this && to.name === this.name)
        FakeBroadcastChannel.queue.push({ to, data })
    }
  }

  close(): void {
    FakeBroadcastChannel.open = FakeBroadcastChannel.open.filter(channel => channel !== this)
  }

  static deliver(): void {
    for (let next = FakeBroadcastChannel.queue.shift(); next; next = FakeBroadcastChannel.queue.shift()) {
      if (FakeBroadcastChannel.open.includes(next.to))
        next.to.onmessage?.({ data: next.data } as MessageEvent<unknown>)
    }
  }
}

describe('createBrowserTabIdentity', () => {
  const opened: Array<ReturnType<typeof createBrowserTabIdentity>> = []
  /** Load a page in a tab whose sessionStorage holds `stored`. A duplicated tab holds the ID of its source. */
  const load = (stored?: string) => {
    if (stored === undefined)
      sessionStorageClearForTests()
    else
      sessionStorageSet(KEY_BROWSER_TAB_ID, stored)
    const identity = createBrowserTabIdentity()
    opened.push(identity)
    return identity
  }

  beforeEach(() => {
    FakeBroadcastChannel.open = []
    FakeBroadcastChannel.queue = []
    vi.stubGlobal('BroadcastChannel', FakeBroadcastChannel)
  })
  afterEach(() => {
    for (const identity of opened.splice(0))
      identity.dispose()
    vi.unstubAllGlobals()
  })

  it('withholds a copied owner ID until the browser grants exclusive ownership', async () => {
    const held = new Set<string>()
    vi.stubGlobal('navigator', {
      locks: {
        async request(key: string, options: LockOptions, use: (lock: object | null) => Promise<void>) {
          expect(options.ifAvailable).toBe(true)
          await Promise.resolve()
          if (held.has(key))
            return use(null)
          held.add(key)
          await use({})
          held.delete(key)
        },
      },
    })
    const source = load('shared')
    await vi.waitFor(() => expect(source.tabId()).toBe('shared'))
    const duplicate = load('shared')
    expect(duplicate.tabId()).toBe('')
    await vi.waitFor(() => expect(duplicate.tabId()).not.toBe(''))
    expect(duplicate.tabId()).not.toBe(source.tabId())
    expect(sessionStorageGet(KEY_BROWSER_TAB_ID)).toBe(duplicate.tabId())
    source.dispose()
    duplicate.dispose()
    await vi.waitFor(() => expect(held.size).toBe(0))
  })

  it('makes an ID for a new tab and keeps it across a reload', () => {
    const first = load()
    const tabId = first.tabId()
    expect(tabId).not.toBe('')
    first.dispose()

    const reloaded = createBrowserTabIdentity()
    opened.push(reloaded)
    FakeBroadcastChannel.deliver()
    expect(reloaded.tabId()).toBe(tabId)
  })

  it('gives a duplicated tab a new ID, and stores it for the next reload of that tab', () => {
    const source = load('shared')
    FakeBroadcastChannel.deliver()
    const duplicate = load('shared')
    FakeBroadcastChannel.deliver()

    expect(source.tabId()).toBe('shared')
    expect(duplicate.tabId()).not.toBe('shared')
    expect(sessionStorageGet(KEY_BROWSER_TAB_ID)).toBe(duplicate.tabId())
  })

  it('keeps the ID of the first tab when two duplicates load at the same time', () => {
    const source = load('shared')
    FakeBroadcastChannel.deliver()
    const duplicates = [
      load('shared'),
      load('shared'),
    ]
    FakeBroadcastChannel.deliver()

    expect(source.tabId()).toBe('shared')
    expect(new Set([
      source.tabId(),
      ...duplicates.map(duplicate => duplicate.tabId()),
    ]).size).toBe(3)
  })

  it('leaves the IDs of unrelated tabs alone', () => {
    const tabs = [
      load('one'),
      load('two'),
    ]
    FakeBroadcastChannel.deliver()
    expect(tabs.map(tab => tab.tabId())).toEqual(['one', 'two'])
  })

  it('gives up its ID when the page goes away', () => {
    load('shared').dispose()
    const successor = load('shared')
    FakeBroadcastChannel.deliver()
    expect(successor.tabId()).toBe('shared')
  })

  it.each([
    ['is missing', undefined],
    ['refuses to construct', class {
      constructor() {
        throw new Error('BroadcastChannel is not supported in this webview')
      }
    }],
  ])('keeps the stored ID when BroadcastChannel %s', (_state, channel) => {
    vi.stubGlobal('BroadcastChannel', channel)
    expect(load('stored').tabId()).toBe('stored')
  })
})
