import type { Accessor, Component } from 'solid-js'
import type { ArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import { createEffect, Show } from 'solid-js'
import { Spinner } from '~/components/common/Spinner'
import * as styles from './workspaceList.css'

/** Loads the archive when the user opens its section, and shows the progress above the rows. */
export const ArchiveStatus: Component<{
  archive: Pick<ArchivedWorkspacesStore, 'load' | 'loading' | 'error'>
  visible: Accessor<boolean>
}> = (props) => {
  createEffect(() => {
    if (props.visible() && props.archive.error() === undefined)
      void props.archive.load()
  })
  return (
    <>
      <Show when={props.archive.loading()}>
        <div class={styles.archiveStatus} role="status">
          <Spinner size="xs" />
          Loading archived workspaces…
        </div>
      </Show>
      <Show when={props.archive.error()}>
        {message => (
          <div class={styles.archiveStatus} role="alert">
            <span>{message()}</span>
            <button type="button" class={`outline ${styles.groupButton}`} onClick={() => void props.archive.load()}>Retry</button>
          </div>
        )}
      </Show>
    </>
  )
}
