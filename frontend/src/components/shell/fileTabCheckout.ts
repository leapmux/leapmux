import { workerGit } from '~/api/workerRpc'

/** The Worker returns an empty root only when it verifies that the directory is outside Git. */
export async function readFileCheckoutRoot(workerId: string, workingDir: string): Promise<string> {
  const git = await workerGit.getGitInfo(workerId, { path: workingDir })
  if (!git.isGitRepo)
    return ''
  if (!git.checkoutRoot)
    throw new Error('The Worker did not report the Git checkout for this directory.')
  return git.checkoutRoot
}
