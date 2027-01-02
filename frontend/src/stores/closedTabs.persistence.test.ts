import type { ClosedTabItem } from './closedTabs.store'
import { createRoot } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import * as storage from '~/lib/browserStorage'
import * as storageDb from '~/lib/browserStorageDb'
import {
  createClosedTabsPersistence,
  deserializeClosedTabs,
  serializeClosedTabs,
} from './closedTabs.persistence'
import { createClosedTabStore, MAX_CLOSED_TABS_PER_WORKSPACE } from './closedTabs.store'
import { createDraftTabStore } from './draftTabs.store'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function makeAllVariantItems(workspaceId: string): ClosedTabItem[] {
  const drafts = createDraftTabStore()
  const draft = drafts.openDraft({ workspaceId, tileId: 'tile-1', mode: 'agent' })
  drafts.edit(draft.id, { prompt: 'Persisted draft prompt' })
  const draftSnapshot = structuredClone(unwrap(drafts.get(draft.id)!))

  return [
    { kind: 'draft', label: 'Persisted draft prompt', draft: draftSnapshot },
    {
      kind: 'agent',
      originalTabId: 'a-1',
      label: 'Claude',
      workerId: 'w-1',
      workingDir: '/repo',
      agentProvider: AgentProvider.CLAUDE_CODE,
      title: 'Claude',
      resumeSessionId: 'sess-1',
      options: { model: 'claude-opus-4-6' },
      additionalDirs: ['/extra'],
      roleId: 'on-call',
      withoutWorkspaceMemory: true,
      scratch: true,
      parentTabId: 'p-1',
      tileId: 'tile-1',
    },
    {
      kind: 'subagent',
      originalTabId: 'sub-1',
      label: 'Explorer',
      childAgentId: 'sub-1',
      parentAgentId: 'a-1',
      rootAgentId: 'a-1',
      title: 'Explorer',
    },
    {
      kind: 'terminal',
      originalTabId: 't-1',
      label: 'Shell',
      workerId: 'w-1',
      workingDir: '/repo',
      shell: '/bin/zsh',
      shellStartDir: '/repo/app',
      title: 'Shell',
      tileId: 'tile-2',
    },
    {
      kind: 'browser',
      originalTabId: 'b-1',
      label: 'example.com',
      workerId: 'w-1',
      workingDir: '/repo',
      url: 'https://example.com',
      networkWorkerId: 'w-2',
      tileId: 'tile-1',
    },
    {
      kind: 'computer',
      originalTabId: 'c-1',
      label: 'Computer',
      workerId: 'w-1',
      mode: ComputerSessionMode.VIRTUAL,
      displayId: 'display-2',
      parentTabId: 'p-1',
      tileId: 'tile-1',
    },
    {
      kind: 'file',
      originalTabId: 'f-1',
      label: 'README.md',
      workerId: 'w-1',
      workingDir: '/repo',
      filePath: '/repo/README.md',
      fileViewMode: 'unified-diff',
      fileDiffBase: 'head-vs-working',
      displayMode: 'split',
      fileOpenSource: 'changed',
      fileBaseRef: 'refs/heads/release/1.4',
      tileId: 'tile-1',
    },
    {
      kind: 'image',
      originalTabId: 'i-1',
      label: 'shot.png',
      workerId: 'w-1',
      title: 'shot.png',
      imageAgentId: 'a-1',
      imageSeq: '9007199254740993',
      imageIndex: 1,
      tileId: 'tile-1',
    },
    {
      kind: 'artifactGroup',
      originalTabId: 'group-1',
      label: 'Checkout',
      workerId: 'w-1',
      groupId: 'group-id',
      parentTabId: 'p-1',
      tileId: 'tile-1',
    },
    {
      kind: 'artifact',
      originalTabId: 'art-1',
      label: 'Plan',
      workerId: 'w-1',
      artifactId: 'art-id',
      revisionId: 'rev-id',
      artifactViewMode: 'source',
      tileId: 'tile-1',
    },
    {
      kind: 'artifacts',
      originalTabId: 'lib-1',
      label: 'Artifacts Library',
      workerId: 'w-1',
      workingDir: '/repo',
      tileId: 'tile-1',
    },
    {
      kind: 'sideChats',
      originalTabId: 'side-chats-1',
      label: 'Side Chats',
      workerId: 'w-1',
      workingDir: '/repo',
      tileId: 'tile-1',
    },
    {
      kind: 'usage',
      originalTabId: 'usage-1',
      label: 'Usage',
      workerId: 'w-1',
      workingDir: '/repo',
      tileId: 'tile-1',
    },
  ]
}

describe('closedTabs.persistence', () => {
  beforeEach(async () => {
    vi.useFakeTimers()
    await storage.resetBrowserStorageForTests()
    storage.setStorageAccountForTests('user-a')
  })

  afterEach(async () => {
    vi.restoreAllMocks()
    vi.useRealTimers()
    await storage.resetBrowserStorageForTests()
  })

  it('round-trips every ClosedTabItem variant across multiple workspaces', () => {
    const store = createClosedTabStore()
    const ws1Items = makeAllVariantItems('ws-1')
    store.push({
      id: 'entry-ws1',
      workspaceId: 'ws-1',
      closedAt: 1797240000000,
      label: '9 tabs',
      items: ws1Items,
    })
    store.push({
      id: 'entry-ws2',
      workspaceId: 'ws-2',
      closedAt: 1797240001000,
      label: 'Second shell',
      items: [
        {
          kind: 'terminal',
          originalTabId: 't-2',
          label: 'Second shell',
          workerId: 'w-2',
          workingDir: '/other',
          shell: '/bin/bash',
          shellStartDir: '/other',
          title: 'Second shell',
        },
      ],
    })

    const serialized = serializeClosedTabs(store)
    const restored = deserializeClosedTabs(serialized)

    expect(Object.keys(restored).sort()).toEqual(['ws-1', 'ws-2'])
    expect(restored['ws-1']).toHaveLength(1)
    expect(restored['ws-1']![0]!.items).toHaveLength(ws1Items.length)
    const restoredDraft = restored['ws-1']![0]!.items[0]!
    expect(restoredDraft.kind).toBe('draft')
    if (restoredDraft.kind === 'draft')
      expect(restoredDraft.draft.forms.agent.prompt).toBe('Persisted draft prompt')
    expect(restored['ws-1']![0]!.items.slice(1)).toEqual(ws1Items.slice(1))
    expect(restored['ws-2']![0]!.id).toBe('entry-ws2')
  })

  it.each([undefined, '', 7])('restores a file without a base branch when the stored one is %j', (fileBaseRef) => {
    const restored = deserializeClosedTabs({
      byWorkspace: {
        'ws-1': [{
          id: 'e-1',
          workspaceId: 'ws-1',
          closedAt: 1,
          label: 'a.ts',
          items: [{ kind: 'file', originalTabId: 'f-1', label: 'a.ts', workerId: 'w-1', workingDir: '/repo', filePath: '/repo/a.ts', fileBaseRef }],
        }],
      },
    })
    expect(restored['ws-1']![0]!.items).toStrictEqual([
      { kind: 'file', originalTabId: 'f-1', label: 'a.ts', workerId: 'w-1', workingDir: '/repo', filePath: '/repo/a.ts' },
    ])
  })

  it.each([undefined, ComputerSessionMode.UNSPECIFIED, 99, 'virtual'])('restores a Computer tab without its mode when the stored mode is %j', (mode) => {
    const restored = deserializeClosedTabs({
      byWorkspace: {
        'ws-1': [{
          id: 'e-1',
          workspaceId: 'ws-1',
          closedAt: 1,
          label: 'Computer',
          items: [
            { kind: 'computer', originalTabId: 'c-1', workerId: 'w-1', mode },
            { kind: 'computer', originalTabId: 'c-2', workerId: '', mode },
          ],
        }],
      },
    })
    expect(restored['ws-1']![0]!.items).toStrictEqual([
      { kind: 'computer', originalTabId: 'c-1', label: 'Computer', workerId: 'w-1' },
    ])
  })

  it('drops corrupt or invalid entries and trims arrays past 20 cleanly', () => {
    const overCapEntries = Array.from({ length: 25 }, (_, i) => ({
      id: `e-${i}`,
      workspaceId: 'ws-cap',
      closedAt: i,
      label: `Shell ${i}`,
      items: [
        {
          kind: 'terminal',
          originalTabId: `t-${i}`,
          label: `Shell ${i}`,
          workerId: 'w-1',
          workingDir: '/repo',
          shell: '/bin/zsh',
          shellStartDir: '/repo',
          title: `Shell ${i}`,
        },
      ],
    }))

    const restored = deserializeClosedTabs({
      byWorkspace: {
        '': [
          {
            id: 'empty-ws',
            workspaceId: '',
            closedAt: 1,
            label: 'Bad',
            items: [
              {
                kind: 'terminal',
                originalTabId: 't',
                label: 'Bad',
                workerId: 'w',
                workingDir: '',
                shell: '',
                shellStartDir: '',
                title: '',
              },
            ],
          },
        ],
        'ws-bad': [
          null,
          {
            id: '',
            workspaceId: 'ws-bad',
            closedAt: 1,
            label: 'No id',
            items: [],
          },
          {
            id: 'bad-items',
            workspaceId: 'ws-bad',
            closedAt: 1,
            label: 'Mixed',
            items: [
              {
                kind: 'image',
                originalTabId: 'i1',
                label: 'Zero',
                workerId: 'w',
                title: '',
                imageAgentId: 'a',
                imageSeq: '0',
                imageIndex: 0,
              },
              {
                kind: 'image',
                originalTabId: 'i2',
                label: 'Neg',
                workerId: 'w',
                title: '',
                imageAgentId: 'a',
                imageSeq: '-1',
                imageIndex: 0,
              },
              {
                kind: 'image',
                originalTabId: 'i3',
                label: 'Overflow',
                workerId: 'w',
                title: '',
                imageAgentId: 'a',
                imageSeq: '9223372036854775808',
                imageIndex: 0,
              },
              {
                kind: 'image',
                originalTabId: 'i4',
                label: 'NegIdx',
                workerId: 'w',
                title: '',
                imageAgentId: 'a',
                imageSeq: '5',
                imageIndex: -1,
              },
              {
                kind: 'image',
                originalTabId: 'i5',
                label: 'FloatIdx',
                workerId: 'w',
                title: '',
                imageAgentId: 'a',
                imageSeq: '5',
                imageIndex: 1.5,
              },
              {
                kind: 'file',
                originalTabId: 'f1',
                label: 'BadMode',
                workerId: 'w',
                workingDir: '',
                filePath: '/a',
                displayMode: 'bogus',
              },
              { kind: 'unknown', originalTabId: 'u1', label: 'Unknown' },
              {
                kind: 'terminal',
                originalTabId: 't-ok',
                label: 'Valid',
                workerId: 'w',
                workingDir: '/r',
                shell: '',
                shellStartDir: '',
                title: 'Valid',
              },
            ],
          },
        ],
        'ws-cap': overCapEntries,
      },
    })

    expect('' in restored).toBe(false)
    expect(restored['ws-bad']).toHaveLength(1)
    expect(restored['ws-bad']![0]!.items).toHaveLength(1)
    expect(restored['ws-bad']![0]!.items[0]!.kind).toBe('terminal')
    expect(restored['ws-cap']).toHaveLength(MAX_CLOSED_TABS_PER_WORKSPACE)
    expect(restored['ws-cap']![0]!.id).toBe('e-5')
  })

  it('merges hydrated entries behind in-flight closes, deduplicates by ID, and re-caps at 20', async () => {
    const loadGate = deferred<unknown>()
    vi.spyOn(storage, 'localStorageLoad').mockReturnValue(loadGate.promise as Promise<never>)

    const store = createClosedTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createClosedTabsPersistence(store, {
        onAccountEnd: () => () => {},
      })
    })

    // Close two tabs while localStorageLoad is pending.
    store.push({
      id: 'dup-id',
      workspaceId: 'ws-1',
      label: 'Newer version',
      items: [
        {
          kind: 'terminal',
          originalTabId: 't-new',
          label: 'Newer version',
          workerId: 'w1',
          workingDir: '/r',
          shell: '',
          shellStartDir: '',
          title: 'Newer version',
        },
      ],
    })
    store.push({
      id: 'in-flight-2',
      workspaceId: 'ws-1',
      label: 'Newest',
      items: [
        {
          kind: 'terminal',
          originalTabId: 't-new2',
          label: 'Newest',
          workerId: 'w1',
          workingDir: '/r',
          shell: '',
          shellStartDir: '',
          title: 'Newest',
        },
      ],
    })

    // Resolve persisted storage with 20 older entries plus a duplicate ID.
    const persistedEntries = [
      ...Array.from({ length: 19 }, (_, i) => ({
        id: `old-${i}`,
        workspaceId: 'ws-1',
        closedAt: i,
        label: `Old ${i}`,
        items: [
          {
            kind: 'terminal' as const,
            originalTabId: `to-${i}`,
            label: `Old ${i}`,
            workerId: 'w1',
            workingDir: '/r',
            shell: '',
            shellStartDir: '',
            title: `Old ${i}`,
          },
        ],
      })),
      {
        id: 'dup-id',
        workspaceId: 'ws-1',
        closedAt: 100,
        label: 'Stale persisted version',
        items: [
          {
            kind: 'terminal' as const,
            originalTabId: 'to-dup',
            label: 'Stale persisted version',
            workerId: 'w1',
            workingDir: '/r',
            shell: '',
            shellStartDir: '',
            title: 'Stale persisted version',
          },
        ],
      },
    ]
    loadGate.resolve({
      byWorkspace: { 'ws-1': persistedEntries },
    })
    await Promise.resolve()
    await Promise.resolve()

    const list = store.forWorkspace('ws-1')
    expect(list).toHaveLength(MAX_CLOSED_TABS_PER_WORKSPACE)
    expect(list[0]?.id).toBe('old-1')
    expect(list[18]?.id).toBe('dup-id')
    expect(list[18]?.label).toBe('Newer version')
    expect(list[19]?.id).toBe('in-flight-2')
    dispose()
  })

  it('writes a closed tab at once, because a reload can drop a write that starts with it', async () => {
    vi.spyOn(storage, 'localStorageLoad').mockResolvedValue(undefined as never)
    const storeSpy = vi.spyOn(storage, 'localStorageStore')
    const store = createClosedTabStore()
    const dispose = createRoot((d) => {
      createClosedTabsPersistence(store, { onAccountEnd: () => () => {} })
      return d
    })
    await vi.advanceTimersByTimeAsync(0)
    const close = (id: string) => store.push({
      id,
      workspaceId: 'ws-1',
      label: id,
      items: [{ kind: 'terminal', originalTabId: id, label: id, workerId: 'w1', workingDir: '/a', shell: '', shellStartDir: '', title: id }],
    })
    close('first')
    close('second')
    await vi.advanceTimersByTimeAsync(1)
    // Tabs that close together need one write.
    expect(storeSpy).toHaveBeenCalledOnce()
    expect(storeSpy).toHaveBeenCalledWith(storage.KEY_CLOSED_TABS, {
      byWorkspace: { 'ws-1': [expect.objectContaining({ id: 'first' }), expect.objectContaining({ id: 'second' })] },
    })
    dispose()
  })

  it('ignores stale Account A loads, cancels pending debounces on account switch, and flushes on pagehide and sign-out', async () => {
    const loadA = deferred<unknown>()
    const loadB = deferred<unknown>()
    vi.spyOn(storage, 'localStorageLoad')
      .mockReturnValueOnce(loadA.promise as Promise<never>)
      .mockReturnValueOnce(loadB.promise as Promise<never>)
    const storeSpy = vi.spyOn(storage, 'localStorageStore')
    const dropSpy = vi.spyOn(storage, 'localStorageDrop')
    const flushSpy = vi.spyOn(storageDb, 'flushKvWrites')

    let endAccount: (() => void) | undefined
    const store = createClosedTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createClosedTabsPersistence(store, {
        onAccountEnd: (fn) => {
          endAccount = fn
          return () => {}
        },
        debounceMs: 300,
      })
    })

    // Switch to Account B before Account A's load resolves.
    storage.setStorageAccountForTests('user-b')
    loadA.resolve({
      byWorkspace: {
        'ws-a': [
          {
            id: 'stale-a',
            workspaceId: 'ws-a',
            closedAt: 1,
            label: 'Stale A',
            items: [
              {
                kind: 'terminal',
                originalTabId: 'ta',
                label: 'Stale A',
                workerId: 'w1',
                workingDir: '/a',
                shell: '',
                shellStartDir: '',
                title: 'Stale A',
              },
            ],
          },
        ],
      },
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(store.workspaceIds()).toEqual([])

    // Resolve Account B, push an entry, and flush immediately on pagehide.
    loadB.resolve(undefined)
    await Promise.resolve()
    await Promise.resolve()
    store.push({
      id: 'b-1',
      workspaceId: 'ws-b',
      label: 'B shell',
      items: [
        {
          kind: 'terminal',
          originalTabId: 'tb',
          label: 'B shell',
          workerId: 'w1',
          workingDir: '/b',
          shell: '',
          shellStartDir: '',
          title: 'B shell',
        },
      ],
    })
    await vi.advanceTimersByTimeAsync(50)
    expect(storeSpy).not.toHaveBeenCalled()

    window.dispatchEvent(new Event('pagehide'))
    expect(storeSpy).toHaveBeenCalledWith(storage.KEY_CLOSED_TABS, expect.objectContaining({
      byWorkspace: expect.objectContaining({
        'ws-b': expect.any(Array),
      }),
    }))
    expect(flushSpy).toHaveBeenCalled()

    // Pop the last entry and end the account mid-debounce: drops KEY_CLOSED_TABS and clears in-memory state.
    store.pop('ws-b')
    await vi.advanceTimersByTimeAsync(50)
    expect(dropSpy).not.toHaveBeenCalled()

    endAccount?.()
    expect(dropSpy).toHaveBeenCalledWith(storage.KEY_CLOSED_TABS)
    expect(store.workspaceIds()).toEqual([])
    dispose()
  })

  it('cancels pending Account A debounced writes on account switch without leaking into Account B', async () => {
    const loadA = deferred<unknown>()
    const loadB = deferred<unknown>()
    vi.spyOn(storage, 'localStorageLoad')
      .mockReturnValueOnce(loadA.promise as Promise<never>)
      .mockReturnValueOnce(loadB.promise as Promise<never>)
    const storeSpy = vi.spyOn(storage, 'localStorageStore')

    const store = createClosedTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createClosedTabsPersistence(store, {
        onAccountEnd: () => () => {},
        debounceMs: 300,
      })
    })

    loadA.resolve(undefined)
    await Promise.resolve()
    await Promise.resolve()

    store.push({
      id: 'a-secret',
      workspaceId: 'ws-a',
      label: 'Secret A',
      items: [
        {
          kind: 'terminal',
          originalTabId: 'ta',
          label: 'Secret A',
          workerId: 'w1',
          workingDir: '/a',
          shell: '',
          shellStartDir: '',
          title: 'Secret A',
        },
      ],
    })
    await vi.advanceTimersByTimeAsync(50)

    storage.setStorageAccountForTests('user-b')
    await vi.advanceTimersByTimeAsync(400)

    expect(storeSpy).not.toHaveBeenCalled()
    expect(store.workspaceIds()).toEqual([])

    loadB.resolve(undefined)
    await Promise.resolve()
    await Promise.resolve()
    expect(store.workspaceIds()).toEqual([])
    dispose()
  })

  it('rejects AgentProvider.UNSPECIFIED and out-of-enum provider integers, drops corrupt payloads, and skips rewriting clean hydrated data', async () => {
    expect(deserializeClosedTabs({
      byWorkspace: {
        'ws-1': [
          {
            id: 'bad-provider-0',
            workspaceId: 'ws-1',
            closedAt: 1,
            label: 'Zero',
            items: [
              {
                kind: 'agent',
                originalTabId: 'a0',
                label: 'Zero',
                workerId: 'w1',
                workingDir: '/r',
                agentProvider: 0,
                title: '',
              },
            ],
          },
          {
            id: 'bad-provider-9999',
            workspaceId: 'ws-1',
            closedAt: 2,
            label: 'OutOfRange',
            items: [
              {
                kind: 'agent',
                originalTabId: 'a9',
                label: 'Out',
                workerId: 'w1',
                workingDir: '/r',
                agentProvider: 9999,
                title: '',
              },
            ],
          },
        ],
      },
    })).toEqual({})

    // Clean load with valid persisted data does NOT rewrite unchanged state to IndexedDB.
    const validRaw = {
      byWorkspace: {
        'ws-1': [
          {
            id: 'ok-1',
            workspaceId: 'ws-1',
            closedAt: 100,
            label: 'Shell',
            items: [
              {
                kind: 'terminal' as const,
                originalTabId: 't1',
                label: 'Shell',
                workerId: 'w1',
                workingDir: '/r',
                shell: '/bin/zsh',
                shellStartDir: '',
                title: 'Shell',
              },
            ],
          },
        ],
      },
    }
    const loadSpy = vi.spyOn(storage, 'localStorageLoad').mockResolvedValueOnce(validRaw)
    const storeSpy = vi.spyOn(storage, 'localStorageStore')
    const dropSpy = vi.spyOn(storage, 'localStorageDrop')

    const cleanStore = createClosedTabStore()
    let disposeClean!: () => void
    createRoot((d) => {
      disposeClean = d
      createClosedTabsPersistence(cleanStore, {
        onAccountEnd: () => () => {},
      })
    })
    await Promise.resolve()
    await Promise.resolve()
    await vi.advanceTimersByTimeAsync(500)
    expect(cleanStore.count('ws-1')).toBe(1)
    expect(storeSpy).not.toHaveBeenCalled()
    expect(dropSpy).not.toHaveBeenCalled()
    disposeClean()

    // Non-empty corrupt payload that decodes to `{}` triggers localStorageDrop to clean up IndexedDB.
    loadSpy.mockResolvedValueOnce({
      byWorkspace: {
        'ws-1': [
          {
            id: 'bad',
            items: [
              { kind: 'bogus' },
            ],
          },
        ],
      },
    })
    const corruptStore = createClosedTabStore()
    let disposeCorrupt!: () => void
    createRoot((d) => {
      disposeCorrupt = d
      createClosedTabsPersistence(corruptStore, {
        onAccountEnd: () => () => {},
      })
    })
    await Promise.resolve()
    await Promise.resolve()
    await vi.advanceTimersByTimeAsync(400)
    expect(dropSpy).toHaveBeenCalledWith(storage.KEY_CLOSED_TABS)
    disposeCorrupt()
  })
})
