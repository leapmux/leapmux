import type { ReviewCommentAnchor, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { basename, cleanPath, detectFlavor, isAbsolute, join, pathEq, relativeUnder, toPosixSeparators } from './paths'

/** Something with a place in a file: a draft comment, or a side chat, which records no repository and no branch. */
export type FileAnchored = Pick<ReviewDraftComment, 'anchor' | 'repoRoot' | 'branchName'>

export interface ExtractedFileAnchor {
  filePath: string
  workingDir: string
}

export interface FileAnchorMatchContext {
  checkoutRoot?: string | undefined
  checkoutRepoRoot?: string | undefined
  checkoutBranch?: string | undefined
}

export interface OpenCheckoutCandidate {
  dir: string
  repoRoot?: string | undefined
  branch?: string | undefined
}

export type ResolvedFileAnchorJump
  = | { ok: true, workingDir: string, absoluteFilePath: string }
    | { ok: false, reason: string }

/** Extracts `{ filePath, workingDir }` from any file-anchored draft comment (`fileDiff`, `fileLines`, `fileQuote`). */
export function extractFileAnchor(comment: Pick<FileAnchored, 'anchor'>): ExtractedFileAnchor | undefined {
  const target = comment.anchor?.target
  switch (target?.case) {
    case 'fileDiff':
      return { filePath: target.value.filePath, workingDir: target.value.workingDir }
    case 'fileLines':
      return { filePath: target.value.filePath, workingDir: target.value.workingDir }
    case 'fileQuote':
      return { filePath: target.value.filePath, workingDir: target.value.workingDir }
    default:
      return undefined
  }
}

/** Compares two resolved file paths using platform-aware cleaning and case rules. */
export function sameResolvedFilePath(a: string, b: string): boolean {
  if (!a || !b)
    return a === b
  const flavor = detectFlavor(a || b)
  return pathEq(cleanPath(a, flavor), cleanPath(b, flavor), flavor)
}

/**
 * Reports whether `comment` applies to the open file at `absoluteFilePath` within `ctx`.
 * Enforces Git branch isolation and supports sibling worktrees and CLI branch comments
 * with empty `workingDir`.
 */
export function matchesFileAnchor(
  comment: FileAnchored,
  absoluteFilePath: string,
  ctx: FileAnchorMatchContext = {},
): boolean {
  const fileAnchor = extractFileAnchor(comment)
  if (!fileAnchor)
    return false
  const flavor = detectFlavor(absoluteFilePath)
  const cleanTarget = cleanPath(absoluteFilePath, flavor)

  const { checkoutRoot, checkoutRepoRoot, checkoutBranch } = ctx
  if (checkoutBranch && comment.branchName && checkoutBranch !== comment.branchName)
    return false

  // Direct match when filePath is already absolute or matches verbatim.
  if (pathEq(cleanPath(fileAnchor.filePath, flavor), cleanTarget, flavor))
    return true
  if (isAbsolute(fileAnchor.filePath, flavor))
    return false

  const bases: string[] = []
  const addBase = (candidate: string | undefined) => {
    if (candidate && !bases.some(existing => pathEq(cleanPath(existing, flavor), cleanPath(candidate, flavor), flavor)))
      bases.push(candidate)
  }

  if (fileAnchor.workingDir) {
    addBase(fileAnchor.workingDir)
    // Include repoRoot as well when workingDir is inside repoRoot (such as a subdirectory
    // checkout), but not when workingDir points to a separate sibling worktree.
    if (
      comment.repoRoot
      && (pathEq(cleanPath(fileAnchor.workingDir, flavor), cleanPath(comment.repoRoot, flavor), flavor)
        || relativeUnder(cleanPath(fileAnchor.workingDir, flavor), cleanPath(comment.repoRoot, flavor), flavor) !== null)
    ) {
      addBase(comment.repoRoot)
    }
  }
  else if (comment.repoRoot) {
    addBase(comment.repoRoot)
  }

  // Only allow the viewer's checkoutRoot as a base when the comment recorded no scope at all,
  // or when checkoutRoot resolves to the same Git repository as the comment (for example, a CLI
  // comment with empty workingDir viewed from a linked worktree on the same branch).
  if (checkoutRoot) {
    const cleanCheckout = cleanPath(checkoutRoot, flavor)
    const noCommentScope = !fileAnchor.workingDir && !comment.repoRoot
    const resolvedRoot = checkoutRepoRoot || checkoutRoot
    const sameRepo = Boolean(comment.repoRoot)
      && pathEq(cleanPath(resolvedRoot, flavor), cleanPath(comment.repoRoot, flavor), flavor)
    const sameWorkingDir = Boolean(fileAnchor.workingDir)
      && pathEq(cleanCheckout, cleanPath(fileAnchor.workingDir, flavor), flavor)
    if (noCommentScope || sameWorkingDir || (sameRepo && !fileAnchor.workingDir)) {
      addBase(checkoutRoot)
    }
    else if (sameRepo && fileAnchor.workingDir && checkoutBranch && comment.branchName && checkoutBranch === comment.branchName) {
      addBase(checkoutRoot)
    }
  }

  for (const base of bases) {
    const rel = relativeUnder(cleanTarget, base, flavor)
    if (rel) {
      const normalizedRel = flavor === 'posix' ? rel : toPosixSeparators(rel)
      const anchorNorm = toPosixSeparators(fileAnchor.filePath)
      if (flavor === 'win32'
        ? normalizedRel.toLowerCase() === anchorNorm.toLowerCase()
        : normalizedRel === anchorNorm) {
        return true
      }
    }
    const joined = join([base, ...toPosixSeparators(fileAnchor.filePath).split('/')], flavor)
    if (pathEq(cleanPath(joined, flavor), cleanTarget, flavor))
      return true
  }
  return false
}

/**
 * Computes a canonical Review Drawer group key and optional disambiguation label
 * for a file-anchored draft comment. Comments on the same `(repoRoot, branchName, filePath)`
 * merge together (including CLI comments with empty `workingDir` and UI comments), while
 * colliding relative paths across different repos or branches stay in separate groups.
 */
export function fileAnchorGroupScope(
  workerId: string,
  comment: ReviewDraftComment,
): { key: string, title: string, scopeLabel?: string | undefined } | undefined {
  const fileAnchor = extractFileAnchor(comment)
  if (!fileAnchor)
    return undefined
  const flavor = detectFlavor(fileAnchor.workingDir || comment.repoRoot || fileAnchor.filePath)
  const cleanFile = toPosixSeparators(cleanPath(fileAnchor.filePath, flavor))
  const fileKey = flavor === 'win32' ? cleanFile.toLowerCase() : cleanFile

  let scopeKey = ''
  let scopeLabel: string | undefined
  if (comment.repoRoot) {
    const cleanRepo = cleanPath(comment.repoRoot, flavor)
    const repoKeyPart = flavor === 'win32' ? cleanRepo.toLowerCase() : cleanRepo
    scopeKey = `repo:${repoKeyPart}:${comment.branchName || ''}`
    const repoName = basename(cleanRepo, flavor)
    scopeLabel = comment.branchName
      ? (repoName ? `${repoName} · ${comment.branchName}` : comment.branchName)
      : (repoName || undefined)
  }
  else if (fileAnchor.workingDir) {
    const cleanDir = cleanPath(fileAnchor.workingDir, flavor)
    const dirKeyPart = flavor === 'win32' ? cleanDir.toLowerCase() : cleanDir
    scopeKey = `dir:${dirKeyPart}`
    scopeLabel = basename(cleanDir, flavor) || undefined
  }

  return {
    key: `file:${workerId}:${scopeKey}:${fileKey}`,
    title: fileAnchor.filePath,
    ...(scopeLabel ? { scopeLabel } : {}),
  }
}

function assembleAbsolutePath(workingDir: string, rawFilePath: string): string {
  const flavor = detectFlavor(workingDir || rawFilePath)
  if (isAbsolute(rawFilePath, flavor) || !workingDir)
    return cleanPath(rawFilePath, flavor)
  return cleanPath(join([workingDir, ...toPosixSeparators(rawFilePath).split('/')], flavor), flavor)
}

/**
 * Resolves the target checkout directory and cleaned absolute file path when jumping
 * to a file-anchored draft comment. Prefers an open worktree matching `(repoRoot, branchName)`,
 * refuses silently opening a checkout confirmed on a different branch, and normalizes paths.
 */
export function resolveFileAnchorJump(
  comment: FileAnchored,
  openCheckouts: readonly OpenCheckoutCandidate[],
): ResolvedFileAnchorJump {
  const fileAnchor = extractFileAnchor(comment)
  if (!fileAnchor)
    return { ok: false, reason: 'This comment does not point to a file.' }

  const flavor = detectFlavor(fileAnchor.workingDir || comment.repoRoot || fileAnchor.filePath)
  const cleanRecordedDir = fileAnchor.workingDir ? cleanPath(fileAnchor.workingDir, flavor) : ''
  const cleanRepoRoot = comment.repoRoot ? cleanPath(comment.repoRoot, flavor) : ''

  const matchesRepo = (candidate: OpenCheckoutCandidate): boolean => {
    if (!cleanRepoRoot)
      return false
    const candFlavor = detectFlavor(candidate.dir)
    const rootToCompare = candidate.repoRoot || candidate.dir
    return pathEq(cleanPath(rootToCompare, candFlavor), cleanPath(comment.repoRoot, candFlavor), candFlavor)
  }

  // 1. Check whether any open checkout in this workspace matches the comment's repo + branch.
  let matchingRepoBranch: OpenCheckoutCandidate | undefined
  let matchingRecordedCheckout: OpenCheckoutCandidate | undefined
  let mismatchedRepoCheckout: OpenCheckoutCandidate | undefined
  for (const candidate of openCheckouts) {
    if (!candidate.dir)
      continue
    const candFlavor = detectFlavor(candidate.dir)
    const cleanCand = cleanPath(candidate.dir, candFlavor)
    const isRecorded = Boolean(cleanRecordedDir) && pathEq(cleanCand, cleanPath(fileAnchor.workingDir, candFlavor), candFlavor)
    if (isRecorded)
      matchingRecordedCheckout = candidate
    if (matchesRepo(candidate)) {
      if (!comment.branchName || candidate.branch === comment.branchName) {
        if (!matchingRepoBranch || isRecorded)
          matchingRepoBranch = candidate
      }
      else if (candidate.branch) {
        mismatchedRepoCheckout ??= candidate
      }
    }
  }

  if (matchingRepoBranch) {
    const dir = cleanPath(matchingRepoBranch.dir, detectFlavor(matchingRepoBranch.dir))
    return { ok: true, workingDir: dir, absoluteFilePath: assembleAbsolutePath(dir, fileAnchor.filePath) }
  }

  // 2. If the recorded workingDir is currently open on a confirmed different branch, warn instead of opening a hidden comment.
  if (
    comment.branchName
    && matchingRecordedCheckout?.branch
    && matchingRecordedCheckout.branch !== comment.branchName
  ) {
    return {
      ok: false,
      reason: `This comment belongs to branch ${comment.branchName}, but the open checkout is on ${matchingRecordedCheckout.branch}.`,
    }
  }

  // 3. Recorded workingDir with no contradicting branch on record.
  if (cleanRecordedDir) {
    return {
      ok: true,
      workingDir: cleanRecordedDir,
      absoluteFilePath: assembleAbsolutePath(cleanRecordedDir, fileAnchor.filePath),
    }
  }

  // 4. CLI comment with empty workingDir: warn if the only open checkout of its repo is on another branch.
  if (comment.branchName && mismatchedRepoCheckout?.branch) {
    return {
      ok: false,
      reason: `This comment belongs to branch ${comment.branchName}, but the open checkout is on ${mismatchedRepoCheckout.branch}.`,
    }
  }

  const fallbackDir = cleanRepoRoot
  return {
    ok: true,
    workingDir: fallbackDir,
    absoluteFilePath: assembleAbsolutePath(fallbackDir, fileAnchor.filePath),
  }
}

/** The name of a git version. Older comments say `base` or nothing. */
function refName(base: string): string {
  return base === 'base' ? 'merge-base' : base || 'working'
}

/**
 * Whether an anchor describes lines of the version that a viewer shows. `version` is the comparison of a diff, such
 * as `head-vs-working`, or the name of one version. A line number means another line in another version. A comment of
 * the command line names no comparison, and it always counts the lines of the whole branch.
 *
 * A quote finds its own text, so it belongs to each version.
 */
export function isAnchorOfVersion(anchor: ReviewCommentAnchor | undefined, version: string): boolean {
  const target = anchor?.target
  const isDiff = version.includes('-vs-')
  if (target?.case === 'fileDiff')
    return isDiff && (target.value.diffBase || 'merge-base-vs-working') === version
  if (target?.case === 'fileLines')
    return !isDiff && refName(target.value.diffBase) === refName(version)
  return true
}
