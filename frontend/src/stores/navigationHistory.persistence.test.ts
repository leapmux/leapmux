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

  it('keeps the selected side chat, and drops an incomplete one', () => {
    setStorageAccountForTests('user-a')
    const entry = (visitId: string, chat: unknown) => ({
      visitId,
      target: { kind: 'tab', tabType: TabType.SIDE_CHATS, tabId: 'chats-1', workspaceHintId: 'ws-1' },
      subLocation: { kind: 'side-chats', chat },
      recordedAt: 1,
    })
    const sanitized = sanitizePersistedNavigationHistory({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 1,
      entries: [
        entry('v-1', { workerId: 'w-1', chatId: 'chat-1', question: 'secret' }),
        entry('v-2', { workerId: 'w-1' }),
      ],
    }, 'bt-1')
    expect(sanitized!.entries.map(item => item.subLocation)).toEqual([
      { kind: 'side-chats', chat: { workerId: 'w-1', chatId: 'chat-1' } },
      { kind: 'side-chats' },
    ])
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

    // Switch back to Account A: clearNavigationHistoryStorage removes KEY_NAV_HISTORY for the active account.
    setStorageAccountForTests('user-a')
    expect(loadNavigationHistory('bt-1')).not.toBeNull()
    clearNavigationHistoryStorage()
    expect(loadNavigationHistory('bt-1')).toBeNull()

    // Re-save under Account A and delete account data: KEY_NAV_HISTORY is purged.
    saveNavigationHistory(store.exportPersisted('bt-1'))
    expect(loadNavigationHistory('bt-1')).not.toBeNull()
    await deleteAccountData(storageAccountId()!)
    setStorageAccountForTests('user-a')
    expect(loadNavigationHistory('bt-1')).toBeNull()
  })

  it('preserves inner pane viewerPosition offsets across export, save, load, and hydrate', () => {
    setStorageAccountForTests('user-a')
    const viewerPosition = {
      outer: { top: 10, left: 0 },
      rendered: { top: 240, left: 12 },
      source: { top: 480, left: 4 },
      hex: { top: 64, left: 0 },
      preview: { top: 120, left: 8 },
      table: { top: 300, left: 16 },
    }
    const store = createNavigationHistoryStore()
    store.arrive({
      target: { kind: 'tab', tabType: TabType.FILE, tabId: 'f-panes', workspaceHintId: 'ws-1' },
      subLocation: {
        kind: 'file',
        filePath: 'docs/spec.md',
        viewerPosition,
      },
      cause: 'visit',
    })

    const exported = store.exportPersisted('bt-panes')
    expect(exported.entries[0]?.subLocation).toEqual({
      kind: 'file',
      filePath: 'docs/spec.md',
      viewerPosition,
    })

    saveNavigationHistory(exported)
    const loaded = loadNavigationHistory('bt-panes')
    expect(loaded).not.toBeNull()
    expect(loaded!.entries[0]?.subLocation).toEqual({
      kind: 'file',
      filePath: 'docs/spec.md',
      viewerPosition,
    })

    const hydrated = createNavigationHistoryStore()
    expect(hydrated.hydratePersisted(loaded!, 'bt-panes')).toBe(true)
    expect(hydrated.currentEntry()?.subLocation).toEqual({
      kind: 'file',
      filePath: 'docs/spec.md',
      viewerPosition,
    })

    // Partial inner panes keep only defined roles without injecting absent ones.
    const partialStore = createNavigationHistoryStore()
    partialStore.arrive({
      target: { kind: 'tab', tabType: TabType.FILE, tabId: 'f-partial', workspaceHintId: 'ws-1' },
      subLocation: {
        kind: 'file',
        filePath: 'README.md',
        viewerPosition: { outer: { top: 0, left: 0 }, rendered: { top: 88, left: 0 } },
      },
      cause: 'visit',
    })
    const partialExported = partialStore.exportPersisted('bt-partial')
    expect(partialExported.entries[0]?.subLocation).toEqual({
      kind: 'file',
      filePath: 'README.md',
      viewerPosition: { outer: { top: 0, left: 0 }, rendered: { top: 88, left: 0 } },
    })
  })

  it('keeps committedIndex on the target entry when multiple invalid or duplicate entries precede it', () => {
    const makeRawEntry = (visitId: string, tabId: string) => ({
      visitId,
      recordedAt: 1000,
      target: { kind: 'tab', tabType: TabType.AGENT, tabId, workspaceHintId: 'ws-1' },
    })

    const afterInvalid = sanitizePersistedNavigationHistory({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 3,
      entries: [
        null,
        { visitId: '' },
        { visitId: 'bad-target', target: { kind: 'invalid' } },
        makeRawEntry('v-3', 'good-3'),
        makeRawEntry('v-4', 'good-4'),
      ],
    }, 'bt-1')

    expect(afterInvalid).not.toBeNull()
    expect(afterInvalid!.entries.map(e => e.visitId)).toEqual(['v-3', 'v-4'])
    expect(afterInvalid!.committedIndex).toBe(0)

    const afterDuplicates = sanitizePersistedNavigationHistory({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 3,
      entries: [
        makeRawEntry('v-0', 'good-0'),
        makeRawEntry('v-0', 'dup-1'),
        makeRawEntry('v-0', 'dup-2'),
        makeRawEntry('v-3', 'good-3'),
        makeRawEntry('v-4', 'good-4'),
      ],
    }, 'bt-1')

    expect(afterDuplicates).not.toBeNull()
    expect(afterDuplicates!.entries.map(e => e.visitId)).toEqual(['v-0', 'v-3', 'v-4'])
    expect(afterDuplicates!.committedIndex).toBe(1)

    const invalidAtCommitted = sanitizePersistedNavigationHistory({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 1,
      entries: [
        makeRawEntry('v-0', 'good-0'),
        { visitId: 'bad-1', target: { kind: 'invalid' } },
        makeRawEntry('v-2', 'good-2'),
      ],
    }, 'bt-1')

    expect(invalidAtCommitted).not.toBeNull()
    expect(invalidAtCommitted!.entries.map(e => e.visitId)).toEqual(['v-0', 'v-2'])
    expect(invalidAtCommitted!.committedIndex).toBe(0)
  })

  it('omits filePath when stripping its query string leaves an empty string', () => {
    const sanitized = sanitizePersistedNavigationHistory({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 0,
      entries: [
        {
          visitId: 'v-1',
          recordedAt: 1000,
          target: { kind: 'tab', tabType: TabType.FILE, tabId: 'f-1', workspaceHintId: 'ws-1' },
          subLocation: {
            kind: 'file',
            filePath: '?token=secret',
            lineRange: { startLine: 1, endLine: 2 },
          },
        },
      ],
    }, 'bt-1')

    expect(sanitized).not.toBeNull()
    expect(sanitized!.entries[0]?.subLocation).toEqual({
      kind: 'file',
      lineRange: { startLine: 1, endLine: 2 },
    })
  })
})
