import type { SetupReceipt } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { IDBFactory, IDBObjectStore } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SetupAction, SetupDirectory, SetupEditDecision, SetupKeySchema, SetupMode, SetupOptionSchema, SetupOutcome, SetupReceiptSchema, SetupRecovery, SetupResourceSchema, SetupResultSummarySchema, SetupRunState, SetupState, SetupSuggestion } from '~/generated/proto/leapmux/v1/setup_pb'
import { addSetupBatch, listSetupBatches, resetBrowserStorageForTests, setStorageAccountForTests, storageAccountId } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { currentWorkerTrustScope, setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/developerTools'
import { DeveloperToolsControl } from './DeveloperToolsControl'

const { apply, get, inspect, list, resume, retire, preview, verify, fleet } = vi.hoisted(() => ({
  fleet: {
    ids: ['one', 'two'],
    offline: new Set<string>(),
    profileRevision: 'profile-revision',
    commandRevision: 'command-revision',
    includeCommand: false,
    profileModified: false,
    skillFixture: false,
  },
  inspect: vi.fn(),
  verify: vi.fn(),
  apply: vi.fn(),
  resume: vi.fn(),
  get: vi.fn(),
  list: vi.fn(),
  retire: vi.fn(),
  preview: vi.fn(),
}))
function inventoryFor(id: string) {
  const inventory = setupHost(id)
  if (fleet.includeCommand) {
    const key = create(SetupKeySchema, {
      option: { case: 'cliDirectory', value: SetupDirectory.USER },
    })
    inventory.options.push(create(SetupOptionSchema, { key, applicable: true, selectedByDefault: true }))
    inventory.resources.push(create(SetupResourceSchema, { id: 'command', key, revision: fleet.commandRevision }))
  }
  for (const resource of inventory.resources) {
    if (resource.id !== 'command')
      resource.revision = fleet.profileRevision
    if (fleet.profileModified)
      resource.state = SetupState.MODIFIED
    if (fleet.skillFixture) {
      resource.key = create(SetupKeySchema, {
        option: { case: 'skillName', value: 'example' },
      })
      resource.qualifiers = [
        create(SetupKeySchema, {
          option: { case: 'skillTarget', value: 'agents' },
        }),
      ]
    }
  }
  if (fleet.skillFixture) {
    inventory.options.push(...['example', 'keep'].map(value => create(SetupOptionSchema, {
      key: {
        option: { case: 'skillName', value },
      },
      applicable: true,
      selectedByDefault: true,
    })))
  }
  return inventory
}

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({ workerTrustScope: currentWorkerTrustScope }),
}))
vi.mock('~/api/developerTools', async (load) => {
  const actual = await load<typeof import('~/api/developerTools')>()
  return {
    ...actual,
    inspectDestinations: async () => ({
      destinations: fleet.ids.map((id) => {
        const inventory = inventoryFor(id)
        return {
          route: id,
          workerId: id,
          label: id,
          ...(fleet.offline.has(id)
            ? {}
            : { inventory }),
          online: !fleet.offline.has(id),
        }
      }),
    }),
    setupClient: (id: string) => ({
      inspectSetup: () => inspect(id),
      previewSetup: async (req: unknown) => ({
        recoveryScopeId: `scope-${id}`,
        ...await preview(id, req),
      }),
      applySetup: async (req: unknown) => scopedReceipt(id, await apply(id, req)),
      resumeSetup: async (req: unknown) => scopedReceipt(id, await resume(id, req)),
      getSetupResult: async (req: unknown) => scopedReceipt(id, await get(id, req)),
      retireSetup: async (req: unknown) => scopedReceipt(id, await retire(id, req)),
      verifySetup: async (req: unknown) => scopedReceipt(id, await verify(id, req)),
      listSetupResults: async (req: unknown) => {
        const page = await list(id, req)
        return {
          ...page,
          results: page.results.map((summary: { recoveryScopeId?: string }) => ({ ...summary, recoveryScopeId: summary.recoveryScopeId || `scope-${id}` })),
        }
      },
    }),
  }
})

function scopedReceipt(id: string, reply: { receipt?: SetupReceipt }) {
  return reply.receipt
    ? {
        receipt: { ...reply.receipt, state: reply.receipt.state || SetupRunState.COMPLETE, recoveryScopeId: reply.receipt.recoveryScopeId || `scope-${id}` },
      }
    : reply
}

let detach: () => void
let sessionLifetime: AbortController
beforeEach(() => {
  vi.stubGlobal('indexedDB', new IDBFactory())
  resetBrowserStorageForTests()
  setStorageAccountForTests('setup-user')
  fleet.ids = ['one', 'two']
  fleet.offline.clear()
  fleet.profileRevision = 'profile-revision'
  fleet.commandRevision = 'command-revision'
  fleet.includeCommand = false
  fleet.profileModified = false
  fleet.skillFixture = false
  sessionLifetime = new AbortController()
  const scope = {
    userId: 'setup-user',
    storageAccount: storageAccountId(),
    generation: 1,
    signal: sessionLifetime.signal,
  }
  detach = setWorkerTrustScopeReader(() => scope)
  vi.clearAllMocks()
  inspect.mockReset().mockImplementation(inventoryFor)
  list.mockReset().mockReturnValue({ results: [], nextCursor: '' })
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
async function reviewSelected() {
  fireEvent.click(await screen.findByRole('button', { name: 'Review setup' }))
  fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
  return screen.findByRole('button', { name: 'Apply selected' })
}
async function reviewBoth() {
  await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
  fireEvent.click(screen.getByLabelText('Select all available'))
  return reviewSelected()
}

describe('DeveloperToolsControl', () => {
  it('reads a lost Worker Apply receipt once and keeps an active operation visible', async () => {
    fleet.ids = ['one']
    apply.mockRejectedValue(new ChannelError('transport', 'The channel closed.', { replyLost: true }))
    get.mockImplementation((id, req) => ({
      receipt: create(SetupReceiptSchema, { ...req, destinationId: id, state: SetupRunState.IN_PROGRESS }),
    }))
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewSelected())
    await screen.findByRole('heading', { name: 'Results by destination' })
    expect(get).toHaveBeenCalledOnce()
    expect(get.mock.calls[0]![1]).toMatchObject({
      operationId: apply.mock.calls[0]![1].operationId,
      destinationId: 'one',
      recoveryScopeId: 'scope-one',
    })
    expect(screen.getByText('The operation is still running.')).toBeVisible()
    expect(screen.queryByRole('button', { name: /retire an unstarted operation/ })).toBeNull()
    expect(apply).toHaveBeenCalledOnce()
    const [stored] = await listSetupBatches(storageAccountId()!)
    expect(stored!.destinations[0]!.confirmedOperationIds).toEqual([apply.mock.calls[0]![1].operationId])
  })

  it('reads a lost Worker Resume receipt once without repeating approved work', async () => {
    fleet.ids = ['one']
    apply.mockImplementation((id, req) => ({
      receipt: create(SetupReceiptSchema, {
        operationId: req.operationId,
        destinationId: id,
        state: SetupRunState.INTERRUPTED,
        items: [
          { nextAction: SetupRecovery.RESUME },
        ],
      }),
    }))
    resume.mockRejectedValue(new ChannelError('transport', 'The relay disconnected.', { replyLost: true }))
    get.mockImplementation((id, req) => ({
      receipt: create(SetupReceiptSchema, {
        ...req,
        destinationId: id,
        state: SetupRunState.COMPLETE,
        items: [
          { outcome: SetupOutcome.APPLIED, detail: 'Finished the resumed setup.' },
        ],
      }),
    }))
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewSelected())
    fireEvent.click(await screen.findByRole('button', { name: 'Resume approved changes' }))
    await screen.findByText('Finished the resumed setup.')
    expect(get).toHaveBeenCalledOnce()
    expect(resume).toHaveBeenCalledOnce()
    expect(apply).toHaveBeenCalledOnce()
    expect(get.mock.calls[0]![1].operationId).toBe(apply.mock.calls[0]![1].operationId)
  })

  it.each(['recovery scope', 'run state'])('leaves an invalid %s unconfirmed and skips lookups for an explicit refusal', async (invalid) => {
    apply.mockImplementation((id) => {
      throw id === 'one'
        ? new ChannelError('rpc', 'Worker refused setup.')
        : new ChannelError('transport', 'The channel closed.', { replyLost: true })
    })
    get.mockImplementation((id, req) => ({
      receipt: create(SetupReceiptSchema, {
        ...req,
        destinationId: id,
        recoveryScopeId: invalid === 'recovery scope'
          ? 'other-scope'
          : req.recoveryScopeId,
        state: invalid === 'run state'
          ? 999 as SetupRunState
          : SetupRunState.COMPLETE,
      }),
    }))
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    await screen.findByRole('heading', { name: 'Results by destination' })
    expect(screen.getByText('Worker refused setup.')).toBeVisible()
    expect(screen.getByText('The latest setup result is unconfirmed. The destination returned a different setup result.')).toBeVisible()
    expect(get).toHaveBeenCalledOnce()
    expect(get.mock.calls[0]![0]).toBe('two')
    const [stored] = await listSetupBatches(storageAccountId()!)
    expect(stored!.destinations.every(d => !d.confirmedOperationIds?.length)).toBe(true)
  })

  it('abandons receipt reconciliation when the account changes during Apply', async () => {
    fleet.ids = ['one']
    const pending = deferred<void>()
    apply.mockImplementation(async () => {
      await pending.promise
      throw new ChannelError('transport', 'The channel closed.', { replyLost: true })
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewSelected())
    await waitFor(() => expect(apply).toHaveBeenCalledOnce())
    sessionLifetime.abort()
    pending.resolve()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Apply selected' })).toBeEnabled())
    expect(get).not.toHaveBeenCalled()
    expect(screen.queryByRole('heading', { name: 'Results by destination' })).toBeNull()
  })

  it('keeps admission confirmed when the latest Resume outcome is unavailable', async () => {
    fleet.ids = ['one']
    apply.mockImplementation((id, req) => ({
      receipt: create(SetupReceiptSchema, {
        operationId: req.operationId,
        destinationId: id,
        state: SetupRunState.INTERRUPTED,
        items: [
          { nextAction: SetupRecovery.RESUME },
        ],
      }),
    }))
    resume.mockRejectedValue(new ChannelError('transport', 'Disconnected.', { replyLost: true }))
    get.mockRejectedValue(new Error('The Worker is offline.'))
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewSelected())
    fireEvent.click(await screen.findByRole('button', { name: 'Resume approved changes' }))
    await screen.findByText('The latest setup result is unconfirmed. The Worker is offline.')
    expect(screen.queryByRole('button', { name: 'Resume approved changes' })).toBeNull()
    expect(screen.queryByRole('button', { name: /retire an unstarted operation/ })).toBeNull()
    expect(get).toHaveBeenCalledOnce()
    expect(resume).toHaveBeenCalledOnce()
  })
  it('keeps dispatching the approved batch while earlier results is unavailable', async () => {
    const gate = deferred<void>()
    fleet.ids = [
      'one',
      'two',
      'three',
      'four',
      'five',
      'offline',
    ]
    fleet.offline.add('offline')
    apply.mockImplementation(async (id, req) => {
      await gate.promise
      return {
        receipt: create(SetupReceiptSchema, { destinationId: id, operationId: req.operationId }),
      }
    })
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
    fireEvent.click(screen.getByTestId('setup-destination-offline'))
    fireEvent.click(await reviewBoth())
    await waitFor(() => expect(apply).toHaveBeenCalledTimes(4))
    expect(screen.getByRole('button', { name: 'Earlier results' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Earlier results' }))
    gate.resolve()
    await screen.findByRole('heading', { name: 'Results by destination' })
    expect(apply.mock.calls.map(([id]) => id)).toEqual(['one', 'two', 'three', 'four', 'five'])
  })

  it('focuses the review and offers profile inspection when no change can be applied', async () => {
    preview.mockImplementation(id => ({
      destinationId: id,
      reviewDigest: 'signed',
      notes: [],
      changes: [
        {
          summary: 'PowerShell profile needs review',
          paths: [],
          outcome: SetupOutcome.NEEDS_REVIEW,
          nextAction: SetupRecovery.RESOLVE_PROFILE,
          retainedFiles: [],
          filesLeavingUpdates: [],
          filesJoiningUpdates: [],
        },
      ],
    }))
    render(() => <DeveloperToolsControl />)
    expect(await reviewBoth()).toBeDisabled()
    expect(screen.getByRole('heading', { name: 'Review changes' })).toHaveFocus()
    const inspect = screen.getAllByRole('button', { name: 'Inspect profile' })
    expect(inspect).toHaveLength(2)
    fireEvent.click(inspect[1]!)
    await waitFor(() => expect(screen.getByTestId('setup-destination-two')).toBeChecked())
    expect(apply).not.toHaveBeenCalled()
  })

  it('keeps corrupt history visible while allowing a read-only review', async () => {
    fleet.ids = ['one']
    const member = {
      workerId: 'one',
      destinationId: 'one',
      operationId: 'ea59d764-11e8-45b9-89e1-41920a0148f2',
      recoveryScopeId: 'scope-one',
    }
    const valid = {
      batchId: 'd1b9ecf4-037b-46b4-a578-c0ec7c0ba4ab',
      destinations: [member],
    }
    const corrupt = {
      batchId: 'fa9d7e41-b7cb-4640-8c99-72ad553c0a50',
      destinations: [
        { ...member, destinationId: '' },
      ],
    }
    const account = storageAccountId()!
    await addSetupBatch(account, valid, [])
    await addSetupBatch(account, corrupt, [valid])
    get.mockResolvedValue({
      receipt: create(SetupReceiptSchema, {
        ...member,
        state: SetupRunState.INTERRUPTED,
        items: [
          { nextAction: SetupRecovery.RESUME, detail: 'Continue the reviewed change' },
        ],
      }),
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(screen.getByRole('button', { name: 'Earlier results' }))
    expect(await screen.findByText(new RegExp(corrupt.batchId))).toBeVisible()
    const group = await screen.findByRole('button', { name: 'View results for 1 destinations' })
    await waitFor(() => expect(group).toBeEnabled())
    fireEvent.click(group)
    expect(await screen.findByRole('button', { name: 'Resume approved changes' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Current status' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review setup' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    const applyButton = await screen.findByRole('button', { name: 'Apply selected' })
    expect(preview).toHaveBeenCalledOnce()
    expect(applyButton).toBeDisabled()
    fireEvent.click(applyButton)
    expect(apply).not.toHaveBeenCalled()
    const stored = await listSetupBatches(account)
    expect(stored).toHaveLength(2)
    expect(stored).toContainEqual(corrupt)
  })

  it('reviews an interrupted startup-only disable using its exact false value and predecessor', async () => {
    fleet.ids = ['one']
    const predecessor = { operationId: 'ea59d764-11e8-45b9-89e1-41920a0148f2', unitId: 'startup', journalRevision: 'before' }
    list.mockResolvedValue({
      results: [
        { operationId: predecessor.operationId },
      ],
      nextCursor: '',
    })
    get.mockResolvedValue({
      receipt: create(SetupReceiptSchema, {
        destinationId: 'one',
        operationId: predecessor.operationId,
        journalRevision: predecessor.journalRevision,
        state: SetupRunState.INTERRUPTED,
        items: [
          {
            unitId: 'other-startup',
            nextAction: SetupRecovery.REVIEW_AGAIN,
            startupUpdates: true,
            detail: 'Enable startup updates',
          },
          {
            unitId: predecessor.unitId,
            detail: 'Turn off startup updates',
            canSupersede: true,
            nextAction: SetupRecovery.REVIEW_AGAIN,
            key: {
              option: { case: 'startupUpdates', value: {} },
            },
            startupUpdates: false,
          },
        ],
      }),
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(screen.getByRole('button', { name: 'Earlier results' }))
    fireEvent.click(await screen.findByRole('button', { name: predecessor.operationId }))
    const recoveryAction = () => within(screen.getByText('Turn off startup updates').closest('article')!).getByRole('button', { name: 'Review remaining changes' })
    await waitFor(() => expect(recoveryAction()).toBeEnabled())
    recoveryAction().focus()
    fireEvent.click(recoveryAction())
    await waitFor(() => expect(screen.getByRole('button', { name: 'Apply selected' })).toBeEnabled())
    expect(preview.mock.calls[0]?.[1].intent).toMatchObject({
      tools: [],
      predecessors: [predecessor],
      changes: [
        {
          key: {
            option: { case: 'startupUpdates' },
          },
          selected: false,
        },
      ],
    })
    fireEvent.click(screen.getByRole('button', { name: 'Edit selection' }))
    await waitFor(() => expect(recoveryAction()).toHaveFocus())
    expect(apply).not.toHaveBeenCalled()
  })

  it('checks only the unconfirmed operation among one hundred saved confirmations', async () => {
    fleet.ids = ['one']
    const account = storageAccountId()!
    const saved = []
    const id = (n: number) => `00000000-0000-4000-8000-${n.toString(16).padStart(12, '0')}`
    const base = { workerId: 'one', destinationId: 'one', recoveryScopeId: 'scope-one' }
    for (let index = 1; index <= 100; index++) {
      const operationId = id(index)
      const verificationId = id(index + 100)
      const batch = {
        batchId: id(index + 200),
        destinations: [
          {
            ...base,
            operationId,
            verificationOperationIds: [verificationId],
            confirmedOperationIds: [operationId, verificationId],
          },
        ],
      }
      await addSetupBatch(account, batch, saved)
      saved.push(batch)
    }
    const missing = {
      ...base,
      operationId: id(301),
    }
    await addSetupBatch(account, {
      batchId: id(302),
      destinations: [missing],
    }, saved)
    let retired = false
    const retiredReceipt = create(SetupReceiptSchema, { ...missing, state: SetupRunState.RETIRED })
    get.mockImplementation((_worker, request) => {
      expect(request.operationId).toBe(missing.operationId)
      return {
        receipt: retired ? retiredReceipt : undefined,
      }
    })
    retire.mockImplementation((_worker, request) => {
      expect(request).toMatchObject(missing)
      retired = true
      return { receipt: retiredReceipt }
    })
    apply.mockImplementation((worker, request) => ({
      receipt: create(SetupReceiptSchema, {
        destinationId: worker,
        operationId: request.operationId,
        state: SetupRunState.COMPLETE,
        items: [
          { detail: 'Installed after admission was settled' },
        ],
      }),
    }))
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review setup' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    expect(await screen.findByText(/previous operation is awaiting confirmation/)).toBeVisible()
    expect(get).toHaveBeenCalledTimes(1)
    expect(preview).not.toHaveBeenCalled()
    const earlier = screen.getByRole('button', { name: 'Earlier results' })
    await waitFor(() => expect(earlier).toBeEnabled())
    fireEvent.click(earlier)
    const group = (await screen.findByText(`Batch ${id(302)}`)).parentElement!
    fireEvent.click(within(group).getByRole('button', { name: /View results/ }))
    fireEvent.click(await screen.findByRole('button', { name: /Check admission and retire/ }))
    expect(await screen.findByText(/retired this operation/)).toBeVisible()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Current status' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Current status' }))
    const evaluated = get.mock.calls.length
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review setup' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    const commit = await screen.findByRole('button', { name: 'Apply selected' })
    await waitFor(() => expect(commit).toBeEnabled())
    fireEvent.click(commit)
    expect(await screen.findByText('Installed after admission was settled')).toBeVisible()
    expect(get.mock.calls.length).toBe(evaluated)
    expect(get.mock.calls.every(([, request]) => request.operationId === missing.operationId)).toBe(true)
    expect(apply).toHaveBeenCalledOnce()
  })

  it('shows the confirmed Apply result when writing the local admission cache fails', async () => {
    fleet.ids = ['one']
    apply.mockImplementation((id, request) => ({
      receipt: create(SetupReceiptSchema, {
        destinationId: id,
        operationId: request.operationId,
        state: SetupRunState.COMPLETE,
        items: [
          { detail: 'The destination installed the reviewed command' },
        ],
      }),
    }))
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review setup' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    const approve = await screen.findByRole('button', { name: 'Apply selected' })
    await waitFor(() => expect(approve).toBeEnabled())
    const write = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementationOnce(() => {
      throw new DOMException('The cache quota was exhausted.', 'QuotaExceededError')
    })
    try {
      fireEvent.click(approve)
      expect(await screen.findByText('The destination installed the reviewed command')).toBeVisible()
      expect(screen.queryByRole('button', { name: /Check admission and retire/ })).toBeNull()
      expect(write).toHaveBeenCalledOnce()
      expect(apply).toHaveBeenCalledOnce()
    }
    finally {
      write.mockRestore()
    }
  })

  it('confirms a standalone verification retry after the reply was lost', async () => {
    fleet.ids = ['one']
    const operationId = 'b09303c1-72a6-4d3d-a49d-9a39eb7ccdee'
    const verificationId = '1ef35c67-11fc-45d9-b2ab-a17fb96abcc6'
    const account = storageAccountId()!
    const original = { workerId: 'one', destinationId: 'one', recoveryScopeId: 'scope-one' }
    await addSetupBatch(account, {
      batchId: 'c3112dd2-015c-4f22-9185-3d2383dc4f92',
      destinations: [
        {
          ...original,
          operationId,
          confirmedOperationIds: [operationId],
          verificationOperationIds: [verificationId],
        },
      ],
    }, [])
    get.mockImplementation((_worker, request) => ({
      receipt: create(SetupReceiptSchema, {
        ...original,
        operationId: request.operationId,
        verificationParentOperationId: '',
        state: SetupRunState.COMPLETE,
      }),
    }))
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review setup' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Apply selected' })).toBeEnabled())
    expect(preview).toHaveBeenCalledOnce()
    expect(get.mock.calls.map(([, request]) => request.operationId)).toEqual([verificationId, operationId])
    expect((await listSetupBatches(account))[0]?.destinations[0]?.confirmedOperationIds).toEqual([operationId, verificationId])
  })

  it('keeps a CLI verification failure visible without offering another retry after success', async () => {
    fleet.ids = ['one']
    const parentId = 'b09303c1-72a6-4d3d-a49d-9a39eb7ccdee'
    const failedId = '1ef35c67-11fc-45d9-b2ab-a17fb96abcc6'
    const check = { resourceId: 'profile', expectedRevision: 'reviewed-revision' }
    const failed = create(SetupReceiptSchema, {
      destinationId: 'one',
      operationId: failedId,
      verificationParentOperationId: parentId,
      state: SetupRunState.COMPLETE,
      items: [
        {
          ...check,
          outcome: SetupOutcome.FAILED,
          detail: 'The CLI verification failed',
          nextAction: SetupRecovery.VERIFY,
        },
      ],
    })
    const receipts = new Map([
      [failedId, failed],
    ])
    const parent = create(SetupReceiptSchema, {
      destinationId: 'one',
      operationId: parentId,
      state: SetupRunState.COMPLETE,
      items: [
        { ...check, nextAction: SetupRecovery.VERIFY },
      ],
    })
    receipts.set(parentId, parent)
    list.mockResolvedValue({
      results: [
        { operationId: failedId },
      ],
      nextCursor: '',
    })
    get.mockImplementation((_worker, req) => ({
      receipt: receipts.get(req.operationId),
    }))
    verify.mockImplementation((worker, req) => {
      expect(req).toMatchObject({
        parentOperationId: parentId,
        resourceId: check.resourceId,
        resourceRevision: check.expectedRevision,
        recoveryScopeId: 'scope-one',
      })
      parent.items[0]!.verifiedRevision = check.expectedRevision
      parent.items[0]!.nextAction = SetupRecovery.UNSPECIFIED
      const receipt = create(SetupReceiptSchema, {
        destinationId: worker,
        operationId: req.operationId,
        verificationParentOperationId: parentId,
        state: SetupRunState.COMPLETE,
        items: [
          {
            ...check,
            outcome: SetupOutcome.APPLIED,
            detail: 'Verified the reviewed revision',
            verifiedRevision: check.expectedRevision,
          },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(screen.getByRole('button', { name: 'Earlier results' }))
    fireEvent.click(await screen.findByRole('button', { name: failedId }))
    fireEvent.click(await screen.findByRole('button', { name: 'Retry verification' }))
    expect(await screen.findByText('Verified the reviewed revision')).toBeVisible()
    const earlier = screen.getByRole('button', { name: 'Earlier results' })
    await waitFor(() => expect(earlier).toBeEnabled())
    fireEvent.click(earlier)
    fireEvent.click(await screen.findByRole('button', { name: failedId }))
    expect(await screen.findByText('The CLI verification failed')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Retry verification' })).toBeNull()
    expect(verify).toHaveBeenCalledOnce()
    const stored = await listSetupBatches(storageAccountId()!)
    expect(stored).toHaveLength(1)
    expect(stored[0]?.destinations[0]?.verificationOperationIds).toEqual([verify.mock.calls[0]?.[1].operationId])
  })

  it.each([
    {
      mode: SetupMode.UNINSTALL_SKILLS,
      recovery: SetupRecovery.REVIEW_EDIT,
      group: 'Agent Skills',
      label: 'Review local file',
    },
    {
      mode: SetupMode.UNINSTALL_COMPLETION,
      recovery: SetupRecovery.REVIEW_AGAIN,
      group: 'Shell completion',
      label: 'Review remaining changes',
    },
    {
      mode: SetupMode.UNINSTALL_SKILLS,
      recovery: SetupRecovery.REVIEW_EDIT,
      group: 'Agent Skills',
      label: 'Review local file',
      dismiss: true,
    },
  ])('handles the exact excluded uninstall review for $group (dismiss: $dismiss)', async ({ mode, recovery, group, label, dismiss }) => {
    fleet.profileModified = true
    fleet.skillFixture = mode === SetupMode.UNINSTALL_SKILLS
    preview.mockImplementation((id, { intent }) => ({
      destinationId: id,
      reviewDigest: 'signed',
      notes: [],
      changes: [
        {
          resourceId: `${id}-profile`,
          actionable: id === 'one' || intent.repairs.length > 0,
          nextAction: id === 'two' && !intent.repairs.length
            ? recovery
            : SetupRecovery.UNSPECIFIED,
          paths: [],
          retainedFiles: [],
          filesLeavingUpdates: [],
          filesJoiningUpdates: [],
          summary: id === 'two'
            ? 'The edited copy needs a decision'
            : 'Remove the first copy',
          diff: '-local copy',
        },
      ],
    }))
    apply.mockImplementation((id, request) => ({
      receipt: create(SetupReceiptSchema, { destinationId: id, operationId: request.operationId, state: SetupRunState.COMPLETE }),
    }))
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByTestId('setup-destination-one')).toBeEnabled())
    fireEvent.click(screen.getByTestId('setup-destination-one'))
    const summary = screen.getByText(new RegExp(`^${group} ·`))
    fireEvent.click(summary)
    fireEvent.click(within(summary.closest('details')!).getByRole('button', { name: 'Review uninstall' }))
    fireEvent.click(screen.getByTestId('setup-destination-two'))
    fireEvent.click(screen.getByRole('checkbox', {
      name: fleet.skillFixture ? /^keep / : /^Update Nushell startup file/,
    }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    const approve = await screen.findByRole('button', { name: 'Apply selected' })
    await waitFor(() => expect(approve).toBeEnabled())
    const original = preview.mock.calls.find(([id]) => id === 'two')?.[1].intent
    expect(original.mode).toBe(mode)
    expect(original.changes).toHaveLength(1)
    fireEvent.click(approve)
    const reviewLater = await screen.findByRole('button', { name: label })
    await waitFor(() => expect(reviewLater).toBeEnabled())
    fireEvent.click(reviewLater)
    if (recovery === SetupRecovery.REVIEW_EDIT) {
      expect(await screen.findByText('-local copy')).toBeVisible()
      if (dismiss) {
        const dialog = screen.getByRole('dialog', { name: 'Review local file' })
        fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
        await waitFor(() => expect(reviewLater).toHaveFocus())
        fireEvent.click(screen.getByRole('button', { name: 'Current status' }))
        expect(await screen.findByTestId('setup-destination-one')).toBeChecked()
        expect(screen.getByTestId('setup-destination-two')).toBeChecked()
        expect(apply).toHaveBeenCalledOnce()
        return
      }
      fireEvent.click(screen.getByRole('button', { name: 'Back up and remove…' }))
      fireEvent.click(screen.getByRole('button', { name: 'Confirm backup and removal' }))
    }
    expect(await screen.findByRole('heading', { name: 'Review changes' })).toHaveFocus()
    expect(preview.mock.lastCall?.[0]).toBe('two')
    expect(preview.mock.lastCall?.[1].intent).toMatchObject({
      mode,
      destinationId: 'two',
      tools: original.tools,
      changes: original.changes,
      repairs: recovery === SetupRecovery.REVIEW_EDIT
        ? [
            expect.objectContaining({ resourceId: 'two-profile', revision: 'profile-revision' }),
          ]
        : [],
    })
    expect(apply).toHaveBeenCalledOnce()
  })

  it('returns to the repaired file after a previous review used a different status control', async () => {
    fleet.ids = ['one']
    fleet.profileModified = true
    preview.mockImplementation((id, request) => ({
      destinationId: id,
      reviewDigest: 'signed',
      notes: [],
      changes: [
        {
          resourceId: request.intent.repairs[0]?.resourceId,
          summary: 'Repair the local file',
          diff: '-custom startup',
          actionable: true,
          paths: [],
          retainedFiles: [],
          filesLeavingUpdates: [],
          filesJoiningUpdates: [],
        },
      ],
    }))
    render(() => <DeveloperToolsControl />)
    await screen.findByRole('button', { name: 'Review setup' })
    fireEvent.click(screen.getByText(/^Agent Skills ·/))
    const startup = screen.getByRole('button', { name: 'Review enabling startup updates' })
    startup.focus()
    fireEvent.click(startup)
    const edit = await screen.findByRole('button', { name: 'Edit selection' })
    await waitFor(() => expect(edit).toBeEnabled())
    fireEvent.click(edit)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review enabling startup updates' })).toHaveFocus())
    fireEvent.click(screen.getByText(/^Shell completion ·/))
    const file = screen.getByRole('button', { name: 'Review local file' })
    file.focus()
    fireEvent.click(file)
    expect(await screen.findByText('-custom startup')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Back up and replace…' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm backup and replacement' }))
    const returnToFile = await screen.findByRole('button', { name: 'Edit selection' })
    await waitFor(() => expect(returnToFile).toBeEnabled())
    fireEvent.click(returnToFile)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review local file' })).toHaveFocus())
    expect(apply).not.toHaveBeenCalled()
  })

  it('opens both disclosures and focuses the repaired skill file on return', async () => {
    fleet.ids = ['one']
    fleet.profileModified = true
    fleet.skillFixture = true
    preview.mockImplementation(id => ({
      destinationId: id,
      reviewDigest: 'signed',
      notes: [],
      changes: [
        {
          resourceId: 'one-profile',
          summary: 'Skill update',
          diff: '-local skill',
          paths: [],
        },
      ],
    }))
    render(() => <DeveloperToolsControl />)
    await screen.findByRole('button', { name: 'Review setup' })
    fireEvent.click(screen.getByText(/^Agent Skills ·/))
    fireEvent.click(screen.getByText(/^agents ·/))
    const file = screen.getByRole('button', { name: 'Review local file' })
    file.focus()
    fireEvent.click(file)
    fireEvent.click(await screen.findByRole('button', { name: 'Keep my copy' }))
    const back = await screen.findByRole('button', { name: 'Edit selection' })
    await waitFor(() => expect(back).toBeEnabled())
    fireEvent.click(back)
    const skill = await screen.findByText(/^Agent Skills ·/)
    expect(skill.closest('details')).toHaveAttribute('open')
    expect(screen.getByText(/^agents ·/).closest('details')).toHaveAttribute('open')
    expect(screen.getByRole('button', { name: 'Review local file' })).toHaveFocus()
    expect(apply).not.toHaveBeenCalled()
  })

  it.each([
    { name: 'retains the repair while its profile is selected', edit: 'none' },
    { name: 'drops the repair when its profile is deselected', edit: 'profile' },
    { name: 'keeps the repair on its original route when another destination joins', edit: 'addDestination' },
    { name: 'drops the repair when its destination is deselected', edit: 'replaceDestination' },
    { name: 'keeps a protected replacement on an unchanged single destination', edit: 'none', replace: true },
    { name: 'drops a protected replacement when another destination joins', edit: 'addDestination', replace: true },
    { name: 'drops a protected replacement when another file is deselected', edit: 'command', replace: true },
    { name: 'drops a protected replacement when fresh inspection reports a changed sibling revision', edit: 'revision', replace: true },
    { name: 'holds a protected replacement when fresh inspection fails', edit: 'offline', replace: true },
    { name: 'holds a protected replacement when fresh inspection reports another account', edit: 'account', replace: true },
    { name: 'holds a protected replacement when fresh inspection reports another recovery scope', edit: 'scope', replace: true },
  ])('$name', async ({ edit, replace }) => {
    fleet.profileModified = true
    fleet.includeCommand = edit === 'command' || edit === 'revision'
    preview.mockImplementation((id, { intent }) => ({
      destinationId: id,
      reviewDigest: 'signed',
      notes: [],
      changes: [
        {
          resourceId: `${id}-profile`,
          actionable: intent.repairs.length > 0,
          nextAction: intent.repairs.length
            ? SetupRecovery.UNSPECIFIED
            : SetupRecovery.REVIEW_EDIT,
          summary: 'Profile update',
          diff: '-custom startup',
          backsUpOriginal: intent.repairs.some((item: { decision: SetupEditDecision }) => item.decision === SetupEditDecision.BACK_UP_AND_REPLACE),
          paths: [],
        },
      ],
    }))
    const repair = {
      resourceId: 'one-profile',
      revision: 'profile-revision',
      decision: replace ? SetupEditDecision.BACK_UP_AND_REPLACE : SetupEditDecision.KEEP,
    }
    render(() => <DeveloperToolsControl />)
    const one = await screen.findByTestId('setup-destination-one')
    await waitFor(() => expect(one).toBeEnabled())
    fireEvent.click(one)
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    const file = await screen.findByRole('button', { name: 'Review local file' })
    await waitFor(() => expect(file).toBeEnabled())
    file.focus()
    fireEvent.click(file)
    if (replace) {
      const replaceButton = await screen.findByRole('button', { name: 'Back up and replace…' })
      await waitFor(() => expect(replaceButton).toBeEnabled())
      fireEvent.click(replaceButton)
      fireEvent.click(screen.getByRole('button', { name: 'Confirm backup and replacement' }))
    }
    else {
      fireEvent.click(await screen.findByRole('button', { name: 'Keep my copy' }))
    }
    await waitFor(() => expect(preview).toHaveBeenCalledTimes(3))
    await waitFor(() => expect(screen.getByRole('heading', { name: 'Review changes' })).toHaveFocus())
    const decision = [
      expect.objectContaining(repair),
    ]
    expect(preview.mock.lastCall![1].intent.repairs).toEqual(decision)
    const back = screen.getByRole('button', { name: 'Edit selection' })
    await waitFor(() => expect(back).toBeEnabled())
    fireEvent.click(back)
    const review = screen.getByRole('button', { name: 'Review changes' })
    await waitFor(() => expect(review).toHaveFocus())
    if (edit === 'profile') {
      fireEvent.click(screen.getByRole('checkbox', { name: /^Update Nushell startup file/ }))
    }
    else if (edit === 'command') {
      fireEvent.click(screen.getByRole('checkbox', { name: /^Command-line tools/ }))
    }
    else if (edit === 'revision') {
      fleet.commandRevision = 'changed-command-revision'
    }
    else if (edit === 'addDestination' || edit === 'replaceDestination') {
      fireEvent.click(screen.getByTestId('setup-destination-two'))
      if (edit === 'replaceDestination')
        fireEvent.click(screen.getByTestId('setup-destination-one'))
    }
    if (edit === 'offline') {
      inspect.mockRejectedValueOnce(new Error('The destination stopped responding.'))
    }
    else if (edit === 'account') {
      inspect.mockReturnValueOnce({
        ...inventoryFor('one'),
        account: 'another-account',
      })
    }
    else if (edit === 'scope') {
      inspect.mockReturnValueOnce({
        ...inventoryFor('one'),
        recoveryScopeId: 'another-scope',
      })
    }
    fireEvent.click(review)
    if (edit === 'offline' || edit === 'account' || edit === 'scope') {
      const message = edit === 'offline'
        ? 'The destination stopped responding.'
        : 'The reviewed destination changed. Refresh its status before continuing.'
      expect(await screen.findByText(message)).toBeVisible()
      expect(inspect.mock.calls).toEqual([
        ['one'],
      ])
      expect(preview).toHaveBeenCalledTimes(3)
      expect(screen.getByRole('button', { name: 'Apply selected' })).toBeDisabled()
      return
    }
    await waitFor(() => expect(preview).toHaveBeenCalledTimes(4 + Number(edit === 'addDestination')))
    const requests = new Map(preview.mock.calls.slice(3).map(([route, request]) => [route, request.intent.repairs]))
    const retainsDecision = edit === 'none' || (!replace && edit === 'addDestination')
    if (edit === 'replaceDestination') {
      expect(requests.has('one')).toBe(false)
    }
    else {
      expect(requests.get('one')).toEqual(retainsDecision
        ? decision
        : [])
    }
    if (edit === 'addDestination' || edit === 'replaceDestination')
      expect(requests.get('two')).toEqual([])
    expect(inspect.mock.calls).toEqual(replace && (edit === 'none' || edit === 'revision')
      ? [
          ['one'],
        ]
      : [])
    if (replace && !retainsDecision) {
      await screen.findByRole('heading', { name: 'Review changes' })
      expect(screen.queryByText('Apply will save a backup of the original file.')).toBeNull()
    }
    expect(apply).not.toHaveBeenCalled()
  })

  it('reviews only the Worker startup preference from single-machine status', async () => {
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
    fireEvent.click(screen.getByTestId('setup-destination-one'))
    fireEvent.click(screen.getByText(/Agent Skills · No resources detected/))
    const startup = screen.getByRole('button', { name: 'Review enabling startup updates' })
    startup.focus()
    fireEvent.click(startup)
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
    const edit = screen.getByRole('button', { name: 'Edit selection' })
    await waitFor(() => expect(edit).toBeEnabled())
    fireEvent.click(edit)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review enabling startup updates' })).toHaveFocus())
  })

  it('keeps two batches through a failed history read and discovers individual receipts after clearing grouping', async () => {
    const receipts = new Map<string, SetupReceipt>()
    apply.mockImplementation((id: string, req: { operationId: string }) => {
      const receipt = create(SetupReceiptSchema, {
        destinationId: id,
        operationId: req.operationId,
        state: SetupRunState.COMPLETE,
        items: [
          { detail: `Receipt ${receipts.size + 1}`, outcome: SetupOutcome.APPLIED },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    get.mockImplementation((_id, req) => ({
      receipt: receipts.get(req.operationId),
    }))
    list.mockImplementation((id: string) => ({
      results: [
        ...receipts.values(),
      ].filter(r => r.destinationId === id).map(r => create(SetupResultSummarySchema, {
        operationId: r.operationId,
        state: r.state,
      })),
      nextCursor: '',
    }))
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    await screen.findByText('Receipt 1')
    fireEvent.click(screen.getByRole('button', { name: 'Current status' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Review setup' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Review setup' }))
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply selected' }))
    await screen.findByText('Receipt 4')
    const batches = await listSetupBatches(storageAccountId()!)
    expect(batches).toHaveLength(2)

    const failedRead = vi.spyOn(IDBObjectStore.prototype, 'index').mockImplementationOnce(() => {
      throw new DOMException('The history prefix could not be read.', 'UnknownError')
    })
    try {
      fireEvent.click(screen.getByRole('button', { name: 'Earlier results' }))
      expect(await screen.findByRole('alert')).toHaveTextContent('The history prefix could not be read.')
      expect(screen.queryByRole('button', { name: /View results for/ })).toBeNull()
    }
    finally {
      failedRead.mockRestore()
    }
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refresh history' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Refresh history' }))
    await waitFor(() => expect(screen.getAllByRole('button', { name: /View results for 2 destinations/ })).toHaveLength(2))
    expect(await listSetupBatches(storageAccountId()!)).toEqual(batches)
    for (const batch of batches) {
      const group = () => within(screen.getByText(`Batch ${batch.batchId}`).parentElement!)
      await waitFor(() => expect(group().getByRole('button', { name: 'Remove local grouping' })).toBeEnabled())
      fireEvent.click(group().getByRole('button', { name: 'Remove local grouping' }))
      fireEvent.click(group().getByRole('button', { name: 'Remove grouping from this browser?' }))
      await waitFor(() => expect(screen.queryByText(`Batch ${batch.batchId}`)).not.toBeInTheDocument())
    }
    expect(await listSetupBatches(storageAccountId()!)).toEqual([])
    fleet.offline.add('two')
    cleanup()
    render(() => <DeveloperToolsControl />)
    fireEvent.click(screen.getByRole('button', { name: 'Earlier results' }))
    const one = [
      ...receipts.values(),
    ].filter(r => r.destinationId === 'one')
    for (const receipt of one)
      expect(await screen.findByRole('button', { name: receipt.operationId })).toBeVisible()
    expect(screen.getByText('Offline', { exact: true })).toBeVisible()
    expect(screen.queryByRole('button', { name: /View results for/ })).toBeNull()
    for (const receipt of [
      ...receipts.values(),
    ].filter(r => r.destinationId === 'two'))
      expect(screen.queryByRole('button', { name: receipt.operationId })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: one[0]!.operationId }))
    expect(await screen.findByText('Receipt 1')).toBeVisible()
    expect(screen.queryByText('Receipt 2')).toBeNull()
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

  it('offers fresh review for a held unit and identifies an accepted successor without offering resume', async () => {
    const receipts = new Map<string, SetupReceipt>()
    apply.mockImplementation((id, req) => {
      const receipt = create(SetupReceiptSchema, {
        destinationId: id,
        operationId: req.operationId,
        journalRevision: 'reviewed-journal',
        state: SetupRunState.INTERRUPTED,
        items: id === 'two'
          ? []
          : [
              {
                action: SetupAction.INSTALL_COMMAND,
                outcome: SetupOutcome.APPLIED,
                detail: 'Installed the command',
              },
              {
                unitId: 'held-unit',
                action: SetupAction.SUGGESTIONS,
                setSuggestions: SetupSuggestion.MUTED,
                outcome: SetupOutcome.NOT_STARTED,
                nextAction: SetupRecovery.REVIEW_AGAIN,
                canSupersede: true,
                detail: 'The old session ended',
              },
              {
                unitId: 'fenced-unit',
                outcome: SetupOutcome.FAILED,
                successorOperationId: 'successor-operation',
                successorUnitId: 'successor-unit',
                detail: 'Preserved the earlier recovery file',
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
    fireEvent.click(await reviewBoth())
    const recover = await screen.findByRole('button', { name: 'Review remaining changes' })
    expect(screen.getByText('Installed the command')).toBeVisible()
    expect(screen.getByText('Preserved the earlier recovery file')).toBeVisible()
    expect(screen.getByText('successor-operation')).toBeVisible()
    expect(screen.getByText('successor-unit')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Resume approved changes' })).toBeNull()
    await waitFor(() => expect(recover).toBeEnabled())
    fireEvent.click(recover)
    await screen.findByRole('button', { name: 'Apply selected' })
    await waitFor(() => expect(preview).toHaveBeenCalledTimes(3))
    expect(preview.mock.calls[2]![1].intent.setSuggestions).toBe(SetupSuggestion.MUTED)
    expect(preview.mock.calls[2]![1].intent.predecessors).toEqual([
      expect.objectContaining({
        operationId: [
          ...receipts.values(),
        ].find(receipt => receipt.destinationId === 'one')?.operationId,
        journalRevision: 'reviewed-journal',
        unitId: 'held-unit',
      }),
    ])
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

  it('refreshes command-line tools for a stale manual link without retrying verification', async () => {
    const receipts = new Map<string, SetupReceipt>()
    const key = {
      option: { case: 'cliDirectory' as const, value: SetupDirectory.SYSTEM },
    }
    apply.mockImplementation((id, req) => {
      const receipt = create(SetupReceiptSchema, {
        destinationId: id,
        operationId: req.operationId,
        state: SetupRunState.COMPLETE,
        items: [
          {
            action: SetupAction.MANUAL_STEP,
            key,
            resourceId: 'system-command',
            expectedRevision: 'old-source',
            nextAction: SetupRecovery.MANUAL_LINK,
            outcome: SetupOutcome.NEEDS_PERMISSION,
          },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    verify.mockImplementation((id, req) => {
      const receipt = create(SetupReceiptSchema, {
        verificationParentOperationId: req.parentOperationId,
        destinationId: id,
        operationId: req.operationId,
        state: SetupRunState.COMPLETE,
        items: [
          {
            action: SetupAction.VERIFY_SHELL,
            key,
            detail: 'The reviewed command source changed.',
            resourceId: req.resourceId,
            expectedRevision: req.resourceRevision,
            outcome: SetupOutcome.FAILED,
            nextAction: SetupRecovery.REINSPECT,
          },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    get.mockImplementation((_id, req) => ({
      receipt: receipts.get(req.operationId),
    }))
    fleet.ids = ['one']
    render(() => <DeveloperToolsControl />)
    const open = await screen.findByRole('button', { name: 'Review setup' })
    await waitFor(() => expect(open).toBeEnabled())
    fireEvent.click(open)
    fireEvent.click(screen.getByRole('button', { name: 'Review changes' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply selected' }))
    const manual = await screen.findByRole('button', { name: 'Check manual link' })
    await waitFor(() => expect(manual).toBeEnabled())
    fireEvent.click(manual)
    await screen.findByText('The reviewed command source changed.')
    const refresh = screen.getByRole('button', { name: 'Refresh status' })
    await waitFor(() => expect(refresh).toBeEnabled())
    fireEvent.click(refresh)
    const commands = await screen.findByText(/Command-line tools ·/)
    expect(commands.closest('details')).toHaveAttribute('open')
    expect(verify).toHaveBeenCalledTimes(1)
  })

  it('reinspects a stale verification and verifies current inputs independently of the old batch', async () => {
    const receipts = new Map<string, SetupReceipt>()
    verify.mockImplementation((id, req) => {
      const stale = receipts.size === 0
      if (stale)
        fleet.profileRevision = 'current-revision'
      const receipt = create(SetupReceiptSchema, {
        verificationParentOperationId: req.parentOperationId,
        destinationId: id,
        operationId: req.operationId,
        state: SetupRunState.COMPLETE,
        items: [
          {
            action: SetupAction.VERIFY_SHELL,
            detail: stale ? 'Completion changed during the probe' : 'Verified current completion',
            resourceId: req.resourceId,
            expectedRevision: req.resourceRevision,
            verifiedRevision: stale ? '' : req.resourceRevision,
            outcome: stale ? SetupOutcome.FAILED : SetupOutcome.APPLIED,
            nextAction: stale ? SetupRecovery.REINSPECT : SetupRecovery.UNSPECIFIED,
          },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    get.mockImplementation((_id, req) => ({
      receipt: receipts.get(req.operationId),
    }))
    fleet.ids = ['one']
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByText(/Shell completion ·/))
    const firstVerify = screen.getByRole('button', { name: 'Verify both commands' })
    await waitFor(() => expect(firstVerify).toBeEnabled())
    fireEvent.click(firstVerify)
    await screen.findByText('Completion changed during the probe')
    const refresh = screen.getByRole('button', { name: 'Refresh status' })
    await waitFor(() => expect(refresh).toBeEnabled())
    fireEvent.click(refresh)
    expect(verify).toHaveBeenCalledTimes(1)
    expect(await listSetupBatches(storageAccountId()!)).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'All destination results' })).toHaveLength(1)
    const verifyCurrent = await screen.findByRole('button', { name: 'Verify both commands' })
    await waitFor(() => expect(verifyCurrent).toBeEnabled())
    fireEvent.click(verifyCurrent)
    await screen.findByText('Verified current completion')
    expect(verify.mock.calls.map(([, req]) => req.resourceRevision)).toEqual(['profile-revision', 'current-revision'])
    expect(verify.mock.calls.map(([, req]) => req.parentOperationId)).toEqual(['', ''])
    expect(await listSetupBatches(storageAccountId()!)).toHaveLength(2)
    fireEvent.click(screen.getByRole('button', { name: 'All destination results' }))
    expect(await screen.findByText('Completion changed during the probe')).toBeVisible()
  })

  it.each([
    {
      mode: SetupMode.CONFIGURE,
      recovery: SetupRecovery.REVIEW_MARKER,
      label: 'Review remaining skill update',
      path: '/fixture/.agents/skills/example/.leapmux-skill.json',
    },
    {
      mode: SetupMode.UNINSTALL_SKILLS,
      recovery: SetupRecovery.REVIEW_AGAIN,
      label: 'Review remaining changes',
      path: '/fixture/.agents/skills/example/SKILL.md',
    },
    {
      mode: SetupMode.UNINSTALL_COMPLETION,
      recovery: SetupRecovery.REVIEW_AGAIN,
      label: 'Review remaining changes',
      path: '/fixture/.zsh/completions/_leapmux',
    },
  ])('reviews only the held predecessor and applies the reviewed change in mode $mode', async ({ mode, recovery, label, path }) => {
    fleet.ids = ['one']
    const predecessor = { operationId: 'held-operation', unitId: 'held-unit', journalRevision: 'held-revision' }
    const prior = create(SetupReceiptSchema, {
      destinationId: 'one',
      operationId: predecessor.operationId,
      journalRevision: predecessor.journalRevision,
      requestedMode: mode,
      state: SetupRunState.INTERRUPTED,
      items: [
        {
          unitId: predecessor.unitId,
          canSupersede: true,
          nextAction: recovery,
          paths: [path],
        },
      ],
    })
    const receipts = new Map([
      [prior.operationId, prior],
    ])
    list.mockReturnValue({
      results: [
        { operationId: prior.operationId },
      ],
      nextCursor: '',
    })
    get.mockImplementation((_id, req) => ({
      receipt: receipts.get(req.operationId),
    }))
    preview.mockImplementationOnce(id => ({
      destinationId: id,
      reviewDigest: 'held-review',
      changes: [
        {
          id: 'only-change',
          precondition: 'held-file',
          summary: 'Change the reviewed file',
          paths: [path],
          actionable: true,
        },
      ],
    }))
    apply.mockImplementation((id, req) => {
      const receipt = create(SetupReceiptSchema, {
        destinationId: id,
        operationId: req.operationId,
        state: SetupRunState.COMPLETE,
        items: [
          {
            detail: 'Applied the reviewed file',
            paths: [path],
            outcome: SetupOutcome.APPLIED,
          },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Earlier results' }))
    fireEvent.click(await screen.findByRole('button', { name: prior.operationId }))
    const reviewAgain = await screen.findByRole('button', { name: label })
    await waitFor(() => expect(reviewAgain).toBeEnabled())
    fireEvent.click(reviewAgain)
    const applyButton = await screen.findByRole('button', { name: 'Apply selected' })
    expect(screen.getAllByRole('article')).toHaveLength(1)
    expect(screen.getByText(path, { exact: true })).toBeVisible()
    await waitFor(() => expect(applyButton).toBeEnabled())
    fireEvent.click(applyButton)
    expect(await screen.findByText('Applied the reviewed file')).toBeVisible()
    const intent = preview.mock.calls[0]![1].intent
    expect(intent).toMatchObject({
      destinationId: 'one',
      mode,
      predecessors: [predecessor],
      tools: [],
      changes: [],
      repairs: [],
      setSuggestions: SetupSuggestion.UNSPECIFIED,
    })
    expect(apply.mock.calls[0]![1]).toMatchObject({ intent, reviewDigest: 'held-review' })
  })

  it('opens the ordinary uninstall choices when the rejected unit holds no reservation', async () => {
    fleet.ids = ['one']
    const receipt = create(SetupReceiptSchema, {
      destinationId: 'one',
      operationId: 'rejected',
      requestedMode: SetupMode.UNINSTALL_SKILLS,
      state: SetupRunState.COMPLETE,
      items: [
        { nextAction: SetupRecovery.REVIEW_AGAIN },
      ],
    })
    list.mockReturnValue({
      results: [
        { operationId: receipt.operationId },
      ],
      nextCursor: '',
    })
    get.mockReturnValue({ receipt })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Earlier results' }))
    fireEvent.click(await screen.findByRole('button', { name: receipt.operationId }))
    const reviewAgain = await screen.findByRole('button', { name: 'Review remaining changes' })
    await waitFor(() => expect(reviewAgain).toBeEnabled())
    fireEvent.click(reviewAgain)
    expect(await screen.findByRole('heading', { name: 'Choose installed items to uninstall' })).toBeVisible()
    expect(screen.getByRole('heading', { name: 'Agent Skills' })).toBeVisible()
    expect(preview).not.toHaveBeenCalled()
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
        state: SetupRunState.COMPLETE,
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
