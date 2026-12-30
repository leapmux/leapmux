import type { Accessor } from 'solid-js'
import { createMemo, createSignal, getOwner, onCleanup } from 'solid-js'

export const VERSION_PAGE_SIZE = 20

export interface VersionPaginationOptions<T extends { number: number }> {
  initialVersions: Accessor<readonly T[]>
  fetchPage: (beforeVersion: number, pageSize: number, signal: AbortSignal) => Promise<readonly T[]>
  formatError: (err: unknown) => string
  pageSize?: number | undefined
}

export interface VersionPagination<T extends { number: number }> {
  allVersions: Accessor<T[]>
  loadingMore: Accessor<boolean>
  loadMoreError: Accessor<string | undefined>
  loadMore: (beforeVersion: number) => Promise<void>
  reset: () => void
}

/**
 * Merges initial earlier versions with lazily fetched intermediate pages, sorted descending by
 * version number, with AbortController cancellation on reset or reactive-owner disposal.
 */
export function createVersionPagination<T extends { number: number }>(
  options: VersionPaginationOptions<T>,
): VersionPagination<T> {
  const pageSize = options.pageSize ?? VERSION_PAGE_SIZE
  const [extraVersions, setExtraVersions] = createSignal<T[]>([])
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [loadMoreError, setLoadMoreError] = createSignal<string>()
  let isClosed = false
  let loadMoreAbort: AbortController | undefined

  const cancelLoadMore = () => {
    loadMoreAbort?.abort()
    loadMoreAbort = undefined
    setLoadingMore(false)
  }

  if (getOwner()) {
    onCleanup(() => {
      isClosed = true
      cancelLoadMore()
    })
  }

  const allVersions = createMemo(() => {
    const byNumber = new Map<number, T>()
    for (const v of options.initialVersions())
      byNumber.set(v.number, v)
    for (const v of extraVersions())
      byNumber.set(v.number, v)
    return [...byNumber.values()].sort((a, b) => b.number - a.number)
  })

  const reset = () => {
    cancelLoadMore()
    setExtraVersions([])
    setLoadMoreError(undefined)
  }

  const loadMore = async (beforeVersion: number) => {
    if (loadingMore() || isClosed)
      return
    cancelLoadMore()
    const controller = new AbortController()
    loadMoreAbort = controller
    setLoadingMore(true)
    setLoadMoreError(undefined)
    try {
      const versions = await options.fetchPage(beforeVersion, pageSize, controller.signal)
      if (controller.signal.aborted || isClosed)
        return
      setExtraVersions(prev => [...prev, ...versions])
    }
    catch (err) {
      if (controller.signal.aborted || isClosed)
        return
      setLoadMoreError(options.formatError(err))
    }
    finally {
      if (loadMoreAbort === controller) {
        loadMoreAbort = undefined
        setLoadingMore(false)
      }
    }
  }

  return { allVersions, loadingMore, loadMoreError, loadMore, reset }
}
