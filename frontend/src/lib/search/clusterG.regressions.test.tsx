// @vitest-environment jsdom
import type { SearchStreamHandle } from '~/api/workerSearch'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import { isValidUtf8TextArtifact } from '~/components/artifacts/ArtifactDocument'
import { ChatFindBar } from '~/components/chat/ChatFindBar'
import { FileFindBar } from '~/components/fileviewer/FileFindBar'
import { searchTerminalBuffer } from '~/components/terminal/terminalSearch'
import {
  CodeHitTargetSchema,
  SearchDomain,
  SearchHitsBatchSchema,
  SearchHitSchema,
  SearchMatchLocationsBatchSchema,
  SearchMatchLocationSchema,
  SearchSourceLocatorSchema,
  SearchStreamEndSchema,
  SearchStreamEventSchema,
} from '~/generated/proto/leapmux/v1/search_pb'

function makeStream(events: SearchStreamEvent[]): SearchStreamHandle {
  let msgCb: ((e: SearchStreamEvent) => void) | null = null
  let endCb: (() => void) | null = null
  const buffered = bufferStreamHandle<SearchStreamEvent>({
    onMessage: (cb) => { msgCb = cb },
    onEnd: (cb) => { endCb = cb },
    onError: () => {},
  })
  queueMicrotask(() => {
    for (const ev of events) msgCb?.(ev)
    endCb?.()
  })
  return {
    onEvent: buffered.onEvent,
    onEnd: buffered.onEnd,
    onError: buffered.onError,
    cancel: () => {},
  }
}

describe('Cluster G deep-review regressions', () => {
  it('rejects NUL-free valid UTF-8 with <85% printable ratio (SCAN-42)', () => {
    // 50% ASCII control bytes (0x01) — valid UTF-8, NUL-free, but not printable text.
    const bytes = new Uint8Array(100)
    for (let i = 0; i < 100; i++)
      bytes[i] = i % 2 === 0 ? 0x01 : 0x41
    expect(isValidUtf8TextArtifact(bytes)).toBe(false)

    const validText = new TextEncoder().encode('Hello 한글 world\nline 2\tindented')
    expect(isValidUtf8TextArtifact(validText)).toBe(true)
  })

  it('converts UTF-16 offsets into xterm cell columns and widths for wide CJK chars (TRAPS-7)', () => {
    // Line content: "한글 ok"
    // Cells: col 0="한" (w=2), col 1="" (w=0), col 2="글" (w=2), col 3="" (w=0),
    //        col 4=" " (w=1), col 5="o" (w=1), col 6="k" (w=1)
    const cells = [
      { getChars: () => '한', getWidth: () => 2 },
      { getChars: () => '', getWidth: () => 0 },
      { getChars: () => '글', getWidth: () => 2 },
      { getChars: () => '', getWidth: () => 0 },
      { getChars: () => ' ', getWidth: () => 1 },
      { getChars: () => 'o', getWidth: () => 1 },
      { getChars: () => 'k', getWidth: () => 1 },
    ]
    const fakeTerm = {
      buffer: {
        active: {
          length: 1,
          getLine: () => ({
            length: cells.length,
            translateToString: () => '한글 ok',
            getCell: (col: number) => cells[col],
          }),
        },
      },
    }
    const okMatches = searchTerminalBuffer(fakeTerm as never, 'ok')
    expect(okMatches).toEqual([{ line: 0, col: 5, length: 2 }])

    const cjkMatches = searchTerminalBuffer(fakeTerm as never, '한글')
    expect(cjkMatches).toEqual([{ line: 0, col: 0, length: 4 }])
  })

  it('preserves multi-part matches on same seq and passes includeArchived/includeClosed (SCAN-38, RIPPLE-9)', async () => {
    let seenReq: unknown = null
    const navigated: { seq: bigint, partId: string }[] = []
    const streamFn = vi.fn(async (_wid: string, req: unknown) => {
      seenReq = req
      return makeStream([
        create(SearchStreamEventSchema, {
          event: {
            case: 'locations',
            value: create(SearchMatchLocationsBatchSchema, {
              locations: [
                create(SearchMatchLocationSchema, { seq: 5n, messageId: 'm5', partId: 'p-early', partField: 'reply', matchCount: 1 }),
                create(SearchMatchLocationSchema, { seq: 10n, messageId: 'm10', partId: 'p-reply', partField: 'reply', matchCount: 1 }),
                create(SearchMatchLocationSchema, { seq: 10n, messageId: 'm10', partId: 'p-tool', partField: 'tool_output', matchCount: 1 }),
              ],
            }),
          },
        }),
        create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
      ])
    })

    const { getByTestId } = render(() => (
      <ChatFindBar
        workerId="w1"
        agentId="ag-1"
        initialQuery="needle"
        liveMessages={() => [{ seq: 10n, id: 'm10', text: 'needle in tail' }]}
        streamFn={streamFn as never}
        onNavigateMatch={(m) => { navigated.push({ seq: m.seq, partId: m.partId }) }}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('chat-find-count').textContent).toBe('1 / 3')
    })
    expect((seenReq as { includeArchived?: boolean, includeClosed?: boolean })?.includeArchived).toBe(true)
    expect((seenReq as { includeClosed?: boolean })?.includeClosed).toBe(true)
    // Arriving earlier seq=5 must become active match 1/3 and trigger navigation to seq=5.
    expect(navigated.at(-1)?.seq).toBe(5n)
  })

  it('passes single file path as roots without glob and rejects other paths (SCAN-40, ALTITUDE-11)', async () => {
    let seenReq: unknown = null
    const targetPath = '/repo/routes/[id].tsx'
    const streamCodeFn = vi.fn(async (_wid: string, req: unknown) => {
      seenReq = req
      return makeStream([
        create(SearchStreamEventSchema, {
          event: {
            case: 'hits',
            value: create(SearchHitsBatchSchema, {
              hits: [
                create(SearchHitSchema, {
                  domain: SearchDomain.CODE,
                  hitId: 'other',
                  locator: create(SearchSourceLocatorSchema, { line: 9, startByte: 100n, endByte: 106n }),
                  target: { case: 'code', value: create(CodeHitTargetSchema, { absPath: '/repo/routes/nested/[id].tsx' }) },
                }),
                create(SearchHitSchema, {
                  domain: SearchDomain.CODE,
                  hitId: 'exact',
                  locator: create(SearchSourceLocatorSchema, { line: 42, startByte: 200n, endByte: 206n }),
                  target: { case: 'code', value: create(CodeHitTargetSchema, { absPath: targetPath }) },
                }),
              ],
            }),
          },
        }),
        create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
      ])
    })

    const { getByTestId } = render(() => (
      <FileFindBar
        ownerId="test-file-find"
        workerId="w1"
        filePath={targetPath}
        lines={[]}
        isTruncated
        containerEl={() => undefined}
        initialQuery="needle"
        streamCodeFn={streamCodeFn as never}
        onNavigateMatch={() => {}}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 1')
    })
    expect((seenReq as { roots?: string[] })?.roots).toEqual([targetPath])
    expect((seenReq as { glob?: string[] })?.glob ?? []).toEqual([])
  })

  it('jumps activeIndex when initialTargetLine changes for the same query (SCAN-41)', async () => {
    const [targetLine, setTargetLine] = createSignal<number | undefined>(1)
    const navigated: number[] = []
    const { getByTestId } = render(() => (
      <FileFindBar
        ownerId="test-file-find-same-query"
        workerId="w1"
        filePath="/repo/a.ts"
        lines={[
          { num: 1, text: 'needle one' },
          { num: 2, text: 'other' },
          { num: 3, text: 'needle two' },
        ]}
        isTruncated={false}
        containerEl={() => undefined}
        initialQuery="needle"
        initialTargetLine={targetLine()}
        onNavigateMatch={(m) => { navigated.push(m.line) }}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 2')
    })
    setTargetLine(3)
    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('2 / 2')
    })
    expect(navigated.at(-1)).toBe(3)
  })
})
