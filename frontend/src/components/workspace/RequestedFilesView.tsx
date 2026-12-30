import type { Component } from 'solid-js'
import type { RequestedFile } from './requestedFiles'
import { createMemo, createUniqueId, For, Show } from 'solid-js'
import { fileEditDrawsDiff } from '~/components/chat/model/fileEditDiff'
import { fileEditCopyFinal, FileEditDiffBody, fileEditLineCounts } from '~/components/chat/results/fileEditDiff'
import { textLabel } from '~/components/common/textParts.css'
import { DiffStatsBadge } from '~/components/tree/gitStatusUtils'
import * as styles from './PromptReviewDialog.css'

const OPERATIONS: Record<RequestedFile['operation'], string> = {
  edit: 'Edit',
  write: 'Write',
  add: 'New file',
  delete: 'Delete',
  move: 'Move',
  unknown: 'File',
}

/** Whether the lines of a file do not show yet, because a worker still compares its two texts. */
export function isPending({ difference, raw }: RequestedFile): boolean {
  return raw === undefined && difference !== undefined && !fileEditCopyFinal(difference)
}

/** How many lines the call adds and removes in its one file. Nothing for several files, whose number the text says. */
export const RequestedSize: Component<{ files: readonly RequestedFile[] }> = (props) => {
  const counts = createMemo(() => {
    const [file] = props.files
    // The difference of a change that applies to several places shows only one of them.
    return props.files.length === 1 && file?.difference && !file.isEverywhere
      ? { ...fileEditLineCounts(file.difference), untracked: 0 }
      : undefined
  })
  return (
    <Show when={counts()}>
      {stats => (
        <>
          {' '}
          <DiffStatsBadge stats={stats()} class={styles.size} />
        </>
      )}
    </Show>
  )
}

/** Every file that a call asks to change, each one with its whole change. */
export const RequestedFilesView: Component<{ files: readonly RequestedFile[] }> = props => (
  <For each={props.files}>
    {(file) => {
      const labelId = createUniqueId()
      const difference = () => file.raw === undefined && file.difference && fileEditDrawsDiff(file.difference)
        ? file.difference
        : undefined
      return (
        <div role="group" aria-labelledby={labelId} data-testid="requested-file">
          <div id={labelId}>
            <span class={textLabel}>{file.path === '' ? 'Patch' : OPERATIONS[file.operation]}</span>
            <Show when={file.path !== ''}>
              <span class={styles.filePath}>
                <Show when={file.previousPath !== undefined && file.previousPath !== file.path}>{`${file.previousPath} → `}</Show>
                {file.path}
                <RequestedSize files={[file]} />
              </span>
            </Show>
          </div>
          <For each={file.notes}>
            {note => <div class={styles.fileNote}>{note}</div>}
          </For>
          <Show when={difference()}>
            {/* With the focus here, the keyboard scrolls the dialog. */}
            {source => <div tabIndex={0}><FileEditDiffBody source={source()} diff={{ view: () => 'unified' }} /></div>}
          </Show>
          <Show when={file.raw}>
            {raw => <div class={styles.approved} tabIndex={0}>{raw()}</div>}
          </Show>
        </div>
      )
    }}
  </For>
)
