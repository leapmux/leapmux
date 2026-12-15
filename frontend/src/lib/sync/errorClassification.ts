import { Code, ConnectError } from '@connectrpc/connect'
import { ChannelError } from '~/lib/channelError'

export interface ClassifySyncRpcErrorOptions {
  /** Treat `Code.AlreadyExists` as a permanent rejection (e.g. duplicate rename). */
  includeAlreadyExists?: boolean
  /** Treat `Code.Unauthenticated` as a permanent rejection (default true). */
  includeUnauthenticated?: boolean
}

/**
 * Classifies a ConnectRPC or Worker E2EE `ChannelError` as a permanent
 * `'rejected'` refusal or a transient `'unknown'` transport failure.
 */
export function classifySyncRpcError(
  err: unknown,
  opts?: ClassifySyncRpcErrorOptions,
): 'rejected' | 'unknown' {
  const code = err instanceof ConnectError
    ? err.code
    : err instanceof ChannelError && err.source === 'rpc'
      ? err.code
      : undefined
  if (code === undefined)
    return 'unknown'

  switch (code) {
    case Code.InvalidArgument:
    case Code.PermissionDenied:
    case Code.FailedPrecondition:
    case Code.NotFound:
      return 'rejected'
    case Code.Unauthenticated:
      return opts?.includeUnauthenticated === false
        ? 'unknown'
        : 'rejected'
    case Code.AlreadyExists:
      return opts?.includeAlreadyExists
        ? 'rejected'
        : 'unknown'
    default:
      return 'unknown'
  }
}
