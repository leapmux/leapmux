import type { Component } from 'solid-js'
import type { ScratchFolderRef } from './scratchFolders'
import { createSignal, createUniqueId, For, Show } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { PathTail } from '~/components/common/PathTail'
import { Spinner } from '~/components/common/Spinner'
import * as styles from './DeleteWorkspaceDialog.css'
import { scratchFolderKey } from './scratchFolders'

/** The deletion that the user confirmed. */
export interface WorkspaceDeletion {
  /** The scratch folders that the user chose. LeapMux deletes no other one. */
  scratchFolders: readonly ScratchFolderRef[]
}

interface DeleteWorkspaceDialogProps {
  /** The folders that the dialog offers. A folder on an offline Worker is not one of them. */
  scratchFolders: readonly ScratchFolderRef[]
  /** The tabs of an archived workspace still load, so a folder can still appear. */
  checking: boolean
  workerName: (workerId: string) => string
  onAnswer: (deletion: WorkspaceDeletion | undefined) => void
}

export const DeleteWorkspaceDialog: Component<DeleteWorkspaceDialogProps> = (props) => {
  const [chosen, setChosen] = createSignal<ReadonlySet<string>>(new Set())
  const choose = (folder: ScratchFolderRef, on: boolean) => setChosen((previous) => {
    const next = new Set(previous)
    if (on)
      next.add(scratchFolderKey(folder))
    else
      next.delete(scratchFolderKey(folder))
    return next
  })
  const sharesWorker = (folder: ScratchFolderRef) => props.scratchFolders.filter(other => other.workerId === folder.workerId).length > 1
  return (
    <ConfirmDialog
      title="Delete Workspace"
      confirmLabel="Delete"
      danger
      onConfirm={() => props.onAnswer({ scratchFolders: props.scratchFolders.filter(folder => chosen().has(scratchFolderKey(folder))) })}
      onCancel={() => props.onAnswer(undefined)}
    >
      <p>This closes every tab of the workspace, and running work stops. Worktrees stay on disk.</p>
      <For each={props.scratchFolders}>
        {(folder) => {
          const adviceId = createUniqueId()
          return (
            <label class={styles.option} data-testid="delete-scratch-folder">
              <input
                type="checkbox"
                checked={chosen().has(scratchFolderKey(folder))}
                aria-describedby={adviceId}
                onChange={e => choose(folder, e.currentTarget.checked)}
              />
              <span>
                Also delete the scratch folder on
                {' '}
                <strong>{props.workerName(folder.workerId)}</strong>
              </span>
              <Show when={sharesWorker(folder)}>
                <PathTail path={folder.path} class={styles.path} mutedPrefix strongName tooltip />
              </Show>
              <span id={adviceId} class={styles.advice}>This deletes every file in the folder. You cannot undo it.</span>
            </label>
          )
        }}
      </For>
      <Show when={props.checking}>
        <p class={styles.checking} role="status">
          <Spinner size="xs" />
          Looking for scratch folders…
        </p>
      </Show>
    </ConfirmDialog>
  )
}
