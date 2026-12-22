import type { LaunchLocation } from './launchContext'
import type { TabCreationOrigin } from './useTabCreation'
import { Code } from '@connectrpc/connect'
import { workerFile } from '~/api/workerRpc'
import { ChannelError } from '~/lib/channelError'

/**
 * Whether the Worker states that `path` is no folder now, such as a worktree
 * that somebody deleted. Any other failure answers false: a folder that the
 * Worker could not read is not a folder that is gone.
 */
export async function isLaunchFolderGone(workerId: string, path: string, signal?: AbortSignal): Promise<boolean> {
  try {
    const { info } = await workerFile.statFile(workerId, { path }, signal
      ? { signal }
      : undefined)
    return info?.isDir === false
  }
  catch (error) {
    return error instanceof ChannelError && error.source === 'rpc' && error.code === Code.NotFound
  }
}

/** The folder that a new tab took over from the tab on screen is gone. */
export class LaunchFolderGoneError extends Error {
  constructor(path: string) {
    super(`The folder ${path} does not exist.`)
    this.name = 'LaunchFolderGoneError'
  }
}

/**
 * The handlers of a creation that starts in a suggested folder without the
 * launcher. When the folder is gone, nothing goes to the Worker, and `fallback`
 * runs in place of `onError`.
 */
export function suggestedFolderHandlers(
  location: LaunchLocation,
  fallback: () => void,
  onError: (error: unknown) => void,
): Pick<TabCreationOrigin, 'beforeSend' | 'onError'> {
  return {
    beforeSend: async () => {
      if (await isLaunchFolderGone(location.workerId, location.workingDir))
        throw new LaunchFolderGoneError(location.workingDir)
    },
    onError: error => (error instanceof LaunchFolderGoneError
      ? fallback()
      : onError(error)),
  }
}
