import { workerGit } from '~/api/workerRpc'
import { MAX_CHECKOUT_ROOT_PATHS } from '~/generated/contracts/wire'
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

// Omit only unresolved directories. An empty root is a verified plain folder.
export async function readCheckoutRoots(workerId: string, paths: Iterable<string>, signal: AbortSignal): Promise<Map<string, string>> {
  const dirs = [...new Set(paths)]
  const roots = new Map<string, string>()
  for (let i = 0; i < dirs.length; i += MAX_CHECKOUT_ROOT_PATHS) {
    signal.throwIfAborted()
    const workingDirs = dirs.slice(i, i + MAX_CHECKOUT_ROOT_PATHS)
    const pending = new Set(workingDirs)
    try {
      const { results } = await workerGit.resolveCheckoutRoots(workerId, { workingDirs }, { signal, timeoutMs: 45_000 })
      signal.throwIfAborted()
      if (results.length !== workingDirs.length || !results.every(row =>
        pending.delete(row.workingDir) && (
          row.discovery === GitCheckoutDiscovery.WORKTREE_FOUND
            ? row.checkoutRoot.length > 0
            : (row.discovery === GitCheckoutDiscovery.NO_WORKTREE || row.discovery === GitCheckoutDiscovery.INDETERMINATE) && row.checkoutRoot === ''
        ))) {
        continue
      }
      for (const row of results) {
        if (row.discovery !== GitCheckoutDiscovery.INDETERMINATE)
          roots.set(row.workingDir, row.checkoutRoot)
      }
    }
    catch {
      // One failed chunk disqualifies only its own candidates.
      signal.throwIfAborted()
    }
  }
  return roots
}
