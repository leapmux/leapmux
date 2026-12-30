import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit, workerPrivate } from '~/api/workerRpc'
import { MAX_ARTIFACT_BATCH } from '~/generated/contracts/artifacts'
import { GetGitFileStatusResponseSchema, GitCheckoutDiscovery, ResolveCheckoutRootsResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import {
  AddCheckoutPinCommandSchema,
  LayoutCommandCommittedSchema,
  LayoutCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { CheckoutPinGitDetailsSchema, CheckoutPinState, PrepareCheckoutPinResponseSchema, ResolveCheckoutPinsResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { generateId } from '~/lib/sync/id'
import { deferred, settle } from '~/test-support/async'
import { seedWorkspace, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createCheckoutPinsStore } from './checkoutPins.store'
import { createRepoGitStore } from './repoGit.store'

vi.mock('~/api/workerRpc', () => ({
  workerPrivate: {
    prepareCheckoutPin: vi.fn(),
    resolveCheckoutPins: vi.fn(),
  },
  workerGit: {
    resolveCheckoutRoots: vi.fn(),
    getGitInfo: vi.fn(),
    getGitFileStatus: vi.fn(),
  },
}))

function discovery(workingDirs: string[] = [], mode = GitCheckoutDiscovery.NO_WORKTREE) {
  return create(ResolveCheckoutRootsResponseSchema, {
    results: workingDirs.map(workingDir => ({
      workingDir,
      discovery: mode,
      checkoutRoot: mode === GitCheckoutDiscovery.WORKTREE_FOUND ? workingDir : '',
    })),
  })
}

function checkoutProbes(count: number) {
  for (let i = 0; i < count; i++) {
    vi.mocked(workerGit.resolveCheckoutRoots).mockImplementationOnce(async (_, request) =>
      discovery(request.workingDirs, GitCheckoutDiscovery.WORKTREE_FOUND))
  }
}

beforeEach(() => {
  vi.mocked(workerGit.resolveCheckoutRoots).mockReset().mockImplementation(async (_, req) => discovery(req.workingDirs))
})

afterEach(() => expect(workerGit.getGitInfo).not.toHaveBeenCalled())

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
    const existing = ws.pins.filter(p => p.pinId !== pinId)
    return {
      ...state,
      workspaces: {
        ...state.workspaces,
        [workspaceId]: {
          ...ws,
          pins: [
            ...existing,
            { pinId, workerId },
          ],
        },
      },
    }
  })
}

function removeConfirmedPin(
  harness: Parameters<typeof seedWorkspace>[0],
  workspaceId: string,
  pinId: string,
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
          pins: ws.pins.filter(p => p.pinId !== pinId),
        },
      },
    }
  })
}

describe('checkoutPins', () => {
  it('waits for Hub membership before resolving or using a pending pin', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId, bridge } = harness
    const workerId = generateId()
    const pinId = generateId()
    bridge.enqueue(create(LayoutCommandSchema, {
      kind: {
        case: 'addCheckoutPin',
        value: create(AddCheckoutPinCommandSchema, { workspaceId, workerId, pinId }),
      },
    }))
    expect(harness.speculativeState.workspaces[workspaceId]?.pins.find(p => p.pinId === pinId)?.workerId).toBe(workerId)
    expect(harness.confirmedState.workspaces[workspaceId]?.pins.find(p => p.pinId === pinId)).toBeUndefined()
    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    expect(pins.hasPin(workspaceId, pinId)).toBe(false)
    expect(pins.pendingAddition(workspaceId)).toBe(true)
    expect(pins.forWorkspace(workspaceId)).toEqual([])
    expect(workerPrivate.resolveCheckoutPins).not.toHaveBeenCalled()
    vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId, state: CheckoutPinState.READY, path: '/confirmed' },
      ],
    }))
    harness.ackPending()
    await settle()
    expect(pins.hasPin(workspaceId, pinId)).toBe(true)
    expect(pins.pendingAddition(workspaceId)).toBe(false)
    expect(pins.ready(pinId)).toBe(true)
  }, {
    workspaceId: generateId(),
  }))

  it('forgets a delayed private reply after unpin and isolates the next account', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const [online, setOnline] = createSignal(false)
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)
    const pins = createCheckoutPinsStore({
      online,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    const held = deferred<ReturnType<typeof response>>()
    function response() {
      return create(ResolveCheckoutPinsResponseSchema, {
        locations: [
          { pinId, state: CheckoutPinState.READY, path: '/private' },
        ],
      })
    }
    vi.mocked(workerPrivate.resolveCheckoutPins).mockReturnValueOnce(held.promise)
    expect(pins.forWorkspace(workspaceId)[0]?.state).toBe('offline')
    setOnline(true)
    await settle()
    expect(workerPrivate.resolveCheckoutPins).toHaveBeenCalledOnce()
    removeConfirmedPin(harness, workspaceId, pinId)
    held.resolve(response())
    await settle()
    expect(pins.forWorkspace(workspaceId)).toEqual([])
    setOnline(false)
    addConfirmedPin(harness, workspaceId, pinId, workerId)
    expect(pins.forWorkspace(workspaceId)[0]?.path).toBe('')
    vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(response())
    setOnline(true)
    await settle()
    pins.inspectPin(workspaceId, pinId)
    expect(pins.inspected()?.path).toBe('/private')
    const late = deferred<ReturnType<typeof response>>()
    vi.mocked(workerPrivate.resolveCheckoutPins).mockReturnValueOnce(late.promise)
    const retry = pins.retryPin(pinId)
    pins.clearAccount()
    late.resolve(response())
    await retry
    expect(pins.inspected()).toBeUndefined()
    expect(pins.ready(pinId)).toBe(false)
    expect(pins.forWorkspace(workspaceId)[0]?.path).toBe('')
  }))

  it('keeps the newest private result when two requests finish in reverse order', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)
    const [visible, setVisible] = createSignal(true)
    const earlier = deferred<ReturnType<typeof response>>()
    const later = deferred<ReturnType<typeof response>>()
    function response(state: CheckoutPinState) {
      return create(ResolveCheckoutPinsResponseSchema, {
        locations: [
          { pinId, state, path: '/repo' },
        ],
      })
    }
    vi.mocked(workerPrivate.resolveCheckoutPins).mockReturnValueOnce(earlier.promise).mockReturnValueOnce(later.promise)
    const pins = createCheckoutPinsStore({
      online: () => true,
      visible,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    const retry = pins.retryPin(pinId)
    const replacement = response(CheckoutPinState.REPLACED)
    replacement.locations[0]!.mismatch = 'Shared Git directory path changed from "old" to "new".'
    later.resolve(replacement)
    await retry
    earlier.resolve(response(CheckoutPinState.READY))
    await settle()
    const expected = {
      workerId,
      pinId,
      path: '/repo',
      state: 'replaced',
      mismatch: 'Shared Git directory path changed from "old" to "new".',
    }
    expect(pins.forWorkspace(workspaceId)).toEqual([expected])
    expect(pins.ready(pinId)).toBe(false)
    const collapsed = deferred<ReturnType<typeof response>>()
    vi.mocked(workerPrivate.resolveCheckoutPins).mockReturnValueOnce(collapsed.promise)
    const pending = pins.retryPin(pinId)
    setVisible(false)
    collapsed.resolve(response(CheckoutPinState.READY))
    await pending
    expect(pins.forWorkspace(workspaceId)).toEqual([expected])

    // Only a fresh resolution after expanding the workspace can clear the
    // warning. A delayed response from the collapsed row cannot do it.
    const restoredReply = response(CheckoutPinState.READY)
    restoredReply.locations[0]!.git = create(CheckoutPinGitDetailsSchema, {
      repoRoot: '/repo',
      branchName: 'restored',
      originUrl: 'git@example.com:o/r.git',
      repositoryKey: 'example.com/o/r',
    })
    vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(restoredReply)
    checkoutProbes(1)
    setVisible(true)
    await settle()
    const [restored] = pins.forWorkspace(workspaceId)
    expect(restored).toMatchObject({
      state: 'ready',
      path: '/repo',
      branchName: 'restored',
      originUrl: 'git@example.com:o/r.git',
      repositoryKey: 'example.com/o/r',
    })
    expect(restored).not.toHaveProperty('mismatch')
    expect(pins.ready(pinId)).toBe(true)
  }))

  it('requires a fresh checkout verification after reconnect or stream replacement', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)
    const [online, setOnline] = createSignal(true)
    const cold = deferred<ReturnType<typeof response>>()
    const reconnect = deferred<ReturnType<typeof response>>()
    const resubscribe = deferred<ReturnType<typeof response>>()
    function response(state: CheckoutPinState, branchName?: string) {
      return create(ResolveCheckoutPinsResponseSchema, {
        locations: [
          { pinId, state, path: '/checkout', ...(branchName && { git: { repoRoot: '/checkout', repoLabel: 'checkout', branchName } }) },
        ],
      })
    }
    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockReturnValueOnce(cold.promise)
      .mockReturnValueOnce(reconnect.promise)
      .mockReturnValueOnce(resubscribe.promise)
    checkoutProbes(2)
    const pins = createCheckoutPinsStore({
      online,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({ path: '', state: 'loading' })
    await settle()
    cold.resolve(response(CheckoutPinState.READY, 'main'))
    await settle()
    expect(pins.ready(pinId)).toBe(true)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({
      path: '/checkout',
      state: 'ready',
      gitToplevel: '/checkout',
      repoLabel: 'checkout',
      branchName: 'main',
    })

    setOnline(false)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({
      path: '/checkout',
      state: 'offline',
      classified: true,
      gitToplevel: '/checkout',
      repoLabel: 'checkout',
      branchName: 'main',
    })
    expect(pins.ready(pinId)).toBe(false)
    setOnline(true)
    await settle()
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({
      path: '/checkout',
      state: 'loading',
      gitToplevel: '/checkout',
      repoLabel: 'checkout',
      branchName: 'main',
    })
    expect(pins.ready(pinId)).toBe(false)
    reconnect.resolve(response(CheckoutPinState.READY, 'reconnected'))
    await settle()
    expect(pins.ready(pinId)).toBe(true)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({
      path: '/checkout',
      state: 'ready',
      branchName: 'reconnected',
    })

    pins.refreshWorker(workerId)
    expect(pins.ready(pinId)).toBe(false)
    resubscribe.resolve(response(CheckoutPinState.REPLACED))
    await settle()
    expect(pins.forWorkspace(workspaceId)[0]).toEqual({
      workerId,
      pinId,
      path: '/checkout',
      state: 'replaced',
    })
    expect(pins.ready(pinId)).toBe(false)
  }))

  it('preserves last-known git metadata on transient resolve or git probe failures and clears it on missing or inaccessible', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)
    function response(state: CheckoutPinState, path = '/checkout', branchName = 'main', withGit = true) {
      return create(ResolveCheckoutPinsResponseSchema, {
        locations: [
          {
            pinId,
            state,
            path,
            ...(state === CheckoutPinState.READY && withGit && { git: { repoRoot: path, repoLabel: 'checkout', branchName } }),
          },
        ],
      })
    }
    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(response(CheckoutPinState.READY))
      .mockRejectedValueOnce(new Error('transient rpc error'))
      .mockResolvedValueOnce(response(CheckoutPinState.UNKNOWN, ''))
      .mockResolvedValueOnce(response(CheckoutPinState.READY, '/checkout', 'main', false))
      .mockResolvedValueOnce(response(CheckoutPinState.READY, '/checkout', 'main', false))
      .mockResolvedValueOnce(response(CheckoutPinState.MISSING))
      .mockResolvedValueOnce(response(CheckoutPinState.READY, '/checkout', 'recovered'))
      .mockResolvedValueOnce(response(CheckoutPinState.INACCESSIBLE))
    vi.mocked(workerGit.resolveCheckoutRoots)
      .mockRejectedValueOnce(new Error('git probe timed out'))
      .mockImplementationOnce(async (_, request) => discovery(request.workingDirs, GitCheckoutDiscovery.UNSPECIFIED))

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    expect(pins.ready(pinId)).toBe(true)
    expect(workerGit.resolveCheckoutRoots).not.toHaveBeenCalled()

    const expectedMeta = {
      workerId,
      pinId,
      path: '/checkout',
      gitToplevel: '/checkout',
      repoLabel: 'checkout',
      branchName: 'main',
      state: 'unknown',
    }

    // 1. resolveCheckoutPins rejects -> keeps last-known git metadata with state 'unknown'.
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject(expectedMeta)
    expect(pins.ready(pinId)).toBe(false)

    // 2. resolveCheckoutPins returns UNKNOWN with empty path -> keeps last-known path & metadata.
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject(expectedMeta)
    expect(pins.ready(pinId)).toBe(false)

    // 3. The checkout probe rejects -> keeps last-known metadata with state 'unknown'.
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject(expectedMeta)
    expect(pins.ready(pinId)).toBe(false)

    // 4. The checkout probe omits a discovery proof -> keeps last-known metadata with state 'unknown'.
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject(expectedMeta)
    expect(pins.ready(pinId)).toBe(false)

    // 5. Affirmative MISSING clears git metadata.
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]).toEqual({
      workerId,
      pinId,
      path: '/checkout',
      state: 'missing',
    })
    expect(pins.ready(pinId)).toBe(false)

    // 6. Recover to READY, then affirmative INACCESSIBLE clears git metadata.
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({
      state: 'ready',
      gitToplevel: '/checkout',
      branchName: 'recovered',
    })
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]).toEqual({
      workerId,
      pinId,
      path: '/checkout',
      state: 'inaccessible',
    })
    expect(pins.ready(pinId)).toBe(false)
  }))

  it.each(['committed', 'unknown'] as const)('limits offline removal to observed pins when a remove command is %s', outcome => withTestLayoutBridge(async (harness) => {
    const { workspaceId } = harness
    const other = generateId()
    seedWorkspace(harness, other, generateId())
    const workerId = generateId()
    const sibling = generateId()
    addConfirmedPin(harness, other, sibling, workerId)
    const ids = Array.from({ length: 3 }, () => generateId())
    for (const pinId of ids)
      addConfirmedPin(harness, workspaceId, pinId, workerId)

    let callIndex = 0
    const seen: { workspaceId: string, pinId: string }[] = []
    harness.onCommit = async (cmd) => {
      if (cmd.kind.case === 'removeCheckoutPin')
        seen.push({ workspaceId: cmd.kind.value.workspaceId, pinId: cmd.kind.value.pinId })
      callIndex++
      if (callIndex === 2 && outcome === 'unknown')
        return { kind: 'unknown', idempotencyKey: `ik-${callIndex}` }
      return {
        kind: 'committed',
        value: create(LayoutCommandCommittedSchema, {
          rev: BigInt(callIndex),
        }),
      }
    }
    const pins = createCheckoutPinsStore({
      online: () => false,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await pins.removePins(workspaceId, [])
    await pins.removePins(workspaceId, [
      sibling,
      generateId(),
    ])
    expect(seen).toEqual([])
    const removal = pins.removePins(workspaceId, [sibling, ...ids, ids[0]!])
    if (outcome === 'unknown') {
      await expect(removal).rejects.toThrow(`confirmed removal of 1 of ${ids.length} pins`)
      expect(seen).toEqual([
        { workspaceId, pinId: ids[0]! },
        { workspaceId, pinId: ids[1]! },
      ])
    }
    else {
      await removal
      expect(seen).toEqual(ids.map(pinId => ({ workspaceId, pinId })))
    }
    expect(MAX_ARTIFACT_BATCH).toBeGreaterThan(0)
  }, {
    workspaceId: generateId(),
  }))

  it('does not submit a prepared pin after the review is cancelled', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId } = harness
    const onCommit = vi.fn()
    harness.onCommit = onCommit
    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    let current = true
    vi.mocked(workerPrivate.prepareCheckoutPin).mockResolvedValueOnce(create(PrepareCheckoutPinResponseSchema, {
      pinId: generateId(),
    }))
    const pending = pins.preparePin(workspaceId, generateId(), '/path', () => current)
    current = false
    await pending
    expect(onCommit).not.toHaveBeenCalled()
  }))
})

describe('pin inspection', () => {
  it('selects the workspace before inspecting its exact pin and reports a failed status probe as unknown', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)
    const [active, setActive] = createSignal('another-workspace')
    const selectWorkspace = vi.fn((id: string) => setActive(id))
    const repoGit = createRepoGitStore()
    const response = create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId, state: CheckoutPinState.READY, path: '/repo', git: { branchName: 'dev' } },
      ],
    })
    vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(response).mockResolvedValueOnce(response)
    vi.mocked(workerGit.getGitFileStatus)
      .mockResolvedValueOnce(create(GetGitFileStatusResponseSchema, {
        repoRoot: '/repo',
        status: { toplevel: '/repo' },
      }))
      .mockRejectedValueOnce(new Error('Status unavailable'))
    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      inspectable: id => active() === id,
      selectWorkspace,
      repoGit,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    pins.inspectPin(workspaceId, pinId)
    expect(selectWorkspace).toHaveBeenCalledExactlyOnceWith(workspaceId)
    expect(pins.inspected()?.pinId).toBe(pinId)
    await settle()
    expect(workerGit.getGitFileStatus).toHaveBeenCalledWith(workerId, { path: '/repo' })
    expect(pins.ready(pinId)).toBe(true)

    await pins.refreshInspection()
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({
      path: '/repo',
      gitToplevel: '/repo',
      branchName: 'dev',
      state: 'unknown',
    })
    expect(pins.inspected()).toBeUndefined()
    await pins.retryPin(pinId)
    expect(pins.ready(pinId)).toBe(true)
  }))

  it('refreshes only on explicit visible inspection, skips overlap and stops on collapse', async () => {
    vi.useFakeTimers({
      toFake: ['setInterval', 'clearInterval'],
    })
    try {
      await withTestLayoutBridge(async (harness) => {
        const { workspaceId } = harness
        const workerId = generateId()
        const pinId = generateId()
        addConfirmedPin(harness, workspaceId, pinId, workerId)
        const [visible, setVisible] = createSignal(true)
        const status = deferred<undefined>()
        const repoGit = createRepoGitStore()
        const refresh = vi.spyOn(repoGit, 'refresh').mockReturnValueOnce(status.promise).mockResolvedValue(undefined)
        vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(create(ResolveCheckoutPinsResponseSchema, {
          locations: [
            { pinId, state: CheckoutPinState.READY, path: '/repo', git: { branchName: 'dev' } },
          ],
        }))
        const pins = createCheckoutPinsStore({
          online: () => true,
          visible,
          repoGit,
          retryablePinEdits: () => [],
          retryPinEdit: vi.fn(),
        })
        await settle()
        expect(refresh).not.toHaveBeenCalled()
        pins.inspectPin(workspaceId, pinId)
        expect(refresh).toHaveBeenCalledOnce()
        await vi.advanceTimersByTimeAsync(5000)
        expect(refresh).toHaveBeenCalledOnce()
        status.resolve(undefined)
        await settle()
        await vi.advanceTimersByTimeAsync(5000)
        expect(refresh).toHaveBeenCalledTimes(2)
        setVisible(false)
        await vi.advanceTimersByTimeAsync(10000)
        expect(refresh).toHaveBeenCalledTimes(2)
        expect(pins.inspected()).toBeUndefined()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('resolves worker pins in collapsed workspaces and returns only live paths for that worker', () => withTestLayoutBridge(async (harness) => {
    const { workspaceId } = harness
    const workerA = generateId()
    const workerB = generateId()
    const pinReady = generateId()
    const pinMissing = generateId()
    const pinOtherWorker = generateId()
    addConfirmedPin(harness, workspaceId, pinReady, workerA)
    addConfirmedPin(harness, workspaceId, pinMissing, workerA)
    addConfirmedPin(harness, workspaceId, pinOtherWorker, workerB)

    vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId: pinReady, state: CheckoutPinState.READY, path: '/work/wt-1', git: { branchName: 'feat' } },
        { pinId: pinMissing, state: CheckoutPinState.MISSING, path: '/work/wt-gone' },
      ],
    }))
    checkoutProbes(1)

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => false,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })

    await settle()
    expect(pins.pinnedPathsForWorker(workerA)).toEqual([])

    pins.resolveWorkerPins(workerA)
    await settle()
    expect(pins.pinnedPathsForWorker(workerA)).toEqual(['/work/wt-1'])
    expect(pins.pinnedPathsForWorker(workerB)).toEqual([])
  }))

  it('re-verifies an unknown pin on demand, tracks isResolving, and coalesces concurrent callers', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)

    const recovery = deferred<ReturnType<typeof readyResponse>>()
    function readyResponse() {
      return create(ResolveCheckoutPinsResponseSchema, {
        locations: [
          { pinId, state: CheckoutPinState.READY, path: '/repo' },
        ],
      })
    }

    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(readyResponse())
      .mockRejectedValueOnce(new Error('transient reconnect error'))
      .mockReturnValueOnce(recovery.promise)
    vi.mocked(workerGit.getGitInfo)
      .mockResolvedValueOnce(create(GetGitInfoResponseSchema, {
        isGitRepo: true,
        repoRoot: '/repo',
        repoDirName: 'repo',
        currentBranch: 'main',
      }))
      .mockResolvedValueOnce(create(GetGitInfoResponseSchema, {
        isGitRepo: true,
        repoRoot: '/repo',
        repoDirName: 'repo',
        currentBranch: 'main',
      }))

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    expect(pins.ready(pinId)).toBe(true)

    // A transient failure leaves the pin cached as unknown with its path intact.
    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({ path: '/repo', gitToplevel: '/repo', state: 'unknown' })
    expect(pins.ready(pinId)).toBe(false)
    expect(pins.isResolving(pinId)).toBe(false)

    // Two concurrent ensureResolved calls coalesce onto one RPC and report isResolving while in flight.
    const callsBefore = vi.mocked(workerPrivate.resolveCheckoutPins).mock.calls.length
    const first = pins.ensureResolved(pinId)
    const second = pins.ensureResolved(pinId)
    expect(pins.isResolving(pinId)).toBe(true)
    expect(vi.mocked(workerPrivate.resolveCheckoutPins)).toHaveBeenCalledTimes(callsBefore + 1)

    recovery.resolve(readyResponse())
    await Promise.all([first, second])
    expect(pins.isResolving(pinId)).toBe(false)
    expect(pins.ready(pinId)).toBe(true)

    // Already ready: ensureResolved issues no further RPC.
    await pins.ensureResolved(pinId)
    expect(vi.mocked(workerPrivate.resolveCheckoutPins)).toHaveBeenCalledTimes(callsBefore + 1)
  }))

  it('re-verifies an invalidated collapsed-workspace pin without cancelling on unrelated visibility changes', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const otherWorkspaceId = generateId()
    seedWorkspace(harness, otherWorkspaceId, generateId())
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)

    const [expanded, setExpanded] = createSignal(true)
    const [otherExpanded, setOtherExpanded] = createSignal(false)
    const pending = deferred<ReturnType<typeof readyResponse>>()
    function readyResponse() {
      return create(ResolveCheckoutPinsResponseSchema, {
        locations: [
          { pinId, state: CheckoutPinState.READY, path: '/repo' },
        ],
      })
    }

    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(readyResponse())
      .mockReturnValueOnce(pending.promise)
    vi.mocked(workerGit.getGitInfo).mockResolvedValue(create(GetGitInfoResponseSchema, {
      isGitRepo: true,
      repoRoot: '/repo',
      repoDirName: 'repo',
      currentBranch: 'main',
    }))

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: id => (id === workspaceId ? expanded() : otherExpanded()),
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    expect(pins.ready(pinId)).toBe(true)

    // Collapse the workspace, then refresh the Worker: pin drops to idle loading.
    setExpanded(false)
    pins.refreshWorker(workerId)
    expect(pins.forWorkspace(workspaceId)[0]).toMatchObject({ path: '/repo', gitToplevel: '/repo', state: 'loading' })
    expect(pins.ready(pinId)).toBe(false)
    expect(pins.isResolving(pinId)).toBe(false)

    // On-demand verification runs while collapsed and survives unrelated sidebar toggles.
    const verify = pins.ensureResolved(pinId)
    expect(pins.isResolving(pinId)).toBe(true)
    setOtherExpanded(true)
    expect(pins.isResolving(pinId)).toBe(true)

    pending.resolve(readyResponse())
    await verify
    expect(pins.isResolving(pinId)).toBe(false)
    expect(pins.ready(pinId)).toBe(true)
  }))

  it('does not auto-retry affirmative disk failures, offline Workers, or unpinned IDs in ensureResolved', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const [online, setOnline] = createSignal(true)
    const missingPin = generateId()
    const replacedPin = generateId()
    const inaccessiblePin = generateId()
    const offlinePin = generateId()
    for (const id of [missingPin, replacedPin, inaccessiblePin, offlinePin])
      addConfirmedPin(harness, workspaceId, id, workerId)

    vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId: missingPin, state: CheckoutPinState.MISSING, path: '/missing' },
        { pinId: replacedPin, state: CheckoutPinState.REPLACED, path: '/replaced' },
        { pinId: inaccessiblePin, state: CheckoutPinState.INACCESSIBLE, path: '/inaccessible' },
        { pinId: offlinePin, state: CheckoutPinState.UNKNOWN, path: '' },
      ],
    }))

    const pins = createCheckoutPinsStore({
      online,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    const callsAfterInitial = vi.mocked(workerPrivate.resolveCheckoutPins).mock.calls.length

    await pins.ensureResolved(missingPin)
    await pins.ensureResolved(replacedPin)
    await pins.ensureResolved(inaccessiblePin)
    await pins.ensureResolved(generateId())
    expect(vi.mocked(workerPrivate.resolveCheckoutPins)).toHaveBeenCalledTimes(callsAfterInitial)

    setOnline(false)
    await pins.ensureResolved(offlinePin)
    expect(pins.isResolving(offlinePin)).toBe(false)
    expect(vi.mocked(workerPrivate.resolveCheckoutPins)).toHaveBeenCalledTimes(callsAfterInitial)
  }))

  it('retries visible unknown pins when returning to foreground and clears isResolving on clearAccount', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)

    const readyResponse = create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId, state: CheckoutPinState.READY, path: '/repo' },
      ],
    })
    const held = deferred<typeof readyResponse>()

    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(readyResponse)
      .mockRejectedValueOnce(new Error('transient error'))
      .mockResolvedValueOnce(readyResponse)
      .mockReturnValueOnce(held.promise)
    vi.mocked(workerGit.getGitInfo).mockResolvedValue(create(GetGitInfoResponseSchema, {
      isGitRepo: true,
      repoRoot: '/repo',
      repoDirName: 'repo',
      currentBranch: 'main',
    }))

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    expect(pins.ready(pinId)).toBe(true)

    await pins.retryPin(pinId)
    expect(pins.forWorkspace(workspaceId)[0]?.state).toBe('unknown')
    expect(pins.ready(pinId)).toBe(false)

    // Hide then restore the browser tab: visible unknown pin recovers automatically.
    const hiddenDesc = Object.getOwnPropertyDescriptor(document, 'hidden')
    try {
      Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
      document.dispatchEvent(new Event('visibilitychange'))
      Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
      document.dispatchEvent(new Event('visibilitychange'))
      await settle()
      expect(pins.ready(pinId)).toBe(true)
    }
    finally {
      if (hiddenDesc)
        Object.defineProperty(document, 'hidden', hiddenDesc)
      else
        Reflect.deleteProperty(document, 'hidden')
    }

    // clearAccount clears isResolving for any in-flight verification.
    const retry = pins.retryPin(pinId)
    expect(pins.isResolving(pinId)).toBe(true)
    pins.clearAccount()
    expect(pins.isResolving(pinId)).toBe(false)
    held.resolve(readyResponse)
    await retry
  }))

  it('re-verifies an unknown pin when inspectPin is invoked on it', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)

    const readyResponse = create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId, state: CheckoutPinState.READY, path: '/repo' },
      ],
    })
    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(readyResponse)
      .mockRejectedValueOnce(new Error('transient'))
      .mockResolvedValueOnce(readyResponse)
    vi.mocked(workerGit.getGitInfo).mockResolvedValue(create(GetGitInfoResponseSchema, {
      isGitRepo: true,
      repoRoot: '/repo',
      repoDirName: 'repo',
      currentBranch: 'main',
    }))

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    await pins.retryPin(pinId)
    expect(pins.ready(pinId)).toBe(false)

    pins.inspectPin(workspaceId, pinId)
    expect(pins.inspected()).toBeUndefined()
    await settle()
    expect(pins.ready(pinId)).toBe(true)
  }))

  it('keeps isResolving true across superseding retryPin and clears it on disconnect or unpin', () => withTestLayoutBridge(async (harness) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const { workspaceId } = harness
    const workerId = generateId()
    const pinId = generateId()
    addConfirmedPin(harness, workspaceId, pinId, workerId)

    const readyResponse = create(ResolveCheckoutPinsResponseSchema, {
      locations: [
        { pinId, state: CheckoutPinState.READY, path: '/repo' },
      ],
    })
    const first = deferred<typeof readyResponse>()
    const second = deferred<typeof readyResponse>()
    const third = deferred<typeof readyResponse>()
    const fourth = deferred<typeof readyResponse>()

    vi.mocked(workerPrivate.resolveCheckoutPins)
      .mockResolvedValueOnce(readyResponse)
      .mockRejectedValueOnce(new Error('transient'))
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)
      .mockReturnValueOnce(third.promise)
      .mockReturnValueOnce(fourth.promise)
    vi.mocked(workerGit.getGitInfo).mockResolvedValue(create(GetGitInfoResponseSchema, {
      isGitRepo: true,
      repoRoot: '/repo',
      repoDirName: 'repo',
      currentBranch: 'main',
    }))

    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    await settle()
    await pins.retryPin(pinId)

    // Superseding retryPin keeps isResolving true even after the earlier request settles first.
    const earlier = pins.ensureResolved(pinId)
    const newer = pins.retryPin(pinId)
    expect(pins.isResolving(pinId)).toBe(true)
    first.resolve(readyResponse)
    await earlier
    expect(pins.isResolving(pinId)).toBe(true)
    expect(pins.ready(pinId)).toBe(false)
    second.resolve(readyResponse)
    await newer
    expect(pins.isResolving(pinId)).toBe(false)
    expect(pins.ready(pinId)).toBe(true)

    // Disconnecting the Worker immediately clears isResolving during an in-flight refresh.
    pins.refreshWorker(workerId)
    expect(pins.isResolving(pinId)).toBe(true)
    pins.disconnectWorker(workerId)
    expect(pins.isResolving(pinId)).toBe(false)
    third.resolve(readyResponse)
    await settle()
    expect(pins.ready(pinId)).toBe(false)

    // Reconnecting starts a fresh verification; unpinning cancels it and clears isResolving.
    pins.reconnectWorker(workerId)
    expect(pins.isResolving(pinId)).toBe(true)
    removeConfirmedPin(harness, workspaceId, pinId)
    expect(pins.isResolving(pinId)).toBe(false)
    fourth.resolve(readyResponse)
    await settle()
    expect(pins.ready(pinId)).toBe(false)
  }))
})
