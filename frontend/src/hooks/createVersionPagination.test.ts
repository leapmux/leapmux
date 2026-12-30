import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { createVersionPagination, VERSION_PAGE_SIZE } from '~/hooks/createVersionPagination'
import { deferred } from '~/test-support/async'

interface StubVersion {
  number: number
  label: string
}

describe('createVersionPagination', () => {
  it('merges initial and fetched pages deduplicated and sorted descending by number', async () => {
    await createRoot(async (dispose) => {
      try {
        const [initial] = createSignal<StubVersion[]>([
          { number: 5, label: 'v5' },
          { number: 1, label: 'v1' },
        ])
        const fetchPage = vi.fn(async () => [
          { number: 4, label: 'v4' },
          { number: 3, label: 'v3' },
          { number: 1, label: 'v1-extra' },
        ])
        const pagination = createVersionPagination({
          initialVersions: initial,
          fetchPage,
          formatError: err => String(err),
        })

        expect(pagination.allVersions().map(v => v.number)).toEqual([5, 1])
        await pagination.loadMore(5)
        expect(fetchPage).toHaveBeenCalledWith(5, VERSION_PAGE_SIZE, expect.any(AbortSignal))
        expect(pagination.allVersions().map(v => [v.number, v.label])).toEqual([
          [5, 'v5'],
          [4, 'v4'],
          [3, 'v3'],
          [1, 'v1-extra'],
        ])
        expect(pagination.loadingMore()).toBe(false)
        expect(pagination.loadMoreError()).toBeUndefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('aborts in-flight page load on reset and ignores late resolution or rejection', async () => {
    await createRoot(async (dispose) => {
      try {
        const pending = deferred<StubVersion[]>()
        let seenSignal: AbortSignal | undefined
        const pagination = createVersionPagination<StubVersion>({
          initialVersions: () => [{ number: 10, label: 'v10' }],
          fetchPage: (_before, _size, signal) => {
            seenSignal = signal
            return pending.promise
          },
          formatError: err => `err:${String(err)}`,
        })

        const req = pagination.loadMore(10)
        expect(pagination.loadingMore()).toBe(true)
        pagination.reset()
        expect(seenSignal?.aborted).toBe(true)
        expect(pagination.loadingMore()).toBe(false)

        pending.resolve([{ number: 9, label: 'late' }])
        await req
        expect(pagination.allVersions().map(v => v.number)).toEqual([10])
        expect(pagination.loadMoreError()).toBeUndefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('records formatted error on failure and clears it on next loadMore or reset', async () => {
    await createRoot(async (dispose) => {
      try {
        let shouldFail = true
        const pagination = createVersionPagination<StubVersion>({
          initialVersions: () => [{ number: 4, label: 'v4' }],
          fetchPage: async () => {
            if (shouldFail)
              throw new Error('offline')
            return [{ number: 3, label: 'v3' }]
          },
          formatError: err => `failed: ${(err as Error).message}`,
        })

        await pagination.loadMore(4)
        expect(pagination.loadMoreError()).toBe('failed: offline')
        expect(pagination.loadingMore()).toBe(false)

        shouldFail = false
        await pagination.loadMore(4)
        expect(pagination.loadMoreError()).toBeUndefined()
        expect(pagination.allVersions().map(v => v.number)).toEqual([4, 3])
      }
      finally {
        dispose()
      }
    })
  })

  it('aborts in-flight load when reactive owner disposes', async () => {
    const pending = deferred<StubVersion[]>()
    let seenSignal: AbortSignal | undefined
    let req!: Promise<void>
    let pagination!: ReturnType<typeof createVersionPagination<StubVersion>>

    const dispose = createRoot((end) => {
      pagination = createVersionPagination<StubVersion>({
        initialVersions: () => [{ number: 3, label: 'v3' }],
        fetchPage: (_before, _size, signal) => {
          seenSignal = signal
          return pending.promise
        },
        formatError: err => String(err),
      })
      req = pagination.loadMore(3)
      return end
    })

    expect(seenSignal?.aborted).toBe(false)
    dispose()
    expect(seenSignal?.aborted).toBe(true)
    pending.reject(new Error('late error'))
    await req
    expect(pagination.loadMoreError()).toBeUndefined()
  })
})
