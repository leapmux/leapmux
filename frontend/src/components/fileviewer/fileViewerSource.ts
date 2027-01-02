import type { ComparedVersions, VersionRead } from './versionDiff'
import type { FilePreviewState } from '~/components/artifacts/ArtifactHtmlPreview'
import type { ReadFileResponse } from '~/generated/proto/leapmux/v1/file_pb'
import type { FileView } from '~/lib/anchorPlacement'
import type { FileViewMode } from '~/lib/fileType'
import type { SelectedGitBlob } from '~/lib/readGitBlob'
import type { FileDiffBase } from '~/stores/tab.types'
import { Code, ConnectError } from '@connectrpc/connect'
import { createSignal } from 'solid-js'
import { workerFile, workerGit } from '~/api/workerRpc'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { GitFileRef } from '~/generated/proto/leapmux/v1/git_pb'
import { uint8ArrayToBase64 } from '~/lib/base64'
import { ChannelError } from '~/lib/channelError'
import { formatErrorMessage } from '~/lib/errors'
import { detectFileViewModeFromExt, isBinaryContent, isHtmlExt, isImageExt, isLikelyBinaryExt } from '~/lib/fileType'
import { MAX_FILE_IMAGE_BYTES } from '~/lib/imageBlocks'
import { extname } from '~/lib/paths'
import { readSelectedGitBlob } from '~/lib/readGitBlob'
import { FileChangedError, readWorkerFile } from '~/lib/readWorkerFile'
import { ABSENT_VERSION, compareVersions } from './versionDiff'

type RefMode = 'head' | 'staged' | 'merge-base'
/** `reviewed` is the version that the user marked as viewed. No tab stores this mode. */
type DiffMode = `diff:${FileDiffBase | 'reviewed-vs-working'}`
export type DiffSourceMode = 'working' | RefMode | DiffMode

export interface ViewerSource {
  workerId: string
  filePath: string
  mode: DiffSourceMode
  /** The base branch of a merge base. Empty means the default base. */
  baseRef: string
  /** The blob of the reviewed version. Empty for a deletion, or outside the diff that shows it. */
  reviewedBlobOid: string
}

const REF_OF_MODE: Record<RefMode, GitFileRef> = {
  'head': GitFileRef.HEAD,
  'staged': GitFileRef.STAGED,
  'merge-base': GitFileRef.MERGE_BASE,
}

/** The two versions that each diff compares. A missing ref on the right is the working file. */
const SIDES_OF_DIFF: Record<DiffMode, { left: GitFileRef, right?: GitFileRef }> = {
  'diff:head-vs-working': { left: GitFileRef.HEAD },
  'diff:head-vs-staged': { left: GitFileRef.HEAD, right: GitFileRef.STAGED },
  'diff:merge-base-vs-working': { left: GitFileRef.MERGE_BASE },
  'diff:merge-base-vs-head': { left: GitFileRef.MERGE_BASE, right: GitFileRef.HEAD },
  'diff:reviewed-vs-working': { left: GitFileRef.REVIEWED },
}

const NAME_OF_REF: Record<GitFileRef, string> = {
  [GitFileRef.UNSPECIFIED]: 'the file',
  [GitFileRef.HEAD]: 'HEAD',
  [GitFileRef.STAGED]: 'the staged file',
  [GitFileRef.MERGE_BASE]: 'the merge base',
  [GitFileRef.REVIEWED]: 'the reviewed version',
}

/** Whether the mode shows one Git version, and not a diff. */
export function isRefMode(mode: DiffSourceMode): mode is RefMode {
  return mode in REF_OF_MODE
}

export function isDiffSourceMode(mode: DiffSourceMode): mode is DiffMode {
  return mode in SIDES_OF_DIFF
}

/** What a mode shows, by the name that an anchor stores. */
export function viewOfMode(mode: DiffSourceMode): FileView {
  return isDiffSourceMode(mode) ? mode.slice('diff:'.length) as FileView : mode
}

/** The version on the left of a diff, or the one version of a ref mode. */
export function leftRefOf(mode: DiffSourceMode): GitFileRef | undefined {
  return isDiffSourceMode(mode)
    ? SIDES_OF_DIFF[mode].left
    : isRefMode(mode)
      ? REF_OF_MODE[mode]
      : undefined
}

/** Whether the mode shows the working file, alone or on the right of a diff. */
export function showsWorkingFile(mode: DiffSourceMode): boolean {
  return mode === 'working' || (isDiffSourceMode(mode) && SIDES_OF_DIFF[mode].right === undefined)
}

function previewState() {
  const [retired, setRetired] = createSignal(false)
  const state: FilePreviewState & { retire: () => void } = {
    get retired() { return retired() },
    retire: () => setRetired(true),
  }
  return state
}

interface SnapshotMetadata {
  mode: FileViewMode
  totalSize: bigint
  modTime: string
}

interface VerifiedSnapshot extends SnapshotMetadata {
  coverage: 'prefix' | 'whole'
  bytes: Uint8Array
  digest: string
  filePreview?: ReturnType<typeof previewState> | undefined
}

export type WorkingSnapshot = VerifiedSnapshot | (SnapshotMetadata & {
  coverage: 'metadata'
  bytes: null
  filePreview?: never
})

export type GitVersionRead = VersionRead & {
  selection: SelectedGitBlob
  filePreview?: ReturnType<typeof previewState> | undefined
}

interface GitStamp {
  exists: boolean
  blobOid: string
  totalSize: bigint
}

/** Why the viewer cannot read a version. */
export interface ReadFailure {
  message: string
  /** Whether the same read can succeed later: it got no answer of the Worker, or the file changed under it. */
  transient: boolean
}

export type GitModeContent
  = | { kind: 'ref', version: GitVersionRead | null }
    | { kind: 'diff', versions: ComparedVersions }
    | { kind: 'binary' }
    | { kind: 'failed' } & ReadFailure

export interface GitModeLoad {
  content: GitModeContent
  /** The version on the left of a diff. */
  left?: GitVersionRead | null
  /** The version on the right of a diff, when it comes from Git. */
  right?: GitVersionRead | null
  /** The version on the right of a diff, when it is the working file. */
  working?: VerifiedSnapshot | null
}

const GIT_READ_LIMIT = BigInt(FILE_READ_LIMIT_BYTES)

function readTruncated(resp: { content: Uint8Array, totalSize: bigint }): boolean {
  return BigInt(resp.content.length) < resp.totalSize
}

function limitedVersion(resp: { content: Uint8Array, totalSize: bigint }): VersionRead {
  return {
    bytes: resp.content.subarray(0, FILE_READ_LIMIT_BYTES),
    truncated: resp.content.length > FILE_READ_LIMIT_BYTES || readTruncated(resp),
  }
}

/** Whether a failed read got no answer of the Worker, or the file changed under it. */
function isTransientFailure(error: unknown): boolean {
  // The Hub fails the call that opens a channel to the Worker. These two codes are its verdict about the Worker.
  if (error instanceof ConnectError)
    return error.code !== Code.NotFound && error.code !== Code.PermissionDenied
  // The Worker answers with `Aborted` when the file changed during the read.
  if (error instanceof ChannelError)
    return error.source !== 'rpc' || error.code === Code.Aborted
  return error instanceof FileChangedError
}

/** Describes a failed read. */
export function readFailure(error: unknown, fallback: string): ReadFailure {
  return {
    message: formatErrorMessage(error, fallback),
    transient: isTransientFailure(error),
  }
}

/** Whether the Worker refused a read for a reason that also retires what an earlier read answered. */
export function authoritative(error: unknown) {
  return error instanceof ChannelError && error.source === 'rpc'
    && [
      Code.Aborted,
      Code.InvalidArgument,
      Code.NotFound,
      Code.PermissionDenied,
    ].includes(error.code)
}

export async function statWorkingFile(source: ViewerSource, signal: AbortSignal) {
  const { info } = await workerFile.statFile(source.workerId, {
    path: source.filePath,
    requireRegularFile: true,
  }, { signal })
  signal.throwIfAborted()
  if (!info || info.isDir || info.size < 0n)
    throw new Error('The Worker returned invalid file metadata.')
  return { totalSize: info.size, modTime: info.modTime }
}

async function readSnapshot(source: ViewerSource, signal: AbortSignal, prefix: boolean, probe: boolean) {
  const limit = probe ? 1n : GIT_READ_LIMIT
  const response = await workerFile.readFile(source.workerId, {
    path: source.filePath,
    limit,
    includePreviewDigest: true,
    ...(prefix
      ? { previewPrefixBytes: GIT_READ_LIMIT }
      : {}),
  }, { signal })
  signal.throwIfAborted()
  if (response.totalSize < 0n || BigInt(response.content.length) > response.totalSize || response.content.length > Number(limit))
    throw new Error('The Worker returned an invalid file range.')
  return response
}

function digestOf(digest: Uint8Array): string {
  if (digest.length !== 32)
    throw new Error('The Worker returned an invalid preview digest.')
  return uint8ArrayToBase64(digest)
}

function verifiedSnapshot(
  response: ReadFileResponse,
  mode: FileViewMode,
  coverage: VerifiedSnapshot['coverage'],
): VerifiedSnapshot {
  return {
    mode,
    bytes: response.content,
    modTime: response.modTime,
    totalSize: response.totalSize,
    coverage,
    digest: digestOf(response.previewSha256),
  }
}

export async function readWorkingSnapshot(source: ViewerSource, signal: AbortSignal, hex: boolean): Promise<WorkingSnapshot> {
  const { workerId, filePath: path } = source
  const ext = extname(path)
  const binary = isLikelyBinaryExt(ext)
  const image = isImageExt(ext)
  const html = isHtmlExt(ext)
  if (binary && !hex) {
    return {
      ...await statWorkingFile(source, signal),
      mode: 'binary',
      coverage: 'metadata',
      bytes: null,
    }
  }

  const readWhole = (maxBytes: number) => readWorkerFile({
    workerId,
    path,
    signal,
    maxBytes,
    verifyPreview: true,
  })
  let coverage: VerifiedSnapshot['coverage'] = 'prefix'
  let response
  if (!hex && (image || html)) {
    const max = html ? MAX_ARTIFACT_MARKUP_BYTES : MAX_FILE_IMAGE_BYTES
    response = await readWhole(max)
    if (response.totalSize <= BigInt(max)) {
      coverage = 'whole'
    }
    else if (image) {
      return {
        bytes: null,
        mode: 'image',
        totalSize: response.totalSize,
        modTime: response.modTime,
        coverage: 'metadata',
      }
    }
    else {
      response = await readSnapshot(source, signal, true, false)
      if (response.totalSize <= BigInt(max)) {
        response = await readWhole(max)
        coverage = 'whole'
      }
    }
  }
  else {
    response = await readSnapshot(source, signal, true, false)
  }
  let detected = binary
    ? 'binary' as const
    : detectFileViewModeFromExt(ext, response.content)
  if (detected === 'image' && response.totalSize <= BigInt(MAX_FILE_IMAGE_BYTES)) {
    if (readTruncated(response)) {
      digestOf(response.previewSha256)
      response = await readWhole(MAX_FILE_IMAGE_BYTES)
      if (response.totalSize > BigInt(MAX_FILE_IMAGE_BYTES))
        throw new FileChangedError()
      detected = detectFileViewModeFromExt(ext, response.content)
      if (detected !== 'image')
        throw new FileChangedError()
    }
    coverage = 'whole'
  }
  const snapshot = verifiedSnapshot(response, detected, coverage)
  if (binary && response.totalSize === 0n) {
    return {
      mode: 'binary',
      bytes: null,
      modTime: response.modTime,
      totalSize: 0n,
      coverage: 'metadata',
    }
  }
  if (detected === 'html')
    snapshot.filePreview = previewState()
  return snapshot
}

export function hasShortWorkingPrefix(snapshot: WorkingSnapshot): boolean {
  return snapshot.coverage === 'prefix'
    && snapshot.bytes.length < FILE_READ_LIMIT_BYTES && BigInt(snapshot.bytes.length) < snapshot.totalSize
}

export async function checkWorkingSnapshot(source: ViewerSource, old: WorkingSnapshot, signal: AbortSignal): Promise<WorkingSnapshot | undefined> {
  if (old.coverage === 'metadata') {
    const info = await statWorkingFile(source, signal)
    if (old.mode === 'image' && info.totalSize <= BigInt(MAX_FILE_IMAGE_BYTES))
      return undefined
    return {
      ...old,
      ...info,
    }
  }
  return checkVerifiedSnapshot(source, old, signal)
}

async function checkVerifiedSnapshot(source: ViewerSource, old: VerifiedSnapshot, signal: AbortSignal) {
  const prefix = old.coverage === 'prefix'
  const reply = await readSnapshot(source, signal, prefix, true)
  // Whole previews above the markup limit return metadata without a digest.
  if (!prefix && reply.totalSize > BigInt(MAX_ARTIFACT_MARKUP_BYTES) && !reply.content.length && !reply.previewSha256.length)
    return undefined
  if (digestOf(reply.previewSha256) !== old.digest || reply.totalSize !== old.totalSize || old.filePreview?.retired) {
    return undefined
  }
  return reply.modTime === old.modTime
    ? old
    : { ...old, modTime: reply.modTime }
}

/** What a request about `ref` states as its base branch. Only a merge base has one. */
function baseOf(source: ViewerSource, ref: GitFileRef): { baseRef?: string } {
  return ref === GitFileRef.MERGE_BASE
    ? { baseRef: source.baseRef }
    : {}
}

/** The Worker does not find the base branch that a request stated. */
export class BaseBranchGoneError extends ChannelError {
  override readonly name = 'BaseBranchGoneError'
  constructor(readonly baseRef: string, reason: ChannelError) {
    super(reason.source, reason.message, { code: reason.code })
  }
}

async function readGitFile(source: ViewerSource, ref: GitFileRef, range: { limit: bigint, expectedBlobOid?: string }, signal: AbortSignal) {
  try {
    return await workerGit.readGitFile(source.workerId, { path: source.filePath, ref, ...baseOf(source, ref), ...range }, { signal })
  }
  catch (error) {
    // A file that the merge base does not have is no error. It answers `exists: false`.
    if (ref === GitFileRef.MERGE_BASE && source.baseRef !== '' && error instanceof ChannelError && error.source === 'rpc' && error.code === Code.NotFound)
      throw new BaseBranchGoneError(source.baseRef, error)
    throw error
  }
}

async function checkGitVersion(source: ViewerSource, ref: GitFileRef, signal: AbortSignal): Promise<GitStamp> {
  const reply = await readGitFile(source, ref, { limit: 1n }, signal)
  signal.throwIfAborted()
  return reply
}

async function readGitVersion(source: ViewerSource, ref: GitFileRef, signal: AbortSignal, stamp?: GitStamp): Promise<GitVersionRead | null> {
  if (stamp && !stamp.exists)
    return null
  const { workerId, filePath: path, mode } = source
  const html = isHtmlExt(extname(path)) && isRefMode(mode)
  const limit = html
    ? BigInt(MAX_ARTIFACT_MARKUP_BYTES)
    : GIT_READ_LIMIT
  const response = await readGitFile(source, ref, {
    limit,
    ...(stamp
      ? { expectedBlobOid: stamp.blobOid }
      : {}),
  }, signal)
  signal.throwIfAborted()
  if (stamp && (!response.exists || response.blobOid !== stamp.blobOid || response.totalSize !== stamp.totalSize))
    throw new ChannelError('rpc', 'The selected Git file changed.', { code: Code.Aborted })
  if (!response.exists)
    return null
  const selection = {
    workerId,
    path,
    ref,
    ...baseOf(source, ref),
    oid: response.blobOid,
    totalSize: response.totalSize,
  }
  if (html && response.totalSize <= limit) {
    const bytes = await readSelectedGitBlob({
      selection,
      maxBytes: MAX_ARTIFACT_MARKUP_BYTES,
      signal,
      firstChunk: response.content,
    })
    return {
      bytes,
      truncated: false,
      selection,
      filePreview: previewState(),
    }
  }
  return {
    ...limitedVersion(response),
    selection,
  }
}

/** The user viewed a version that Git deleted since then, so nothing can show what changed. */
const REVIEWED_VERSION_GONE = 'The version that you reviewed is no longer available.'

export async function loadGitMode(source: ViewerSource, previous: GitModeLoad | undefined, parentSignal: AbortSignal, resume: boolean, changed: () => void, retained: WorkingSnapshot | undefined): Promise<GitModeLoad> {
  const pairController = new AbortController()
  const signal = AbortSignal.any([parentSignal, pairController.signal])
  const { mode } = source
  const sides = isDiffSourceMode(mode)
    ? SIDES_OF_DIFF[mode]
    : undefined
  const rightRef = sides?.right

  // One request checks both Git versions of a diff. It answers a merge base only for a stated base.
  const metadata = sides && rightRef !== undefined && previous?.left !== undefined && previous.right !== undefined
    && (sides.left !== GitFileRef.MERGE_BASE || source.baseRef !== '')
    ? await workerGit.getGitFileMetadata(source.workerId, { path: source.filePath, ...baseOf(source, sides.left) }, { signal })
    : undefined
  signal.throwIfAborted()

  async function stampOf(ref: GitFileRef): Promise<GitStamp> {
    if (!metadata)
      return checkGitVersion(source, ref, signal)
    const stamp = ref === GitFileRef.HEAD
      ? metadata.head
      : ref === GitFileRef.STAGED
        ? metadata.staged
        : metadata.mergeBase
    if (!stamp) {
      // The metadata say nothing about the reason, such as a base branch that is gone.
      if (ref === GitFileRef.MERGE_BASE)
        return checkGitVersion(source, ref, signal)
      throw new Error(`Could not check ${NAME_OF_REF[ref]}.`)
    }
    return stamp
  }

  async function version(ref: GitFileRef, old: GitVersionRead | null | undefined) {
    if (old === undefined)
      return readGitVersion(source, ref, signal)
    const stamp = await stampOf(ref)
    if (old === null
      ? !stamp.exists
      : stamp.exists && stamp.blobOid === old.selection.oid && stamp.totalSize === old.selection.totalSize && !old.filePreview?.retired) {
      if (resume && old?.truncated && old.bytes.length < FILE_READ_LIMIT_BYTES) {
        const extended = await readGitVersion(source, ref, signal, stamp)
        if (extended && extended.bytes.length > old.bytes.length)
          return extended
      }
      return old
    }
    old?.filePreview?.retire()
    changed()
    return readGitVersion(source, ref, signal, stamp)
  }

  /** The version that the user viewed. A viewed deletion has no blob, and null then compares as an empty file. */
  async function reviewedVersion() {
    if (source.reviewedBlobOid === '')
      return null
    const reviewed = await version(GitFileRef.REVIEWED, previous?.left)
    if (!reviewed)
      throw new Error(REVIEWED_VERSION_GONE)
    return reviewed
  }

  if (isRefMode(mode)) {
    const old = previous?.content.kind === 'ref'
      ? previous.content.version
      : undefined
    const selected = await version(REF_OF_MODE[mode], old)
    if (previous && selected === old)
      return previous
    return {
      content: { kind: 'ref', version: selected },
    }
  }
  if (!sides)
    throw new Error('The working file has no Git version.')
  if (isLikelyBinaryExt(extname(source.filePath))) {
    return {
      content: { kind: 'binary' },
    }
  }

  async function workingSide() {
    const old = previous ? previous.working : retained
    try {
      if (old?.coverage === 'prefix') {
        const same = await checkVerifiedSnapshot(source, old, signal)
        if (!same)
          changed()
        else if (!resume || !hasShortWorkingPrefix(same))
          return same
      }
      const reply = await readSnapshot(source, signal, true, false)
      return verifiedSnapshot(reply, detectFileViewModeFromExt(extname(source.filePath), reply.content), 'prefix')
    }
    catch (error) {
      if (error instanceof ChannelError && error.source === 'rpc' && error.code === Code.NotFound) {
        if (old)
          changed()
        return null
      }
      throw error
    }
  }
  // A transient failure still allows a binary verdict from the other side.
  // A refusal invalidates the pair immediately, even if the other read stalls.
  async function readSide<T>(read: Promise<T>): Promise<PromiseSettledResult<T>> {
    try {
      return { status: 'fulfilled', value: await read }
    }
    catch (reason) {
      if (authoritative(reason)) {
        pairController.abort(reason)
        throw reason
      }
      return { status: 'rejected', reason }
    }
  }
  const [leftResult, rightResult] = await Promise.all([
    readSide(sides.left === GitFileRef.REVIEWED
      ? reviewedVersion()
      : version(sides.left, previous?.left)),
    rightRef === undefined
      ? readSide(workingSide())
      : readSide(version(rightRef, previous?.right)),
  ])
  signal.throwIfAborted()
  const left = leftResult.status === 'fulfilled'
    ? leftResult.value
    : undefined
  const right = rightResult.status === 'fulfilled'
    ? rightResult.value
    : undefined
  const pair = {
    ...(left !== undefined
      ? { left }
      : {}),
    ...(right === undefined
      ? {}
      : right === null
        ? rightRef === undefined
          ? { working: null }
          : { right: null }
        : 'selection' in right
          ? { right }
          : { working: right }),
  }
  if ((left && isBinaryContent(left.bytes)) || (right?.bytes && isBinaryContent(right.bytes))) {
    return {
      ...pair,
      content: { kind: 'binary' },
    }
  }
  if (leftResult.status === 'rejected')
    throw leftResult.reason
  if (rightResult.status === 'rejected')
    throw rightResult.reason
  if (previous && left === previous.left && (rightRef === undefined
    ? right?.bytes === previous.working?.bytes && right !== undefined && previous.working !== undefined
    : right === previous.right)) {
    return right === previous.working || rightRef !== undefined
      ? previous
      : {
          ...previous,
          ...pair,
        }
  }
  const next = !right
    ? ABSENT_VERSION
    : 'selection' in right
      ? right
      : limitedVersion({ content: right.bytes, totalSize: right.totalSize })
  return {
    ...pair,
    content: {
      kind: 'diff',
      versions: compareVersions(left ?? ABSENT_VERSION, next),
    },
  }
}
