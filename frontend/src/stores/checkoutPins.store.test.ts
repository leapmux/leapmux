import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { workerGit, workerPrivate } from '~/api/workerRpc'
import { MAX_ARTIFACT_BATCH } from '~/generated/contracts/artifacts'
import { GetGitInfoResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { CheckoutPinSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { CheckoutPinState, PrepareCheckoutPinResponseSchema, ResolveCheckoutPinsResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { getCRDTBridge } from '~/lib/crdt/bridge'
import { addCheckoutPin, generateId, newBatch } from '~/lib/crdt/ops'
import { deferred, settle } from '~/test-support/async'
import { seedWorkspace, withTestBridge } from '~/test-support/crdtBridge'
import { createCheckoutPinsStore } from './checkoutPins.store'
import { createRepoGitStore } from './repoGit.store'

vi.mock('~/api/workerRpc', () => ({
  workerPrivate: {
    prepareCheckoutPin: vi.fn(),
    resolveCheckoutPins: vi.fn(),
  },
  workerGit: {
    getGitInfo: vi.fn(async () => ({ isGitRepo: false })),
  },
}))

describe('checkoutPins', () => {
  it('waits for Hub membership before resolving or using a pending pin', () => withTestBridge(async ({ workspaceId, pending }) => {
    const bridge = getCRDTBridge()!
    const workerId = generateId()
    const pinId = generateId()
    const [epoch, update] = createSignal(0)
    bridge.confirmedState = () => {
      epoch()
      return pending.state.confirmedState
    }
    pending.submit(newBatch([
      addCheckoutPin({
        clock: pending.clock,
        originClientId: bridge.originClientId(),
      }, workspaceId, workerId, pinId),
    ]))
    const spec = bridge.speculativeState()!.workspaces[workspaceId]!
    const confirmed = pending.state.confirmedState.workspaces[workspaceId]!
    expect(spec).not.toBe(confirmed)
    expect(spec.pins[pinId]?.workerId).toBe(workerId)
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
    confirmed.pins[pinId] = create(CheckoutPinSchema, { workerId })
    update(1)
    await settle()
    expect(pins.hasPin(workspaceId, pinId)).toBe(true)
    expect(pins.pendingAddition(workspaceId)).toBe(false)
    expect(pins.ready(pinId)).toBe(true)
  }, {
    workspaceId: generateId(),
  }))

  it('forgets a delayed private reply after unpin and isolates the next account', () => withTestBridge(async ({ workspaceId }) => {
    vi.mocked(workerPrivate.resolveCheckoutPins).mockClear()
    const bridge = getCRDTBridge()!
    const [online, setOnline] = createSignal(false)
    const workerId = generateId()
    const pinId = generateId()
    const membership = bridge.speculativeState()!.workspaces[workspaceId]!.pins
    const [revision, change] = createSignal(0)
    membership[pinId] = create(CheckoutPinSchema, { workerId })
    bridge.confirmedState = () => {
      revision()
      return bridge.speculativeState()
    }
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
    delete membership[pinId]
    change(1)
    held.resolve(response())
    await settle()
    expect(pins.forWorkspace(workspaceId)).toEqual([])
    setOnline(false)
    membership[pinId] = create(CheckoutPinSchema, { workerId })
    change(2)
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

  it.each(['committed', 'unknown'] as const)('limits offline removal to observed pins when the second batch is %s', outcome => withTestBridge(async (harness) => {
    const { workspaceId, pending } = harness
    const other = generateId()
    seedWorkspace(harness, other, generateId())
    const state = pending.state.confirmedState
    const workerId = generateId()
    const sibling = generateId()
    state.workspaces[other]!.pins[sibling] = create(CheckoutPinSchema, { workerId })
    const ids = Array.from({ length: 2 * MAX_ARTIFACT_BATCH + 1 }, () => generateId())
    for (const pinId of ids)
      state.workspaces[workspaceId]!.pins[pinId] = create(CheckoutPinSchema, { workerId })

    const bridge = getCRDTBridge()!
    bridge.confirmedState = () => state
    const commit = vi.fn<NonNullable<typeof bridge.commit>>()
      .mockResolvedValueOnce({ kind: 'committed' })
      .mockResolvedValueOnce({ kind: outcome })
      .mockResolvedValue({ kind: 'committed' })
    bridge.commit = commit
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
    expect(commit).not.toHaveBeenCalled()
    const removal = pins.removePins(workspaceId, [sibling, ...ids, ids[0]!])
    if (outcome === 'unknown') {
      await expect(removal).rejects.toThrow(`confirmed removal of ${MAX_ARTIFACT_BATCH} of ${ids.length} pins`)
      expect(commit).toHaveBeenCalledTimes(2)
    }
    else {
      await removal
      expect(commit).toHaveBeenCalledTimes(3)
    }
    for (const [index, [batch]] of commit.mock.calls.entries()) {
      const start = index * MAX_ARTIFACT_BATCH
      expect(batch.ops.map(op => op.body)).toMatchObject(ids.slice(start, start + MAX_ARTIFACT_BATCH).map(pinId => ({
        case: 'removeCheckoutPin',
        value: { workspaceId, pinId },
      })))
    }
  }, {
    workspaceId: generateId(),
  }))

  it('does not submit a prepared pin after the review is cancelled', () => withTestBridge(async ({ workspaceId }) => {
    const bridge = getCRDTBridge()!
    bridge.confirmedState = bridge.speculativeState
    const commit = vi.fn()
    bridge.commit = commit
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
    expect(commit).not.toHaveBeenCalled()
  }))
})

describe('pin inspection', () => {
  it('refreshes only on explicit visible inspection, skips overlap and stops on collapse', async () => {
    vi.useFakeTimers({
      toFake: ['setInterval', 'clearInterval'],
    })
    try {
      await withTestBridge(async ({ workspaceId }) => {
        const bridge = getCRDTBridge()!
        bridge.confirmedState = bridge.speculativeState
        const workerId = generateId()
        const pinId = generateId()
        bridge.speculativeState()!.workspaces[workspaceId]!.pins[pinId] = create(CheckoutPinSchema, { workerId })
        const [visible, setVisible] = createSignal(true)
        const status = deferred<undefined>()
        const repoGit = createRepoGitStore()
        const refresh = vi.spyOn(repoGit, 'refresh').mockReturnValueOnce(status.promise).mockResolvedValue(undefined)
        vi.mocked(workerPrivate.resolveCheckoutPins).mockResolvedValueOnce(create(ResolveCheckoutPinsResponseSchema, {
          locations: [
            { pinId, state: CheckoutPinState.READY, path: '/repo' },
          ],
        }))
        vi.mocked(workerGit.getGitInfo).mockResolvedValueOnce(create(GetGitInfoResponseSchema, { isGitRepo: true, currentBranch: 'dev' }))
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
})
