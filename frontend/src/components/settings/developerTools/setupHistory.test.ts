import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupOutcome, SetupReceiptSchema, SetupRecovery, SetupRunState } from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'
import { hasFinished, matchingDestination, readMember } from './setupHistory'

const { get, route } = vi.hoisted(() => {
  const get = vi.fn()
  const route = vi.fn(() => ({ getSetupResult: get }))
  return { get, route }
})
vi.mock('~/api/developerTools', async load => ({
  ...await load<typeof import('~/api/developerTools')>(),
  setupClient: route,
}))
afterEach(() => vi.clearAllMocks())
const member = {
  workerId: 'one',
  destinationId: 'installation-one',
  operationId: 'recorded-op',
  recoveryScopeId: 'scope-one',
}

describe('readMember', () => {
  it('recovers the recorded Worker operation when a batch opens before inventories arrive', async () => {
    const receipt = create(SetupReceiptSchema, {
      ...member,
      state: SetupRunState.COMPLETE,
      items: [
        {
          paths: ['/home/one/.local/bin/lmx'],
        },
      ],
    })
    get.mockResolvedValue({ receipt })
    const row = await readMember(member, [], new AbortController().signal)
    expect(route).toHaveBeenCalledExactlyOnceWith('one')
    expect(row.receipt?.items[0]?.paths).toEqual(['/home/one/.local/bin/lmx'])
  })

  it('reads and resumes the original Worker route even when Desktop shares its installation', async () => {
    const worker = {
      route: 'one',
      workerId: 'one',
      label: 'Build',
      online: true,
      inventory: {
        ...setupHost('one'),
        destinationId: member.destinationId,
      },
    }
    const desktop = {
      route: 'desktop',
      label: 'This computer',
      online: true,
      inventory: { ...worker.inventory, recoveryScopeId: 'desktop-scope' },
    }
    const receipt = create(SetupReceiptSchema, { ...member, state: SetupRunState.COMPLETE })
    get.mockResolvedValue({ receipt })
    const signal = new AbortController().signal
    const result = await readMember(member, [desktop, worker], signal)
    expect(result.receipt).toBe(receipt)
    expect(get).toHaveBeenCalledExactlyOnceWith(member, { signal })
    expect(matchingDestination(member, [desktop, worker])).toBe(worker)
    expect(matchingDestination({ ...member, recoveryScopeId: 'old-scope' }, [desktop, worker])).toBeUndefined()
  })

  it('does not query a saved operation without a recorded scope', async () => {
    const unscoped = { workerId: member.workerId, destinationId: member.destinationId, operationId: member.operationId }
    const result = await readMember(unscoped, [], new AbortController().signal)
    expect(result.error).toMatch(/original recovery route/)
    expect(get).not.toHaveBeenCalled()
  })

  it('refuses a known different installation on the recorded route', async () => {
    const row = await readMember(member, [
      {
        route: 'one',
        workerId: 'one',
        label: 'replacement',
        online: true,
        inventory: setupHost('different'),
      },
    ], new AbortController().signal)
    expect(row.error).toBeTruthy()
    expect(get).not.toHaveBeenCalled()
  })
})

describe('hasFinished', () => {
  it('permits grouping removal when a historically interrupted Apply has a valid successor and no outstanding work', () => {
    const receipt = create(SetupReceiptSchema, {
      state: SetupRunState.INTERRUPTED,
      items: [
        { outcome: SetupOutcome.APPLIED },
        { outcome: SetupOutcome.NOT_STARTED, successorOperationId: 'new-operation', successorUnitId: 'new-unit' },
      ],
    })
    expect(hasFinished({ member, label: 'Build', receipt })).toBe(true)
    expect(receipt.state).toBe(SetupRunState.INTERRUPTED)
    receipt.items[1]!.successorUnitId = ''
    expect(hasFinished({ member, label: 'Build', receipt })).toBe(false)
  })

  it('allows browser grouping removal for a completed probe that must inspect changed input', () => {
    const receipt = create(SetupReceiptSchema, {
      state: SetupRunState.COMPLETE,
      verificationParentOperationId: '',
      items: [
        { outcome: SetupOutcome.FAILED, nextAction: SetupRecovery.REINSPECT, expectedRevision: 'old' },
      ],
    })
    const row = { member, label: 'Build', receipt }
    expect(hasFinished(row)).toBe(false)
    expect(hasFinished(row, true)).toBe(true)
    expect(receipt.items[0]!.verifiedRevision).toBe('')
  })

  it('keeps a completed receipt with outstanding manual work or unconfirmed admission', () => {
    const receipt = create(SetupReceiptSchema, {
      state: SetupRunState.COMPLETE,
      items: [
        { resourceId: 'link', nextAction: SetupRecovery.MANUAL_LINK },
      ],
    })
    expect(hasFinished({ label: 'Build', member, receipt })).toBe(false)
    expect(hasFinished({ label: 'Build', member })).toBe(false)
  })

  it.each([
    {
      resourceId: 'profile',
      revision: 'r1',
      parent: member.operationId,
      state: SetupRunState.COMPLETE,
      resolved: true,
    },
    {
      resourceId: 'profile',
      revision: 'r2',
      parent: member.operationId,
      state: SetupRunState.COMPLETE,
      resolved: false,
    },
    {
      resourceId: 'other',
      revision: 'r1',
      parent: member.operationId,
      state: SetupRunState.COMPLETE,
      resolved: false,
    },
    {
      resourceId: 'profile',
      revision: 'r1',
      parent: 'other-parent',
      state: SetupRunState.COMPLETE,
      resolved: false,
    },
    {
      resourceId: 'profile',
      revision: 'r1',
      parent: member.operationId,
      state: SetupRunState.IN_PROGRESS,
      resolved: false,
    },
  ])('requires a completed retry for the exact interrupted verification scope ($resourceId, $revision, $parent, $state)', ({ resourceId, revision, parent, state, resolved }) => {
    const receipt = create(SetupReceiptSchema, { operationId: member.operationId, state: SetupRunState.COMPLETE })
    function attempt(operationId: string, verificationParentOperationId: string, state: SetupRunState, resourceId: string, expectedRevision: string, outcome: SetupOutcome, verifiedRevision = '') {
      return {
        member: { ...member, operationId },
        label: 'Build',
        receipt: create(SetupReceiptSchema, {
          operationId,
          verificationParentOperationId,
          state,
          items: [
            {
              resourceId,
              expectedRevision,
              outcome,
              verifiedRevision,
            },
          ],
        }),
      }
    }
    const interrupted = attempt('interrupted', member.operationId, SetupRunState.INTERRUPTED, 'profile', 'r1', SetupOutcome.NOT_STARTED)
    const retry = attempt('retry', parent, state, resourceId, revision, SetupOutcome.APPLIED, revision)
    expect(hasFinished({
      label: 'Build',
      member,
      receipt,
      verifications: [interrupted, retry],
    })).toBe(resolved)
  })

  it.each([
    [SetupRunState.IN_PROGRESS, false],
    [SetupRunState.INTERRUPTED, false],
    [SetupRunState.UNSPECIFIED, false],
    [SetupRunState.COMPLETE, true],
    [SetupRunState.RETIRED, true],
  ])('checks whether child state %s permits removing a completed batch', (state, finished) => {
    const result = {
      label: 'Build',
      member,
      receipt: create(SetupReceiptSchema, { state: SetupRunState.COMPLETE }),
      verifications: [
        {
          label: 'Build',
          member: { ...member, operationId: 'verification' },
          receipt: create(SetupReceiptSchema, { state, verificationParentOperationId: member.operationId }),
        },
      ],
    }
    expect(hasFinished(result)).toBe(finished)
  })
})
