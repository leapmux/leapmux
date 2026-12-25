import type { Component } from 'solid-js'
import type { ReviewDebt, WorkspaceReviewDebt } from './reviewDebt'
import type { WorkspaceTitleFn } from '~/lib/workspaceSort'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Lock from 'lucide-solid/icons/lock'
import { createEffect, createMemo, createSignal, Index, on, onCleanup, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { pluralize } from '~/lib/plural'
import { workspaceTitleText } from '~/lib/workspaceTitle'
import { menuItemContent, menuItemDetail, srOnly } from '~/styles/shared.css'
import { TitlePlaceholder } from './TitlePlaceholder'
import * as styles from './workspaceList.css'

/** How long the number stays the same before a screen reader hears it. An agent changes it with each file that it writes. */
export const SPOKEN_DEBT_MS = 2000

/** What the user still has to review, as a button. Its menu leads to the changes of one workspace. */
export const ReviewDebtNotice: Component<{
  debt: ReviewDebt
  titleOf: WorkspaceTitleFn
  /** The workspaces in the order of the sidebar. */
  order: readonly string[]
  onChoose: (review: WorkspaceReviewDebt) => void
  /** Whether a choice still leads somewhere. The workspace can end while the menu is open. */
  canChoose: (review: WorkspaceReviewDebt) => boolean
  /** The notice disappears while it has the focus. */
  onFocusAfterEnd: () => void
}> = (props) => {
  let root: HTMLDivElement | undefined
  const [open, setOpen] = createSignal(false)

  const sorted = createMemo(() => {
    const places = new Map(props.order.map((id, index) => [id, index]))
    const place = ({ workspace }: WorkspaceReviewDebt) => places.get(workspace.id) ?? places.size
    return props.debt.workspaces.toSorted((a, b) => b.lines - a.lines || place(a) - place(b))
  })
  /** An open menu keeps the place of each entry, so a click never meets another one. A new entry comes last. */
  const rows = createMemo<readonly WorkspaceReviewDebt[]>((shown) => {
    if (!open())
      return sorted()
    const present = new Map(props.debt.workspaces.map(review => [review.workspace.id, review]))
    const kept = shown.map(review => present.get(review.workspace.id) ?? { ...review, lines: 0 })
    const ids = new Set(kept.map(review => review.workspace.id))
    return [...kept, ...sorted().filter(review => !ids.has(review.workspace.id))]
  }, [])

  const count = () => pluralize(props.debt.lines, 'unreviewed line')
  const places = () => ` in ${props.debt.workspaces.length} workspaces`

  // The region is empty at first, because a screen reader announces only a change of its text.
  const [spoken, setSpoken] = createSignal('')
  // A memo, because each change of a tab makes a new debt, also with the same number.
  const text = createMemo(() => count() + places())
  createEffect(on(text, (text) => {
    const timer = setTimeout(() => setSpoken(text), SPOKEN_DEBT_MS)
    onCleanup(() => clearTimeout(timer))
  }))

  onCleanup(() => {
    if (root?.contains(document.activeElement))
      queueMicrotask(props.onFocusAfterEnd)
  })

  return (
    <div ref={root} class={styles.reviewDebtRow}>
      <DropdownMenu
        aria-label="Unreviewed Changes"
        data-testid="workspace-review-debt-menu"
        matchTriggerWidth
        onBeforeToggle={setOpen}
        trigger={trigger => (
          <button
            {...trigger}
            type="button"
            class={styles.reviewDebt}
            aria-haspopup="menu"
            data-testid="workspace-review-debt"
          >
            <span>
              <strong>{count()}</strong>
              {places()}
            </span>
            <Icon icon={ChevronDown} size="xs" />
          </button>
        )}
      >
        <Index each={rows()}>
          {(review) => {
            const title = () => props.titleOf(review().workspace)
            return (
              <button
                type="button"
                role="menuitem"
                aria-label={`${workspaceTitleText(title())}: ${pluralize(review().lines, 'unreviewed line')}`}
                data-testid="workspace-review-debt-item"
                data-workspace-id={review().workspace.id}
                disabled={!props.canChoose(review())}
                onClick={() => props.onChoose(review())}
              >
                <span class={menuItemContent}>
                  <Show when={title().kind !== 'opening'} fallback={<TitlePlaceholder />}>
                    <Show when={title().kind === 'locked'} fallback={<ClippedText text={workspaceTitleText(title())} />}>
                      <Lock class={styles.lockedInMenu} size={14} aria-hidden="true" />
                      <ClippedText class={styles.lockedInMenu} text={workspaceTitleText(title())} />
                    </Show>
                  </Show>
                  <span class={menuItemDetail}>{review().lines}</span>
                </span>
              </button>
            )
          }}
        </Index>
      </DropdownMenu>
      <span class={srOnly} role="status" data-testid="workspace-review-debt-status">{spoken()}</span>
    </div>
  )
}
