import { create, toBinary } from '@bufbuild/protobuf'
import { IDBFactory } from 'fake-indexeddb'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { HLCSchema, UserCrdtStateSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { CrdtOpSchema, OpBatchSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { flushStorageWrites, localStorageStore, PREFIX_CRDT_OUTBOX_BATCH, resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { HLCClock } from './hlc'
import { addCheckoutPin, generateId, newBatch, removeCheckoutPin } from './ops'
import { dropOutboxBatch, outboxBatchIsStale, readOutboxBatches, stageOutboxBatch } from './outbox'

function hlc(physical: bigint) {
  return { physical, logical: 0n, clientId: 'client' }
}

function xBatch(physical = 10n) {
  return create(OpBatchSchema, {
    batchId: 'batch-1',
    epoch: 7n,
    ops: [
      {
        opId: 'op-1',
        originClientId: 'client',
        clientHlc: hlc(physical),
        body: {
          case: 'setFloatingWindowRegister',
          value: {
            windowId: 'window-1',
            field: { case: 'x', value: 42 },
          },
        },
      },
    ],
  })
}

describe('CRDT outbox', () => {
  beforeEach(() => {
    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    setStorageAccountForTests('outbox-user')
  })

  it('keeps independent pin records and skips a mismatched key', async () => {
    const ctx = {
      clock: new HLCClock('client'),
      originClientId: 'client',
    }
    const ws = generateId()
    const a = generateId()
    const b = generateId()
    const add = newBatch([
      addCheckoutPin(ctx, ws, generateId(), a),
    ])
    const remove = newBatch([
      removeCheckoutPin(ctx, ws, a),
      removeCheckoutPin(ctx, ws, b),
    ])
    add.epoch = remove.epoch = 7n
    expect(await stageOutboxBatch(add).durable).toBe(true)
    expect(await stageOutboxBatch(remove).durable).toBe(true)
    localStorageStore(`${PREFIX_CRDT_OUTBOX_BATCH}${generateId()}`, toBinary(OpBatchSchema, add))
    expect(await readOutboxBatches('pin')).toHaveLength(2)
    await dropOutboxBatch(add.batchId).durable
    expect(await readOutboxBatches('pin')).toEqual([remove])
    const state = create(UserCrdtStateSchema, {
      workspaces: {
        [ws]: {
          workspaceId: ws,
          pins: {
            [b]: { workerId: 'worker' },
          },
        },
      },
    })
    expect(outboxBatchIsStale(remove, state, 7n)).toBe(false)
    expect(outboxBatchIsStale(add, state, 7n)).toBe(false)
    delete state.workspaces[ws]
    expect(outboxBatchIsStale(remove, state, 7n)).toBe(true)
    expect(outboxBatchIsStale(add, state, 7n)).toBe(true)
  })

  it('round-trips the original batch id, epoch, HLC and operations in deterministic HLC order', async () => {
    const later = create(OpBatchSchema, {
      ...xBatch(20n),
      batchId: 'a-later-id',
    })
    const earlier = create(OpBatchSchema, {
      ...xBatch(10n),
      batchId: 'z-earlier-id',
    })
    expect(await stageOutboxBatch(later).durable).toBe(true)
    expect(await stageOutboxBatch(earlier).durable).toBe(true)
    await flushStorageWrites()

    // Despite lexicographically smaller batchId on `later`, HLC ordering puts `earlier` first.
    expect(await readOutboxBatches('ordinary')).toEqual([earlier, later])
    // Dropping one batch leaves the neighboring window's batch intact.
    await dropOutboxBatch(earlier.batchId).durable
    expect(await readOutboxBatches('ordinary')).toEqual([later])
  })

  it('drops a batch when a matching canonical register is newer', () => {
    const state = create(UserCrdtStateSchema, {
      currentEpoch: 7n,
      floatingWindows: {
        'window-1': {
          windowId: 'window-1',
          x: {
            value: 100,
            hlc: hlc(11n),
          },
        },
      },
    })

    expect(outboxBatchIsStale(xBatch(10n), state, 7n)).toBe(true)
    expect(outboxBatchIsStale(xBatch(12n), state, 7n)).toBe(false)
  })

  it.each([
    { parent: 'parent', move: false },
    { parent: '', move: true },
  ])(
    'restores a parent write with optional move $move and drops it as a unit when superseded',
    async ({ parent, move }) => {
      const batch = create(OpBatchSchema, {
        batchId: 'offline-parenting',
        epoch: 7n,
        ops: [
          {
            opId: 'set-parent',
            clientHlc: hlc(10n),
            body: {
              case: 'setTabRegister',
              value: {
                tab: { tabId: 'child', tabType: TabType.AGENT },
                field: { case: 'parentTabId', value: parent },
              },
            },
          },
        ],
      })
      if (move) {
        batch.ops.push(create(CrdtOpSchema, {
          opId: 'move-child',
          clientHlc: hlc(10n),
          body: {
            case: 'setTabRegister',
            value: {
              tab: { tabId: 'child', tabType: TabType.AGENT },
              field: { case: 'tileId', value: 'destination' },
            },
          },
        }))
      }
      const state = create(UserCrdtStateSchema, {
        currentEpoch: 8n,
        tabs: {
          child: {
            tabId: 'child',
            tabType: TabType.AGENT,
            tileId: {
              value: 'source',
              hlc: hlc(8n),
            },
            parentTabId: {
              value: 'earlier-parent',
              hlc: hlc(9n),
            },
          },
        },
      })
      expect(await stageOutboxBatch(batch).durable).toBe(true)
      const retained = await readOutboxBatches('ordinary')
      expect(retained.filter(candidate => !outboxBatchIsStale(candidate, state, 8n))).toEqual([batch])

      const child = state.tabs.child!
      child.parentTabId = {
        ...child.parentTabId!,
        value: 'newer-parent',
        hlc: create(HLCSchema, hlc(11n)),
      }
      const superseded = await readOutboxBatches('ordinary')
      expect(superseded.filter(candidate => !outboxBatchIsStale(candidate, state, 8n))).toEqual([])
      expect(superseded).toEqual([batch])
    },
  )

  it('accepts the previous epoch and drops an older server epoch', () => {
    const state = create(UserCrdtStateSchema)

    expect(outboxBatchIsStale(xBatch(), state, 8n)).toBe(false)
    const older = xBatch()
    older.epoch = 6n
    expect(outboxBatchIsStale(older, state, 8n)).toBe(true)
  })
})
