import type { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { ConnectError } from '@connectrpc/connect'
import { RpcErrorSchema } from '~/generated/proto/leapmux/v1/channel_pb'
import { ChannelError } from '~/lib/channelError'

/**
 * The machine-readable reason of a refusal, of a Worker or of the Hub. The Hub sends it as a
 * detail of the Connect error.
 */
export function rpcErrorReason(err: unknown): RpcErrorReason | undefined {
  if (err instanceof ChannelError)
    return err.reason
  if (err instanceof ConnectError)
    return err.findDetails(RpcErrorSchema)[0]?.reason
  return undefined
}
