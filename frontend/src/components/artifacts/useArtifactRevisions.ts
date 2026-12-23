import type { Accessor } from 'solid-js'
import type { ArtifactAddress, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import { equals } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactRevisionViewSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ChannelError } from '~/lib/channelError'
import { onArtifactHistoryChange } from './artifactHistory'

export interface UseArtifactRevisionsOptions {
  workerId: Accessor<string>
  address: Accessor<ArtifactAddress>
  /** True while the owning view is visible and ready to fetch/subscribe to history. */
  active: Accessor<boolean>
}

export interface ArtifactRevisionsState {
  versions: Accessor<readonly ArtifactRevisionView[]>
  earlier: Accessor<bigint>
  loading: Accessor<boolean>
  failed: Accessor<boolean>
  loadMore: () => void
  retry: () => void
}

/**
 * Fetches and paginates revision history for an artifact family via
 * `listArtifactRevisions`, subscribes to `onArtifactHistoryChange`, aborts
 * in-flight requests when hidden or unmounted, and preserves cached revisions
 * across tab visibility toggles while resetting when the artifact family or
 * authorization source changes.
 */
export function useArtifactRevisions(opts: UseArtifactRevisionsOptions): ArtifactRevisionsState {
  const [versions, setVersions] = createSignal<ArtifactRevisionView[]>([])
  const [earlier, setEarlier] = createSignal(0n)
  const [failed, setFailed] = createSignal(false)
  const [loading, setLoading] = createSignal(false)
  let current: AbortController | undefined
  let refreshPending = false

  async function load(before: bigint, append: boolean) {
    if (current || !opts.active())
      return
    const worker = opts.workerId()
    const selected = opts.address()
    const artifactId = selected.ref?.artifactId
    if (!artifactId)
      return
    // Family history stays accessible when the selected revision disappears.
    const address = {
      source: selected.source,
      ref: { artifactId },
    }
    const controller = new AbortController()
    current = controller
    setLoading(true)
    setFailed(false)
    const previous = versions()
    const oldest = previous.at(-1)?.revision?.ordinal
    const prior = new Map(previous.map(item => [item.revision?.ref?.revisionId, item]))
    const collected = append
      ? prior
      : new Map<string, ArtifactRevisionView>()
    let cursor = before
    try {
      for (;;) {
        // Refresh the loaded range in larger pages without expanding a short history.
        const limit = append || !oldest
          ? 25
          : cursor > oldest
            ? Math.min(100, Number(cursor - oldest))
            : Math.min(100, Math.max(25, previous.length))
        const result = await workerArtifact.listArtifactRevisions(worker, {
          address,
          beforeOrdinal: cursor,
          limit,
        }, { signal: controller.signal })
        if (controller.signal.aborted)
          return
        for (const item of result.revisions) {
          const id = item.revision?.ref?.revisionId
          if (!id)
            continue
          const old = prior.get(id)
          // Solid keeps the focused menu item mounted when its view is unchanged.
          collected.set(id, old && equals(ArtifactRevisionViewSchema, old, item)
            ? old
            : item)
        }
        const next = result.revisions.length ? result.nextBeforeOrdinal : 0n
        if (cursor > 0n && next >= cursor)
          throw new Error('The revision cursor did not advance.')
        cursor = next
        if (append || !oldest || cursor <= oldest)
          break
      }
      batch(() => {
        setVersions([
          ...collected.values(),
        ])
        setEarlier(cursor)
      })
    }
    catch (error) {
      if (controller.signal.aborted)
        return
      batch(() => {
        if (error instanceof ChannelError && error.source === 'rpc' && (error.code === Code.PermissionDenied || error.code === Code.NotFound)) {
          setVersions([])
          setEarlier(0n)
        }
        setFailed(true)
      })
    }
    finally {
      if (current === controller) {
        current = undefined
        setLoading(false)
        if (refreshPending) {
          refreshPending = false
          void load(0n, false)
        }
      }
    }
  }

  function refresh() {
    if (current)
      refreshPending = true
    else
      void load(0n, false)
  }

  function loadMore() {
    const cursor = earlier()
    if (cursor > 0n)
      void load(cursor, true)
  }

  const sourceKey = createMemo(() => {
    const source = opts.address().source?.reference
    if (!source?.case)
      return ''
    return `${source.case}:${String(source.value)}`
  })
  const familyKey = createMemo(() => {
    const id = opts.address().ref?.artifactId
    return id
      ? `${opts.workerId()}\0${id}\0${sourceKey()}`
      : ''
  })
  const revisionId = createMemo(() => opts.address().ref?.revisionId ?? '')

  // Reset cached history only when the artifact family or authorization source
  // changes, never when a tab simply hides (so Compare mode survives tab switches).
  createEffect(() => {
    familyKey()
    setVersions([])
    setEarlier(0n)
    setFailed(false)
  })

  createEffect(() => {
    const active = opts.active()
    const key = familyKey()
    if (!active || !key)
      return
    const workerId = opts.workerId()
    const id = untrack(() => opts.address().ref?.artifactId)
    if (!id)
      return
    const unsubscribe = onArtifactHistoryChange(workerId, id, refresh)
    void untrack(() => load(0n, false))
    onCleanup(() => {
      unsubscribe()
      current?.abort()
      current = undefined
      setLoading(false)
      refreshPending = false
    })
  })

  // Reload when revisionId changes after a failed load or to a revision not yet
  // in the loaded list, while keeping healthy same-artifact switches cache-warm.
  createEffect(() => {
    const revId = revisionId()
    const active = opts.active()
    const key = familyKey()
    if (!active || !key || !revId)
      return
    const loaded = untrack(versions)
    const alreadyKnown = !untrack(failed) && loaded.some(item => item.revision?.ref?.revisionId === revId)
    if (!alreadyKnown && !current)
      void untrack(() => load(0n, false))
  })

  return {
    versions,
    earlier,
    loading,
    failed,
    loadMore,
    retry: refresh,
  }
}
