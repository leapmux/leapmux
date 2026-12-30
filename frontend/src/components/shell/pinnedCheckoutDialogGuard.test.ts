import type { seedWorkspace } from '~/test-support/layoutBridge'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { workerPrivate } from '~/api/workerRpc'
import { GetGitInfoResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { CheckoutPinState, ResolveCheckoutPinsResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { createDialogState } from '~/hooks/createDialogState'
import { generateId } from '~/lib/sync/id'
import { createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred, settle } from '~/test-support/async'
import { withTestLayoutBridge } from '~/test-support/layoutBridge'
import {
  openPinnedCheckoutDialog,
  PINNED_CHECKOUT_CHANGED_MESSAGE,
  usePinnedCheckoutDialogGuard,
} from './pinnedCheckoutDialogGuard'

vi.mock('~/api/workerRpc', () => ({
  workerPrivate: {
    prepareCheckoutPin: vi.fn(),
    resolveCheckoutPins: vi.fn(),
  },
  workerGit: {
    getGitInfo: vi.fn(async () => create(GetGitInfoResponseSchema, {
      isGitRepo: true,
      repoRoot: '/repo',
      repoDirName: 'repo',
      currentBranch: 'main',
    })),
    getGitFileStatus: vi.fn(),
  },
}))

function addConfirmedPin(
  harness: Parameters<typeof seedWorkspace>[0],
  workspaceId: string,
  pinId: string,
  workerId: string,
) {
  harness.mutateConfirmed((state) => {
    const ws = state.workspaces[workspaceId]
    if (!ws)
      return state
    return {
      ...state,
      workspaces: {
        ...state.workspaces,
        [workspaceId]: {
          ...ws,
          pins: [
            ...ws.pins.filter(p => p.pinId !== pinId),
            { pinId, workerId },
          ],
        },
      },
    }
  })
}

describe('openPinnedCheckoutDialog and usePinnedCheckoutDialogGuard', () => {
  it('re-verifies an unknown pin and keeps the dialog open when verification succeeds', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)

    const ready = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{ pinId, state: CheckoutPinState.READY, path: '/repo' }],
    })
    const recheck = deferred<typeof ready>()
    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(ready)
      .mockRejectedValueOnce(new Error('transient reconnect failure'))
      .mockReturnValueOnce(recheck.promise)

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    const dialog = createDialogState<{ checkoutPinId?: string, label: string }>()
    const onUnavailable = vi.fn()
    usePinnedCheckoutDialogGuard([dialog], pins, onUnavailable)

    await settle()
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]?.state).toBe('unknown')

    openPinnedCheckoutDialog(dialog, pins, { checkoutPinId: pinId, label: 'Create worktree' })
    expect(dialog.value()).toEqual({ checkoutPinId: pinId, label: 'Create worktree' })
    expect(onUnavailable).not.toHaveBeenCalled()

    recheck.resolve(ready)
    await settle()
    expect(dialog.value()).toEqual({ checkoutPinId: pinId, label: 'Create worktree' })
    expect(onUnavailable).not.toHaveBeenCalled()
  }))

  it('re-verifies a collapsed-workspace pin invalidated by refreshWorker and keeps the dialog open on ready', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)
    const [visible, setVisible] = createSignal(true)

    const ready = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{ pinId, state: CheckoutPinState.READY, path: '/repo' }],
    })
    const recheck = deferred<typeof ready>()
    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(ready)
      .mockReturnValueOnce(recheck.promise)

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    const dialog = createDialogState<{ checkoutPinId?: string }>()
    const onUnavailable = vi.fn()
    usePinnedCheckoutDialogGuard([dialog], pins, onUnavailable)

    await settle()
    setVisible(false)
    pins.refreshWorker(workerId)
    expect(pins.ready(pinId)).toBe(false)

    openPinnedCheckoutDialog(dialog, pins, { checkoutPinId: pinId })
    expect(dialog.value()).toEqual({ checkoutPinId: pinId })
    expect(onUnavailable).not.toHaveBeenCalled()

    recheck.resolve(ready)
    await settle()
    expect(dialog.value()).toEqual({ checkoutPinId: pinId })
    expect(onUnavailable).not.toHaveBeenCalled()
  }))

  it('closes the dialog and notifies when re-verification finds the pin replaced or still unknown', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)

    const ready = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{ pinId, state: CheckoutPinState.READY, path: '/repo' }],
    })
    const replaced = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{ pinId, state: CheckoutPinState.REPLACED, path: '/repo' }],
    })
    const recheck = deferred<typeof replaced>()
    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(ready)
      .mockRejectedValueOnce(new Error('transient'))
      .mockReturnValueOnce(recheck.promise)

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    const dialog = createDialogState<{ checkoutPinId?: string }>()
    const onUnavailable = vi.fn()
    usePinnedCheckoutDialogGuard([dialog], pins, onUnavailable)

    await settle()
    await pins.retryPin(pinId)
    openPinnedCheckoutDialog(dialog, pins, { checkoutPinId: pinId })
    expect(dialog.value()).not.toBeNull()

    recheck.resolve(replaced)
    await settle()
    expect(dialog.value()).toBeNull()
    expect(onUnavailable).toHaveBeenCalledExactlyOnceWith(PINNED_CHECKOUT_CHANGED_MESSAGE)
  }))

  it('closes when re-verification fails transiently as unknown, and survives a visible refreshWorker that succeeds', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)

    const ready = create(ResolveCheckoutPinsResponseSchema, {
      locations: [{ pinId, state: CheckoutPinState.READY, path: '/repo' }],
    })
    const refreshed = deferred<typeof ready>()
    const failingRecheck = deferred<typeof ready>()
    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(ready)
      .mockReturnValueOnce(refreshed.promise)
      .mockRejectedValueOnce(new Error('transient 1'))
      .mockReturnValueOnce(failingRecheck.promise)

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    const dialog = createDialogState<{ checkoutPinId?: string | undefined }>()
    const onUnavailable = vi.fn()
    usePinnedCheckoutDialogGuard([dialog], pins, onUnavailable)

    await settle()
    openPinnedCheckoutDialog(dialog, pins, { checkoutPinId: pinId })
    expect(dialog.value()).toEqual({ checkoutPinId: pinId })

    // refreshWorker on a visible pin transitions atomically into resolving so the open dialog stays open.
    pins.refreshWorker(workerId)
    expect(dialog.value()).toEqual({ checkoutPinId: pinId })
    expect(onUnavailable).not.toHaveBeenCalled()
    refreshed.resolve(ready)
    await settle()
    expect(dialog.value()).toEqual({ checkoutPinId: pinId })

    // A transient failure on re-verification settles to unknown and closes the dialog.
    dialog.close()
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]?.state).toBe('unknown')
    openPinnedCheckoutDialog(dialog, pins, { checkoutPinId: pinId })
    expect(dialog.value()).toEqual({ checkoutPinId: pinId })
    failingRecheck.reject(new Error('still failing'))
    await settle()
    expect(dialog.value()).toBeNull()
    expect(onUnavailable).toHaveBeenCalledExactlyOnceWith(PINNED_CHECKOUT_CHANGED_MESSAGE)
  }))

  it('closes immediately for missing, replaced, offline, or unpinned targets, and leaves unpinned dialogs alone', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const [online, setOnline] = createSignal(true)
    const missingPin = generateId()
    const readyPin = generateId()
    addConfirmedPin(harness, workspaceId, missingPin, workerId)
    addConfirmedPin(harness, workspaceId, readyPin, workerId)

    vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId: missingPin, state: CheckoutPinState.MISSING, path: '/missing' },
        { pinId: readyPin, state: CheckoutPinState.READY, path: '/repo' },
      ],
    }))

    const pins = createCheckoutPinsStore({
      online,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    const changeDialog = createDialogState<{ checkoutPinId?: string }>()
    const deleteDialog = createDialogState<{ checkoutPinId?: string }>()
    const onUnavailable = vi.fn()
    usePinnedCheckoutDialogGuard([changeDialog, deleteDialog], pins, onUnavailable)

    await settle()
    const callsAfterInitial = vi.mocked(workerPrivate.resolveCheckoutPins).mock.calls.length

    // Unpinned dialog stays open without touching pins.
    openPinnedCheckoutDialog(changeDialog, pins, {})
    expect(changeDialog.value()).toEqual({})
    expect(onUnavailable).not.toHaveBeenCalled()

    // Missing pin closes immediately without firing an RPC.
    openPinnedCheckoutDialog(deleteDialog, pins, { checkoutPinId: missingPin })
    expect(deleteDialog.value()).toBeNull()
    expect(onUnavailable).toHaveBeenCalledTimes(1)
    expect(vi.mocked(workerPrivate.resolveCheckoutPins)).toHaveBeenCalledTimes(callsAfterInitial)

    // Unknown/unpinned ID closes immediately.
    openPinnedCheckoutDialog(deleteDialog, pins, { checkoutPinId: generateId() })
    expect(deleteDialog.value()).toBeNull()
    expect(onUnavailable).toHaveBeenCalledTimes(2)

    // Ready pin stays open until the Worker goes offline.
    openPinnedCheckoutDialog(changeDialog, pins, { checkoutPinId: readyPin })
    expect(changeDialog.value()).toEqual({ checkoutPinId: readyPin })
    setOnline(false)
    expect(changeDialog.value()).toBeNull()
    expect(onUnavailable).toHaveBeenCalledTimes(3)
  }))
})
