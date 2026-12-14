import type { InspectLastTabCloseResponse } from '~/generated/proto/leapmux/v1/git_pb'

// A clean inspection omits its verdict. A partial dialog update must also
// clear optional fields that only the previous inspection returned.
export function lastTabStatus(status: InspectLastTabCloseResponse): InspectLastTabCloseResponse {
  return { ...status, worktreeRemovalVerdict: status.worktreeRemovalVerdict, gitState: status.gitState }
}
