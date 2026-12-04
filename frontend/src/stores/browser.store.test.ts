import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { createEffect, createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { BrowserController, BrowserFrameSchema, BrowserSessionStatus, BrowserStateSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { browserFrameInfo, createBrowserStore } from './browser.store'

function state(overrides: MessageInitShape<typeof BrowserStateSchema> = {}): BrowserState {
  return create(BrowserStateSchema, {
    tabId: 'b1',
    status: BrowserSessionStatus.READY,
    controller: BrowserController.AGENT,
    activePageId: 'p1',
    pages: [
      { pageId: 'p1', url: 'http://localhost:5173/', title: 'Home' },
      { pageId: 'p2', url: 'http://localhost:5173/settings', title: 'Settings' },
    ],
    ...overrides,
  })
}

describe('createBrowserStore', () => {
  it('answers nothing for a tab that no stream reported', () => {
    const store = createBrowserStore()
    expect(store.state('b1')).toBeUndefined()
    expect(store.frame('b1')).toBeUndefined()
    expect(store.connection('b1')).toBe('idle')
    expect(store.activePageTitle('b1')).toBe('')
  })

  // A state event states the whole state, so it replaces the stored one: a
  // dialog that the page closed must not survive in a merge.
  it('replaces the stored state with each state event', () => {
    const store = createBrowserStore()
    store.applyState('b1', state({
      dialog: { message: 'Leave?' },
    }))
    const next = state({ activePageId: 'p2' })
    store.applyState('b1', next)
    expect(store.state('b1')).toBe(next)
    expect(store.state('b1')?.dialog).toBeUndefined()
  })

  it('reads the title of the active page', () => {
    const store = createBrowserStore()
    store.applyState('b1', state())
    expect(store.activePageTitle('b1')).toBe('Home')
    store.applyState('b1', state({ activePageId: 'p2' }))
    expect(store.activePageTitle('b1')).toBe('Settings')
  })

  it('reads no title when the active page is not among the pages', () => {
    const store = createBrowserStore()
    store.applyState('b1', state({ activePageId: 'p9' }))
    expect(store.activePageTitle('b1')).toBe('')
  })

  it('keeps the tabs apart', () => {
    const store = createBrowserStore()
    store.applyState('b1', state())
    expect(store.state('b2')).toBeUndefined()
  })

  it('stores a frame\'s metadata and never its bytes', () => {
    const store = createBrowserStore()
    const frame = create(BrowserFrameSchema, {
      seq: 3n,
      pageId: 'p1',
      jpeg: new Uint8Array([1, 2, 3]),
      deviceWidth: 1280,
      deviceHeight: 800,
      pageScaleFactor: 1,
    })
    store.applyFrame('b1', browserFrameInfo(frame))
    expect(store.frame('b1')).toEqual({
      seq: 3n,
      pageId: 'p1',
      deviceWidth: 1280,
      deviceHeight: 800,
      pageScaleFactor: 1,
      offsetTop: 0,
      scrollOffsetX: 0,
      scrollOffsetY: 0,
    })
    expect(store.frame('b1')).not.toHaveProperty('jpeg')
  })

  // A frame arrives 60 times a second; a reader of the page title must not
  // re-run for any of them.
  it('notifies no reader of the title when a frame lands', () => {
    const store = createBrowserStore()
    store.applyState('b1', state())
    let runs = 0
    const dispose = createRoot((d) => {
      createEffect(() => {
        store.activePageTitle('b1')
        runs++
      })
      return d
    })
    expect(runs).toBe(1)
    store.applyFrame('b1', browserFrameInfo(create(BrowserFrameSchema, { seq: 1n })))
    store.applyFrame('b1', browserFrameInfo(create(BrowserFrameSchema, { seq: 2n })))
    expect(runs).toBe(1)
    // A state event does reach it.
    store.applyState('b1', state({ activePageId: 'p2' }))
    expect(runs).toBe(2)
    dispose()
  })

  it('notifies a reader that asked before the first state arrived', () => {
    const store = createBrowserStore()
    const titles: string[] = []
    const dispose = createRoot((d) => {
      createEffect(() => titles.push(store.activePageTitle('b1')))
      return d
    })
    expect(titles).toEqual([''])
    store.applyState('b1', state())
    expect(titles).toEqual(['', 'Home'])
    dispose()
  })

  describe('the connection', () => {
    it('follows the lease of the stream', () => {
      const store = createBrowserStore()
      const lease = store.leaseConnection('b1')
      lease.set('connecting')
      expect(store.connection('b1')).toBe('connecting')
      lease.set('error', 'The channel closed.')
      expect(store.connection('b1')).toBe('error')
      expect(store.connectionError('b1')).toBe('The channel closed.')
      lease.set('open')
      expect(store.connection('b1')).toBe('open')
      expect(store.connectionError('b1')).toBeUndefined()
      lease.end()
      expect(store.connection('b1')).toBe('idle')
    })

    // A remount may open the new stream before Solid disposes the old one.
    it('ignores a lease that a newer one replaced', () => {
      const store = createBrowserStore()
      const old = store.leaseConnection('b1')
      const current = store.leaseConnection('b1')
      current.set('open')
      old.set('error', 'stale')
      old.end()
      expect(store.connection('b1')).toBe('open')
    })

    // An error belongs to the `error` state alone, so a caller that passes
    // one with another state cannot leave a stale reason on screen.
    it('keeps no error for a connection that is not in error', () => {
      const store = createBrowserStore()
      const lease = store.leaseConnection('b1')
      lease.set('connecting', 'not an error')
      expect(store.connection('b1')).toBe('connecting')
      expect(store.connectionError('b1')).toBeUndefined()
    })

    it('ends the connection only once, and a later end of the same lease changes nothing', () => {
      const store = createBrowserStore()
      const first = store.leaseConnection('b1')
      first.set('open')
      first.end()
      const second = store.leaseConnection('b1')
      second.set('connecting')
      first.end()
      expect(store.connection('b1')).toBe('connecting')
    })

    // The stream of a closed tab can still settle after the sweep dropped the
    // tab. Its writes must not bring the tab back as connected.
    it('drops the lease of a dropped tab, so its stream writes nothing afterwards', () => {
      const store = createBrowserStore()
      const lease = store.leaseConnection('b1')
      lease.set('open')
      store.dropTabs(['b1'])
      expect(store.connection('b1')).toBe('idle')
      lease.set('error', 'The channel closed.')
      expect(store.connection('b1')).toBe('idle')
      expect(store.connectionError('b1')).toBeUndefined()
    })
  })

  describe('the restart notice', () => {
    it('raises once a suspended session is ready again, through starting', () => {
      const store = createBrowserStore()
      store.applyState('b1', state({ status: BrowserSessionStatus.SUSPENDED }))
      expect(store.restartNotice('b1')).toBe(false)
      store.applyState('b1', state({ status: BrowserSessionStatus.STARTING }))
      expect(store.restartNotice('b1')).toBe(false)
      store.applyState('b1', state({ status: BrowserSessionStatus.READY }))
      expect(store.restartNotice('b1')).toBe(true)
    })

    it('stays down for a session that was never suspended', () => {
      const store = createBrowserStore()
      store.applyState('b1', state({ status: BrowserSessionStatus.STARTING }))
      store.applyState('b1', state({ status: BrowserSessionStatus.READY }))
      expect(store.restartNotice('b1')).toBe(false)
    })

    it('raises only once per restart', () => {
      const store = createBrowserStore()
      store.applyState('b1', state({ status: BrowserSessionStatus.SUSPENDED }))
      store.applyState('b1', state({ status: BrowserSessionStatus.READY }))
      store.dismissRestartNotice('b1')
      store.applyState('b1', state({ status: BrowserSessionStatus.READY, activePageId: 'p2' }))
      expect(store.restartNotice('b1')).toBe(false)
    })

    // Nothing came back, so nothing restarted.
    it('stays down when the browser turns out to be unavailable', () => {
      const store = createBrowserStore()
      store.applyState('b1', state({ status: BrowserSessionStatus.SUSPENDED }))
      store.applyState('b1', state({ status: BrowserSessionStatus.UNAVAILABLE }))
      store.applyState('b1', state({ status: BrowserSessionStatus.READY }))
      expect(store.restartNotice('b1')).toBe(false)
    })

    // UNSPECIFIED states nothing, so it neither raises the notice nor
    // forgets the suspension that a READY then ends.
    it('keeps a pending restart across a state that states no status', () => {
      const store = createBrowserStore()
      store.applyState('b1', state({ status: BrowserSessionStatus.SUSPENDED }))
      store.applyState('b1', state({ status: BrowserSessionStatus.UNSPECIFIED }))
      expect(store.restartNotice('b1')).toBe(false)
      store.applyState('b1', state({ status: BrowserSessionStatus.READY }))
      expect(store.restartNotice('b1')).toBe(true)
    })

    it('raises for one tab only', () => {
      const store = createBrowserStore()
      store.applyState('b1', state({ status: BrowserSessionStatus.SUSPENDED }))
      store.applyState('b2', state({ tabId: 'b2', status: BrowserSessionStatus.READY }))
      store.applyState('b1', state({ status: BrowserSessionStatus.READY }))
      expect(store.restartNotice('b1')).toBe(true)
      expect(store.restartNotice('b2')).toBe(false)
    })

    // A tab id that comes back after a drop is a new tab, and it did not
    // restart.
    it('forgets a pending restart and a raised notice when the tab is dropped', () => {
      const store = createBrowserStore()
      store.applyState('b1', state({ status: BrowserSessionStatus.SUSPENDED }))
      store.applyState('b2', state({ tabId: 'b2', status: BrowserSessionStatus.SUSPENDED }))
      store.applyState('b2', state({ tabId: 'b2', status: BrowserSessionStatus.READY }))
      expect(store.restartNotice('b2')).toBe(true)
      store.dropTabs(['b1', 'b2'])
      expect(store.restartNotice('b2')).toBe(false)
      store.applyState('b1', state({ status: BrowserSessionStatus.READY }))
      expect(store.restartNotice('b1')).toBe(false)
    })

    it('ignores a dismissal for a tab that it never held', () => {
      const store = createBrowserStore()
      expect(() => store.dismissRestartNotice('never-seen')).not.toThrow()
      expect(store.restartNotice('never-seen')).toBe(false)
    })
  })

  it('forgets a dropped tab, and a subscribed reader sees it gone', () => {
    const store = createBrowserStore()
    store.applyState('b1', state())
    store.applyState('b2', state({ tabId: 'b2' }))
    const titles: string[] = []
    const dispose = createRoot((d) => {
      createEffect(() => titles.push(store.activePageTitle('b1')))
      return d
    })
    expect(titles).toEqual(['Home'])
    store.dropTabs(['b1'])
    expect(titles).toEqual(['Home', ''])
    expect(store.state('b1')).toBeUndefined()
    expect(store.state('b2')).toBeDefined()
    dispose()
  })

  // The sweep reports every retired tab, and most of them are agents or
  // terminals that this store never held.
  it('ignores a dropped tab that it never held, and keeps the others', () => {
    const store = createBrowserStore()
    store.applyState('b1', state())
    expect(() => store.dropTabs(['agent-1', 'terminal-1'])).not.toThrow()
    expect(() => store.dropTabs([])).not.toThrow()
    expect(store.activePageTitle('b1')).toBe('Home')
  })

  it('forgets every tab on a reset', () => {
    const store = createBrowserStore()
    store.applyState('b1', state())
    store.applyState('b2', state({ tabId: 'b2' }))
    store.applyFrame('b2', browserFrameInfo(create(BrowserFrameSchema, { seq: 1n })))
    store.leaseConnection('b2').set('open')
    store.reset()
    expect(store.state('b1')).toBeUndefined()
    expect(store.state('b2')).toBeUndefined()
    expect(store.frame('b2')).toBeUndefined()
    expect(store.connection('b2')).toBe('idle')
  })
})

describe('browserStore', () => {
  // The tabs belong to the account. The subscription is made when the module
  // loads, and the test setup clears every listener before each test, so a
  // fresh module graph is the only way to see it fire.
  it('forgets every tab when the storage account changes', async () => {
    vi.resetModules()
    const storage = await import('~/lib/browserStorage')
    const { browserStore } = await import('./browser.store')
    browserStore.applyState('b1', state())
    expect(browserStore.activePageTitle('b1')).toBe('Home')
    storage.setStorageAccountForTests('another-account')
    expect(browserStore.state('b1')).toBeUndefined()
    expect(browserStore.activePageTitle('b1')).toBe('')
  })
})
