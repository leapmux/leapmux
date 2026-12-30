import { workerGit } from '~/api/workerRpc'
import { GitCheckoutDiscovery } from '~/generated/proto/leapmux/v1/git_pb'

/** Return an empty root only after the Worker verifies the directory is outside Git. */
export async function readFileCheckoutRoot(workerId: string, workingDir: string, signal: AbortSignal): Promise<string> {
  const git = await workerGit.getGitInfo(workerId, { path: workingDir }, { signal })
  if (git.checkoutDiscovery === GitCheckoutDiscovery.NO_WORKTREE)
    return ''
  if (git.checkoutDiscovery !== GitCheckoutDiscovery.WORKTREE_FOUND)
    throw new Error(git.errorHint || 'The Worker could not verify the Git checkout for this directory.')
  if (!git.checkoutRoot)
    throw new Error('The Worker did not report the Git checkout for this directory.')
  return git.checkoutRoot
}
