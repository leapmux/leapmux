import type { JSX } from 'solid-js'
import type { ArtifactCatalogController } from './artifactCatalog'
import { Show } from 'solid-js'
import { artifactActionOutline } from './artifacts.css'
import * as styles from './artifactsLibrary.css'

export function ArtifactCatalogStatus(props: {
  catalog: ArtifactCatalogController
  emptyMessage: string
  hasEntries?: boolean | undefined
}): JSX.Element {
  const isEmpty = () => props.hasEntries === undefined
    ? props.catalog.entries().length === 0
    : !props.hasEntries
  return (
    <>
      <Show when={props.catalog.partialError()}>
        {msg => (
          <div class={styles.libraryPartialNotice} role="status">
            <span>{msg()}</span>
            <button type="button" class={artifactActionOutline} onClick={props.catalog.triggerRefresh}>
              Retry
            </button>
          </div>
        )}
      </Show>

      <Show when={props.catalog.error()}>
        {msg => (
          <div class={styles.libraryEmptyState}>
            <p role="alert">{msg()}</p>
            <button type="button" class={artifactActionOutline} onClick={props.catalog.triggerRefresh}>
              Retry
            </button>
          </div>
        )}
      </Show>

      <Show when={!props.catalog.error() && props.catalog.loading() && isEmpty()}>
        <p class={styles.libraryEmptyState} role="status">Loading artifacts…</p>
      </Show>

      <Show when={!props.catalog.error() && !props.catalog.loading() && isEmpty()}>
        <p class={styles.libraryEmptyState}>
          {props.catalog.selectedWorkerOffline()
            ? 'The selected Worker is offline.'
            : props.emptyMessage}
        </p>
      </Show>
    </>
  )
}

export function ArtifactCatalogLoadMoreFooter(props: {
  catalog: ArtifactCatalogController
}): JSX.Element {
  return (
    <Show when={props.catalog.hasMore() || props.catalog.loadMoreError()}>
      <div class={styles.libraryFooter}>
        <Show when={props.catalog.loadMoreError()}>
          {msg => <p role="alert">{msg()}</p>}
        </Show>
        <button
          type="button"
          class={artifactActionOutline}
          disabled={props.catalog.loading() || props.catalog.loadingMore()}
          onClick={() => void props.catalog.loadMore()}
        >
          {props.catalog.loadingMore()
            ? 'Loading…'
            : props.catalog.loadMoreError()
              ? 'Retry'
              : 'Load more'}
        </button>
      </div>
    </Show>
  )
}
