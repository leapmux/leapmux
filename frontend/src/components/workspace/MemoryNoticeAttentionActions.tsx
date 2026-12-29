import type { Component } from 'solid-js'
import type { AttentionQueueActions, MemoryNoticeAttentionItem } from './attentionQueue'
import type { AttentionRow } from './attentionRow'
import { Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { showWarnToast } from '~/components/common/Toast'
import {
  createdNoticeDeleteOpensDialog,
  deleteCreatedTarget,
  restoreMemoryNotice,
} from '~/components/memory/memoryNotices'
import { MemoryNoticeKind } from '~/generated/proto/leapmux/v1/memory_pb'
import { pluralize } from '~/lib/plural'
import { memory } from '~/stores/memory.store'
import { AttentionButton } from './AttentionButton'
import { AttentionSnooze } from './AttentionSnooze'
import * as css from './needsAttentionSection.css'

/** Post-change summary line and actions for a MemoryNotice card in Tabs That Need You. */
export const MemoryNoticeAttentionActions: Component<{
  item: MemoryNoticeAttentionItem
  row: AttentionRow
  actions: AttentionQueueActions
}> = (props) => {
  const notice = () => props.item.notice
  const isCreated = () => notice().kind === MemoryNoticeKind.CREATED
    && (notice().targetKind === 'role' || notice().targetKind === 'entry')

  const review = (button: HTMLButtonElement) => {
    const { actions, item, row } = props
    row.review(button, () => actions.review(item))
  }

  const showEarlierCount = () => notice().earlierVersions > (isCreated() ? 0 : 1)
  const showExpired = () => notice().baselineExpired && notice().earlierVersions === 0

  const restoreOne = async () => {
    const store = memory()
    if (!store)
      return
    const result = await restoreMemoryNotice(store, notice().view, { version: 1 })
    if (result.kind === 'refused')
      showWarnToast(`LeapMux could not restore “${props.item.title}”. ${result.reason}`)
  }

  const deleteDirectly = async () => {
    const store = memory()
    if (!store)
      return
    await deleteCreatedTarget(store, notice().view)
  }

  return (
    <div class={css.request}>
      <div class={css.newsLine}>
        <ClippedText text={notice().summaryStart} class={css.newsStart} />
        <Show when={notice().permissionLabel}>
          {label => (
            <span class={css.newsPermissions} data-testid="needs-attention-permissions">
              {' · '}
              <span classList={{ [css.warningWord]: notice().permissionWarning }}>{label()}</span>
            </span>
          )}
        </Show>
        <button
          type="button"
          class={css.reviewLink}
          aria-label={`Review: ${props.item.title}`}
          aria-haspopup="dialog"
          aria-disabled={props.row.settling() || undefined}
          disabled={props.row.pressed() !== undefined}
          data-testid="needs-attention-review"
          onClick={event => review(event.currentTarget)}
        >
          Review…
        </button>
      </div>
      <Show when={showEarlierCount()}>
        <div class={css.below}>{pluralize(notice().earlierVersions, 'earlier version')}</div>
      </Show>
      <Show when={showExpired()}>
        <div class={css.below}>Older than 30 days (cannot restore)</div>
      </Show>

      <div class={css.actions} data-testid="needs-attention-actions">
        <AttentionSnooze row={props.row} onSnooze={until => props.actions.snooze(props.item, until)} />
        <div class={css.answers}>
          <Show
            when={isCreated()}
            fallback={(
              <Show when={notice().earlierVersions > 0}>
                <Show
                  when={notice().earlierVersions > 1}
                  fallback={(
                    <AttentionButton
                      id="restore"
                      row={props.row}
                      label="Restore"
                      look="outline"
                      onPress={button => void props.row.run(button, 'restore', restoreOne)}
                    />
                  )}
                >
                  <AttentionButton
                    id="restore"
                    row={props.row}
                    label="Restore…"
                    look="outline"
                    opensDialog
                    onPress={review}
                  />
                </Show>
              </Show>
            )}
          >
            <Show
              when={createdNoticeDeleteOpensDialog(notice())}
              fallback={(
                <AttentionButton
                  id="delete"
                  row={props.row}
                  label="Delete"
                  look="danger"
                  onPress={button => void props.row.run(button, 'delete', deleteDirectly)}
                />
              )}
            >
              <AttentionButton
                id="delete"
                row={props.row}
                label="Delete"
                look="danger"
                opensDialog
                onPress={review}
              />
            </Show>
          </Show>
        </div>
      </div>
    </div>
  )
}
