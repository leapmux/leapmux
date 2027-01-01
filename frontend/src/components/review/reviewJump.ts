import type { ReviewCommentAnchor } from '~/generated/proto/leapmux/v1/git_pb'
import { extractFileAnchor, sameResolvedFilePath } from '~/lib/draftCommentFileAnchor'

/** What a jump shows: a draft comment, or a side chat with a card in its file. */
export interface ReviewJumpTarget {
  kind: 'comment' | 'sideChat'
  /** The ID of the comment or of the side chat. */
  id: string
  anchor: ReviewCommentAnchor | undefined
}

export interface FileReviewJump {
  target: ReviewJumpTarget
  nonce: number
}

/** A jump to the place of a draft comment or of a side chat, on its way to the view that shows the place. */
export interface ReviewJump extends FileReviewJump {
  workerId: string
  resolvedFilePath?: string | undefined
}

/** The jump when it goes to a file, and to this one. */
export function reviewJumpToFile(jump: ReviewJump | undefined, workerId: string, filePath: string): FileReviewJump | undefined {
  if (!jump || jump.workerId !== workerId
    || (jump.resolvedFilePath && !sameResolvedFilePath(jump.resolvedFilePath, filePath))
    || !extractFileAnchor(jump.target)) {
    return undefined
  }
  return { target: jump.target, nonce: jump.nonce }
}

/** Ends a jump after its view showed the place. */
export function endReviewJump(jump: ReviewJump | undefined, onConsumed: ((nonce: number) => void) | undefined): void {
  if (jump)
    onConsumed?.(jump.nonce)
}

/** The comment that a jump shows in the transcript of this agent. */
export function commentJumpToAgent(jump: ReviewJump | undefined, agentId: string): string | undefined {
  const anchor = jump?.target.anchor?.target
  return jump?.target.kind === 'comment' && anchor?.case === 'chatMessage' && anchor.value.agentId === agentId
    ? jump.target.id
    : undefined
}

/** The comment that a jump shows in this revision of an artifact. */
export function commentJumpToArtifact(
  jump: ReviewJump | undefined,
  workerId: string,
  ref: { artifactId: string, revisionId: string } | undefined,
): string | undefined {
  const anchor = jump?.target.anchor?.target
  return jump?.target.kind === 'comment' && jump.workerId === workerId && anchor?.case === 'artifact'
    && anchor.value.artifactId === ref?.artifactId && anchor.value.artifactRevisionId === ref.revisionId
    ? jump.target.id
    : undefined
}
