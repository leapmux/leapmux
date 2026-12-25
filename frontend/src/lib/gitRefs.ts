import type { GitBranchEntry } from '~/generated/proto/leapmux/v1/git_pb'

const LOCAL_BRANCHES = 'refs/heads/'
const REMOTE_BRANCHES = 'refs/remotes/'

/** The full name of a branch, which no tag and no other branch can have. */
export function branchRef(branch: Pick<GitBranchEntry, 'name' | 'isRemote'>): string {
  return (branch.isRemote
    ? REMOTE_BRANCHES
    : LOCAL_BRANCHES) + branch.name
}

/** What the user reads for a ref: `release/1.4` for `refs/heads/release/1.4`. */
export function refLabel(ref: string): string {
  const prefix = [LOCAL_BRANCHES, REMOTE_BRANCHES].find(candidate => ref.startsWith(candidate)) ?? ''
  return ref.slice(prefix.length)
}
