import type { SearchStreamHandle } from '~/api/workerSearch'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import {
  CodeHitTargetSchema,
  SearchDomain,
  SearchHitsBatchSchema,
  SearchHitSchema,
  SearchSourceLocatorSchema,
  SearchStreamEndSchema,
  SearchStreamEventSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { FileFindBar } from './FileFindBar'

function makeCodeStream(hits: { line: number, startByte: bigint, endByte: bigint }[]): SearchStreamHandle {
  let msgCb: ((e: SearchStreamEvent) => void) | null = null
  let endCb: (() => void) | null = null
  const buffered = bufferStreamHandle<SearchStreamEvent>({
    onMessage: (cb) => { msgCb = cb },
    onEnd: (cb) => { endCb = cb },
    onError: () => {},
  })
  queueMicrotask(() => {
    msgCb?.(create(SearchStreamEventSchema, {
      event: {
        case: 'hits',
        value: create(SearchHitsBatchSchema, {
          hits: hits.map((h, i) => create(SearchHitSchema, {
            domain: SearchDomain.CODE,
            hitId: `code:${i}`,
            workerId: 'w1',
            locator: create(SearchSourceLocatorSchema, {
              line: h.line,
              startByte: h.startByte,
              endByte: h.endByte,
            }),
            target: {
              case: 'code',
              value: create(CodeHitTargetSchema, { absPath: '/repo/big.log', relPath: 'big.log' }),
            },
          })),
        }),
      },
    }))
    msgCb?.(create(SearchStreamEventSchema, {
      event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) },
    }))
    endCb?.()
  })
  return {
    onEvent: buffered.onEvent,
    onEnd: buffered.onEnd,
    onError: buffered.onError,
    cancel: () => {},
  }
}

describe('FileFindBar', () => {
  it('scans loaded lines at 0 ms for non-truncated files and steps through matches', async () => {
    const onNavigate = vi.fn()
    const { getByTestId } = render(() => (
      <FileFindBar
        ownerId="file-1"
        workerId="w1"
        filePath="/repo/app.ts"
        isTruncated={false}
        containerEl={() => undefined}
        initialQuery="retry"
        lines={[
          { num: 1, text: 'const retry = 1' },
          { num: 2, text: 'const other = 2' },
          { num: 3, text: 'return retry + 1' },
        ]}
        onNavigateMatch={onNavigate}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 2')
    })
    expect(onNavigate).toHaveBeenCalledWith(expect.objectContaining({ line: 1 }), 'retry', expect.any(Object))

    fireEvent.click(getByTestId('file-find-next'))
    expect(getByTestId('file-find-count').textContent).toBe('2 / 2')
    expect(onNavigate).toHaveBeenLastCalledWith(expect.objectContaining({ line: 3 }), 'retry', expect.any(Object))
  })

  it('falls back to SearchCode streaming for truncated files >1 MiB and emits byte offsets', async () => {
    const onNavigate = vi.fn()
    const streamCodeFn = async () => makeCodeStream([{ line: 40000, startByte: 1_500_000n, endByte: 1_500_006n }])
    const { getByTestId } = render(() => (
      <FileFindBar
        ownerId="file-2"
        workerId="w1"
        filePath="/repo/big.log"
        isTruncated={true}
        containerEl={() => undefined}
        initialQuery="needle"
        lines={[]}
        streamCodeFn={streamCodeFn}
        onNavigateMatch={onNavigate}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 1')
    })
    expect(onNavigate).toHaveBeenCalledWith(
      { line: 40000, byteOffset: 1_500_000, matchEndByteOffset: 1_500_006 },
      'needle',
      expect.any(Object),
    )
  })

  it('honors case, whole-word, and regex toggles and handles invalid regex safely', async () => {
    const { getByTestId } = render(() => (
      <FileFindBar
        ownerId="file-3"
        workerId="w1"
        filePath="/repo/tokens.ts"
        isTruncated={false}
        containerEl={() => undefined}
        initialQuery="Retry"
        lines={[
          { num: 1, text: 'Retry once' },
          { num: 2, text: 'retryDelay twice' },
          { num: 3, text: 'retry thrice' },
        ]}
        onNavigateMatch={() => {}}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 3')
    })

    // Case-sensitive narrows to exact "Retry".
    fireEvent.click(getByTestId('file-find-case'))
    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 1')
    })

    // Disable case-sensitive and enable whole-word to exclude "retryDelay".
    fireEvent.click(getByTestId('file-find-case'))
    fireEvent.click(getByTestId('file-find-word'))
    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 2')
    })

    // Invalid regex produces zero matches without throwing.
    fireEvent.click(getByTestId('file-find-word'))
    fireEvent.click(getByTestId('file-find-regex'))
    fireEvent.input(getByTestId('file-find-input'), { target: { value: '[unclosed' } })
    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('0 / 0')
    })
  })
})
