import { clone, create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { MAX_ARTIFACT_THUMBNAIL_BYTES } from '~/generated/contracts/artifacts'
import {
  ArtifactAddressSchema,
  ArtifactKind,
  ArtifactOriginSchema,
  ArtifactRepresentation,
  ArtifactRevisionSchema,
  ArtifactRevisionViewSchema,
  GetArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import {
  artifactViewAddress,
  clearArtifactBodyCache,
  peekCachedArtifactBody,
  peekCachedArtifactThumbnail,
  readArtifactBody,
  readArtifactTextPreview,
  readArtifactThumbnail,
  storeCachedArtifactBody,
} from './artifactData'

const source = Uint8Array.of(0x00, 0xFF, 0x09, 0x80)
const revision = create(ArtifactRevisionSchema, {
  ref: { artifactId: 'artifact-1', revisionId: 'revision-1' },
  kind: ArtifactKind.BINARY,
  ordinal: 1n,
  schemaVersion: 1,
  sourceSize: BigInt(source.byteLength),
  mediaType: 'application/octet-stream',
  title: 'Exact source',
})

const address = create(ArtifactAddressSchema, {
  ref: revision.ref,
  source: {
    reference: { case: 'messageId', value: 'message-1' },
  },
})

function page(
  chunk: Uint8Array,
  currentRevision = revision,
  totalSize = source.byteLength,
  representation = ArtifactRepresentation.SOURCE,
) {
  return create(GetArtifactResponseSchema, {
    view: { revision: currentRevision, source: address.source },
    totalSize: BigInt(totalSize),
    representation,
    chunk,
  })
}

afterEach(() => {
  clearArtifactBodyCache()
  vi.restoreAllMocks()
})

describe('readArtifactBody', () => {
  it('distinguishes a normalized preview from Markdown source of the same length', async () => {
    const source = new TextEncoder().encode('```mermaid\r\n> graph LR\r\n> ```')
    const preview = new TextEncoder().encode('```mermaid\ngraph LR\n```\n     ')
    expect(preview).toHaveLength(source.length)
    const metadata = create(ArtifactRevisionSchema, {
      ...revision,
      kind: ArtifactKind.MERMAID,
      sourceSize: BigInt(source.length),
    })
    const request = vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(page(preview, metadata, preview.length, ArtifactRepresentation.PREVIEW))
      .mockResolvedValueOnce(page(source, metadata, source.length))
    const signal = new AbortController().signal
    const rendered = await readArtifactBody('worker-1', address, ArtifactRepresentation.PREVIEW, signal)
    const exact = await readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, signal)
    expect(Array.from(rendered.bytes)).toEqual(Array.from(preview))
    expect(rendered.representation).toBe(ArtifactRepresentation.PREVIEW)
    expect(Array.from(exact.bytes)).toEqual(Array.from(source))
    expect(exact.representation).toBe(ArtifactRepresentation.SOURCE)
    expect(request.mock.calls.map(([, input]) => input?.representation)).toEqual([ArtifactRepresentation.PREVIEW, ArtifactRepresentation.SOURCE])
  })

  it('rejects a normalized representation for a binary preview', async () => {
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValue(page(source, revision, source.length, ArtifactRepresentation.PREVIEW))
    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.PREVIEW, new AbortController().signal))
      .rejects
      .toThrow('invalid artifact range')
  })

  it('uses advancing offsets and returns exact bytes for a separate table representation', async () => {
    const table = Uint8Array.of(0x12, 0x20, 0x21, 0x10, 0x40)
    const metadata = { ...revision, kind: ArtifactKind.CSV }
    const request = vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(page(table.slice(0, 2), metadata, table.length, ArtifactRepresentation.DELIMITED_TABLE))
      .mockResolvedValueOnce(page(table.slice(2), metadata, table.length, ArtifactRepresentation.DELIMITED_TABLE))

    const result = await readArtifactBody('worker-1', address, ArtifactRepresentation.DELIMITED_TABLE, new AbortController().signal)

    expect(result.bytes).toEqual(table)
    expect(result.revision).toEqual(metadata)
    expect(result.representation).toBe(ArtifactRepresentation.DELIMITED_TABLE)
    expect(request.mock.calls.map(([, input]) => input?.offset)).toEqual([0n, 2n])
  })

  const cloneOrigin = create(ArtifactOriginSchema, {
    agentId: 'clone',
    messageId: 'new',
    messageSeq: 3n,
  })
  it.each([
    {
      label: 'clears a removed origin',
      latestOrigin: undefined,
    },
    {
      label: 'uses the latest origin',
      latestOrigin: cloneOrigin,
    },
  ])('$label when a pinned transfer finishes', async ({ latestOrigin }) => {
    const pinnedAddress = create(ArtifactAddressSchema, {
      ref: address.ref,
      source: {
        reference: { case: 'tabId', value: 'saved-tab' },
      },
    })
    const initial = page(source.slice(0, 2))
    initial.view!.source = pinnedAddress.source
    initial.view!.origin = create(ArtifactOriginSchema, { agentId: 'agent', messageId: 'first', messageSeq: 2n })
    const final = page(source.slice(2))
    final.view!.source = pinnedAddress.source
    final.view!.origin = latestOrigin
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(initial).mockResolvedValueOnce(final)

    const result = await readArtifactBody('worker-1', pinnedAddress, ArtifactRepresentation.SOURCE, new AbortController().signal)

    expect(result.bytes).toEqual(source)
    expect(result.revision).toEqual(revision)
    expect(result.origin).toEqual(latestOrigin)
  })

  it('refuses changed revision metadata even when both pages carry matching bytes', async () => {
    const changed = clone(ArtifactRevisionSchema, revision)
    changed.kind = ArtifactKind.HTML
    changed.mediaType = 'text/html'
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(page(source.slice(0, 2)))
      .mockResolvedValueOnce(page(source.slice(2), changed))

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, new AbortController().signal))
      .rejects
      .toThrow('Artifact range changed during transfer')
  })

  it('refuses a later page with a different access source even when its origin matches', async () => {
    const initial = page(source.slice(0, 2))
    initial.view!.origin = create(ArtifactOriginSchema, { agentId: 'agent', messageId: 'message-1', messageSeq: 1n })
    const changed = clone(GetArtifactResponseSchema, initial)
    changed.view!.source!.reference = { case: 'messageId', value: 'message-2' }
    changed.chunk = source.slice(2)
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(initial).mockResolvedValueOnce(changed)

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, new AbortController().signal))
      .rejects
      .toThrow('invalid artifact range')
  })

  it('propagates cancellation when the final page resolves just after abort', async () => {
    const pending = deferred<ReturnType<typeof page>>()
    vi.spyOn(workerArtifact, 'getArtifact').mockReturnValueOnce(pending.promise)
    const controller = new AbortController()
    const result = readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, controller.signal)
    const cancelled = new DOMException('Artifact replaced', 'AbortError')
    controller.abort(cancelled)
    pending.resolve(page(source))

    await expect(result).rejects.toBe(cancelled)
  })

  it('rejects a response that makes no progress', async () => {
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(page(new Uint8Array()))

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, new AbortController().signal))
      .rejects
      .toThrow('invalid artifact range')
  })

  it('rejects source pages whose total size differs from the revision source size', async () => {
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(page(source.slice(0, 2), revision, 2))

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, new AbortController().signal))
      .rejects
      .toThrow('invalid artifact range')
  })

  it('rejects a representation change between pages with stable size and metadata', async () => {
    const metadata = { ...revision, kind: ArtifactKind.MERMAID }
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(page(source.slice(0, 2), metadata, source.length, ArtifactRepresentation.PREVIEW))
      .mockResolvedValueOnce(page(source.slice(2), metadata))

    await expect(readArtifactBody('worker-1', address, ArtifactRepresentation.PREVIEW, new AbortController().signal))
      .rejects
      .toThrow('Artifact range changed during transfer')
  })
})

describe('artifactViewAddress', () => {
  it('returns undefined when a library source is explicitly false', () => {
    const view = create(ArtifactRevisionViewSchema, {
      revision,
      source: {
        reference: { case: 'library', value: false },
      },
    })
    expect(artifactViewAddress(view)).toBeUndefined()
  })

  it('builds an address when a library source is true', () => {
    const view = create(ArtifactRevisionViewSchema, {
      revision,
      source: {
        reference: { case: 'library', value: true },
      },
    })
    expect(artifactViewAddress(view)).toMatchObject({
      ref: { artifactId: 'artifact-1', revisionId: 'revision-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
  })
})

describe('peekCachedArtifactBody', () => {
  const sampleBody = {
    revision,
    origin: undefined,
    bytes: new Uint8Array(source),
    representation: ArtifactRepresentation.SOURCE,
  }

  it('ignores addresses with library set to false or an empty workerId', () => {
    const falseLibrary = create(ArtifactAddressSchema, {
      ref: revision.ref,
      source: {
        reference: { case: 'library', value: false },
      },
    })
    storeCachedArtifactBody('worker-1', falseLibrary, ArtifactRepresentation.SOURCE, sampleBody)
    expect(peekCachedArtifactBody('worker-1', falseLibrary, ArtifactRepresentation.SOURCE)).toBeUndefined()

    storeCachedArtifactBody('', address, ArtifactRepresentation.SOURCE, sampleBody)
    expect(peekCachedArtifactBody('', address, ArtifactRepresentation.SOURCE)).toBeUndefined()
  })

  it('skips bodies larger than the single-entry cache limit', () => {
    const oversized = {
      ...sampleBody,
      bytes: new Uint8Array(4 * 1024 * 1024 + 1),
    }
    storeCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, oversized)
    expect(peekCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE)).toBeUndefined()
  })

  it('clears cached bodies when the storage account changes', () => {
    setStorageAccountForTests('acct-artifact-data-a')
    storeCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, sampleBody)
    expect(peekCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE)).toBe(sampleBody)

    setStorageAccountForTests('acct-artifact-data-b')
    expect(peekCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE)).toBeUndefined()
  })
})

describe('readArtifactThumbnail', () => {
  const png = Uint8Array.of(0x89, 0x50, 0x4E, 0x47)
  const image = create(ArtifactRevisionSchema, { ...revision, kind: ArtifactKind.IMAGE, sourceSize: 9000n, mediaType: 'image/webp' })
  const thumbnail = (chunk: Uint8Array, totalSize = chunk.length, mediaType = 'image/png', metadata = image, representation = ArtifactRepresentation.THUMBNAIL) =>
    create(GetArtifactResponseSchema, { ...page(chunk, metadata, totalSize, representation), mediaType })
  const signal = () => new AbortController().signal

  it('keeps the media type of the thumbnail, and answers the next read from the cache', async () => {
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(thumbnail(png))
    const body = await readArtifactThumbnail('worker-1', address, signal())
    expect(body.contentMediaType).toBe('image/png')
    expect(body.revision.mediaType).toBe('image/webp')
    expect(await readArtifactThumbnail('worker-1', address, signal())).toBe(body)
    expect(request).toHaveBeenCalledOnce()
    expect(request.mock.calls[0]![1]?.representation).toBe(ArtifactRepresentation.THUMBNAIL)
    // A thumbnail is no original, so it never answers a read of the original.
    expect(peekCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE)).toBeUndefined()

    setStorageAccountForTests('another-account')
    expect(peekCachedArtifactThumbnail('worker-1', address)).toBeUndefined()
    setStorageAccountForTests('test-account-default')
  })

  it('also keeps an original that the Worker returns in place of a thumbnail', async () => {
    const small = create(ArtifactRevisionSchema, { ...image, sourceSize: BigInt(png.length), mediaType: 'image/png' })
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(thumbnail(png, png.length, '', small, ArtifactRepresentation.SOURCE))
    const body = await readArtifactThumbnail('worker-1', address, signal())
    expect(body.contentMediaType).toBe('image/png')
    expect(peekCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE)).toBe(body)
    expect(peekCachedArtifactBody('worker-1', address, ArtifactRepresentation.PREVIEW)).toBe(body)
  })

  it.each([
    ['a thumbnail above the size limit', () => thumbnail(png, MAX_ARTIFACT_THUMBNAIL_BYTES + 1)],
    ['a thumbnail of a kind that has none', () => thumbnail(png, png.length, 'image/png', create(ArtifactRevisionSchema, { ...image, kind: ArtifactKind.MARKDOWN }))],
    ['another representation', () => thumbnail(png, png.length, '', image, ArtifactRepresentation.PREVIEW)],
  ])('refuses %s', async (_, reply) => {
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(reply())
    await expect(readArtifactThumbnail('worker-1', address, signal())).rejects.toThrow('invalid artifact range')
    expect(peekCachedArtifactThumbnail('worker-1', address)).toBeUndefined()
  })

  it('refuses a media type that changes between two chunks', async () => {
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(thumbnail(png.slice(0, 2), 4))
      .mockResolvedValueOnce(thumbnail(png.slice(2), 4, 'image/jpeg'))
    await expect(readArtifactThumbnail('worker-1', address, signal())).rejects.toThrow('changed during transfer')
  })

  it('keeps an open artifact in its cache while a gallery reads many thumbnails', async () => {
    const markdown = create(ArtifactRevisionSchema, { ...revision, kind: ArtifactKind.MARKDOWN, sourceSize: BigInt(png.length) })
    const opened = { revision: markdown, origin: undefined, bytes: png.slice(), representation: ArtifactRepresentation.SOURCE }
    storeCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE, opened)
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, request) => create(GetArtifactResponseSchema, {
      view: { revision: image, source: request.address!.source! },
      totalSize: BigInt(png.length),
      representation: ArtifactRepresentation.THUMBNAIL,
      chunk: png,
      mediaType: 'image/png',
    }))
    // More thumbnails than the cache of the artifacts holds.
    await Promise.all(Array.from({ length: 40 }, (_, index) => readArtifactThumbnail('worker-1', create(ArtifactAddressSchema, {
      ref: revision.ref!,
      source: { reference: { case: 'messageId', value: `gallery-${index}` } },
    }), signal())))
    expect(peekCachedArtifactBody('worker-1', address, ArtifactRepresentation.SOURCE)).toBe(opened)
  })

  it('reads four thumbnails at a time', async () => {
    const replies = Array.from({ length: 6 }, () => deferred<ReturnType<typeof thumbnail>>())
    let index = 0
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(() => replies[index++]!.promise)
    const addresses = replies.map((_, i) => create(ArtifactAddressSchema, {
      ref: revision.ref!,
      source: { reference: { case: 'messageId', value: `message-${i}` } },
    }))
    const reads = addresses.map(current => readArtifactThumbnail('worker-1', current, signal()))
    await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(4))
    replies.forEach((reply, i) => {
      reply.resolve(create(GetArtifactResponseSchema, {
        view: { revision: image, source: addresses[i]!.source! },
        totalSize: BigInt(png.length),
        representation: ArtifactRepresentation.THUMBNAIL,
        chunk: png,
        mediaType: 'image/png',
      }))
    })
    await Promise.all(reads)
    expect(request).toHaveBeenCalledTimes(6)
  })
})

describe('readArtifactTextPreview', () => {
  const read = async (chunk: Uint8Array, totalSize: number) => {
    const metadata = create(ArtifactRevisionSchema, { ...revision, kind: ArtifactKind.MARKDOWN, sourceSize: BigInt(totalSize) })
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(page(chunk, metadata, totalSize))
    const preview = await readArtifactTextPreview('worker-1', address, 2048)
    expect(request).toHaveBeenCalledOnce()
    expect(request.mock.calls[0]![1]).toMatchObject({ offset: 0n, limit: 2048, representation: ArtifactRepresentation.SOURCE })
    return { text: preview.text, complete: preview.complete }
  }
  const encode = (text: string) => new TextEncoder().encode(text)

  it('returns a complete file without a change', async () => {
    const bytes = encode('# Title\nlast line')
    await expect(read(bytes, bytes.length)).resolves.toEqual({ text: '# Title\nlast line', complete: true })
  })

  it('drops the last line of a longer file, also when a character is cut', async () => {
    await expect(read(encode('one\ntwo\nthree é').slice(0, -1), 5000)).resolves.toEqual({ text: 'one\ntwo', complete: false })
  })

  it('keeps one long line without the character that the slice cut', async () => {
    await expect(read(encode('long é').slice(0, -1), 5000)).resolves.toEqual({ text: 'long ', complete: false })
  })

  it('forwards the abort signal and rejects when cancelled', async () => {
    const reason = new Error('cancelled')
    const preAborted = new AbortController()
    preAborted.abort(reason)
    const request = vi.spyOn(workerArtifact, 'getArtifact')
    await expect(readArtifactTextPreview('worker-1', address, 2048, preAborted.signal)).rejects.toBe(reason)
    expect(request).not.toHaveBeenCalled()

    const controller = new AbortController()
    const metadata = create(ArtifactRevisionSchema, { ...revision, kind: ArtifactKind.MARKDOWN, sourceSize: 10n })
    request.mockImplementation(async (_worker, _req, options) => {
      expect(options?.signal).toBe(controller.signal)
      controller.abort(reason)
      return page(encode('# Title'), metadata, 10)
    })
    await expect(readArtifactTextPreview('worker-1', address, 2048, controller.signal)).rejects.toBe(reason)
    expect(request).toHaveBeenCalledOnce()
  })
})
