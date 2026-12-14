import { beforeEach, describe, expect, it } from 'vitest'
import {
  accountStorageKey,
  deliverStorageChangeForTests,
  flushStorageWrites,
  KEY_EXPANDED_WORKSPACES,
  localStorageGet,
  localStorageSet,
  PREFIX_TAB_TREE,
  resetBrowserStorageForTests,
  setStorageAccountForTests,
  storedKeyFor,
} from '~/lib/browserStorage'
import { readKvRow } from '~/lib/browserStorageDb'
import {
  hydrateTestStorageAccount,
  rehydrateTestStorageAccount,
  useTestStorage,
} from '~/test-support/persistentStorage'
import {
  evictWorkspaceTreeCollapse,
  isWorkspaceTreeRowCollapsed,
  resetWorkspaceTreeCollapseForTests,
  setWorkspaceTreeRowsCollapsed,
  toggleWorkspaceTreeRowCollapsed,
  workspaceTreeCollapsed,
} from './workspaceTabTreeCollapse'

beforeEach(() => {
  resetBrowserStorageForTests()
  setStorageAccountForTests('u-1')
  resetWorkspaceTreeCollapseForTests()
})

describe('workspaceTabTreeCollapse', () => {
  it('toggles individual rows and isolates state per workspace', () => {
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(false)

    toggleWorkspaceTreeRowCollapsed('ws-a', 'place-1')
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(true)
    expect(isWorkspaceTreeRowCollapsed('ws-b', 'place-1')).toBe(false)
    expect(localStorageGet(`${PREFIX_TAB_TREE}ws-a`)).toEqual({ 'place-1': true })

    toggleWorkspaceTreeRowCollapsed('ws-a', 'place-1')
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(false)
    expect(localStorageGet(`${PREFIX_TAB_TREE}ws-a`)).toEqual({ 'place-1': false })
  })

  it('sets multiple rows at once and ignores empty or already-matching bulk updates', () => {
    setWorkspaceTreeRowsCollapsed('ws-a', [], true)
    expect(workspaceTreeCollapsed('ws-a')).toEqual({})

    setWorkspaceTreeRowsCollapsed('ws-a', ['p1', 'p2'], true)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'p1')).toBe(true)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'p2')).toBe(true)

    const snapshot = workspaceTreeCollapsed('ws-a')
    setWorkspaceTreeRowsCollapsed('ws-a', ['p1', 'p2'], true)
    expect(workspaceTreeCollapsed('ws-a')).toBe(snapshot)

    setWorkspaceTreeRowsCollapsed('ws-a', ['p1', 'p2'], false)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'p1')).toBe(false)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'p2')).toBe(false)
  })

  it('restores persisted collapse state from IndexedDB and evicts on workspace deletion', () => {
    localStorageSet(`${PREFIX_TAB_TREE}ws-a`, { 'place-1': true, 'bad': 'ignored' })
    resetWorkspaceTreeCollapseForTests()

    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(true)
    expect(workspaceTreeCollapsed('ws-a')).toEqual({ 'place-1': true })

    evictWorkspaceTreeCollapse('ws-a')
    expect(localStorageGet(`${PREFIX_TAB_TREE}ws-a`)).toBeUndefined()
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(false)
  })

  it('isolates collapse state per account and re-reads reactively on account switch', () => {
    setStorageAccountForTests('u-2')
    localStorageSet(`${PREFIX_TAB_TREE}ws-shared`, { 'place-b': true })
    setStorageAccountForTests('u-1')
    localStorageSet(`${PREFIX_TAB_TREE}ws-shared`, { 'place-a': true })
    resetWorkspaceTreeCollapseForTests()

    expect(isWorkspaceTreeRowCollapsed('ws-shared', 'place-a')).toBe(true)
    expect(isWorkspaceTreeRowCollapsed('ws-shared', 'place-b')).toBe(false)

    setStorageAccountForTests('u-2')
    expect(isWorkspaceTreeRowCollapsed('ws-shared', 'place-a')).toBe(false)
    expect(isWorkspaceTreeRowCollapsed('ws-shared', 'place-b')).toBe(true)

    setStorageAccountForTests('u-3')
    expect(isWorkspaceTreeRowCollapsed('ws-shared', 'place-a')).toBe(false)
    expect(isWorkspaceTreeRowCollapsed('ws-shared', 'place-b')).toBe(false)
  })

  it('re-reads tracked workspace collapse maps on matching or full peer notifications and ignores unrelated keys', () => {
    toggleWorkspaceTreeRowCollapsed('ws-a', 'place-1')
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-2')).toBe(false)

    // Unrelated key broadcast leaves existing snapshot identity untouched.
    const before = workspaceTreeCollapsed('ws-a')
    deliverStorageChangeForTests(new Set([
      storedKeyFor(KEY_EXPANDED_WORKSPACES)!,
    ]))
    expect(workspaceTreeCollapsed('ws-a')).toBe(before)

    localStorageSet(`${PREFIX_TAB_TREE}ws-a`, { 'place-1': true, 'place-2': true })
    const key = storedKeyFor(`${PREFIX_TAB_TREE}ws-a`)!
    deliverStorageChangeForTests(new Set([key]))

    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-2')).toBe(true)

    localStorageSet(`${PREFIX_TAB_TREE}ws-a`, { 'place-1': false })
    deliverStorageChangeForTests(null)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(false)
  })

  describe('IndexedDB persistence', () => {
    useTestStorage()

    it('persists workspace tab-tree collapse maps under the account key in IndexedDB', async () => {
      const account = await hydrateTestStorageAccount('u-idb', resetWorkspaceTreeCollapseForTests)

      toggleWorkspaceTreeRowCollapsed('ws-1', 'place-branch')
      await flushStorageWrites()

      const row = await readKvRow(accountStorageKey(account, `${PREFIX_TAB_TREE}ws-1`))
      expect(row?.v).toEqual({ 'place-branch': true })

      await rehydrateTestStorageAccount(account, resetWorkspaceTreeCollapseForTests)

      expect(isWorkspaceTreeRowCollapsed('ws-1', 'place-branch')).toBe(true)
    })
  })
})
