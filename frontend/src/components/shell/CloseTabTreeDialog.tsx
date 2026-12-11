import type { Component } from 'solid-js'
import type { BusyTab } from './tabBusyProbe'
import type { TabCloseCheckoutReview, TabCloseReviewedPush } from '~/generated/proto/leapmux/v1/git_pb'
import type { Tab } from '~/stores/tab.types'
import { createSignal, createUniqueId, For, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { PillGroup } from '~/components/common/PillGroup'
import { WorkingTreeIcon } from '~/components/common/WorkingTree'
import { BranchStatusInfo } from '~/components/workspace/BranchStatusInfo'
import { WorktreeForceWarning } from '~/components/workspace/WorktreeForceWarning'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LastTabCloseTarget, TabCloseCheckoutDisposition } from '~/generated/proto/leapmux/v1/git_pb'
import { formatErrorMessage } from '~/lib/errors'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import * as styles from './CloseTabTreeDialog.css'
import { TabBusyDetails } from './TabBusyDetails'

export interface CloseCheckout {
  workerId: string
  review: TabCloseCheckoutReview
}

export function closeCheckoutKey(row: CloseCheckout): string {
  return JSON.stringify([row.workerId, row.review.checkoutPath, row.review.branchName])
}

export interface CloseTabTreeReview {
  tabs: readonly Tab[]
  busy: readonly BusyTab[]
  checkouts: readonly CloseCheckout[]
  hints: readonly string[]
}

interface CloseTabTreeDialogProps {
  review: CloseTabTreeReview
  lookupTab?: ((type: Tab['type'], id: string) => Tab | undefined) | undefined
  onCancel: () => void
  onMove?: (() => void) | undefined
  onCloseTabs: (deletions: ReadonlySet<string>) => Promise<string | undefined>
  onPush: (row: CloseCheckout, push: TabCloseReviewedPush) => Promise<string>
}

const choices = [
  { key: 'keep', label: 'Keep worktree' },
  { key: 'delete', label: 'Delete worktree' },
] as const

const forceChoices = [
  { key: 'keep', label: 'Keep worktree' },
  { key: 'delete', label: 'Force delete' },
] as const

export const CloseTabTreeDialog: Component<CloseTabTreeDialogProps> = (props) => {
  const [selected, setSelected] = createSignal(new Map<string, string>())
  const [pending, setPending] = createSignal(false)
  const [message, setMessage] = createSignal('')
  const [pushRow, setPushRow] = createSignal<string>()
  const selectedRows = () => props.review.checkouts.filter((row) => {
    const token = row.review.removalSelectionId
    return token && selected().get(closeCheckoutKey(row)) === token
  })
  const checkoutLabel = (row: CloseCheckout) => {
    const branch = row.review.branchName || 'Checkout'
    return props.review.checkouts.some(other => other.workerId !== row.workerId && other.review.checkoutPath === row.review.checkoutPath)
      ? `${branch} · Worker ${row.workerId}`
      : branch
  }
  const actionText = () => {
    const tabCount = props.review.tabs.length
    const rows = selectedRows()
    const forceCount = rows.filter(row => row.review.worktreeRemovalForceReasons.length > 0).length
    const safeCount = rows.length - forceCount
    const tabPart = `Close ${tabCount} ${tabCount === 1
      ? 'tab'
      : 'tabs'}`
    if (safeCount === 0 && forceCount === 0)
      return tabPart
    if (forceCount === 0) {
      return `${tabPart} and delete ${safeCount} ${safeCount === 1
        ? 'worktree'
        : 'worktrees'}`
    }
    if (safeCount === 0) {
      return `${tabPart} and force delete ${forceCount} ${forceCount === 1
        ? 'worktree'
        : 'worktrees'}`
    }
    return `${tabPart}, delete ${safeCount} and force delete ${forceCount} ${forceCount === 1
      ? 'worktree'
      : 'worktrees'}`
  }

  const submit = async () => {
    if (pending())
      return
    setPending(true)
    setMessage('')
    try {
      const error = await props.onCloseTabs(new Set(selectedRows().map(closeCheckoutKey)))
      if (error)
        setMessage(error)
    }
    catch (err) {
      setMessage(formatErrorMessage(err, 'Could not close the selected tabs.'))
    }
    finally {
      setPending(false)
    }
  }

  const push = async (row: CloseCheckout, reviewed: TabCloseReviewedPush) => {
    if (!reviewed.selectionId)
      return
    setPending(true)
    setMessage('')
    try {
      setMessage(await props.onPush(row, reviewed))
      setSelected((previous) => {
        const next = new Map(previous)
        next.delete(closeCheckoutKey(row))
        return next
      })
      setPushRow(undefined)
    }
    catch (err) {
      setMessage(formatErrorMessage(err, 'Could not push the reviewed commit.'))
    }
    finally {
      setPending(false)
    }
  }

  return (
    <Dialog title="Close tabs" busy={pending()} onClose={() => !pending() && props.onCancel()}>
      <div class={styles.content}>
        <Show when={props.review.tabs.length > 0}>
          <div class={styles.sectionBlock}>
            <h3 class={styles.sectionHeading}>Tabs to close</h3>
            <ul class={styles.tabs}>
              <For each={props.review.tabs}>
                {tab => <li>{tabDisplayLabel(props.lookupTab?.(tab.type, tab.id) ?? tab)}</li>}
              </For>
            </ul>
          </div>
        </Show>
        <Show when={props.review.tabs.some(tab => tab.type === TabType.ARTIFACT)}>
          <p class={styles.note} data-testid="close-tab-tree-artifact-note">
            Artifact tabs close as viewers; saved artifacts remain in the Artifacts catalog.
          </p>
        </Show>
        <For each={props.review.busy}>
          {tab => (
            <section aria-label={`Activity for ${tab.title}`}>
              <p>{tab.title}</p>
              <TabBusyDetails reason={tab.reason} />
            </section>
          )}
        </For>
        <For each={props.review.hints}>
          {hint => <p role="status">{hint}</p>}
        </For>
        <Show when={props.review.checkouts.length > 0}>
          <div class={styles.sectionBlock}>
            <h3 class={styles.sectionHeading}>Checkouts</h3>
            <div class={styles.checkoutList}>
              <For each={props.review.checkouts}>
                {(row) => {
                  const headingId = `close-checkout-heading-${createUniqueId()}`
                  const key = () => closeCheckoutKey(row)
                  const reviewed = () => {
                    const selection = row.review.reviewedPush
                    return selection?.selectionId ? selection : undefined
                  }
                  const pushUnavailableReason = () => {
                    const reason = row.review.reviewedPushUnavailableReason
                    if (reason)
                      return reason
                    // A selection without a token identifies no reviewed commit.
                    return row.review.reviewedPush?.selectionId === ''
                      ? 'Review the commit and Push destination again before pushing.'
                      : undefined
                  }
                  const worktree = () => row.review.target === LastTabCloseTarget.WORKTREE
                  const inUse = () => row.review.disposition === TabCloseCheckoutDisposition.STILL_IN_USE
                  const forceReasons = () => row.review.worktreeRemovalForceReasons
                  const requiresForce = () => worktree() && !inUse() && Boolean(row.review.removalSelectionId) && forceReasons().length > 0
                  const deleteSelected = () => Boolean(row.review.removalSelectionId) && selected().get(key()) === row.review.removalSelectionId
                  const blocked = () => row.review.worktreeRemovalBlockedReason || row.review.errorHint || 'Worktree deletion is unavailable for this checkout.'
                  const isHardBlocked = () => worktree() && !inUse() && !row.review.removalSelectionId
                  const removalNote = () => {
                    if (row.review.removalSelectionId) {
                      if (requiresForce() && deleteSelected())
                        return 'Force deleting removes this worktree, discards uncommitted or uninspected contents, and deletes its branch.'
                      return 'Deleting the worktree also deletes its branch. Commits that no other branch or remote holds are lost.'
                    }
                    const reason = blocked()
                    // An unverified row states its verification error above already.
                    return row.review.disposition === TabCloseCheckoutDisposition.UNVERIFIED && reason === row.review.errorHint
                      ? undefined
                      : reason
                  }
                  const activeChoices = () => (requiresForce()
                    ? forceChoices
                    : choices)
                  return (
                    <section class={styles.checkoutCard} role="group" aria-labelledby={headingId}>
                      <div class={styles.checkoutHeader}>
                        <h3 id={headingId} class={styles.checkoutTitle}>
                          <WorkingTreeIcon isWorktree={worktree()} size="xs" />
                          <span>{checkoutLabel(row)}</span>
                        </h3>
                        <Show when={row.review.tabs.length}>
                          {count => (
                            <span class={styles.tabCountTag}>
                              {count() === 1
                                ? '1 tab uses this checkout'
                                : `${count()} tabs use this checkout`}
                            </span>
                          )}
                        </Show>
                      </div>
                      <p class={styles.path}>{row.review.checkoutPath}</p>
                      <Show when={row.review.gitState} keyed>
                        {state => (
                          <BranchStatusInfo
                            hideWorkingTreeRows
                            branch={{
                              isWorktree: worktree(),
                              branchName: row.review.branchName,
                              directory: row.review.checkoutPath,
                              homeDir: '',
                              gitState: state,
                            }}
                          />
                        )}
                      </Show>
                      <Show when={row.review.disposition === TabCloseCheckoutDisposition.UNVERIFIED && row.review.errorHint}>
                        {reason => <p class={styles.note}>{reason()}</p>}
                      </Show>
                      <Show when={requiresForce()}>
                        <WorktreeForceWarning
                          reasons={forceReasons()}
                          heading="Requires force delete:"
                        />
                      </Show>
                      <Show when={isHardBlocked() && removalNote()}>
                        {reason => <p class={styles.dangerCallout}>{reason()}</p>}
                      </Show>
                      <Show when={inUse()}>
                        <span class={styles.note}>Still in use by other tabs</span>
                      </Show>
                      <Show when={worktree() && !inUse()}>
                        <div class={styles.actionRow}>
                          <PillGroup
                            label={`Worktree action for ${row.review.checkoutPath}`}
                            options={[
                              activeChoices()[0],
                              row.review.removalSelectionId
                                ? activeChoices()[1]
                                : {
                                    ...activeChoices()[1],
                                    disabledReason: blocked(),
                                  },
                            ]}
                            selectedKey={deleteSelected()
                              ? 'delete'
                              : 'keep'}
                            disabled={pending()}
                            onSelect={(choice) => {
                              const replacement = new Map(selected())
                              if (choice === 'delete' && row.review.removalSelectionId)
                                replacement.set(key(), row.review.removalSelectionId)
                              else
                                replacement.delete(key())
                              setSelected(replacement)
                            }}
                          />
                        </div>
                        <Show when={!isHardBlocked() && removalNote()}>
                          {note => <p class={styles.note}>{note()}</p>}
                        </Show>
                      </Show>
                      <Show when={row.review.target === LastTabCloseTarget.BRANCH && !inUse() && (row.review.disposition === TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED || reviewed())}>
                        <p class={styles.note}>Keep files</p>
                      </Show>
                      <Show when={!reviewed() && pushUnavailableReason()}>
                        {reason => <p class={styles.note}>{reason()}</p>}
                      </Show>
                      <Show when={reviewed()} keyed>
                        {selection => (
                          <Show
                            when={pushRow() === key()}
                            fallback={(
                              <button type="button" class="outline" disabled={pending()} onClick={() => setPushRow(key())}>Push reviewed commits…</button>
                            )}
                          >
                            <p class={styles.path}>
                              Push
                              {' '}
                              {selection.sourceRef}
                              {' '}
                              at
                              {' '}
                              {selection.sourceCommit.slice(0, 10)}
                              {' '}
                              to
                              {' '}
                              {selection.destinationLabel}
                              {' '}
                              {selection.destinationRef}
                            </p>
                            <button type="button" class="outline" disabled={pending()} onClick={() => void push(row, selection)}>Push commit</button>
                          </Show>
                        )}
                      </Show>
                    </section>
                  )
                }}
              </For>
            </div>
          </div>
        </Show>
        <Show when={message()}>
          <p role="status">{message()}</p>
        </Show>
      </div>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={pending()} onClick={() => props.onCancel()}>Cancel</button>
        <Show when={props.onMove}>
          {move => <button type="button" class="outline" disabled={pending()} onClick={() => move()()}>Move tabs</button>}
        </Show>
        <Show
          when={selectedRows().length > 0}
          fallback={(
            <button type="button" disabled={pending()} onClick={() => void submit()}>{actionText()}</button>
          )}
        >
          <ConfirmButton disabled={pending()} confirmLabel={`Confirm ${actionText().toLocaleLowerCase()}`} onClick={() => void submit()}>
            {actionText()}
          </ConfirmButton>
        </Show>
      </footer>
    </Dialog>
  )
}
