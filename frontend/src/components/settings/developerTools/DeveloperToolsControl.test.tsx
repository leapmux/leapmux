import type { SetupReceipt } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { IDBFactory, IDBObjectStore } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SetupAction, SetupOutcome, SetupReceiptSchema, SetupRecovery, SetupRunState } from '~/generated/proto/leapmux/v1/setup_pb'
import { listSetupBatches, resetBrowserStorageForTests, setStorageAccountForTests, storageAccountId } from '~/lib/browserStorage'
import { currentWorkerTrustScope, setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/developerTools'
import { DeveloperToolsControl } from './DeveloperToolsControl'

const { apply, get, retire, preview, verify, fleet } = vi.hoisted(() => ({
  fleet: {
    ids: ['one', 'two'],
    offline: new Set<string>(),
  },
  verify: vi.fn(),
  apply: vi.fn(),
  get: vi.fn(),
  retire: vi.fn(),
  preview: vi.fn(),
}))
vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({ workerTrustScope: currentWorkerTrustScope }),
}))
vi.mock('~/api/developerTools', async (load) => {
  const actual = await load<typeof import('~/api/developerTools')>()
  return {
    ...actual,
    inspectDestinations: async () => fleet.ids.map(id => ({
      route: id,
      workerId: id,
      label: id,
      ...(fleet.offline.has(id)
        ? {}
        : {
            inventory: setupHost(id),
          }),
      online: !fleet.offline.has(id),
    })),
    setupClient: (id: string) => ({
      previewSetup: (req: unknown) => preview(id, req),
      applySetup: (req: unknown) => apply(id, req),
      getSetupResult: (req: unknown) => get(id, req),
      retireSetup: (req: unknown) => retire(id, req),
      verifySetup: (req: unknown) => verify(id, req),
      listSetupResults: () => ({ results: [], nextCursor: '' }),
    }),
  }
})

let detach: () => void
let sessionLifetime: AbortController
beforeEach(() => {
  vi.stubGlobal('indexedDB', new IDBFactory())
  resetBrowserStorageForTests()
  setStorageAccountForTests('setup-user')
  fleet.ids = ['one', 'two']
  fleet.offline.clear()
  sessionLifetime = new AbortController()
  const scope = {
    userId: 'setup-user',
    storageAccount: storageAccountId(),
    generation: 1,
    signal: sessionLifetime.signal,
  }
  detach = setWorkerTrustScopeReader(() => scope)
  vi.clearAllMocks()
  preview.mockImplementation((id: string) => ({
    destinationId: id,
    reviewDigest: 'digest',
    notes: [],
    changes: [
      {
        id: 'one',
        precondition: 'observed',
        actionable: true,
        summary: 'Install commands',
        paths: [],
        retainedFiles: [],
        filesJoiningUpdates: [],
        filesLeavingUpdates: [],
      },
    ],
  }))
})
afterEach(() => {
  cleanup()
  detach()
  resetBrowserStorageForTests()
  vi.unstubAllGlobals()
})
async function reviewBoth() {
  await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
  fireEvent.click(screen.getByLabelText('Select all available'))
  fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
  fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
  return screen.findByRole('button', { name: 'Apply selected' })
}

describe('DeveloperToolsControl', () => {
  it('reviews only the Worker startup preference from single-machine status', async () => {
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
    fireEvent.click(screen.getByTestId('setup-destination-one'))
    fireEvent.click(screen.getByText(/Agent Skills · No resources detected/))
    fireEvent.click(screen.getByRole('button', { name: 'Review enabling startup updates' }))
    await screen.findByRole('button', { name: 'Apply selected' })
    expect(preview).toHaveBeenCalledTimes(1)
    const [worker, request] = preview.mock.calls[0]!
    expect(worker).toBe('one')
    expect(request.intent.tools).toEqual([])
    expect(request.intent.changes).toHaveLength(1)
    expect(request.intent.changes[0]).toMatchObject({
      key: {
        option: { case: 'startupUpdates' },
      },
      selected: true,
    })
  })

  it('refuses Apply before any dispatch when the browser cannot commit the reviewed membership', async () => {
    render(() => <DeveloperToolsControl />)
    const button = await reviewBoth()
    const fail = vi.spyOn(IDBObjectStore.prototype, 'add').mockImplementationOnce(() => {
      throw new DOMException('Setup store is full.', 'QuotaExceededError')
    })
    try {
      fireEvent.click(button)
      expect(await screen.findByRole('alert')).toHaveTextContent(/store is full/i)
      expect(apply).not.toHaveBeenCalled()
      expect(await listSetupBatches(storageAccountId()!)).toEqual([])
    }
    finally {
      fail.mockRestore()
    }
  })

  it('checks the initiating session before each later dispatch in a large batch', async () => {
    fleet.ids = ['one', 'two', 'three', 'four', 'five']
    const first = deferred<void>()
    apply.mockImplementation(async (id, req) => {
      await first.promise
      return {
        receipt: create(SetupReceiptSchema, { destinationId: id, operationId: req.operationId }),
      }
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    await waitFor(() => expect(apply).toHaveBeenCalledTimes(4))
    sessionLifetime.abort()
    first.resolve()
    await screen.findByRole('alert')
    expect(apply.mock.calls.map(([id]) => id)).toEqual(['one', 'two', 'three', 'four'])
    expect((await listSetupBatches(storageAccountId()!))[0]?.destinations).toHaveLength(5)
  })

  it('inspects an excluded Worker after reconnection without dispatching the earlier Apply to it', async () => {
    fleet.offline.add('two')
    apply.mockImplementation((id, req) => ({
      receipt: create(SetupReceiptSchema, { destinationId: id, operationId: req.operationId }),
    }))
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
    fireEvent.click(screen.getByTestId('setup-destination-one'))
    fireEvent.click(screen.getByTestId('setup-destination-two'))
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    const confirm = await screen.findByRole('button', { name: 'Apply selected' })
    await waitFor(() => expect(confirm).toBeEnabled())
    fireEvent.click(confirm)
    const inspect = await screen.findByRole('button', { name: 'Inspect destination' })
    await waitFor(() => expect(inspect).toBeEnabled())
    fleet.offline.delete('two')
    fireEvent.click(inspect)
    await waitFor(() => expect(screen.getByTestId('setup-destination-two')).toBeChecked())
    expect(screen.getByTestId('setup-destination-one')).not.toBeChecked()
    expect(apply.mock.calls.map(([id]) => id)).toEqual(['one'])
  })

  it('keeps the blocked preview item beside a successful sibling and sends no empty Apply', async () => {
    preview.mockImplementation(id => ({
      destinationId: id,
      reviewDigest: 'signed',
      changes: [
        {
          id: 'item',
          precondition: 'p',
          actionable: id === 'one',
          summary: id === 'one'
            ? 'Install command'
            : 'PowerShell profile needs review',
          paths: [`${id}/file`],
          outcome: id === 'one'
            ? SetupOutcome.NOT_STARTED
            : SetupOutcome.NEEDS_REVIEW,
          nextAction: id === 'one'
            ? SetupRecovery.UNSPECIFIED
            : SetupRecovery.RESOLVE_PROFILE,
          retainedFiles: [],
          filesLeavingUpdates: [],
          filesJoiningUpdates: [],
        },
      ],
      notes: [],
    }))
    apply.mockImplementation((id, req) => ({
      receipt: create(SetupReceiptSchema, { destinationId: id, operationId: req.operationId }),
    }))
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    await screen.findByRole('heading', { name: 'Results by destination' })
    expect(screen.getByText('PowerShell profile needs review')).toBeVisible()
    expect(screen.getByText('two/file')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Inspect profile' })).toBeEnabled()
    expect(apply.mock.calls.map(([id]) => id)).toEqual(['one'])
  })

  it.each([
    {
      kind: 'interrupted',
      state: SetupRunState.INTERRUPTED,
      outcome: SetupOutcome.NOT_STARTED,
      recovery: SetupRecovery.RESUME,
    },
    {
      kind: 'failed',
      state: SetupRunState.COMPLETE,
      outcome: SetupOutcome.FAILED,
      recovery: SetupRecovery.VERIFY,
    },
  ])('retries a $kind standalone verification without resuming or using its UUID as an Apply parent', async ({ state, outcome, recovery }) => {
    const receipts = new Map<string, SetupReceipt>()
    verify.mockImplementation((id, req) => {
      const first = receipts.size === 0
      const receipt = create(SetupReceiptSchema, {
        verificationParentOperationId: req.parentOperationId,
        destinationId: id,
        operationId: req.operationId,
        state: first ? state : SetupRunState.COMPLETE,
        items: [
          {
            action: SetupAction.VERIFY_SHELL,
            detail: first ? 'Standalone probe needs another run' : 'Standalone probe succeeded',
            resourceId: req.resourceId,
            expectedRevision: req.resourceRevision,
            verifiedRevision: first ? '' : req.resourceRevision,
            outcome: first ? outcome : SetupOutcome.APPLIED,
            nextAction: first ? recovery : SetupRecovery.UNSPECIFIED,
          },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    get.mockImplementation((_id, req) => ({
      receipt: receipts.get(req.operationId),
    }))
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
    fireEvent.click(screen.getByTestId('setup-destination-one'))
    fireEvent.click(screen.getByText(/Shell completion ·/))
    fireEvent.click(screen.getByRole('button', { name: 'Verify both commands' }))
    const retry = await screen.findByRole('button', { name: 'Retry verification' })
    expect(screen.queryByRole('button', { name: 'Resume approved changes' })).toBeNull()
    await waitFor(() => expect(retry).toBeEnabled())
    fireEvent.click(retry)
    await screen.findByText('Standalone probe succeeded')
    expect(screen.getByText(/0 of 1 destinations have steps/)).toBeVisible()
    expect(verify.mock.calls.map(([, req]) => req.parentOperationId)).toEqual(['', ''])
    expect(verify.mock.calls[0]![1].operationId).not.toBe(verify.mock.calls[1]![1].operationId)
    expect(await listSetupBatches(storageAccountId()!)).toHaveLength(1)
  })

  it('keeps an unconfirmed child UUID on the original Worker and retires it without reapplying either machine', async () => {
    const receipts = new Map<string, SetupReceipt>()
    const makeReceipt = (id: string, op: string, state: SetupRunState) => create(SetupReceiptSchema, {
      destinationId: id,
      operationId: op,
      state,
      items: state === SetupRunState.RETIRED
        ? []
        : [
            {
              detail: `${id} installation`,
              resourceId: 'profile',
              expectedRevision: 'r',
              nextAction: id === 'one'
                ? SetupRecovery.VERIFY
                : SetupRecovery.MANUAL_LINK,
            },
          ],
    })
    apply.mockImplementation((id, req) => {
      const receipt = makeReceipt(id, req.operationId, SetupRunState.COMPLETE)
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    get.mockImplementation((_id, req) => ({
      receipt: receipts.get(req.operationId),
    }))
    let persistedBeforeDispatch = false
    verify.mockImplementation(async (id, req) => {
      const [batch] = await listSetupBatches(storageAccountId()!)
      persistedBeforeDispatch = batch?.destinations.find(m => m.workerId === id)?.verificationOperationIds?.includes(req.operationId) === true
      throw new Error('Connection lost before verification admission.')
    })
    retire.mockImplementation((id, req) => {
      const receipt = makeReceipt(id, req.operationId, SetupRunState.RETIRED)
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    fireEvent.click(await screen.findByRole('button', { name: 'Verify both commands' }))
    await screen.findByRole('button', { name: 'Check verification admission' })
    expect(persistedBeforeDispatch).toBe(true)
    cleanup()
    render(() => <DeveloperToolsControl />)
    fireEvent.click(screen.getByRole('button', { name: 'Earlier results' }))
    fireEvent.click(await screen.findByRole('button', { name: 'View results for 2 destinations' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Check verification admission' }))
    await screen.findByText('Verification retired before it started.')
    expect(retire.mock.calls[0]![0]).toBe('one')
    expect(retire.mock.calls[0]![1].operationId).toBe(verify.mock.calls[0]![1].operationId)
    expect(screen.getByText('two installation')).toBeVisible()
    expect(apply).toHaveBeenCalledTimes(2)
  })

  it('retains a failed verification under its original destination and retries against the original Apply after reload', async () => {
    const receipts = new Map<string, SetupReceipt>()
    apply.mockImplementation((id, req) => {
      const receipt = create(SetupReceiptSchema, {
        destinationId: id,
        operationId: req.operationId,
        items: [
          id === 'one'
            ? {
                detail: 'First installation',
                resourceId: 'profile',
                expectedRevision: 'reviewed',
                nextAction: SetupRecovery.VERIFY,
              }
            : { detail: 'Second machine still needs a link', nextAction: SetupRecovery.MANUAL_LINK },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    get.mockImplementation((_id, req) => ({
      receipt: receipts.get(req.operationId),
    }))
    verify.mockImplementation((id, req) => {
      const receipt = create(SetupReceiptSchema, {
        verificationParentOperationId: req.parentOperationId,
        operationId: req.operationId,
        destinationId: id,
        items: [
          {
            action: SetupAction.VERIFY_SHELL,
            detail: 'First probe failed',
            resourceId: 'profile',
            expectedRevision: 'reviewed',
            outcome: SetupOutcome.FAILED,
            nextAction: SetupRecovery.VERIFY,
          },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    fireEvent.click(await screen.findByRole('button', { name: 'Verify both commands' }))
    await screen.findByText('First probe failed')
    const saved = await listSetupBatches(storageAccountId()!)
    expect(saved).toHaveLength(1)
    expect(saved[0]!.destinations.map(d => d.workerId)).toEqual(['one', 'two'])
    expect(saved[0]!.destinations[0]).toMatchObject({
      verificationOperationIds: [verify.mock.calls[0]![1].operationId],
    })
    cleanup()
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Earlier results' }))
    fireEvent.click(await screen.findByRole('button', { name: 'View results for 2 destinations' }))
    const retry = await screen.findByRole('button', { name: 'Retry verification' })
    expect(screen.getByText('Second machine still needs a link')).toBeVisible()
    await waitFor(() => expect(retry).toBeEnabled())
    fireEvent.click(retry)
    await waitFor(() => expect(verify).toHaveBeenCalledTimes(2))
    expect(verify.mock.calls.map(([, req]) => req.parentOperationId)).toEqual([saved[0]!.destinations[0]!.operationId, saved[0]!.destinations[0]!.operationId])
  })

  it('restores a partial batch after remount and blocks another review until the missing UUID is retired', async () => {
    let fenced = false
    const receipt = (id: string, operationId: string) => create(SetupReceiptSchema, {
      destinationId: id,
      operationId,
      state: id === 'two' && fenced
        ? SetupRunState.RETIRED
        : SetupRunState.COMPLETE,
      items: id === 'one'
        ? [
            { detail: 'Installed on the first machine.' },
          ]
        : [],
    })
    apply.mockImplementation(async (id, req) => {
      const stored = await listSetupBatches(storageAccountId()!)
      expect(stored[0]?.destinations.find(m => m.workerId === id)?.operationId).toBe(req.operationId)
      if (id === 'two')
        throw new Error('Connection closed before admission.')
      return {
        receipt: receipt(id, req.operationId),
      }
    })
    get.mockImplementation((id, req) => {
      if (id === 'two' && !fenced)
        throw new Error('No receipt yet.')
      return {
        receipt: receipt(id, req.operationId),
      }
    })
    retire.mockImplementation((id, req) => {
      fenced = true
      return {
        receipt: receipt(id, req.operationId),
      }
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    await screen.findByText('Installed on the first machine.')
    expect(screen.getByText('Connection closed before admission.')).toBeVisible()
    cleanup()
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
    fireEvent.click(screen.getByLabelText('Select all available'))
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    await screen.findByText(/previous operation is awaiting confirmation/)
    expect(preview).toHaveBeenCalledTimes(3)
    expect(preview.mock.calls.at(-1)?.[0]).toBe('one')
    fireEvent.click(screen.getByRole('button', { name: 'Earlier results' }))
    fireEvent.click(await screen.findByRole('button', { name: 'View results for 2 destinations' }))
    fireEvent.click(await screen.findByRole('button', { name: /Check admission/ }))
    await screen.findByText('The destination retired this operation before it started.')
    expect(screen.getByText('Installed on the first machine.')).toBeVisible()
    expect(retire.mock.calls[0]?.[1].operationId).toBe(apply.mock.calls.find(([id]) => id === 'two')?.[1].operationId)
    expect(apply).toHaveBeenCalledTimes(2)
  })
})
