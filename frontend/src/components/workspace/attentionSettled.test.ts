import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { ATTENTION_WAIT_MS, createAttentionSettled } from './attentionSettled'

const worker = (id: string, online = true): Worker => create(WorkerSchema, { id, online })
let dispose: () => void

function open(first: Worker[], loaded = true) {
  return createRoot((end) => {
    dispose = end
    const [workers, setWorkers] = createSignal(first)
    const [workersLoaded, setWorkersLoaded] = createSignal(loaded)
    const [states, setStates] = createSignal<string[]>([])
    const [memoryLoaded, setMemoryLoaded] = createSignal(false)
    return { settled: createAttentionSettled({ workers, workersLoaded, hasState: id => states().includes(id), memoryLoaded }), setWorkers, setWorkersLoaded, setStates, setMemoryLoaded }
  })
}

beforeEach(() => vi.useFakeTimers())
afterEach(() => {
  dispose()
  vi.useRealTimers()
})

describe('createAttentionSettled', () => {
  it('waits for the state of each online Worker, and for the memory', () => {
    const { settled, setStates, setMemoryLoaded } = open([worker('a'), worker('b'), worker('off', false)])
    expect(settled()).toBe(false)
    setStates(['a'])
    setMemoryLoaded(true)
    expect(settled()).toBe(false)
    setStates(['a', 'b'])
    expect(settled()).toBe(true)
    setMemoryLoaded(false)
    expect(settled()).toBe(false)
  })

  it('waits at most 2 seconds, from the first online Worker on', () => {
    const { settled, setWorkersLoaded, setWorkers } = open([worker('a')], false)
    vi.advanceTimersByTime(10 * ATTENTION_WAIT_MS)
    expect(settled(), 'the list of the Workers did not load').toBe(false)
    setWorkersLoaded(true)
    vi.advanceTimersByTime(ATTENTION_WAIT_MS / 2)
    // Another Worker starts no second wait.
    setWorkers([worker('a'), worker('b')])
    vi.advanceTimersByTime(ATTENTION_WAIT_MS / 2 - 1)
    expect(settled()).toBe(false)
    vi.advanceTimersByTime(1)
    expect(settled()).toBe(true)
  })

  it('does not wait without an online Worker', () => {
    const { settled } = open([worker('off', false)])
    expect(settled()).toBe(true)
  })
})
