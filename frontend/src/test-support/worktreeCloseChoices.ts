import type { WorktreeCloseChoice } from '~/components/shell/closeTabOnWorker'
import { WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'

/** The full commit ID that a test's REMOVE close pins. */
export const REVIEWED_HEAD = '3f9c1e2a7b4d5c6e8f9012a3b4c5d6e7f8091a2b'

/** A REMOVE close pinned to REVIEWED_HEAD. */
export const REMOVE_REVIEWED: WorktreeCloseChoice = { action: WorktreeAction.REMOVE, expectedHeadCommit: REVIEWED_HEAD }
