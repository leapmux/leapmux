import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SetupReceiptSchema } from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'
import { readMember } from './setupHistory'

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
const member = { workerId: 'one', destinationId: 'installation-one', operationId: 'recorded-op' }

describe('readMember', () => {
  it('recovers the recorded Worker operation when a batch opens before inventories arrive', async () => {
    const receipt = create(SetupReceiptSchema, {
      ...member,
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
