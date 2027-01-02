import type { AgentDraftForm } from './draftTabs.store'
import type { LayoutCommandOutcome } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { LayoutCommandCommittedSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { GitMode } from '~/hooks/useGitModeState'
import * as storage from '~/lib/browserStorage'
import * as storageDb from '~/lib/browserStorageDb'
import { projectLayoutCommand, setLayoutBridge } from '~/lib/layout'
import { installTestLayoutBridge } from '~/test-support/layoutBridge'
import {
  createDraftTabsPersistence,
  deserializeDraftTabs,
  serializeDraftTabs,
  useDraftBeforeUnloadGuard,
} from './draftTabs.persistence'
import { createDraftTabStore, hasMeaningfulFormContent, isDraftDirty, NO_WORKSPACE_TILE_ID } from './draftTabs.store'
import { emitSplitTile, submitLayout } from './layoutOps'
import { newMemoryTask } from './memoryTask'
import { buildCloseTileCommand } from './tileOps'
import { createTilePlacement } from './tilePlacement'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('draftTabs.persistence', () => {
  beforeEach(async () => {
    vi.useFakeTimers()
    await storage.resetBrowserStorageForTests()
    storage.setStorageAccountForTests('user-a')
  })

  afterEach(async () => {
    setLayoutBridge(null)
    vi.restoreAllMocks()
    vi.useRealTimers()
    await storage.resetBrowserStorageForTests()
  })

  it.each([false, true])('reloads the confirmed draft binding across two predictions with an account reset %s', async (resetAccount) => {
    const load = vi.spyOn(storage, 'localStorageLoad').mockResolvedValue(undefined)
    const store = vi.spyOn(storage, 'localStorageStore')
    await createRoot(async (dispose) => {
      try {
        const h = installTestLayoutBridge({ workspaceId: 'ws-1', rootTileId: 'root' })
        const placement = createTilePlacement()
        const drafts = createDraftTabStore({ placement })
        createDraftTabsPersistence(drafts, { onAccountEnd: () => () => {} })
        await Promise.resolve()
        const split = emitSplitTile(h.bridge, 'root', 'horizontal', placement, drafts)!
        const draft = drafts.openDraft({ workspaceId: h.workspaceId, tileId: split.childB })
        drafts.edit(draft.id, { prompt: 'Saved on the confirmed tile' })
        const first = deferred<LayoutCommandOutcome>()
        const second = deferred<LayoutCommandOutcome>()
        h.onCommit = cmd => (cmd.kind.case === 'closeTile' ? first : second).promise
        const promoted = new Map<string, string>()
        const close = buildCloseTileCommand(h.confirmedState, split.childA, {
          promoted,
          expectedWorkspaceId: h.workspaceId,
          close: { enforceExpectedPhysicalTabs: true },
        })
        const transition = projectLayoutCommand(h.confirmedState, close)
        submitLayout(h.bridge, close, placement, promoted, { drafts })
        const predicted = emitSplitTile(h.bridge, 'root', 'vertical', placement, drafts)!
        expect(drafts.effectiveTileId(draft)).toBe(predicted.childA)
        const toClose = drafts.openDraft({ workspaceId: h.workspaceId, tileId: predicted.childB })
        drafts.edit(toClose.id, { prompt: 'Explicitly closed' })
        drafts.closeDraft(toClose.id)
        drafts.edit(draft.id, { prompt: 'Newest text' })
        window.dispatchEvent(new Event('pagehide'))
        const [key, saved] = store.mock.calls.at(-1)!
        expect(key).toBe(storage.KEY_DRAFT_TABS)
        expect(saved).toMatchObject({
          items: [{ id: draft.id, tileId: split.childB, forms: { agent: { prompt: 'Newest text' } } }],
          selected: { [split.childB]: draft.id },
        })
        load.mockResolvedValue(saved as never)
        const reloaded = createDraftTabStore()
        const disposeReloaded = createRoot((disposeReloaded) => {
          createDraftTabsPersistence(reloaded, { onAccountEnd: () => () => {} })
          return disposeReloaded
        })
        try {
          await Promise.resolve()
          await Promise.resolve()
          expect(reloaded.selected(split.childB)?.id).toBe(draft.id)
          expect(reloaded.get(draft.id)?.forms.agent.prompt).toBe('Newest text')
        }
        finally {
          disposeReloaded()
        }
        expect(deserializeDraftTabs(saved).items.map(item => item.id)).toEqual([draft.id])
        const receipt = create(LayoutCommandCommittedSchema, { rev: 9n, effects: transition.effects! })
        first.resolve({ kind: 'committed', value: receipt })
        await Promise.resolve()
        expect(draft.tileId).toBe('root')
        expect(drafts.effectiveTileId(draft)).toBe(predicted.childA)
        if (resetAccount) {
          drafts.clearAccount()
          const fresh = drafts.openDraft({ workspaceId: h.workspaceId, tileId: 'root' })
          drafts.edit(fresh.id, { prompt: 'New account text' })
        }
        second.resolve({ kind: 'rejected', reason: 'The destination changed' })
        await Promise.resolve()
        expect(drafts.selected('root')?.forms.agent.prompt).toBe(resetAccount ? 'New account text' : 'Newest text')
        expect(drafts.get(toClose.id)).toBeUndefined()
      }
      finally {
        dispose()
      }
    })
  })

  it.each([
    [undefined, undefined],
    [ComputerSessionMode.PHYSICAL, ComputerSessionMode.PHYSICAL],
    [ComputerSessionMode.VIRTUAL, ComputerSessionMode.VIRTUAL],
    [ComputerSessionMode.UNSPECIFIED, undefined],
  ])('restores the Computer session mode %j as %j', (mode, restoredMode) => {
    const store = createDraftTabStore()
    const draft = store.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'computer', workerId: 'w-1', workingDir: '/repo', checkoutPinId: 'pin-1' })
    if (mode)
      store.editForm(draft.id, 'computer', { mode })
    const stored = JSON.parse(JSON.stringify(serializeDraftTabs(store)))
    stored.items[0].forms.computer.mode = mode
    const { items } = deserializeDraftTabs(stored)
    expect(items[0]?.forms.computer).toStrictEqual({
      workerId: 'w-1',
      ...(restoredMode === undefined ? {} : { mode: restoredMode }),
      error: '',
    })
  })

  it('round-trips CreateWorktree branch fields as string GitModeToken and falls back on unrecognized tokens', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    drafts.edit(d.id, {
      prompt: 'Add OAuth tests',
      provider: AgentProvider.CLAUDE_CODE,
      options: { model: 'claude-opus-4-6', effort: 'high' },
      startupOptions: { sandbox: 'workspace-write' },
      attachments: [
        {
          id: 'a1',
          filename: 'img.png',
          mimeType: 'image/png',
          size: 42,
        },
      ],
      initialGitMode: GitMode.CreateWorktree,
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'feat/draft-persist',
        worktreeBranchError: null,
        worktreeBaseBranch: 'main',
      },
    })

    const serialized = serializeDraftTabs(drafts, 1700000000000)
    expect(serialized.items).toHaveLength(1)
    const form = serialized.items[0]!.forms.agent
    expect(form.initialGitMode).toBe('create-worktree')
    expect(form.git).toEqual({
      mode: 'create-worktree',
      worktreeBranch: 'feat/draft-persist',
      worktreeBranchError: null,
      worktreeBaseBranch: 'main',
    })
    expect('attachments' in form).toBe(false)
    expect('error' in form).toBe(false)

    const restored = deserializeDraftTabs(serialized)
    expect(restored.items).toHaveLength(1)
    const restoredForm = restored.items[0]!.forms.agent
    expect(restoredForm.initialGitMode).toBe(GitMode.CreateWorktree)
    expect(restoredForm.git).toEqual({
      mode: GitMode.CreateWorktree,
      worktreeBranch: 'feat/draft-persist',
      worktreeBranchError: null,
      worktreeBaseBranch: 'main',
    })
    expect(restoredForm.attachments).toEqual([])
    expect(restoredForm.options).toEqual({ model: 'claude-opus-4-6', effort: 'high' })
    expect(restoredForm.startupOptions).toEqual({ sandbox: 'workspace-write' })

    // Unrecognized token falls back safely to GitMode.Current.
    const corrupted = structuredClone(serialized) as unknown as Record<string, unknown>
    const item0 = (corrupted.items as Record<string, unknown>[])[0]!
    const forms0 = item0.forms as Record<string, Record<string, unknown>>
    forms0.agent!.initialGitMode = 'nonexistent-mode'
    forms0.agent!.git = { mode: 'future-mode' }
    const fallback = deserializeDraftTabs(corrupted)
    expect(fallback.items[0]!.forms.agent.initialGitMode).toBe(GitMode.Current)
    expect(fallback.items[0]!.forms.agent.git).toEqual({ mode: GitMode.Current })
  })

  it('schedules persistence for pre-hydration edits immediately once localStorageLoad resolves undefined and suppresses pre-hydration drops', async () => {
    const loadGate = deferred<unknown>()
    vi.spyOn(storage, 'localStorageLoad').mockReturnValue(loadGate.promise as Promise<never>)
    const storeSpy = vi.spyOn(storage, 'localStorageStore')
    const dropSpy = vi.spyOn(storage, 'localStorageDrop')

    const drafts = createDraftTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createDraftTabsPersistence(drafts, {
        onAccountEnd: () => () => {},
      })
    })

    // Open and edit while load is still in flight; neither store nor drop may run yet.
    const draft = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1' })
    drafts.edit(draft.id, { prompt: 'Typed before hydration' })
    await vi.advanceTimersByTimeAsync(500)
    expect(storeSpy).not.toHaveBeenCalled()
    expect(dropSpy).not.toHaveBeenCalled()

    // Now resolve load as undefined: reactive hydrated signal must schedule the write.
    loadGate.resolve(undefined)
    await Promise.resolve()
    await Promise.resolve()
    await vi.advanceTimersByTimeAsync(350)

    expect(storeSpy).toHaveBeenCalledWith(storage.KEY_DRAFT_TABS, expect.objectContaining({
      items: [
        expect.objectContaining({ id: draft.id }),
      ],
    }))
    dispose()
  })

  it('flushes immediately on pagehide within 50ms of an edit', async () => {
    vi.spyOn(storage, 'localStorageLoad').mockResolvedValue(undefined)
    const storeSpy = vi.spyOn(storage, 'localStorageStore')
    const flushSpy = vi.spyOn(storageDb, 'flushKvWrites')

    const drafts = createDraftTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createDraftTabsPersistence(drafts, {
        onAccountEnd: () => () => {},
      })
    })
    await Promise.resolve()
    await Promise.resolve()

    const draft = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1' })
    drafts.edit(draft.id, { prompt: 'Flush on pagehide' })
    await vi.advanceTimersByTimeAsync(50)
    expect(storeSpy).not.toHaveBeenCalled()

    window.dispatchEvent(new Event('pagehide'))
    expect(storeSpy).toHaveBeenCalledWith(storage.KEY_DRAFT_TABS, expect.objectContaining({
      items: [
        expect.objectContaining({ id: draft.id }),
      ],
    }))
    expect(flushSpy).toHaveBeenCalled()
    dispose()
  })

  it('drops persisted drafts on sign-out when the last draft was closed within 50ms', async () => {
    const seedStore = createDraftTabStore()
    const savedDraft = seedStore.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1' })
    seedStore.edit(savedDraft.id, { prompt: 'Existing saved draft' })
    const initialSnapshot = serializeDraftTabs(seedStore)

    vi.spyOn(storage, 'localStorageLoad').mockResolvedValue(initialSnapshot)
    const dropSpy = vi.spyOn(storage, 'localStorageDrop')
    const flushSpy = vi.spyOn(storage, 'flushStorageWrites')

    let endAccount: (() => void) | undefined
    const drafts = createDraftTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createDraftTabsPersistence(drafts, {
        onAccountEnd: (fn) => {
          endAccount = fn
          return () => {}
        },
      })
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(drafts.get(savedDraft.id)?.forms.agent.prompt).toBe('Existing saved draft')

    // Close the last draft and sign out before the 300ms debounce fires.
    drafts.closeDraft(savedDraft.id)
    await vi.advanceTimersByTimeAsync(50)
    expect(dropSpy).not.toHaveBeenCalled()

    endAccount?.()
    expect(dropSpy).toHaveBeenCalledWith(storage.KEY_DRAFT_TABS)
    expect(flushSpy).toHaveBeenCalled()
    expect(drafts.all()).toEqual([])
    dispose()
  })

  it('cancels pending Account A debounces and drops stale Account A loads on account switch', async () => {
    const loadA = deferred<unknown>()
    const loadB = deferred<unknown>()
    const loadSpy = vi.spyOn(storage, 'localStorageLoad')
      .mockReturnValueOnce(loadA.promise as Promise<never>)
      .mockReturnValueOnce(loadB.promise as Promise<never>)
    const storeSpy = vi.spyOn(storage, 'localStorageStore')

    const drafts = createDraftTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createDraftTabsPersistence(drafts, {
        onAccountEnd: () => () => {},
      })
    })

    // Resolve Account A load and edit a draft (arming the 300ms debounce).
    loadA.resolve(undefined)
    await Promise.resolve()
    await Promise.resolve()
    const draftA = drafts.openDraft({ workspaceId: 'ws-a', tileId: 'tile-a' })
    drafts.edit(draftA.id, { prompt: 'Account A secret' })
    await vi.advanceTimersByTimeAsync(50)

    // Switch to Account B mid-debounce.
    storage.setStorageAccountForTests('user-b')

    await vi.advanceTimersByTimeAsync(400)
    expect(storeSpy).not.toHaveBeenCalled()
    expect(drafts.all()).toEqual([])
    expect(loadSpy).toHaveBeenCalledTimes(2)

    loadB.resolve(undefined)
    await Promise.resolve()
    await Promise.resolve()
    expect(drafts.all()).toEqual([])
    dispose()
  })

  it('ignores a stale Account A localStorageLoad that resolves after switching to Account B', async () => {
    const seedA = createDraftTabStore()
    const staleA = seedA.openDraft({ workspaceId: 'ws-a', tileId: 'tile-a' })
    seedA.edit(staleA.id, { prompt: 'Stale Account A draft' })
    const snapshotA = serializeDraftTabs(seedA)

    const loadA = deferred<unknown>()
    const loadB = deferred<unknown>()
    vi.spyOn(storage, 'localStorageLoad')
      .mockReturnValueOnce(loadA.promise as Promise<never>)
      .mockReturnValueOnce(loadB.promise as Promise<never>)

    const drafts = createDraftTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createDraftTabsPersistence(drafts, {
        onAccountEnd: () => () => {},
      })
    })

    // Switch to Account B before Account A's load resolves.
    storage.setStorageAccountForTests('user-b')
    loadA.resolve(snapshotA)
    loadB.resolve(undefined)
    await Promise.resolve()
    await Promise.resolve()

    expect(drafts.all()).toEqual([])
    dispose()
  })

  it('preserves a user tile selection made while hydration is in flight', async () => {
    const seedStore = createDraftTabStore()
    const saved = seedStore.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1' })
    seedStore.edit(saved.id, { prompt: 'Restored draft' })
    const snapshot = serializeDraftTabs(seedStore)

    const loadGate = deferred<unknown>()
    vi.spyOn(storage, 'localStorageLoad').mockReturnValue(loadGate.promise as Promise<never>)

    const drafts = createDraftTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createDraftTabsPersistence(drafts, {
        onAccountEnd: () => () => {},
      })
    })

    // User selects a real tab in tile-1 before hydration resolves.
    drafts.selectReal('tile-1')
    loadGate.resolve(snapshot)
    await Promise.resolve()
    await Promise.resolve()

    expect(drafts.get(saved.id)).toBeDefined()
    expect(drafts.selected('tile-1')).toBeUndefined()
    dispose()
  })

  it('keeps an untouched Terminal draft with an auto-loaded default shell clean across reload while keeping explicit shell overrides dirty', () => {
    const store = createDraftTabStore()
    const clean = store.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'terminal' })
    // Simulate Worker default shell arrival (`markDirty = false`), which sets shell + initialShell.
    store.edit(clean.id, { shell: '/bin/zsh' }, false)
    expect(isDraftDirty(store.get(clean.id)!)).toBe(false)
    expect(hasMeaningfulFormContent(store.get(clean.id)!.forms, store.get(clean.id)!.origin, 'terminal')).toBe(false)

    const overridden = store.openDraft({ workspaceId: 'ws-1', tileId: 'tile-2', mode: 'terminal' })
    store.edit(overridden.id, { shell: '/bin/zsh' }, false)
    store.edit(overridden.id, { shell: '/opt/homebrew/bin/fish' })
    expect(isDraftDirty(store.get(overridden.id)!)).toBe(true)

    const snapshot = serializeDraftTabs(store)
    const restored = deserializeDraftTabs(snapshot)
    const restoredClean = restored.items.find(d => d.id === clean.id)!
    const restoredOverridden = restored.items.find(d => d.id === overridden.id)!
    expect(isDraftDirty(restoredClean)).toBe(false)
    expect(hasMeaningfulFormContent(restoredClean.forms, restoredClean.origin, 'terminal')).toBe(false)
    expect(isDraftDirty(restoredOverridden)).toBe(true)
    expect(restoredOverridden.forms.terminal.shell).toBe('/opt/homebrew/bin/fish')
  })

  it('guards beforeunload only for unsaved attachments or pending launches, never for text-only drafts', () => {
    const drafts = createDraftTabStore()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      useDraftBeforeUnloadGuard(drafts)
    })

    const fireBeforeUnload = () => {
      const event = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(event)
      return event.defaultPrevented
    }

    const draft = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1' })
    drafts.edit(draft.id, { prompt: 'Persisted text draft' })
    expect(fireBeforeUnload()).toBe(false)

    drafts.edit(draft.id, {
      attachments: [
        {
          id: 'a1',
          filename: 'shot.png',
          mimeType: 'image/png',
          size: 12,
        },
      ],
    })
    expect(fireBeforeUnload()).toBe(true)

    drafts.edit(draft.id, { attachments: [] })
    expect(fireBeforeUnload()).toBe(false)

    drafts.update(draft.id, { phase: 'sending' })
    expect(fireBeforeUnload()).toBe(true)

    dispose()
  })

  it('cancels a pending debounce when a draft returns to empty before the timer fires', async () => {
    vi.useFakeTimers()
    try {
      const storageMod = await import('~/lib/browserStorage')
      const dropSpy = vi.spyOn(storageMod, 'localStorageDrop')
      const drafts = createDraftTabStore()
      let dispose!: () => void
      createRoot((d) => {
        dispose = d
        createDraftTabsPersistence(drafts, {
          debounceMs: 250,
          onAccountEnd: () => () => {},
        })
      })
      await Promise.resolve()
      await Promise.resolve()
      dropSpy.mockClear()

      const draft = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1' })
      drafts.edit(draft.id, { prompt: 'temporary' })
      drafts.edit(draft.id, { prompt: '' })
      await vi.advanceTimersByTimeAsync(500)
      expect(dropSpy).not.toHaveBeenCalled()
      dispose()
      dropSpy.mockRestore()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('preserves unavailable parent status on both sharedParent and form.parent across reload', () => {
    const store = createDraftTabStore()
    const shared = store.openDraft({
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      mode: 'agent',
      parentTabId: 'parent-gone',
    })
    store.update(shared.id, {
      sharedParent: { placement: 'child', status: 'unavailable' },
    })

    const ordinary = store.openDraft({
      workspaceId: 'ws-1',
      tileId: 'tile-2',
      mode: 'terminal',
    })
    store.editForm(ordinary.id, 'terminal', {
      parent: { placement: 'child', status: 'unavailable' },
    })

    const snapshot = serializeDraftTabs(store)
    expect('file' in snapshot.items[0]!.forms).toBe(false)
    const restored = deserializeDraftTabs(snapshot)
    const restoredShared = restored.items.find(d => d.id === shared.id)!
    const restoredOrdinary = restored.items.find(d => d.id === ordinary.id)!
    expect(restoredShared.sharedParent).toEqual({ placement: 'child', status: 'unavailable' })
    expect(isDraftDirty(restoredShared)).toBe(true)
    expect(restoredOrdinary.forms.terminal.parent).toEqual({ placement: 'child', status: 'unavailable' })
    expect(restoredOrdinary.forms.terminal.optionsOpen).toBe(true)
    expect(isDraftDirty(restoredOrdinary)).toBe(true)
  })

  it('persists and restores terminal initialCommand across reload', () => {
    const store = createDraftTabStore()
    const term = store.openDraft({
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      mode: 'terminal',
    })
    store.editForm(term.id, 'terminal', {
      initialCommand: 'git status',
    })

    const restored = deserializeDraftTabs(serializeDraftTabs(store))
    const restoredTerm = restored.items.find(d => d.id === term.id)!
    expect(restoredTerm.forms.terminal.initialCommand).toBe('git status')
    expect(isDraftDirty(restoredTerm)).toBe(true)
  })

  it('persists and restores per-Worker stateByWorker entries for Agent and Terminal forms', () => {
    const store = createDraftTabStore()
    const d = store.openDraft({
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      mode: 'agent',
    })
    store.editForm(d.id, 'agent', {
      workerId: 'w-2',
      stateByWorker: {
        'w-1': {
          workingDir: '/repo-a',
          directoryChoice: 'selected',
          checkoutPinId: 'pin-a',
          git: {
            mode: GitMode.CreateWorktree,
            worktreeBranch: 'feat-a',
            worktreeBranchError: null,
            worktreeBaseBranch: 'main',
          },
          initialGitMode: GitMode.Current,
          scratch: false,
          additionalDirs: ['/extra-a'],
          options: { model: 'sonnet' },
          startupOptions: { trust: 'agent' },
          resume: 'sess-a',
        },
      },
    })
    store.editForm(d.id, 'terminal', {
      workerId: 'w-2',
      stateByWorker: {
        'w-1': {
          workingDir: '/term-a',
          directoryChoice: 'selected',
          checkoutPinId: '',
          scratch: false,
          initialGitMode: GitMode.Current,
          shell: '/bin/zsh',
          initialShell: '/bin/zsh',
          shellStartDir: '/term-a/sub',
        },
      },
    })

    const snapshot = serializeDraftTabs(store)
    const restored = deserializeDraftTabs(snapshot).items[0]!
    expect(restored.forms.agent.stateByWorker['w-1']).toMatchObject({
      workingDir: '/repo-a',
      directoryChoice: 'selected',
      checkoutPinId: 'pin-a',
      additionalDirs: ['/extra-a'],
      options: { model: 'sonnet' },
      startupOptions: { trust: 'agent' },
      resume: 'sess-a',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'feat-a',
        worktreeBaseBranch: 'main',
      },
    })
    // Untouched default shell in cached worker state is omitted on save.
    expect(restored.forms.terminal.stateByWorker['w-1']).toMatchObject({
      workingDir: '/term-a',
      directoryChoice: 'selected',
      shell: '',
      shellStartDir: '/term-a/sub',
    })

    // Explicitly overridden shell, provider/scratch fields, and malformed entries are handled cleanly.
    store.editForm(d.id, 'agent', {
      stateByWorker: {
        'w-scratch': {
          workingDir: '',
          directoryChoice: 'suggested',
          checkoutPinId: '',
          initialGitMode: GitMode.Current,
          scratch: true,
          additionalDirs: [],
          provider: AgentProvider.CLAUDE_CODE,
          lastProvider: AgentProvider.CLAUDE_CODE,
          options: {},
          startupOptions: {},
          resume: '',
        },
      },
    })
    store.editForm(d.id, 'terminal', {
      stateByWorker: {
        'w-custom': {
          workingDir: '/term-custom',
          directoryChoice: 'selected',
          checkoutPinId: '',
          scratch: false,
          initialGitMode: GitMode.Current,
          shell: '/bin/fish',
          initialShell: '/bin/zsh',
          shellStartDir: '',
        },
      },
    })
    const serialized = serializeDraftTabs(store)
    const rawWithBadEntries = structuredClone(serialized) as unknown as {
      items: {
        forms: {
          agent: { stateByWorker: Record<string, unknown> }
          terminal: { stateByWorker: Record<string, unknown> }
        }
      }[]
    }
    rawWithBadEntries.items[0]!.forms.agent.stateByWorker.corrupt = 'not-an-object'
    rawWithBadEntries.items[0]!.forms.agent.stateByWorker.missingDir = { scratch: true }
    rawWithBadEntries.items[0]!.forms.terminal.stateByWorker.badChoice = {
      workingDir: '/ok',
      directoryChoice: 'invalid',
      shell: '/bin/sh',
    }
    const sanitized = deserializeDraftTabs(rawWithBadEntries).items[0]!
    expect(sanitized.forms.agent.stateByWorker['w-scratch']).toMatchObject({
      scratch: true,
      provider: AgentProvider.CLAUDE_CODE,
      lastProvider: AgentProvider.CLAUDE_CODE,
    })
    expect(sanitized.forms.agent.stateByWorker.corrupt).toBeUndefined()
    expect(sanitized.forms.agent.stateByWorker.missingDir).toBeUndefined()
    expect(sanitized.forms.terminal.stateByWorker['w-custom']).toMatchObject({
      workingDir: '/term-custom',
      shell: '/bin/fish',
    })
    expect(sanitized.forms.terminal.stateByWorker.badChoice).toMatchObject({
      workingDir: '/ok',
      directoryChoice: 'suggested',
      shell: '/bin/sh',
    })
  })

  it('round-trips the scratch choice, the pending workspace, and the target section', () => {
    const store = createDraftTabStore()
    const d = store.openDraft({ workspaceId: '', tileId: NO_WORKSPACE_TILE_ID, mode: 'agent' })
    store.editForm(d.id, 'agent', { prompt: 'Prompt' })
    store.update(d.id, { scratch: true, pendingWorkspaceId: 'ws-new', targetSectionId: 'section', phase: 'sending' })
    const plain = store.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    store.editForm(plain.id, 'agent', { prompt: 'Other' })

    const [restored, other] = deserializeDraftTabs(serializeDraftTabs(store)).items
    expect(restored).toMatchObject({ scratch: true, pendingWorkspaceId: 'ws-new', targetSectionId: 'section' })
    expect(restored!.forms.agent.prompt).toBe('Prompt')
    expect(other).toMatchObject({ scratch: false })
    expect(other!.pendingWorkspaceId).toBeUndefined()
    expect(other!.targetSectionId).toBeUndefined()
  })

  it('stores only the repository of a task of the shared memory, and no text of an entry', () => {
    const store = createDraftTabStore()
    const text = 'Write facts into AGENTS.md. --task task-1\n\n[8f2k] The staging Hub\nIts password is on the wall.'
    const memoryTask = { repository: 'github.com/acme/app', workerId: 'w1', workingDir: '/app', taskId: 'task-1', text }
    const open = (tileId: string, workspaceId = 'ws-1') => store.openDraft({ workspaceId, tileId, mode: 'agent' }).id
    store.editForm(open('tile-1'), 'agent', { prompt: `Be short.\n\n${text}\n\nAsk me first.`, memoryTask })
    store.editForm(open('tile-2'), 'agent', { prompt: `Be short.\n\n${text.replace('the wall', 'the door')}`, memoryTask })
    store.editForm(open('tile-3'), 'agent', { prompt: 'Be short.', memoryTask: newMemoryTask('github.com/acme/app') })
    store.editForm(open('tile-4'), 'agent', { prompt: 'The user deleted the task.', memoryTask })
    // The text of a deleted workspace is what the user wrote.
    store.editForm(open('tile-5', 'ws-2'), 'agent', { prompt: `Recover me.\n\n${text}`, memoryTask })
    store.deleteWorkspace('ws-2')

    const saved = JSON.stringify(serializeDraftTabs(store))
    expect(saved).not.toMatch(/staging|password|8f2k|task-1/)
    const { items, recovered } = deserializeDraftTabs(JSON.parse(saved))
    const asksAgain = newMemoryTask('github.com/acme/app')
    expect(items.map(({ forms: { agent } }) => [agent.prompt, agent.memoryTask])).toEqual([
      ['Be short.\n\nAsk me first.', asksAgain],
      ['Be short.', asksAgain],
      ['Be short.', asksAgain],
      ['The user deleted the task.', undefined],
    ])
    expect(recovered.map(row => row.text)).toEqual(['Recover me.'])
    // The launcher on the screen keeps its task.
    expect(store.all()[0]!.forms.agent.memoryTask).toEqual(memoryTask)
  })

  it('ignores a damaged task of the shared memory', () => {
    const store = createDraftTabStore()
    store.editForm(store.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' }).id, 'agent', { memoryTask: newMemoryTask('acme/app') })
    const saved = serializeDraftTabs(store)
    Object.assign(saved.items[0]!.forms.agent.memoryTask!, { repository: 5 })
    expect(deserializeDraftTabs(saved).items[0]!.forms.agent.memoryTask).toBeUndefined()
  })

  it('saves no draft whose launch does not wait for a workspace', () => {
    const store = createDraftTabStore()
    const d = store.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    store.editForm(d.id, 'agent', { prompt: 'Prompt' })
    store.update(d.id, { phase: 'sending' })
    expect(serializeDraftTabs(store).items).toEqual([])
  })

  it('ignores a pending workspace, a target section, and a scratch choice of the wrong type', () => {
    const store = createDraftTabStore()
    const d = store.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    store.editForm(d.id, 'agent', { prompt: 'Prompt' })
    const raw = structuredClone(serializeDraftTabs(store)) as unknown as { items: Record<string, unknown>[] }
    Object.assign(raw.items[0]!, { scratch: 'yes', pendingWorkspaceId: 3, targetSectionId: null })
    const restored = deserializeDraftTabs(raw).items[0]!
    expect(restored.scratch).toBe(false)
    expect(restored.pendingWorkspaceId).toBeUndefined()
    expect(restored.targetSectionId).toBeUndefined()
  })
})

describe('the stored form of an agent', () => {
  /** Every field of the form, so a new one fails the type check here until somebody decides about it. */
  const form: Required<{ [K in keyof AgentDraftForm]: AgentDraftForm[K] }> = {
    workerId: 'w1',
    workingDir: '/repo',
    checkoutPinId: 'pin',
    parent: { placement: 'child', status: 'selected', tabId: 'p1' },
    title: 'Title',
    generatedTitle: false,
    directoryChoice: 'selected',
    optionsOpen: true,
    git: { mode: GitMode.Current },
    initialGitMode: GitMode.Current,
    error: 'Failed',
    stateByWorker: {},
    additionalDirs: ['/extra'],
    prompt: 'Prompt',
    provider: AgentProvider.CODEX,
    lastProvider: AgentProvider.CODEX,
    options: { model: 'gpt-6' },
    startupOptions: { trust: 'yes' },
    attachments: [{ id: 'a', filename: 'a.png', mimeType: 'image/png', size: 1 }],
    resume: 'session',
    history: true,
    memoryTask: newMemoryTask('r'),
    roleId: 'on-call',
    roleAgentNumber: 2,
    withoutWorkspaceMemory: true,
  }
  /** The fields that a reload loses, each with its reason. */
  const NOT_STORED: Partial<Record<keyof AgentDraftForm, string>> = {
    optionsOpen: 'The panel opens again for a child tab, and it stays closed otherwise.',
    error: 'The attempt that failed is over.',
    attachments: 'Their content stands only in the memory of the browser.',
  }

  it('has each field of the form, and gives it back after a reload', () => {
    const store = createDraftTabStore()
    const { id } = store.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    store.editForm(id, 'agent', form)
    const saved = serializeDraftTabs(store)
    const kept = Object.fromEntries(Object.entries(form).filter(([field]) => !(field in NOT_STORED)))
    expect(Object.keys(saved.items[0]!.forms.agent).sort()).toEqual(Object.keys(kept).sort())
    expect(deserializeDraftTabs(JSON.parse(JSON.stringify(saved))).items[0]!.forms.agent).toMatchObject(kept)
  })

  it('tells No Role from no choice, and ignores a damaged one', () => {
    const store = createDraftTabStore()
    for (const [tileId, roleId] of [['tile-1', ''], ['tile-2', undefined]] as const)
      store.editForm(store.openDraft({ workspaceId: 'ws-1', tileId, mode: 'agent' }).id, 'agent', { prompt: 'x', roleId })
    const saved = serializeDraftTabs(store)
    expect(deserializeDraftTabs(saved).items.map(item => item.forms.agent.roleId)).toEqual(['', undefined])
    Object.assign(saved.items[0]!.forms.agent, { roleId: 5, withoutWorkspaceMemory: 'yes' })
    expect(deserializeDraftTabs(saved).items[0]!.forms.agent.roleId).toBeUndefined()
    expect(deserializeDraftTabs(saved).items[0]!.forms.agent.withoutWorkspaceMemory).toBeUndefined()
  })
})
