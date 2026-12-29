import { Code, ConnectError } from '@connectrpc/connect'
import { describe, expect, it } from 'vitest'
import { RpcErrorReason, RpcErrorSchema } from '~/generated/proto/leapmux/v1/channel_pb'
import { ChannelError } from './channelError'
import { rpcErrorReason } from './rpcErrorReason'

describe('rpcErrorReason', () => {
  it('reads the reason of a Worker and of the Hub', () => {
    expect(rpcErrorReason(new ChannelError('rpc', 'refused', { reason: RpcErrorReason.FORCE_REQUIRED }))).toBe(RpcErrorReason.FORCE_REQUIRED)
    const fromHub = new ConnectError('refused', Code.FailedPrecondition, undefined, [
      { desc: RpcErrorSchema, value: { reason: RpcErrorReason.LAST_ACCOUNT_COPY } },
    ])
    expect(rpcErrorReason(fromHub)).toBe(RpcErrorReason.LAST_ACCOUNT_COPY)
  })

  it('gives nothing for every other error', () => {
    for (const err of [new ConnectError('refused', Code.FailedPrecondition), new ChannelError('rpc', 'refused'), new Error('refused'), 'refused', undefined])
      expect(rpcErrorReason(err)).toBeUndefined()
  })
})
