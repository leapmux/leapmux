import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  deleteAccountData,
  KEY_NAV_HISTORY,
  resetStorageAccountForTests,
  sessionStorageClearForTests,
  sessionStorageSet,
  setStorageAccountForTests,
  storageAccountId,
} from '~/lib/browserStorage'
import {
  clearNavigationHistoryStorage,
  loadNavigationHistory,
  sanitizePersistedNavigationHistory,
  saveNavigationHistory,
} from './navigationHistory.persistence'
import { createNavigationHistoryStore } from './navigationHistory.store'
import { MAX_PERSISTED_HISTORY_ENTRIES } from './navigationHistory.types'

describe('navigationHistory.persistence', () => {
  beforeEach(() => {
    sessionStorageClearForTests()
    resetStorageAccountForTests()
  })

  afterEach(() => {
    sessionStorageClearForTests()
    resetStorageAccountForTests()
  })

  it('serializes semantic anchors with decimal seq, enforces 50-entry cap, and isolates browserTabId', () => {
    setStorageAccountForTests('user-a')
    const store = createNavigationHistoryStore()
    for (let i = 0; i < 70; i++) {
      store.arrive({
        target: { kind: 'tab', tabType: TabType.AGENT, tabId: `a-${i}`, workspaceHintId: 'ws-1' },
        subLocation: { kind: 'chat', position: { kind: 'anchor', seq: String(1000 + i), offsetWithinRow: 12 } },
        cause: 'visit',
      })
    }
    store.arrive({
      target: { kind: 'tab', tabType: TabType.FILE, tabId: 'f-1', workspaceHintId: 'ws-1' },
      subLocation: { kind: 'file', filePath: 'src/auth.ts', lineRange: { startLine: 40, endLine: 45 } },
      cause: 'visit',
    })

    const exported = store.exportPersisted('tab-browser-1')
    expect(exported.entries.length).toBeLessThanOrEqual(MAX_PERSISTED_HISTORY_ENTRIES)
    saveNavigationHistory(exported)

    // Matching browserTabId restores cleanly.
    const loaded = loadNavigationHistory('tab-browser-1')
    expect(loaded).not.toBeNull()
    expect(loaded!.entries.length).toBeLessThanOrEqual(MAX_PERSISTED_HISTORY_ENTRIES)
    expect(loaded!.entries.at(-1)?.subLocation).toEqual({
      kind: 'file',
      filePath: 'src/auth.ts',
      lineRange: { startLine: 40, endLine: 45 },
    })
    expect(loaded!.entries.at(-2)?.subLocation).toEqual({
      kind: 'chat',
      position: { kind: 'anchor', seq: '1069', offsetWithinRow: 12 },
    })

    // Mismatched browserTabId returns null.
    expect(loadNavigationHistory('tab-browser-2')).toBeNull()
  })

  it('strips unknown secret fields and rejects corrupt payloads', () => {
    setStorageAccountForTests('user-a')
    const sanitized = sanitizePersistedNavigationHistory({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 0,
      secretToken: 'leaked-token',
      entries: [
        {
          visitId: 'v-1',
          target: { kind: 'tab', tabType: TabType.AGENT, tabId: 'a-1', workspaceHintId: 'ws-1', promptText: 'secret' },
          subLocation: { kind: 'chat', position: { kind: 'anchor', seq: '42', offsetWithinRow: 4, text: 'secret' } },
          recordedAt: 1234,
          extra: 'ignored',
        },
      ],
    }, 'bt-1')

    expect(sanitized).not.toBeNull()
    expect(JSON.stringify(sanitized)).not.toContain('secret')
    expect(JSON.stringify(sanitized)).not.toContain('leaked-token')
    expect(sanitizePersistedNavigationHistory({ version: 2, browserTabId: 'bt-1', committedIndex: 0, entries: [] }, 'bt-1')).toBeNull()

    sessionStorageSet(KEY_NAV_HISTORY, '{not-json')
    expect(loadNavigationHistory('bt-1')).toBeNull()
  })

  it('guards missing storage account, isolates accounts, and cleans up on clear and deleteAccountData', async () => {
    // No active storage account: returns null / no-op without throwing.
    expect(loadNavigationHistory('bt-1')).toBeNull()
    expect(() => saveNavigationHistory({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: -1,
      entries: [],
    })).not.toThrow()
    expect(() => clearNavigationHistoryStorage()).not.toThrow()

    // Save under Account A.
    setStorageAccountForTests('user-a')
    const store = createNavigationHistoryStore()
    store.arrive({ target: { kind: 'workspace', workspaceId: 'ws-a' }, cause: 'visit' })
    saveNavigationHistory(store.exportPersisted('bt-1'))
    expect(loadNavigationHistory('bt-1')).not.toBeNull()

    // Switch to Account B: sees null.
    setStorageAccountForTests('user-b')
    expect(loadNavigationHistory('bt-1')).toBeNull()

    // Switch back to Account A and delete account data: KEY_NAV_HISTORY is purged.
    setStorageAccountForTests('user-a')
    expect(loadNavigationHistory('bt-1')).not.toBeNull()
    await deleteAccountData(storageAccountId()!)
    setStorageAccountForTests('user-a')
    expect(loadNavigationHistory('bt-1')).toBeNull()
  })
})
