import type { SetupReceipt } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { IDBFactory, IDBObjectStore } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SetupAction, SetupDirectory, SetupEditDecision, SetupKeySchema, SetupMode, SetupOptionSchema, SetupOutcome, SetupReceiptSchema, SetupRecovery, SetupResourceSchema, SetupResultSummarySchema, SetupRunState, SetupShell, SetupState, SetupSuggestion } from '~/generated/proto/leapmux/v1/setup_pb'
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
    completionInstalled: false,
    systemCliOutdated: false,
    skillFixture: false,
    desktopSuggestions: 0 as SetupSuggestion,
    desktopMode: false,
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
  if (fleet.desktopMode && id === 'desktop') {
    inventory.workerId = ''
    inventory.suggestions = fleet.desktopSuggestions
  }
  if (fleet.includeCommand) {
    const key = create(SetupKeySchema, {
      option: { case: 'cliDirectory', value: SetupDirectory.USER },
    })
    inventory.options.push(create(SetupOptionSchema, { key, applicable: true, selectedByDefault: true }))
    inventory.resources.push(create(SetupResourceSchema, {
      id: 'command',
      name: 'leapmux',
      key,
      state: SetupState.ABSENT,
      revision: fleet.commandRevision,
      qualifiers: [
        create(SetupKeySchema, {
          option: { case: 'tool', value: 1 },
        }),
      ],
    }))
  }
  if (fleet.completionInstalled) {
    inventory.resources.push(create(SetupResourceSchema, {
      id: `${id}-completion`,
      name: 'nushell completion',
      state: SetupState.CURRENT,
      key: create(SetupKeySchema, {
        option: { case: 'completion', value: SetupShell.NUSHELL },
      }),
      qualifiers: [
        create(SetupKeySchema, {
          option: { case: 'tool', value: 2 },
        }),
      ],
    }))
  }
  for (const resource of inventory.resources) {
    if (resource.id !== 'command' && resource.id !== `${id}-completion`)
      resource.revision = fleet.profileRevision
    if (fleet.profileModified && resource.id !== 'command' && resource.id !== `${id}-completion`)
      resource.state = SetupState.MODIFIED
    if (fleet.skillFixture && resource.id !== 'command' && resource.id !== `${id}-completion`) {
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
    inventory.options.push(
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillTarget', value: 'agents' },
        },
        applicable: true,
        selectedByDefault: true,
      }),
      ...['example', 'keep'].map(value => create(SetupOptionSchema, {
        key: {
          option: { case: 'skillName', value },
        },
        applicable: true,
        selectedByDefault: true,
      })),
    )
  }
  if (fleet.systemCliOutdated && id === 'desktop') {
    inventory.options.push(
      create(SetupOptionSchema, {
        key: {
          option: { case: 'cliDirectory', value: SetupDirectory.USER },
        },
        applicable: true,
        selectedByDefault: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'cliDirectory', value: SetupDirectory.SYSTEM },
        },
        applicable: true,
        selectedByDefault: false,
      }),
    )
    inventory.resources.push(
      create(SetupResourceSchema, {
        id: 'cmd-user',
        name: 'leapmux',
        state: SetupState.ABSENT,
        key: {
          option: { case: 'cliDirectory', value: SetupDirectory.USER },
        },
      }),
      create(SetupResourceSchema, {
        id: 'cmd-sys',
        name: 'leapmux',
        state: SetupState.OUTDATED,
        key: {
          option: { case: 'cliDirectory', value: SetupDirectory.SYSTEM },
        },
      }),
    )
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
        const isDesktop = fleet.desktopMode && id === 'desktop'
        return {
          route: id,
          ...(isDesktop
            ? {}
            : { workerId: id }),
          label: isDesktop ? 'This computer' : id,
          ...(fleet.offline.has(id)
            ? {}
            : { inventory }),
          online: !fleet.offline.has(id),
        }
      }),
    }),
    setupClient: (id: string | undefined) => {
      const route = id ?? 'desktop'
      return {
        inspectSetup: () => inspect(route),
        previewSetup: async (req: unknown) => ({
          recoveryScopeId: `scope-${route}`,
          ...await preview(route, req),
        }),
        applySetup: async (req: unknown) => scopedReceipt(route, await apply(route, req)),
        resumeSetup: async (req: unknown) => scopedReceipt(route, await resume(route, req)),
        getSetupResult: async (req: unknown) => scopedReceipt(route, await get(route, req)),
        retireSetup: async (req: unknown) => scopedReceipt(route, await retire(route, req)),
        verifySetup: async (req: unknown) => scopedReceipt(route, await verify(route, req)),
        listSetupResults: async (req: unknown) => {
          const page = await list(route, req)
          return {
            ...page,
            results: page.results.map((summary: { recoveryScopeId?: string }) => ({ ...summary, recoveryScopeId: summary.recoveryScopeId || `scope-${route}` })),
          }
        },
      }
    },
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
  fleet.completionInstalled = false
  fleet.systemCliOutdated = false
  fleet.skillFixture = false
  fleet.desktopSuggestions = SetupSuggestion.AVAILABLE
  fleet.desktopMode = false
  sessionLifetime = new AbortController()
  const scope = {
    userId: 'setup-user',
    storageAccount: storageAccountId(),
    generation: 1,
    signal: sessionLifetime.signal,
  }
  detach = setWorkerTrustScopeReader(() => scope)
  vi.clearAllMocks()
  apply.mockReset()
  get.mockReset()
  resume.mockReset()
  retire.mockReset()
  verify.mockReset()
  inspect.mockReset().mockImplementation(inventoryFor)
  list.mockReset().mockReturnValue({ results: [], nextCursor: '' })
  preview.mockReset().mockImplementation((id: string) => ({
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
  const nushell = await screen.findByRole<HTMLInputElement>('checkbox', { name: /^Nushell/ })
  await waitFor(() => expect(nushell).toBeEnabled())
  if (!nushell.checked)
    fireEvent.click(nushell)
  const reviewBtn = await screen.findByRole('button', { name: 'Review & Apply…' })
  await waitFor(() => expect(reviewBtn).toBeEnabled())
  fireEvent.click(reviewBtn)
  const dialog = await screen.findByRole('dialog', { name: 'Review changes' })
  return within(dialog).findByRole('button', { name: 'Apply changes' })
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
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    expect(get).toHaveBeenCalledOnce()
    expect(get.mock.calls[0]![1]).toMatchObject({
      operationId: apply.mock.calls[0]![1].operationId,
      destinationId: 'one',
      recoveryScopeId: 'scope-one',
    })
    expect(within(resultsDialog).getByText('The operation is still running.')).toBeVisible()
    expect(within(resultsDialog).queryByRole('button', { name: /retire an unstarted operation/ })).toBeNull()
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
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    expect(within(resultsDialog).getByText('Worker refused setup.')).toBeVisible()
    expect(within(resultsDialog).getByText('The latest setup result is unconfirmed. The destination returned a different setup result.')).toBeVisible()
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
    await waitFor(() => expect(screen.getByRole('button', { name: 'Apply changes' })).toBeEnabled())
    expect(get).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog', { name: 'Setup results' })).toBeNull()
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

  it('keeps dispatching the approved batch while History is disabled and ignores Escape while busy', async () => {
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

    const reviewDialog = screen.getByRole('dialog', { name: 'Review changes' })
    expect(within(reviewDialog).getByRole('button', { name: 'History' })).toBeDisabled()
    expect(within(reviewDialog).getByRole('button', { name: 'Close' })).toBeDisabled()
    fireEvent.click(within(reviewDialog).getByRole('button', { name: 'History' }))
    // Escape/cancel and backdrop clicks are ignored while Apply is in flight (busy).
    const cancelEvent = new Event('cancel', { bubbles: false, cancelable: true })
    reviewDialog.dispatchEvent(cancelEvent)
    expect(cancelEvent.defaultPrevented).toBe(true)
    expect(reviewDialog).not.toHaveAttribute('data-closing')
    reviewDialog.getBoundingClientRect = () => ({
      left: 100,
      top: 100,
      right: 500,
      bottom: 500,
      width: 400,
      height: 400,
      x: 100,
      y: 100,
      toJSON: () => ({}),
    })
    fireEvent.pointerDown(reviewDialog, { clientX: 10, clientY: 10 })
    fireEvent.click(reviewDialog, { clientX: 10, clientY: 10 })
    expect(reviewDialog).not.toHaveAttribute('data-closing')
    expect(screen.getByRole('dialog', { name: 'Review changes' })).toBeVisible()

    gate.resolve()
    await screen.findByRole('dialog', { name: 'Setup results' })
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
    const reviewHeading = screen.getByRole('heading', { name: 'Review changes' })
    await waitFor(() => expect(reviewHeading).toHaveFocus())
    const inspectButtons = screen.getAllByRole('button', { name: 'Inspect profile' })
    expect(inspectButtons).toHaveLength(2)
    fireEvent.click(inspectButtons[1]!)
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Review changes' })).toBeNull())
    expect(screen.getByTestId('setup-destination-two')).toBeChecked()
    expect(apply).not.toHaveBeenCalled()
  })

  it('keeps corrupt history visible while allowing a read-only review and explains the Apply block inside the Review modal', async () => {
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
    // Mount-time alert appears without issuing listSetupResults on mount.
    expect(await screen.findByText(/Setup history contains invalid batches/)).toBeVisible()
    expect(list).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Open setup history' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    expect(await within(historyDialog).findByText(new RegExp(corrupt.batchId))).toBeVisible()
    const group = await within(historyDialog).findByRole('button', { name: 'View results for 1 machine' })
    await waitFor(() => expect(group).toBeEnabled())
    fireEvent.click(group)
    expect(await screen.findByRole('button', { name: 'Resume approved changes' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))

    const applyButton = await reviewSelected()
    const reviewDialog = screen.getByRole('dialog', { name: 'Review changes' })
    expect(preview).toHaveBeenCalledOnce()
    expect(applyButton).toBeDisabled()
    expect(within(reviewDialog).getByRole('alert')).toHaveTextContent(/invalid batches/)
    expect(within(reviewDialog).getByRole('button', { name: 'History' })).toBeEnabled()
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
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    fireEvent.click(await within(historyDialog).findByRole('button', { name: predecessor.operationId }))
    const recoveryAction = () => within(screen.getByText('Turn off startup updates').closest('article')!).getByRole('button', { name: 'Review remaining changes' })
    await waitFor(() => expect(recoveryAction()).toBeEnabled())
    recoveryAction().focus()
    fireEvent.click(recoveryAction())
    await waitFor(() => expect(screen.getByRole('button', { name: 'Apply changes' })).toBeEnabled())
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
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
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
      const b = {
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
      await addSetupBatch(account, b, saved)
      saved.push(b)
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
    await reviewSelected()
    expect(await screen.findByText(/previous operation is awaiting confirmation/)).toBeVisible()
    expect(get).toHaveBeenCalledTimes(1)
    expect(preview).not.toHaveBeenCalled()
    const reviewDialog = screen.getByRole('dialog', { name: 'Review changes' })
    const historyBtn = within(reviewDialog).getByRole('button', { name: 'History' })
    await waitFor(() => expect(historyBtn).toBeEnabled())
    fireEvent.click(historyBtn)
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    const group = (await within(historyDialog).findByText(id(302))).closest('article')!
    const viewGroup = within(group).getByRole('button', { name: /View results/ })
    await waitFor(() => expect(viewGroup).toBeEnabled())
    fireEvent.click(viewGroup)
    fireEvent.click(await screen.findByRole('button', { name: /Check admission and retire/ }))
    expect(await screen.findByText(/retired the operation/)).toBeVisible()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Done' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    const evaluated = get.mock.calls.length
    const commit = await reviewSelected()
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
    const approve = await reviewSelected()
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
    const applyBtn = await reviewSelected()
    await waitFor(() => expect(applyBtn).toBeEnabled())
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
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    fireEvent.click(await within(historyDialog).findByRole('button', { name: failedId }))
    fireEvent.click(await screen.findByRole('button', { name: 'Retry verification' }))
    expect(await screen.findByText('Verified the reviewed revision')).toBeVisible()
    const resultsDialog = screen.getByRole('dialog', { name: 'Setup results' })
    const historyBtn = within(resultsDialog).getByRole('button', { name: 'History' })
    await waitFor(() => expect(historyBtn).toBeEnabled())
    fireEvent.click(historyBtn)
    const reopenedHistory = await screen.findByRole('dialog', { name: 'Setup history' })
    const failedBtn = await within(reopenedHistory).findByRole('button', { name: failedId })
    await waitFor(() => expect(failedBtn).toBeEnabled())
    fireEvent.click(failedBtn)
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
      uninstallButton: 'Uninstall skills…',
      label: 'Resolve conflict…',
    },
    {
      mode: SetupMode.UNINSTALL_COMPLETION,
      recovery: SetupRecovery.REVIEW_AGAIN,
      uninstallButton: 'Uninstall completions…',
      label: 'Review remaining changes',
    },
    {
      mode: SetupMode.UNINSTALL_SKILLS,
      recovery: SetupRecovery.REVIEW_EDIT,
      uninstallButton: 'Uninstall skills…',
      label: 'Resolve conflict…',
      dismiss: true,
    },
  ])('handles the exact excluded uninstall review for $uninstallButton (dismiss: $dismiss)', async ({ mode, recovery, uninstallButton, label, dismiss }) => {
    fleet.profileModified = true
    fleet.skillFixture = mode === SetupMode.UNINSTALL_SKILLS
    fleet.completionInstalled = mode === SetupMode.UNINSTALL_COMPLETION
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
    fireEvent.click(screen.getByTestId('setup-destination-two'))
    fireEvent.click(screen.getByRole('button', { name: uninstallButton }))

    const uninstallDialog = await screen.findByRole('dialog', {
      name: mode === SetupMode.UNINSTALL_SKILLS
        ? 'Uninstall Agent Skills'
        : 'Uninstall shell completion',
    })
    fireEvent.click(within(uninstallDialog).getByRole('checkbox', {
      name: fleet.skillFixture ? /^keep/ : /^Update Nushell startup file/,
    }))
    fireEvent.click(within(uninstallDialog).getByRole('button', { name: 'Review removal…' }))
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    const approve = within(reviewDialog).getByRole('button', { name: 'Apply changes' })
    await waitFor(() => expect(approve).toBeEnabled())
    const original = preview.mock.calls.find(([id]) => id === 'two')?.[1].intent
    expect(original.mode).toBe(mode)
    expect(original.changes).toHaveLength(1)
    fireEvent.click(approve)

    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    const reviewLater = await within(resultsDialog).findByRole('button', { name: label })
    await waitFor(() => expect(reviewLater).toBeEnabled())
    fireEvent.click(reviewLater)
    if (recovery === SetupRecovery.REVIEW_EDIT) {
      expect(await screen.findByText('-local copy')).toBeVisible()
      if (dismiss) {
        const repairDlg = screen.getByRole('dialog', { name: 'Resolve file conflict' })
        fireEvent.click(within(repairDlg).getByRole('button', { name: 'Cancel' }))
        await waitFor(() => expect(reviewLater).toHaveFocus())
        fireEvent.click(within(resultsDialog).getByRole('button', { name: 'Done' }))
        expect(await screen.findByTestId('setup-destination-one')).toBeChecked()
        expect(screen.getByTestId('setup-destination-two')).toBeChecked()
        expect(apply).toHaveBeenCalledOnce()
        return
      }
      const repairDlg = screen.getByRole('dialog', { name: 'Resolve file conflict' })
      fireEvent.click(within(repairDlg).getByRole('button', { name: 'Back up and remove…' }))
      fireEvent.click(within(repairDlg).getByRole('button', { name: 'Confirm backup and removal' }))
    }
    const reopenedReview = await screen.findByRole('dialog', { name: 'Review changes' })
    await waitFor(() => expect(within(reopenedReview).getByRole('heading', { name: 'Review changes' })).toHaveFocus())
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

  it('returns to the repaired file after closing the Review modal', async () => {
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
    const shellSection = within(await screen.findByRole('region', { name: 'Shell completion' }))
    fireEvent.click(shellSection.getByRole('button', { name: 'Details' }))
    const file = shellSection.getByRole('button', { name: 'Resolve conflict…' })
    file.focus()
    fireEvent.click(file)
    expect(await screen.findByText('-custom startup')).toBeVisible()
    const repairDlg = screen.getByRole('dialog', { name: 'Resolve file conflict' })
    fireEvent.click(within(repairDlg).getByRole('button', { name: 'Back up and replace…' }))
    fireEvent.click(within(repairDlg).getByRole('button', { name: 'Confirm backup and replacement' }))
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    const backBtn = within(reviewDialog).getByRole('button', { name: 'Back' })
    await waitFor(() => expect(backBtn).toBeEnabled())
    fireEvent.click(backBtn)
    await waitFor(() => expect(shellSection.getByRole('button', { name: 'Resolve conflict…' })).toHaveFocus())
    expect(apply).not.toHaveBeenCalled()
  })

  it('keeps skill details open and focuses the repaired skill file on return', async () => {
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
    const skillRegion = within(await screen.findByRole('region', { name: 'example' }))
    fireEvent.click(skillRegion.getByRole('button', { name: 'Details' }))
    const file = skillRegion.getByRole('button', { name: 'Resolve conflict…' })
    file.focus()
    fireEvent.click(file)
    fireEvent.click(await screen.findByRole('button', { name: 'Keep my copy' }))
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    const back = within(reviewDialog).getByRole('button', { name: 'Back' })
    await waitFor(() => expect(back).toBeEnabled())
    fireEvent.click(back)
    await waitFor(() => expect(skillRegion.getByRole('button', { name: 'Resolve conflict…' })).toHaveFocus())
    expect(skillRegion.getByRole('button', { name: 'Hide details' })).toHaveAttribute('aria-expanded', 'true')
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
          nextAction: intent.repairs.length ? SetupRecovery.UNSPECIFIED : SetupRecovery.REVIEW_EDIT,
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
    fireEvent.click(screen.getByRole('checkbox', { name: /^Nushell/ }))
    if (fleet.includeCommand)
      fireEvent.click(screen.getByRole('checkbox', { name: /^User/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Review & Apply…' }))

    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    const file = await within(reviewDialog).findByRole('button', { name: 'Resolve conflict…' })
    await waitFor(() => expect(file).toBeEnabled())
    file.focus()
    fireEvent.click(file)
    const repairDlg = await screen.findByRole('dialog', { name: 'Resolve file conflict' })
    if (replace) {
      const replaceButton = await within(repairDlg).findByRole('button', { name: 'Back up and replace…' })
      await waitFor(() => expect(replaceButton).toBeEnabled())
      fireEvent.click(replaceButton)
      fireEvent.click(within(repairDlg).getByRole('button', { name: 'Confirm backup and replacement' }))
    }
    else {
      fireEvent.click(await within(repairDlg).findByRole('button', { name: 'Keep my copy' }))
    }
    await waitFor(() => expect(preview).toHaveBeenCalledTimes(3))
    await waitFor(() => expect(within(screen.getByRole('dialog', { name: 'Review changes' })).getByRole('heading', { name: 'Review changes' })).toHaveFocus())
    const decision = [
      expect.objectContaining(repair),
    ]
    expect(preview.mock.lastCall![1].intent.repairs).toEqual(decision)

    const back = within(screen.getByRole('dialog', { name: 'Review changes' })).getByRole('button', { name: 'Edit selection' })
    await waitFor(() => expect(back).toBeEnabled())
    fireEvent.click(back)
    const reviewBtn = screen.getByRole('button', { name: 'Review & Apply…' })
    await waitFor(() => expect(reviewBtn).toHaveFocus())

    if (edit === 'profile') {
      fireEvent.click(screen.getByRole('checkbox', { name: /^Update Nushell startup file/ }))
    }
    else if (edit === 'command') {
      fireEvent.click(screen.getByRole('checkbox', { name: /^User/ }))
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
    fireEvent.click(reviewBtn)

    if (edit === 'offline' || edit === 'account' || edit === 'scope') {
      const message = edit === 'offline'
        ? 'The destination stopped responding.'
        : 'The reviewed destination changed. Refresh its status before continuing.'
      const nextReview = await screen.findByRole('dialog', { name: 'Review changes' })
      expect(await within(nextReview).findByText(message)).toBeVisible()
      expect(inspect.mock.calls).toEqual([
        ['one'],
      ])
      expect(preview).toHaveBeenCalledTimes(3)
      expect(within(nextReview).getByRole('button', { name: 'Apply changes' })).toBeDisabled()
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
      const nextReview = await screen.findByRole('dialog', { name: 'Review changes' })
      expect(within(nextReview).queryByText('Apply will save a backup of the original file.')).toBeNull()
    }
    expect(apply).not.toHaveBeenCalled()
  })

  it('reviews only the Worker startup preference from single-machine direct edit', async () => {
    render(() => <DeveloperToolsControl />)
    await waitFor(() => expect(screen.getByLabelText('Select all available')).toBeEnabled())
    fireEvent.click(screen.getByTestId('setup-destination-one'))
    const startup = screen.getByRole('switch', { name: /Keep skills updated when Worker starts/ })
    fireEvent.click(startup)
    fireEvent.click(screen.getByRole('button', { name: 'Review & Apply…' }))
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    expect(within(reviewDialog).getByRole('button', { name: 'Apply changes' })).toBeEnabled()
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
      ]
        .filter(r => r.destinationId === id)
        .map(r => create(SetupResultSummarySchema, { operationId: r.operationId, state: r.state })),
      nextCursor: '',
    }))
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    await screen.findByText('Receipt 1')
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Setup results' })).getByRole('button', { name: 'Done' }))
    fireEvent.click(await reviewSelected())
    await screen.findByText('Receipt 4')
    const batches = await listSetupBatches(storageAccountId()!)
    expect(batches).toHaveLength(2)

    const failedRead = vi.spyOn(IDBObjectStore.prototype, 'index').mockImplementationOnce(() => {
      throw new DOMException('The history prefix could not be read.', 'UnknownError')
    })
    try {
      const resultsDialog = screen.getByRole('dialog', { name: 'Setup results' })
      fireEvent.click(within(resultsDialog).getByRole('button', { name: 'History' }))
      const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
      expect(await within(historyDialog).findByRole('alert')).toHaveTextContent('The history prefix could not be read.')
      expect(within(historyDialog).queryByRole('button', { name: /View results/ })).toBeNull()
    }
    finally {
      failedRead.mockRestore()
    }
    const historyDialog = screen.getByRole('dialog', { name: 'Setup history' })
    const refreshBtn = within(historyDialog).getByRole('button', { name: 'Refresh' })
    await waitFor(() => expect(refreshBtn).toBeEnabled())
    fireEvent.click(refreshBtn)
    await waitFor(() => expect(within(historyDialog).getAllByRole('button', { name: /View results for 2 machines/ })).toHaveLength(2))
    expect(await listSetupBatches(storageAccountId()!)).toEqual(batches)
    for (const b of batches) {
      const group = () => within(within(historyDialog).getByText(b.batchId).closest('article')!)
      await waitFor(() => expect(group().getByRole('button', { name: 'Remove local grouping' })).toBeEnabled())
      fireEvent.click(group().getByRole('button', { name: 'Remove local grouping' }))
      fireEvent.click(group().getByRole('button', { name: 'Remove grouping from this browser?' }))
      await waitFor(() => expect(within(historyDialog).queryByText(b.batchId)).not.toBeInTheDocument())
    }
    expect(await listSetupBatches(storageAccountId()!)).toEqual([])
    fleet.offline.add('two')
    cleanup()
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const reopened = await screen.findByRole('dialog', { name: 'Setup history' })
    const one = [
      ...receipts.values(),
    ].filter(r => r.destinationId === 'one')
    for (const receipt of one)
      expect(await within(reopened).findByRole('button', { name: receipt.operationId })).toBeVisible()
    expect(within(reopened).getByText('Offline', { exact: true })).toBeVisible()
    expect(within(reopened).queryByRole('button', { name: /View results/ })).toBeNull()
    for (const receipt of [
      ...receipts.values(),
    ].filter(r => r.destinationId === 'two'))
      expect(within(reopened).queryByRole('button', { name: receipt.operationId })).toBeNull()
    fireEvent.click(within(reopened).getByRole('button', { name: one[0]!.operationId }))
    expect(await screen.findByText('Receipt 1')).toBeVisible()
    expect(screen.queryByText('Receipt 2')).toBeNull()
  })

  it('refuses Apply before any dispatch when the browser cannot commit the reviewed membership and clears modal error on close', async () => {
    render(() => <DeveloperToolsControl />)
    const button = await reviewBoth()
    const fail = vi.spyOn(IDBObjectStore.prototype, 'add').mockImplementationOnce(() => {
      throw new DOMException('Setup store is full.', 'QuotaExceededError')
    })
    try {
      fireEvent.click(button)
      const reviewDialog = screen.getByRole('dialog', { name: 'Review changes' })
      expect(await within(reviewDialog).findByRole('alert')).toHaveTextContent(/store is full/i)
      expect(apply).not.toHaveBeenCalled()
      expect(await listSetupBatches(storageAccountId()!)).toEqual([])
      // Closing the modal clears the modal-only error so it does not leak onto the main panel.
      fireEvent.click(within(reviewDialog).getByRole('button', { name: 'Edit selection' }))
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Review changes' })).toBeNull())
      expect(screen.queryByText(/store is full/i)).toBeNull()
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
    const reviewDialog = screen.getByRole('dialog', { name: 'Review changes' })
    await within(reviewDialog).findByRole('alert')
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
    const confirm = await reviewSelected()
    await waitFor(() => expect(confirm).toBeEnabled())
    fireEvent.click(confirm)
    const inspectBtn = await screen.findByRole('button', { name: 'Inspect machine' })
    await waitFor(() => expect(inspectBtn).toBeEnabled())
    fleet.offline.delete('two')
    fireEvent.click(inspectBtn)
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Setup results' })).toBeNull())
    expect(screen.getByTestId('setup-destination-two')).toBeChecked()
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
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    expect(within(resultsDialog).getByText('PowerShell profile needs review')).toBeVisible()
    expect(within(resultsDialog).getByText('two/file')).toBeVisible()
    expect(within(resultsDialog).getByRole('button', { name: 'Inspect profile' })).toBeEnabled()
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
              { action: SetupAction.INSTALL_COMMAND, outcome: SetupOutcome.APPLIED, detail: 'Installed the command' },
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
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    const recoverBtn = await within(resultsDialog).findByRole('button', { name: 'Review remaining changes' })
    expect(within(resultsDialog).getByText('Installed the command')).toBeVisible()
    expect(within(resultsDialog).getByText('Preserved the earlier recovery file')).toBeVisible()
    const techDetails = within(resultsDialog).getAllByText('Technical details')[0]!.closest('details') as HTMLDetailsElement
    techDetails.open = true
    expect(within(resultsDialog).getByText('successor-operation')).toBeVisible()
    expect(within(resultsDialog).getByText('successor-unit')).toBeVisible()
    expect(within(resultsDialog).queryByRole('button', { name: 'Resume approved changes' })).toBeNull()
    await waitFor(() => expect(recoverBtn).toBeEnabled())
    fireEvent.click(recoverBtn)
    await screen.findByRole('dialog', { name: 'Review changes' })
    await waitFor(() => expect(preview).toHaveBeenCalledTimes(3))
    expect(preview.mock.calls[2]![1].intent.setSuggestions).toBe(SetupSuggestion.MUTED)
    expect(preview.mock.calls[2]![1].intent.predecessors).toEqual([
      expect.objectContaining({
        operationId: [
          ...receipts.values(),
        ].find(r => r.destinationId === 'one')?.operationId,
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
    fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
    const retry = await screen.findByRole('button', { name: 'Retry verification' })
    expect(screen.queryByRole('button', { name: 'Resume approved changes' })).toBeNull()
    await waitFor(() => expect(retry).toBeEnabled())
    fireEvent.click(retry)
    await screen.findByText('Standalone probe succeeded')
    expect(screen.getByText('All changes applied')).toBeVisible()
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
    fireEvent.click(await reviewSelected())
    const manual = await screen.findByRole('button', { name: 'Check manual link' })
    await waitFor(() => expect(manual).toBeEnabled())
    fireEvent.click(manual)
    await screen.findByText('The reviewed command source changed.')
    const refresh = screen.getByRole('button', { name: 'Refresh status' })
    await waitFor(() => expect(refresh).toBeEnabled())
    fireEvent.click(refresh)
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Setup results' })).toBeNull())
    expect(screen.getByRole('region', { name: 'Command-line tools' })).toBeVisible()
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
    const firstVerify = await screen.findByRole('button', { name: 'Verify' })
    await waitFor(() => expect(firstVerify).toBeEnabled())
    fireEvent.click(firstVerify)
    await screen.findByText('Completion changed during the probe')
    const refresh = screen.getByRole('button', { name: 'Refresh status' })
    await waitFor(() => expect(refresh).toBeEnabled())
    fireEvent.click(refresh)
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Setup results' })).toBeNull())
    expect(verify).toHaveBeenCalledTimes(1)
    expect(await listSetupBatches(storageAccountId()!)).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'All machine results' })).toBeVisible()
    const verifyCurrent = await screen.findByRole('button', { name: 'Verify' })
    await waitFor(() => expect(verifyCurrent).toBeEnabled())
    fireEvent.click(verifyCurrent)
    await screen.findByText('Verified current completion')
    expect(verify.mock.calls.map(([, req]) => req.resourceRevision)).toEqual(['profile-revision', 'current-revision'])
    expect(verify.mock.calls.map(([, req]) => req.parentOperationId)).toEqual(['', ''])
    expect(await listSetupBatches(storageAccountId()!)).toHaveLength(2)
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Setup results' })).getByRole('button', { name: 'All machine results' }))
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
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    fireEvent.click(await within(historyDialog).findByRole('button', { name: prior.operationId }))
    const reviewAgain = await screen.findByRole('button', { name: label })
    await waitFor(() => expect(reviewAgain).toBeEnabled())
    fireEvent.click(reviewAgain)
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    const applyButton = within(reviewDialog).getByRole('button', { name: 'Apply changes' })
    expect(within(reviewDialog).getAllByRole('article')).toHaveLength(1)
    expect(within(reviewDialog).getByText(path, { exact: true })).toBeVisible()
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

  it('opens the uninstall modal when the rejected unit holds no reservation', async () => {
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
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    fireEvent.click(await within(historyDialog).findByRole('button', { name: receipt.operationId }))
    const reviewAgain = await screen.findByRole('button', { name: 'Review remaining changes' })
    await waitFor(() => expect(reviewAgain).toBeEnabled())
    fireEvent.click(reviewAgain)
    expect(await screen.findByRole('dialog', { name: 'Uninstall Agent Skills' })).toBeVisible()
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
      const [b] = await listSetupBatches(storageAccountId()!)
      persistedBeforeDispatch = b?.destinations.find(m => m.workerId === id)?.verificationOperationIds?.includes(req.operationId) === true
      throw new Error('Connection lost before verification admission.')
    })
    retire.mockImplementation((id, req) => {
      const receipt = makeReceipt(id, req.operationId, SetupRunState.RETIRED)
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await reviewBoth())
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    fireEvent.click(await within(resultsDialog).findByRole('button', { name: 'Verify' }))
    await within(resultsDialog).findByRole('button', { name: 'Check verification admission' })
    expect(persistedBeforeDispatch).toBe(true)
    cleanup()
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    const viewTwo = await within(historyDialog).findByRole('button', { name: 'View results for 2 machines' })
    await waitFor(() => expect(viewTwo).toBeEnabled())
    fireEvent.click(viewTwo)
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
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    fireEvent.click(await within(resultsDialog).findByRole('button', { name: 'Verify' }))
    await within(resultsDialog).findByText('First probe failed')
    const saved = await listSetupBatches(storageAccountId()!)
    expect(saved).toHaveLength(1)
    expect(saved[0]!.destinations.map(d => d.workerId)).toEqual(['one', 'two'])
    expect(saved[0]!.destinations[0]).toMatchObject({
      verificationOperationIds: [verify.mock.calls[0]![1].operationId],
    })
    cleanup()
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    const viewTwo = await within(historyDialog).findByRole('button', { name: 'View results for 2 machines' })
    await waitFor(() => expect(viewTwo).toBeEnabled())
    fireEvent.click(viewTwo)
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
    await reviewBoth()
    await screen.findByText(/previous operation is awaiting confirmation/)
    expect(preview).toHaveBeenCalledTimes(3)
    expect(preview.mock.calls.at(-1)?.[0]).toBe('one')
    const reviewDialog = screen.getByRole('dialog', { name: 'Review changes' })
    fireEvent.click(within(reviewDialog).getByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    const viewTwo = await within(historyDialog).findByRole('button', { name: 'View results for 2 machines' })
    await waitFor(() => expect(viewTwo).toBeEnabled())
    fireEvent.click(viewTwo)
    fireEvent.click(await screen.findByRole('button', { name: /Check admission/ }))
    await screen.findByText('This machine retired the operation before it started.')
    expect(screen.getByText('Installed on the first machine.')).toBeVisible()
    expect(retire.mock.calls[0]?.[1].operationId).toBe(apply.mock.calls.find(([id]) => id === 'two')?.[1].operationId)
    expect(apply).toHaveBeenCalledTimes(2)
  })

  it('toggles Desktop Workspace setup invitation directly and handles scope mismatch, review fallback, pending admission, abort, interrupted receipt, and storage errors', async () => {
    fleet.desktopMode = true
    fleet.ids = ['desktop']
    fleet.desktopSuggestions = SetupSuggestion.AVAILABLE

    // 1. Happy path: silent apply + in-memory confirmation sync + refresh.
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      reviewDigest: 'sug-digest',
      notes: [],
      changes: [
        {
          id: 's1',
          action: SetupAction.SUGGESTIONS,
          actionable: true,
          summary: 'Mute invitation',
        },
      ],
    })
    apply.mockImplementationOnce((id, req) => {
      fleet.desktopSuggestions = SetupSuggestion.MUTED
      return {
        receipt: create(SetupReceiptSchema, {
          destinationId: id,
          operationId: req.operationId,
          state: SetupRunState.COMPLETE,
          items: [
            { action: SetupAction.SUGGESTIONS, outcome: SetupOutcome.APPLIED },
          ],
        }),
      }
    })
    render(() => <DeveloperToolsControl />)
    const toggle = await screen.findByRole<HTMLInputElement>('switch', { name: /Workspace setup invitation/ })
    expect(toggle.checked).toBe(true)
    fireEvent.click(toggle)
    await waitFor(() => expect(apply).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(toggle).toBeEnabled())
    expect(toggle.checked).toBe(false)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByText(/needs follow-up or confirmation/)).toBeNull()

    // 2. Scope mismatch throws error, resyncs switch checked, and does NOT open actionable review.
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'wrong-scope',
      reviewDigest: 'sug-digest',
      notes: [],
      changes: [
        {
          id: 's2',
          action: SetupAction.SUGGESTIONS,
          actionable: true,
          summary: 'Enable invitation',
        },
      ],
    })
    fireEvent.click(toggle)
    expect(await screen.findByRole('alert')).toHaveTextContent('The preview belongs to another destination.')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(toggle.checked).toBe(false)

    // 3. Non-suggestion / note preview opens Review modal (ExactReviewDraft), does not apply, Back restores focus and resyncs checked.
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      reviewDigest: 'sug-digest',
      notes: ['Requires manual confirmation'],
      changes: [
        {
          id: 's3',
          action: SetupAction.SUGGESTIONS,
          actionable: true,
          summary: 'Enable invitation',
        },
      ],
    })
    fireEvent.click(toggle)
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    expect(apply).toHaveBeenCalledTimes(1)
    fireEvent.click(within(reviewDialog).getByRole('button', { name: 'Back' }))
    await waitFor(() => expect(toggle).toHaveFocus())
    expect(toggle.checked).toBe(false)

    // 4. Unfinished/INTERRUPTED receipt clears stale comparison/parentBatch and opens Setup results modal.
    // First populate stale comparison + parentBatch by viewing a completed result, comparing its backup,
    // and navigating back to the main panel via Refresh status.
    const staleOpId = '00000000-0000-4000-8000-000000000099'
    get.mockResolvedValueOnce({
      receipt: create(SetupReceiptSchema, {
        destinationId: 'desktop',
        recoveryScopeId: 'scope-desktop',
        operationId: staleOpId,
        state: SetupRunState.COMPLETE,
        items: [
          {
            resourceId: 'desktop-profile',
            detail: 'Edited profile',
            backupPath: '/home/dev/.nu.bak',
            backupResourceId: 'bak-1',
            nextAction: SetupRecovery.REINSPECT,
          },
        ],
      }),
    })
    list.mockResolvedValueOnce({
      results: [
        {
          operationId: staleOpId,
          destinationId: 'desktop',
          recoveryScopeId: 'scope-desktop',
          createdUnixMillis: 1700000000000n,
        },
      ],
      nextCursor: '',
    })
    fireEvent.click(screen.getByRole('button', { name: 'History' }))
    const historyModal = await screen.findByRole('dialog', { name: 'Setup history' })
    fireEvent.click(await within(historyModal).findByText(/Unlinked machine operations/))
    fireEvent.click(await within(historyModal).findByRole('button', { name: staleOpId }))
    const staleResults = await screen.findByRole('dialog', { name: 'Setup results' })
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      notes: [],
      changes: [
        {
          resourceId: 'bak-1',
          summary: 'Stale backup diff',
          paths: ['/home/dev/.nu'],
          diff: '-old\n+new',
        },
      ],
    })
    fireEvent.click(within(staleResults).getByRole('button', { name: 'Compare with backup' }))
    expect(await within(staleResults).findByText('Stale backup diff')).toBeVisible()
    fireEvent.click(within(staleResults).getByRole('button', { name: 'Refresh status' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.getByRole('button', { name: 'All machine results' })).toBeVisible()

    const refreshedToggle = await screen.findByRole<HTMLInputElement>('switch', { name: /Workspace setup invitation/ })
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      reviewDigest: 'sug-digest',
      notes: [],
      changes: [
        {
          id: 's4',
          action: SetupAction.SUGGESTIONS,
          actionable: true,
          summary: 'Enable invitation',
        },
      ],
    })
    apply.mockImplementationOnce((id, req) => ({
      receipt: create(SetupReceiptSchema, {
        destinationId: id,
        operationId: req.operationId,
        state: SetupRunState.INTERRUPTED,
        items: [
          { nextAction: SetupRecovery.RESUME, detail: 'Interrupted toggle' },
        ],
      }),
    }))
    fireEvent.click(refreshedToggle)
    const interruptedDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    expect(interruptedDialog).toBeVisible()
    expect(within(interruptedDialog).getByText('Interrupted toggle')).toBeVisible()
    expect(within(interruptedDialog).queryByRole('region', { name: 'Backup comparison' })).toBeNull()
    expect(within(interruptedDialog).queryByRole('button', { name: 'All machine results' })).toBeNull()
    fireEvent.click(within(interruptedDialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const liveToggle = await screen.findByRole<HTMLInputElement>('switch', { name: /Workspace setup invitation/ })

    // 5. Storage remember error shows alert and resyncs switch checked.
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      reviewDigest: 'sug-digest',
      notes: [],
      changes: [
        {
          id: 's5',
          action: SetupAction.SUGGESTIONS,
          actionable: true,
          summary: 'Enable invitation',
        },
      ],
    })
    const failRemember = vi.spyOn(IDBObjectStore.prototype, 'add').mockImplementationOnce(() => {
      throw new DOMException('Quota full.', 'QuotaExceededError')
    })
    try {
      fireEvent.click(liveToggle)
      const quotaAlert = await screen.findByText(/Quota full/i)
      expect(quotaAlert.closest('[role="alert"]')).not.toBeNull()
      expect(liveToggle.checked).toBe(false)
    }
    finally {
      failRemember.mockRestore()
    }

    // 6. Session abort during applySetup does NOT open Setup results and resyncs checked.
    const abortGate = deferred<void>()
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      reviewDigest: 'sug-digest',
      notes: [],
      changes: [
        {
          id: 's6',
          action: SetupAction.SUGGESTIONS,
          actionable: true,
          summary: 'Enable invitation',
        },
      ],
    })
    apply.mockImplementationOnce(async () => {
      await abortGate.promise
      throw new Error('aborted')
    })
    fireEvent.click(liveToggle)
    await waitFor(() => expect(apply).toHaveBeenCalledTimes(3))
    sessionLifetime.abort()
    abortGate.resolve()
    await waitFor(() => expect(liveToggle).toBeEnabled())
    expect(screen.queryByRole('dialog', { name: 'Setup results' })).toBeNull()
    expect(liveToggle.checked).toBe(false)
  })

  it('shows mount-time recovery alert for unconfirmed local operations and keeps checkAdmissions confirmations in history during verify()', async () => {
    fleet.ids = ['one']
    const account = storageAccountId()!
    const priorOp = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa'
    await addSetupBatch(account, {
      batchId: 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb',
      destinations: [
        {
          workerId: 'one',
          destinationId: 'one',
          operationId: priorOp,
          recoveryScopeId: 'scope-one',
        },
      ],
    }, [])
    const receipts = new Map<string, SetupReceipt>()
    get.mockImplementation((id, req) => ({
      receipt: receipts.get(req.operationId) ?? create(SetupReceiptSchema, {
        destinationId: id,
        operationId: req.operationId,
        state: SetupRunState.COMPLETE,
      }),
    }))
    verify.mockImplementation((id, req) => {
      const receipt = create(SetupReceiptSchema, {
        destinationId: id,
        operationId: req.operationId,
        verificationParentOperationId: req.parentOperationId,
        state: SetupRunState.COMPLETE,
        items: [
          { outcome: SetupOutcome.APPLIED, detail: 'Verified cleanly' },
        ],
      })
      receipts.set(req.operationId, receipt)
      return { receipt }
    })
    render(() => <DeveloperToolsControl />)
    expect(await screen.findByText(/needs follow-up or confirmation/)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Open setup history' })).toBeVisible()
    expect(list).not.toHaveBeenCalled()

    // Triggering verify runs checkAdmissions (confirming priorOp) and preserves that confirmation in history().
    fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByText('Verified cleanly')).toBeVisible()
    const doneBtn = within(screen.getByRole('dialog', { name: 'Setup results' })).getByRole('button', { name: 'Done' })
    await waitFor(() => expect(doneBtn).toBeEnabled())
    fireEvent.click(doneBtn)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.queryByText(/needs follow-up or confirmation/)).toBeNull()
  })

  it('renders SetupHistoryDialog empty state, created===0 fallback heading, and Unlinked machine operations disclosure', async () => {
    fleet.ids = ['one']
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const emptyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    expect(await within(emptyDialog).findByText('No setup history yet.')).toBeVisible()
    const closeBtn = within(emptyDialog).getAllByRole('button', { name: 'Close' }).at(-1)!
    await waitFor(() => expect(closeBtn).toBeEnabled())
    fireEvent.click(closeBtn)
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Setup history' })).toBeNull())

    // Add a batch with created === 0 and an unlinked operation.
    const account = storageAccountId()!
    await addSetupBatch(account, {
      batchId: '12345678-0000-4000-8000-000000000000',
      destinations: [
        {
          workerId: 'one',
          destinationId: 'one',
          operationId: '11111111-1111-4111-8111-111111111111',
          recoveryScopeId: 'scope-one',
          confirmedOperationIds: ['11111111-1111-4111-8111-111111111111'],
        },
      ],
    }, [])
    list.mockResolvedValue({
      results: [
        { operationId: 'unlinked-op-9' },
      ],
      nextCursor: '',
    })
    fireEvent.click(screen.getByRole('button', { name: 'History' }))
    const populatedDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    expect(await within(populatedDialog).findByText('Saved batch (12345678)')).toBeVisible()
    const unlinkedSummary = await within(populatedDialog).findByText('Unlinked machine operations (1)')
    expect(unlinkedSummary.closest('details')).not.toHaveAttribute('open')
  })

  it('focuses Review removal inside Uninstall dialog on Edit selection even when direct edits are pending behind the modal', async () => {
    fleet.ids = ['one']
    fleet.completionInstalled = true
    render(() => <DeveloperToolsControl />)
    // Create a pending direct edit so the sticky bar (`Review & Apply…`) is mounted behind the dialog.
    const startupSwitch = await screen.findByRole('switch', { name: /Keep skills updated when Worker starts/ })
    fireEvent.click(startupSwitch)
    const stickyReview = screen.getByRole('button', { name: 'Review & Apply…' })
    expect(stickyReview).toBeVisible()

    // Open Uninstall completions -> Review removal… -> Edit selection.
    fireEvent.click(screen.getByRole('button', { name: 'Uninstall completions…' }))
    const uninstallDialog = await screen.findByRole('dialog', { name: 'Uninstall shell completion' })
    fireEvent.click(within(uninstallDialog).getByRole('button', { name: 'Review removal…' }))
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    fireEvent.click(within(reviewDialog).getByRole('button', { name: 'Edit selection' }))
    const returnedUninstall = await screen.findByRole('dialog', { name: 'Uninstall shell completion' })
    const reviewRemoval = within(returnedUninstall).getByRole('button', { name: 'Review removal…' })
    await waitFor(() => expect(reviewRemoval).toHaveFocus())
    expect(stickyReview).not.toHaveFocus()
  })

  it('returns to Setup results and preserves parentBatch when cancelling an Uninstall modal opened from recover()', async () => {
    fleet.ids = ['one']
    fleet.completionInstalled = true
    const opId = '00000000-0000-4000-8000-0000000000aa'
    get.mockResolvedValue({
      receipt: create(SetupReceiptSchema, {
        destinationId: 'one',
        recoveryScopeId: 'scope-one',
        operationId: opId,
        requestedMode: SetupMode.UNINSTALL_COMPLETION,
        state: SetupRunState.COMPLETE,
        items: [
          {
            detail: 'Completion removal blocked by missing reservation',
            nextAction: SetupRecovery.REVIEW_AGAIN,
            canSupersede: false,
          },
        ],
      }),
    })
    list.mockResolvedValue({
      results: [
        {
          operationId: opId,
          destinationId: 'one',
          recoveryScopeId: 'scope-one',
          createdUnixMillis: 1700000000000n,
        },
      ],
      nextCursor: '',
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    fireEvent.click(await within(historyDialog).findByText(/Unlinked machine operations/))
    fireEvent.click(await within(historyDialog).findByRole('button', { name: opId }))
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    const reviewRemaining = within(resultsDialog).getByRole('button', { name: 'Review remaining changes' })
    fireEvent.click(reviewRemaining)

    const uninstallDialog = await screen.findByRole('dialog', { name: 'Uninstall shell completion' })
    fireEvent.click(within(uninstallDialog).getByRole('button', { name: 'Cancel' }))
    const returnedResults = await screen.findByRole('dialog', { name: 'Setup results' })
    expect(returnedResults).toBeVisible()
    const retryRecovery = within(returnedResults).getByRole('button', { name: 'Review remaining changes' })
    await waitFor(() => expect(retryRecovery).toHaveFocus())

    // Opening Uninstall again from recover() and applying a new operation preserves parentBatch
    // so the new Setup results dialog still offers All machine results.
    fireEvent.click(retryRecovery)
    const secondUninstall = await screen.findByRole('dialog', { name: 'Uninstall shell completion' })
    fireEvent.click(within(secondUninstall).getByRole('button', { name: 'Review removal…' }))
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    fireEvent.click(within(reviewDialog).getByRole('button', { name: 'Apply changes' }))
    const followUpResults = await screen.findByRole('dialog', { name: 'Setup results' })
    expect(within(followUpResults).getByRole('button', { name: 'All machine results' })).toBeVisible()
  })

  it('does not wedge Dialog in data-closing when dismissing Uninstall opened from Setup results via the header Close button', async () => {
    fleet.ids = ['one']
    fleet.completionInstalled = true
    const opId = '00000000-0000-4000-8000-0000000000ab'
    get.mockResolvedValue({
      receipt: create(SetupReceiptSchema, {
        destinationId: 'one',
        recoveryScopeId: 'scope-one',
        operationId: opId,
        requestedMode: SetupMode.UNINSTALL_COMPLETION,
        state: SetupRunState.COMPLETE,
        items: [
          {
            detail: 'Completion removal blocked',
            nextAction: SetupRecovery.REVIEW_AGAIN,
            canSupersede: false,
          },
        ],
      }),
    })
    list.mockResolvedValue({
      results: [
        {
          operationId: opId,
          destinationId: 'one',
          recoveryScopeId: 'scope-one',
          createdUnixMillis: 1700000000000n,
        },
      ],
      nextCursor: '',
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    fireEvent.click(await within(historyDialog).findByText(/Unlinked machine operations/))
    fireEvent.click(await within(historyDialog).findByRole('button', { name: opId }))
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    fireEvent.click(within(resultsDialog).getByRole('button', { name: 'Review remaining changes' }))

    const uninstallDialog = await screen.findByRole('dialog', { name: 'Uninstall shell completion' })
    // Dismiss via the Dialog header X button (goes through Dialog.beginClose()).
    fireEvent.click(within(uninstallDialog).getByRole('button', { name: 'Close' }))
    const returnedResults = await screen.findByRole('dialog', { name: 'Setup results' })
    await waitFor(() => expect(returnedResults).not.toHaveAttribute('data-closing'))
    expect(returnedResults).toBeVisible()
  })

  it('honors item.recoveryMode for held skill units and preserves predecessors when clicking Edit selection on CONFIGURE recovery', async () => {
    fleet.ids = ['one']
    const opId = '00000000-0000-4000-8000-0000000000ac'
    get.mockResolvedValue({
      receipt: create(SetupReceiptSchema, {
        destinationId: 'one',
        recoveryScopeId: 'scope-one',
        operationId: opId,
        journalRevision: 'jr-1',
        requestedMode: SetupMode.CONFIGURE,
        state: SetupRunState.INTERRUPTED,
        items: [
          {
            unitId: 'skill-unit-1',
            detail: 'Held skill unit',
            nextAction: SetupRecovery.REVIEW_AGAIN,
            canSupersede: true,
            recoveryMode: SetupMode.RECOVER_SKILL_UNIT,
            key: {
              option: { case: 'skillName', value: 'example' },
            },
          },
          {
            unitId: 'comp-unit-1',
            detail: 'Held completion unit',
            nextAction: SetupRecovery.REVIEW_AGAIN,
            canSupersede: true,
            key: {
              option: { case: 'completion', value: SetupShell.NUSHELL },
            },
          },
        ],
      }),
    })
    list.mockResolvedValue({
      results: [
        {
          operationId: opId,
          destinationId: 'one',
          recoveryScopeId: 'scope-one',
          createdUnixMillis: 1700000000000n,
        },
      ],
      nextCursor: '',
    })
    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'History' }))
    const historyDialog = await screen.findByRole('dialog', { name: 'Setup history' })
    fireEvent.click(await within(historyDialog).findByText(/Unlinked machine operations/))
    fireEvent.click(await within(historyDialog).findByRole('button', { name: opId }))
    const resultsDialog = await screen.findByRole('dialog', { name: 'Setup results' })
    const buttons = within(resultsDialog).getAllByRole('button', { name: 'Review remaining changes' })

    // 1. Held CONFIGURE skill unit routes through SetupMode.RECOVER_SKILL_UNIT with empty tools.
    fireEvent.click(buttons[0]!)
    const skillReview = await screen.findByRole('dialog', { name: 'Review changes' })
    expect(preview.mock.lastCall?.[1].intent).toMatchObject({
      mode: SetupMode.RECOVER_SKILL_UNIT,
      tools: [],
      predecessors: [
        expect.objectContaining({ operationId: opId, unitId: 'skill-unit-1', journalRevision: 'jr-1' }),
      ],
    })
    const skillBack = within(skillReview).getByRole('button', { name: 'Back' })
    await waitFor(() => expect(skillBack).toBeEnabled())
    fireEvent.click(skillBack)
    const backToResults = await screen.findByRole('dialog', { name: 'Setup results' })

    // 2. Held CONFIGURE non-skill unit allows Edit selection while preserving predecessors onto SetupStatus.
    fireEvent.click(within(backToResults).getAllByRole('button', { name: 'Review remaining changes' })[1]!)
    const compReview = await screen.findByRole('dialog', { name: 'Review changes' })
    const editBtn = within(compReview).getByRole('button', { name: 'Edit selection' })
    await waitFor(() => expect(editBtn).toBeEnabled())
    fireEvent.click(editBtn)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.getByText('Scoped changes ready')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Review & Apply…' }))
    await screen.findByRole('dialog', { name: 'Review changes' })
    expect(preview.mock.lastCall?.[1].intent.predecessors).toEqual([
      expect.objectContaining({ operationId: opId, unitId: 'comp-unit-1', journalRevision: 'jr-1' }),
    ])
  })

  it('targets System CLI on inline Update, re-inspects only Desktop on toggleSuggestions, and blocks toggleSuggestions on pending admission', async () => {
    fleet.desktopMode = true
    fleet.ids = ['desktop', 'worker-a']
    fleet.desktopSuggestions = SetupSuggestion.AVAILABLE
    fleet.systemCliOutdated = true

    render(() => <DeveloperToolsControl />)
    const sysCard = (await screen.findByRole('checkbox', { name: /^System/ })).closest('div')!
    fireEvent.click(within(sysCard).getByRole('button', { name: 'Update' }))
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    expect(preview.mock.lastCall?.[1].intent.changes).toContainEqual(
      expect.objectContaining({
        key: expect.objectContaining({
          option: { case: 'cliDirectory', value: SetupDirectory.SYSTEM },
        }),
        selected: true,
      }),
    )
    fireEvent.click(within(reviewDialog).getByRole('button', { name: 'Back' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    // Toggling Workspace setup invitation re-inspects ONLY Desktop, not remote worker-a.
    inspect.mockClear()
    list.mockClear()
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      reviewDigest: 'sug-digest',
      notes: [],
      changes: [
        {
          id: 's1',
          action: SetupAction.SUGGESTIONS,
          actionable: true,
          summary: 'Mute invitation',
        },
      ],
    })
    apply.mockImplementationOnce((id, req) => {
      fleet.desktopSuggestions = SetupSuggestion.MUTED
      return {
        receipt: create(SetupReceiptSchema, {
          destinationId: id,
          operationId: req.operationId,
          state: SetupRunState.COMPLETE,
          items: [
            { action: SetupAction.SUGGESTIONS, outcome: SetupOutcome.APPLIED },
          ],
        }),
      }
    })
    const toggle = screen.getByRole<HTMLInputElement>('switch', { name: /Workspace setup invitation/ })
    fireEvent.click(toggle)
    await waitFor(() => expect(apply).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(toggle).toBeEnabled())
    expect(inspect.mock.calls.map(c => c[0])).toEqual(['desktop'])

    // Pending unconfirmed operation on Desktop blocks toggleSuggestions cleanly.
    const account = storageAccountId()!
    const existingBatches = await listSetupBatches(account)
    await addSetupBatch(account, {
      batchId: 'cccccccc-cccc-4ccc-8ccc-cccccccccccc',
      destinations: [
        { destinationId: 'desktop', operationId: 'dddddddd-dddd-4ddd-8ddd-dddddddddddd', recoveryScopeId: 'scope-desktop' },
      ],
    }, existingBatches)
    get.mockRejectedValueOnce(new Error('not found'))
    fireEvent.click(toggle)
    const pendingAlert = await screen.findByText(/previous operation is awaiting confirmation/i)
    expect(pendingAlert.closest('[role="alert"]')).not.toBeNull()
  })

  it('clears stale results on Done, clears stale comparison on main-panel All machine results, and falls back to Review on corrupt history during toggleSuggestions', async () => {
    fleet.desktopMode = true
    fleet.ids = ['desktop']
    fleet.desktopSuggestions = SetupSuggestion.AVAILABLE
    const account = storageAccountId()!
    const corrupt = {
      batchId: '99999999-0000-4000-8000-000000000099',
      destinations: [
        { destinationId: 'desktop', operationId: 'not-a-uuid' },
      ],
    }
    await addSetupBatch(account, corrupt, [])

    render(() => <DeveloperToolsControl />)
    expect(await screen.findByText(/Setup history contains invalid batches/)).toBeVisible()
    const toggle = screen.getByRole<HTMLInputElement>('switch', { name: /Workspace setup invitation/ })
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      reviewDigest: 'sug-digest',
      notes: [],
      changes: [
        {
          id: 's1',
          action: SetupAction.SUGGESTIONS,
          actionable: true,
          summary: 'Mute invitation',
        },
      ],
    })
    fireEvent.click(toggle)
    // Corrupt history forces toggleSuggestions into Review modal rather than applying directly.
    const reviewDialog = await screen.findByRole('dialog', { name: 'Review changes' })
    expect(apply).not.toHaveBeenCalled()
    expect(within(reviewDialog).getByRole('button', { name: 'Apply changes' })).toBeDisabled()
    fireEvent.click(within(reviewDialog).getByRole('button', { name: 'Back' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    // Stale comparison is cleared when clicking main-panel All machine results, and Done clears interrupted results.
    const staleOpId = '00000000-0000-4000-8000-0000000000fe'
    get.mockResolvedValue({
      receipt: create(SetupReceiptSchema, {
        destinationId: 'desktop',
        recoveryScopeId: 'scope-desktop',
        operationId: staleOpId,
        state: SetupRunState.INTERRUPTED,
        items: [
          {
            resourceId: 'desktop-profile',
            detail: 'Interrupted profile edit',
            backupPath: '/home/dev/.nu.bak',
            backupResourceId: 'bak-stale',
            nextAction: SetupRecovery.REINSPECT,
          },
        ],
      }),
    })
    list.mockResolvedValue({
      results: [
        {
          operationId: staleOpId,
          destinationId: 'desktop',
          recoveryScopeId: 'scope-desktop',
          createdUnixMillis: 1700000000000n,
        },
      ],
      nextCursor: '',
    })
    fireEvent.click(screen.getByRole('button', { name: 'History' }))
    const historyModal = await screen.findByRole('dialog', { name: 'Setup history' })
    const unlinkedBtn = await within(historyModal).findByRole('button', { name: staleOpId })
    await waitFor(() => expect(unlinkedBtn).toBeEnabled())
    fireEvent.click(unlinkedBtn)
    const resultsModal = await screen.findByRole('dialog', { name: 'Setup results' })
    preview.mockResolvedValueOnce({
      destinationId: 'desktop',
      recoveryScopeId: 'scope-desktop',
      notes: [],
      changes: [
        {
          resourceId: 'bak-stale',
          summary: 'Old backup diff',
          paths: ['/home/dev/.nu'],
          diff: '-a\n+b',
        },
      ],
    })
    fireEvent.click(within(resultsModal).getByRole('button', { name: 'Compare with backup' }))
    expect(await within(resultsModal).findByText('Old backup diff')).toBeVisible()
    fireEvent.click(within(resultsModal).getByRole('button', { name: 'Refresh status' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    // Main-panel All machine results uses openMembers and clears stale comparison.
    fireEvent.click(screen.getByRole('button', { name: 'All machine results' }))
    const reopenedResults = await screen.findByRole('dialog', { name: 'Setup results' })
    expect(within(reopenedResults).queryByRole('region', { name: 'Backup comparison' })).toBeNull()
    const doneBtn = within(reopenedResults).getByRole('button', { name: 'Done' })
    await waitFor(() => expect(doneBtn).toBeEnabled())
    fireEvent.click(doneBtn)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })
})
