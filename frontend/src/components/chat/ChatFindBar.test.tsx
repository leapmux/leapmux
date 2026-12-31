import type { SearchStreamHandle } from '~/api/workerSearch'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import {
  SearchMatchLocationsBatchSchema,
  SearchMatchLocationSchema,
  SearchStreamEndSchema,
  SearchStreamEventSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { ChatFindBar } from './ChatFindBar'

function makeLocationStream(seqs: bigint[]): SearchStreamHandle {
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
        case: 'locations',
        value: create(SearchMatchLocationsBatchSchema, {
          locations: seqs.map(seq => create(SearchMatchLocationSchema, {
            agentId: 'ag-1',
            seq,
            messageId: `m-${seq}`,
            partId: 'p0',
            partField: 'reply',
            matchCount: 1,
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

describe('ChatFindBar', () => {
  it('streams MATCH_LOCATIONS, merges live tail, steps matches, and hands off to Search Everywhere', async () => {
    const onNavigate = vi.fn()
    const onEverywhere = vi.fn()
    const onClose = vi.fn()
    const streamFn = async () => makeLocationStream([5n, 12n])

    const { getByTestId } = render(() => (
      <ChatFindBar
        workerId="w1"
        agentId="ag-1"
        initialQuery="retry"
        liveMessages={() => [{ seq: 20n, id: 'm-20', text: 'live retry tail', partField: 'tool_call' }]}
        streamFn={streamFn}
        onNavigateMatch={onNavigate}
        onSearchEverywhere={onEverywhere}
        onClose={onClose}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('chat-find-count').textContent).toBe('1 / 3')
    })

    fireEvent.click(getByTestId('chat-find-next'))
    expect(getByTestId('chat-find-count').textContent).toBe('2 / 3')
    expect(onNavigate).toHaveBeenLastCalledWith(
      expect.objectContaining({ seq: 12n }),
      'retry',
      expect.any(Object),
    )

    fireEvent.click(getByTestId('chat-find-next'))
    expect(getByTestId('chat-find-count').textContent).toBe('3 / 3')
    expect(onNavigate).toHaveBeenLastCalledWith(
      expect.objectContaining({ seq: 20n, partField: 'tool_call' }),
      'retry',
      expect.any(Object),
    )

    fireEvent.click(getByTestId('chat-find-search-everywhere'))
    expect(onEverywhere).toHaveBeenCalledWith('retry')

    fireEvent.keyDown(getByTestId('chat-find-input'), { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('defers search during IME composition and searches once composition ends', async () => {
    const streamFn = vi.fn(async () => makeLocationStream([3n]))
    const { getByTestId } = render(() => (
      <ChatFindBar
        workerId="w1"
        agentId="ag-1"
        liveMessages={() => []}
        streamFn={streamFn}
        onNavigateMatch={() => {}}
        onSearchEverywhere={() => {}}
        onClose={() => {}}
      />
    ))

    const input = getByTestId('chat-find-input')
    fireEvent.compositionStart(input)
    fireEvent.input(input, { target: { value: '연' } })
    await Promise.resolve()
    expect(streamFn).not.toHaveBeenCalled()
    expect(getByTestId('chat-find-count').textContent).toBe('')

    fireEvent.compositionEnd(input, { target: { value: '연결' } })
    await waitFor(() => {
      expect(streamFn).toHaveBeenCalledTimes(1)
      expect(getByTestId('chat-find-count').textContent).toBe('1 / 1')
    })
  })
})
