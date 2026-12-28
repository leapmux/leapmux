import { describe, expect, it, vi } from 'vitest'
import * as storage from '~/lib/browserStorage'
import {
  accountStorageKey,
  deleteAccountData,
  deliverStorageChangeForTests,
  localStorageLoad,
  PREFIX_COMPOSER_SCHEDULE_DRAFT,
  PREFIX_EDITOR_DRAFT,
  setStorageAccountForTests,
} from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'
import { clearDraft, getCachedDraft, invalidateDraftCache, loadDraft, saveDraft } from './draftPersistence'

// Drafts are on the ASYNCHRONOUS storage tier -- they are arbitrary user prose,
// so the family is unbounded and is deliberately not mirrored in memory. These
// round-trips therefore need a database to round-trip through.
useTestStorage()

const AGENT = 'agent-draft-1'

describe('draftPersistence', () => {
  it('returns empty content and cursor=-1 when no draft is stored', async () => {
    expect(await loadDraft(AGENT)).toEqual({ content: '', cursor: -1 })
  })

  it('round-trips content and cursor through saveDraft / loadDraft', async () => {
    saveDraft(AGENT, 'some draft text', 7)
    expect(await loadDraft(AGENT)).toEqual({ content: 'some draft text', cursor: 7 })
  })

  it('persists drafts under a per-agent key', async () => {
    saveDraft('agent-a', 'a-content', 1)
    saveDraft('agent-b', 'b-content', 2)
    expect((await loadDraft('agent-a')).content).toBe('a-content')
    expect((await loadDraft('agent-b')).content).toBe('b-content')
    // Through the gateway rather than by poking the store: the draft lives in
    // IndexedDB under a composed key, and naming that layout here is what goes
    // stale the moment it changes.
    expect(await localStorageLoad(`${PREFIX_EDITOR_DRAFT}agent-a`)).toBeDefined()
    expect(await localStorageLoad(`${PREFIX_EDITOR_DRAFT}agent-b`)).toBeDefined()
  })

  it('saving an empty string removes the stored draft', async () => {
    saveDraft(AGENT, 'something', 3)
    expect((await loadDraft(AGENT)).content).toBe('something')

    saveDraft(AGENT, '', -1)
    expect(await loadDraft(AGENT)).toEqual({ content: '', cursor: -1 })
    expect(await localStorageLoad(`${PREFIX_EDITOR_DRAFT}${AGENT}`)).toBeUndefined()
  })

  it('persists metadata even when the draft text is empty', async () => {
    const name = `${PREFIX_COMPOSER_SCHEDULE_DRAFT}${AGENT}` as const
    saveDraft(AGENT, '', -1, [
      { name, value: '' },
    ])
    expect(await localStorageLoad(name)).toBe('')
    expect(await localStorageLoad(`${PREFIX_EDITOR_DRAFT}${AGENT}`)).toBeUndefined()
  })

  it('removes any persisted draft through clearDraft', async () => {
    saveDraft(AGENT, 'persisted text', 5)
    clearDraft(AGENT)
    expect(await loadDraft(AGENT)).toEqual({ content: '', cursor: -1 })
  })

  it('isolates drafts between agents on clear', async () => {
    saveDraft('agent-a', 'a-content', 1)
    saveDraft('agent-b', 'b-content', 2)
    clearDraft('agent-a')
    expect((await loadDraft('agent-a')).content).toBe('')
    expect((await loadDraft('agent-b')).content).toBe('b-content')
  })

  it('serves cached drafts synchronously and evicts LRU past 32 entries and 2 MiB total text', () => {
    for (let i = 0; i < 33; i++)
      saveDraft(`agent-${i}`, `draft-${i}`, i)

    expect(getCachedDraft('agent-0')).toBeUndefined()
    expect(getCachedDraft('agent-1')).toEqual({ content: 'draft-1', cursor: 1 })
    expect(getCachedDraft('agent-32')).toEqual({ content: 'draft-32', cursor: 32 })

    // Accessing agent-1 refreshes its recency ahead of agent-2.
    saveDraft('agent-33', 'draft-33', 33)
    expect(getCachedDraft('agent-1')).toEqual({ content: 'draft-1', cursor: 1 })
    expect(getCachedDraft('agent-2')).toBeUndefined()

    invalidateDraftCache()
    const chunk = 'a'.repeat(1_100_000)
    saveDraft('big-1', chunk, 1)
    expect(getCachedDraft('big-1')?.content.length).toBe(1_100_000)
    saveDraft('big-2', chunk, 2)
    expect(getCachedDraft('big-1')).toBeUndefined()
    expect(getCachedDraft('big-2')?.content.length).toBe(1_100_000)
  })

  it('fences in-flight loadDraft against account switches, edits, and invalidations', async () => {
    const read1 = deferred<{ content: string, cursor: number } | undefined>()
    const spy = vi.spyOn(storage, 'localStorageLoad').mockReturnValueOnce(read1.promise)
    try {
      const pending1 = loadDraft('raced-edit')
      saveDraft('raced-edit', 'newer local text', 4)
      read1.resolve({ content: 'stale disk text', cursor: 1 })
      await pending1
      expect(getCachedDraft('raced-edit')).toEqual({ content: 'newer local text', cursor: 4 })

      const read2 = deferred<{ content: string, cursor: number } | undefined>()
      spy.mockReturnValueOnce(read2.promise)
      const pending2 = loadDraft('raced-account')
      setStorageAccountForTests('other-draft-account')
      read2.resolve({ content: 'prior account text', cursor: 2 })
      await pending2
      expect(getCachedDraft('raced-account')).toBeUndefined()

      setStorageAccountForTests(TEST_USER_ID)
      const read3 = deferred<{ content: string, cursor: number } | undefined>()
      spy.mockReturnValueOnce(read3.promise)
      const pending3 = loadDraft('raced-invalidated')
      invalidateDraftCache('raced-invalidated')
      read3.resolve({ content: 'stale invalidated text', cursor: 3 })
      await pending3
      expect(getCachedDraft('raced-invalidated')).toBeUndefined()
    }
    finally {
      spy.mockRestore()
    }
  })

  it('skips LRU updates on refused writes and clears on BroadcastChannel, storage wipe, account switch, and deleteAccountData', async () => {
    saveDraft('agent-x', 'live text', 5)
    expect(getCachedDraft('agent-x')).toEqual({ content: 'live text', cursor: 5 })

    // Cross-tab BroadcastChannel invalidation evicts the single key.
    const sender = new BroadcastChannel('leapmux:browser-storage')
    try {
      sender.postMessage({
        from: 'peer-tab-draft-cache',
        changes: [{ k: accountStorageKey(TEST_ACCOUNT, `${PREFIX_EDITOR_DRAFT}agent-x`), invalidate: true }],
      })
      await vi.waitFor(() => expect(getCachedDraft('agent-x')).toBeUndefined())
    }
    finally {
      sender.close()
    }

    // Whole-store change (null) wipes cache.
    saveDraft('agent-y', 'other text', 2)
    expect(getCachedDraft('agent-y')).toBeDefined()
    deliverStorageChangeForTests(null)
    expect(getCachedDraft('agent-y')).toBeUndefined()

    // Account switch wipes cache.
    saveDraft('agent-z', 'account text', 1)
    setStorageAccountForTests('second-draft-account')
    expect(getCachedDraft('agent-z')).toBeUndefined()

    // deleteAccountData wipes cache and subsequent refused saveDraft does not repopulate LRU.
    setStorageAccountForTests(TEST_USER_ID)
    saveDraft('agent-del', 'before delete', 1)
    expect(getCachedDraft('agent-del')).toBeDefined()
    await deleteAccountData(TEST_ACCOUNT)
    expect(getCachedDraft('agent-del')).toBeUndefined()
    saveDraft('agent-del', 'after delete refused', 2)
    expect(getCachedDraft('agent-del')).toBeUndefined()
  })
})
