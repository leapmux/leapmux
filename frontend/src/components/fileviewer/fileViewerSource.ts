import type { ComparedVersions, VersionRead } from './versionDiff'
import type { FilePreviewState } from '~/components/artifacts/ArtifactHtmlPreview'
import type { FileViewMode } from '~/lib/fileType'
import type { SelectedGitBlob } from '~/lib/readGitBlob'
import { Code } from '@connectrpc/connect'
import { createSignal } from 'solid-js'
import { workerFile, workerGit } from '~/api/workerRpc'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { GitFileRef } from '~/generated/proto/leapmux/v1/git_pb'
import { uint8ArrayToBase64 } from '~/lib/base64'
import { ChannelError } from '~/lib/channelError'
import { detectFileViewModeFromExt, isBinaryContent, isHtmlExt, isImageExt, isLikelyBinaryExt } from '~/lib/fileType'
import { MAX_FILE_IMAGE_BYTES } from '~/lib/imageBlocks'
import { extname } from '~/lib/paths'
import { readSelectedGitBlob } from '~/lib/readGitBlob'
import { readWorkerFile } from '~/lib/readWorkerFile'
import { ABSENT_VERSION, compareVersions } from './versionDiff'

export type DiffSourceMode = 'working' | 'head' | 'staged' | 'diff:head-vs-working' | 'diff:head-vs-staged'

export interface ViewerSource {
  workerId: string
  filePath: string
  mode: DiffSourceMode
}

function previewState() {
  const [retired, setRetired] = createSignal(false)
  const state: FilePreviewState & { retire: () => void } = {
    get retired() { return retired() },
    retire: () => setRetired(true),
  }
  return state
}

export interface WorkingSnapshot {
  bytes: Uint8Array | null
  mode: FileViewMode
  totalSize: bigint
  modTime: string
  digest?: string
  coverage: 'prefix' | 'whole' | 'metadata'
  filePreview?: ReturnType<typeof previewState> | undefined
}

export type GitVersionRead = VersionRead & {
  selection: SelectedGitBlob
  filePreview?: ReturnType<typeof previewState> | undefined
}

interface GitStamp {
  exists: boolean
  blobOid: string
  totalSize: bigint
}

export type GitModeContent
  = | { kind: 'ref', version: GitVersionRead | null }
    | { kind: 'diff', versions: ComparedVersions }
    | { kind: 'binary' }
    | { kind: 'failed', message: string }

export interface GitModeLoad {
  content: GitModeContent
  head?: GitVersionRead | null
  staged?: GitVersionRead | null
  working?: WorkingSnapshot | null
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

export async function readWorkingSnapshot(source: ViewerSource, signal: AbortSignal, hex: boolean): Promise<WorkingSnapshot> {
  const { workerId, filePath: path, mode } = source
  const ext = extname(path)
  const binary = isLikelyBinaryExt(ext)
  const image = isImageExt(ext)
  const html = isHtmlExt(ext)
  const diff = mode !== 'working'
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
  let coverage: WorkingSnapshot['coverage'] = 'prefix'
  let response
  if (!diff && !hex && (image || html)) {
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
  if (!diff && detected === 'image' && response.totalSize <= BigInt(MAX_FILE_IMAGE_BYTES)) {
    if (readTruncated(response)) {
      digestOf(response.previewSha256)
      response = await readWhole(MAX_FILE_IMAGE_BYTES)
      if (response.totalSize > BigInt(MAX_FILE_IMAGE_BYTES))
        throw new Error('The file changed while it was read.')
      detected = detectFileViewModeFromExt(ext, response.content)
      if (detected !== 'image')
        throw new Error('The file changed while it was read.')
    }
    coverage = 'whole'
  }
  const digest = digestOf(response.previewSha256)
  if (binary && response.totalSize === 0n) {
    return {
      mode: 'binary',
      bytes: null,
      modTime: response.modTime,
      totalSize: 0n,
      coverage: 'metadata',
    }
  }
  return {
    mode: detected,
    bytes: response.content,
    modTime: response.modTime,
    totalSize: response.totalSize,
    coverage,
    digest,
    filePreview: detected === 'html' && !diff
      ? previewState()
      : undefined,
  }
}

export function hasShortWorkingPrefix(snapshot: WorkingSnapshot): boolean {
  const bytes = snapshot.bytes
  return snapshot.coverage === 'prefix' && bytes !== null
    && bytes.length < FILE_READ_LIMIT_BYTES && BigInt(bytes.length) < snapshot.totalSize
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

export async function checkGitVersion(source: ViewerSource, ref: GitFileRef, signal: AbortSignal): Promise<GitStamp> {
  const reply = await workerGit.readGitFile(source.workerId, { path: source.filePath, ref, limit: 1n }, { signal })
  signal.throwIfAborted()
  return reply
}

export async function readGitVersion(source: ViewerSource, ref: GitFileRef, signal: AbortSignal, stamp?: GitStamp): Promise<GitVersionRead | null> {
  if (stamp && !stamp.exists)
    return null
  const { workerId, filePath: path, mode } = source
  const html = isHtmlExt(extname(path)) && (mode === 'head' || mode === 'staged')
  const limit = html
    ? BigInt(MAX_ARTIFACT_MARKUP_BYTES)
    : GIT_READ_LIMIT
  const response = await workerGit.readGitFile(workerId, {
    path,
    ref,
    limit,
    ...(stamp
      ? { expectedBlobOid: stamp.blobOid }
      : {}),
  }, { signal })
  signal.throwIfAborted()
  if (stamp && (!response.exists || response.blobOid !== stamp.blobOid || response.totalSize !== stamp.totalSize))
    throw new ChannelError('rpc', 'The selected Git file changed.', { code: Code.Aborted })
  if (!response.exists)
    return null
  const selection = {
    workerId,
    path,
    ref,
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

export async function loadGitMode(source: ViewerSource, previous: GitModeLoad | undefined, parentSignal: AbortSignal, resume: boolean, changed: () => void, retained: WorkingSnapshot | undefined): Promise<GitModeLoad> {
  const pairController = new AbortController()
  const signal = AbortSignal.any([parentSignal, pairController.signal])

  async function version(ref: GitFileRef, old: GitVersionRead | null | undefined) {
    if (old === undefined)
      return readGitVersion(source, ref, signal)
    const stamp = await checkGitVersion(source, ref, signal)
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
  if (source.mode === 'head' || source.mode === 'staged') {
    const ref = source.mode === 'head'
      ? GitFileRef.HEAD
      : GitFileRef.STAGED
    const old = previous?.content.kind === 'ref'
      ? previous.content.version
      : undefined
    const selected = await version(ref, old)
    if (previous && selected === old)
      return previous
    return {
      content: { kind: 'ref', version: selected },
    }
  }
  if (isLikelyBinaryExt(extname(source.filePath))) {
    return {
      content: { kind: 'binary' },
    }
  }

  async function workingSide() {
    const old = previous ? previous.working : retained
    try {
      if (old?.coverage === 'prefix') {
        const same = await checkWorkingSnapshot(source, old, signal)
        if (!same)
          changed()
        else if (!resume || !hasShortWorkingPrefix(same))
          return same
      }
      return await readWorkingSnapshot(source, signal, false)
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
  const staged = source.mode === 'diff:head-vs-staged'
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
  const [left, right] = await Promise.all([
    readSide(version(GitFileRef.HEAD, previous?.head)),
    staged
      ? readSide(version(GitFileRef.STAGED, previous?.staged))
      : readSide(workingSide()),
  ])
  signal.throwIfAborted()
  const head = left.status === 'fulfilled'
    ? left.value
    : undefined
  const other = right.status === 'fulfilled'
    ? right.value
    : undefined
  const pair = {
    ...(head !== undefined
      ? { head }
      : {}),
    ...(other === undefined
      ? {}
      : other === null
        ? staged
          ? { staged: null }
          : { working: null }
        : 'selection' in other
          ? { staged: other }
          : { working: other }),
  }
  if ((head && isBinaryContent(head.bytes)) || (other?.bytes && isBinaryContent(other.bytes))) {
    return {
      ...pair,
      content: { kind: 'binary' },
    }
  }
  if (left.status === 'rejected')
    throw left.reason
  if (right.status === 'rejected')
    throw right.reason
  if (previous && head === previous.head && (staged
    ? other === previous.staged
    : other?.bytes === previous.working?.bytes && other !== undefined && previous.working !== undefined)) {
    return other === previous.working || staged
      ? previous
      : {
          ...previous,
          ...pair,
        }
  }
  const next = !other
    ? ABSENT_VERSION
    : 'selection' in other
      ? other
      : limitedVersion({ content: other.bytes!, totalSize: other.totalSize })
  return {
    ...pair,
    content: {
      kind: 'diff',
      versions: compareVersions(head ?? ABSENT_VERSION, next),
    },
  }
}
