import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactGroupNodeSchema, ArtifactGroupSource, ArtifactGroupSummarySchema, ArtifactSource, GetArtifactRequest, GetArtifactResponse } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import {
  ArtifactKind,
  ArtifactRepresentation,
  GetArtifactGroupTreeResponseSchema,
  GetArtifactResponseSchema,
  ListArtifactRevisionsResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { ChannelError } from '~/lib/channelError'

/** One file of a fake group. The artifact ID is the path, with a dash for each slash and dot. */
export interface FakeGroupFile {
  kind: ArtifactKind
  text?: string
  ordinal?: number
  size?: number
  title?: string
  workingDir?: string
  mediaType?: string
}

/** The files of a fake group by path. A path with a slash makes the subgroups that it needs. */
export type FakeGroupFiles = Record<string, FakeGroupFile>

type NodeInit = MessageInitShape<typeof ArtifactGroupNodeSchema>
type SummaryInit = MessageInitShape<typeof ArtifactGroupSummarySchema>

export function fakeArtifactId(path: string): string {
  return path.replaceAll(/[/.]/gu, '-')
}

/** The ID of the subgroup at a path. The root group has the path "". */
export function fakeGroupId(path: string): string {
  return path === ''
    ? 'group-root'
    : `group-${path.replaceAll('/', '-')}`
}

const PNG = new Uint8Array([0x89, 0x50, 0x4E, 0x47])

function parentPath(path: string): string {
  return path.slice(0, Math.max(0, path.lastIndexOf('/')))
}

function leafSource(source: ArtifactGroupSource['reference']): ArtifactSource['reference'] {
  switch (source.case) {
    case 'tabId':
      return { case: 'groupTabId', value: source.value }
    case 'messageId':
      return { case: 'groupMessageId', value: source.value }
    default:
      return { case: 'library', value: true }
  }
}

/**
 * A Worker that holds one artifact group and answers the calls of the group views.
 *
 * Change `files` and invalidate the history of the group to play a live revision.
 */
export function fakeArtifactGroupWorker(options: {
  files: FakeGroupFiles
  title?: string
  summary?: string
  /** The number of levels in the reply for the whole tree. The deeper content needs its own request. */
  wholeTreeDepth?: number
  origin?: MessageInitShape<typeof ArtifactGroupSummarySchema>['origin']
}) {
  const worker = { ...options, files: { ...options.files } }

  const isBelow = (path: string, folder: string) => folder === '' || path.startsWith(`${folder}/`)
  const folderPaths = () => {
    const paths = new Set<string>([''])
    for (const file of Object.keys(worker.files)) {
      for (let folder = parentPath(file); folder !== ''; folder = parentPath(folder))
        paths.add(folder)
    }
    return [...paths].toSorted()
  }

  function summary(folder: string): SummaryInit {
    const files = Object.entries(worker.files).filter(([path]) => isBelow(path, folder)).map(([, file]) => file)
    const kinds = new Map<ArtifactKind, number>()
    for (const { kind } of files)
      kinds.set(kind, (kinds.get(kind) ?? 0) + 1)
    return {
      groupId: fakeGroupId(folder),
      rootGroupId: fakeGroupId(''),
      parentGroupId: folder === ''
        ? ''
        : fakeGroupId(parentPath(folder)),
      relativePath: folder,
      title: folder === ''
        ? worker.title ?? 'Checkout Flow Verification'
        : folder.slice(folder.lastIndexOf('/') + 1),
      summary: folder === ''
        ? worker.summary ?? ''
        : '',
      itemCount: files.length,
      subgroupCount: folderPaths().filter(path => path !== '' && path !== folder && isBelow(path, folder)).length,
      totalSize: BigInt(files.reduce((total, file) => total + (file.size ?? 1024), 0)),
      kindCounts: [...kinds].map(([kind, count]) => ({ kind, count })),
      ...(worker.origin
        ? { origin: worker.origin }
        : {}),
    }
  }

  function revisionOf(path: string, ordinal: number) {
    const file = worker.files[path]!
    return {
      ref: { artifactId: fakeArtifactId(path), revisionId: `${fakeArtifactId(path)}-v${ordinal}` },
      title: file.title ?? path.slice(path.lastIndexOf('/') + 1),
      kind: file.kind,
      ordinal: BigInt(ordinal),
      sourceSize: BigInt(file.size ?? 1024),
      mediaType: file.mediaType ?? 'text/plain',
      workingDir: file.workingDir ?? '',
    }
  }

  function nodes(folder: string, depth: number, source: ArtifactGroupSource['reference']): NodeInit[] {
    if (depth === 0)
      return []
    const files = Object.keys(worker.files).filter(path => parentPath(path) === folder).map((path): NodeInit => ({
      relativePath: path,
      entry: {
        case: 'artifact',
        value: {
          latest: {
            revision: revisionOf(path, worker.files[path]!.ordinal ?? 1),
            source: { reference: leafSource(source) },
          },
        },
      },
    }))
    const folders = folderPaths().filter(path => path !== '' && parentPath(path) === folder).map((path): NodeInit => ({
      relativePath: path,
      entry: { case: 'group', value: summary(path) },
      children: nodes(path, depth - 1, source),
    }))
    return [...files, ...folders]
  }

  const getTree = vi.spyOn(workerArtifact, 'getArtifactGroupTree').mockImplementation(async (_workerId, request) => {
    const groupId = request.address?.ref?.groupId
    const folder = folderPaths().find(path => fakeGroupId(path) === groupId)
    if (folder === undefined)
      throw new ChannelError('rpc', 'group not found', { code: Code.NotFound })
    const depth = request.maxDepth || (worker.wholeTreeDepth ?? 64)
    const source = request.address?.source?.reference as ArtifactGroupSource['reference']
    return create(GetArtifactGroupTreeResponseSchema, {
      group: summary(folder),
      nodes: nodes(folder, depth, source),
      truncated: worker.wholeTreeDepth !== undefined,
    })
  })

  const getArtifact = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_workerId, init): Promise<GetArtifactResponse> => {
    const request = init as GetArtifactRequest
    const ref = request.address?.ref
    const path = Object.keys(worker.files).find(candidate => fakeArtifactId(candidate) === ref?.artifactId)
    if (path === undefined || !ref)
      throw new ChannelError('rpc', 'artifact not found', { code: Code.NotFound })
    const media = worker.files[path]!.kind === ArtifactKind.IMAGE
    const bytes = media
      ? PNG
      : new TextEncoder().encode(worker.files[path]!.text ?? path)
    const offset = Number(request.offset ?? 0n)
    const end = request.limit
      ? offset + Number(request.limit)
      : bytes.length
    return create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ...revisionOf(path, Number(ref.revisionId.slice(ref.revisionId.lastIndexOf('v') + 1))),
          sourceSize: BigInt(bytes.length),
        },
        source: request.address!.source!,
      },
      // The Worker makes a thumbnail of an image only. An SVG file is its own thumbnail.
      representation: request.representation === ArtifactRepresentation.THUMBNAIL && media
        ? ArtifactRepresentation.THUMBNAIL
        : ArtifactRepresentation.SOURCE,
      totalSize: BigInt(bytes.length),
      chunk: bytes.slice(offset, end),
      mediaType: media
        ? 'image/png'
        : '',
    })
  })

  const listRevisions = vi.spyOn(workerArtifact, 'listArtifactRevisions').mockImplementation(async (_workerId, request) => {
    const path = Object.keys(worker.files).find(candidate => fakeArtifactId(candidate) === request.address?.ref?.artifactId)
    const latest = path === undefined
      ? 0
      : worker.files[path]!.ordinal ?? 1
    return create(ListArtifactRevisionsResponseSchema, {
      revisions: Array.from({ length: latest }, (_, index) => ({
        revision: revisionOf(path!, latest - index),
        source: request.address!.source!,
      })),
    })
  })

  return { worker, getTree, getArtifact, listRevisions }
}
