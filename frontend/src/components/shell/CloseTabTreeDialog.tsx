import type { Component } from 'solid-js'
import type { BusyTab } from './tabBusyProbe'
import type { TabCloseCheckoutReview, TabCloseReviewedPush } from '~/generated/proto/leapmux/v1/git_pb'
import type { Tab } from '~/stores/tab.types'
import { createMemo, createSignal, createUniqueId, For, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { BusyLabel } from '~/components/common/BusyLabel'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { CheckoutRefIcons } from '~/components/common/EntityRef'
import { PillGroup } from '~/components/common/PillGroup'
import { workingTreeKindLabel } from '~/components/common/WorkingTree'
import { BranchGitStatusLines } from '~/components/workspace/BranchStatusInfo'
import {
  contentForceReasons,
  ForceDeleteWarning,
  worktreeRemovalBlockedReason,
  worktreeRemovalCommitLoss,
  worktreeRemovalForceReasons,
} from '~/components/workspace/ForceDeleteWarning'
import { LastTabCloseTarget, TabCloseCheckoutDisposition } from '~/generated/proto/leapmux/v1/git_pb'
import { formatErrorMessage } from '~/lib/errors'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { isArtifactViewerTabType } from '~/stores/tab.types'
import * as styles from './CloseTabTreeDialog.css'
import { PinnedTabsAlert } from './PinnedTabsAlert'
import { TabBusyDetails } from './TabBusyDetails'

export interface CloseCheckout {
  workerId: string
  review: TabCloseCheckoutReview
}

/** The push that the Worker verified against the remote, or why it cannot run. */
export type PreparedPush = { push: TabCloseReviewedPush } | { unavailableReason: string }

export function closeCheckoutKey(row: CloseCheckout): string {
  return JSON.stringify([row.workerId, row.review.checkoutPath, row.review.branchName])
}

/**
 * Whether the dialog asks what happens to this checkout. It shows Keep
 * Worktree as the selected answer, and the user confirms the shown answers.
 */
export function asksAboutWorktree(review: TabCloseCheckoutReview): boolean {
  return review.target === LastTabCloseTarget.WORKTREE && review.disposition !== TabCloseCheckoutDisposition.STILL_IN_USE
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
  /** Checks the push against the remote, which can take seconds. */
  onPreparePush: (row: CloseCheckout) => Promise<PreparedPush>
  onPush: (row: CloseCheckout, push: TabCloseReviewedPush) => Promise<string>
}

const choices = [
  { key: 'keep', label: 'Keep Worktree' },
  { key: 'delete', label: 'Delete Worktree' },
] as const

const forceChoices = [
  { key: 'keep', label: 'Keep Worktree' },
  { key: 'delete', label: 'Force Delete' },
] as const

interface CheckoutReviewCardProps {
  row: CloseCheckout
  label: string
  selectedToken: string | undefined
  pending: boolean
  onSelectWorktreeChoice: (choice: 'keep' | 'delete') => void
  onPreparePush: () => Promise<PreparedPush>
  onPush: (selection: TabCloseReviewedPush) => Promise<void>
}

const CheckoutReviewCard: Component<CheckoutReviewCardProps> = (props) => {
  const headingId = `close-checkout-heading-${createUniqueId()}`
  const review = () => props.row.review
  // A new review makes a new card, so a push prepared for an older review never
  // reaches the new one.
  const [preparing, setPreparing] = createSignal(false)
  const [prepared, setPrepared] = createSignal<PreparedPush>()
  const preparedPush = () => {
    const result = prepared()
    return result && 'push' in result ? result.push : undefined
  }
  const pushUnavailableReason = () => {
    const result = prepared()
    return result && 'unavailableReason' in result
      ? result.unavailableReason
      : review().pushUnavailableReason
  }
  const preparePush = async () => {
    setPreparing(true)
    setPrepared(undefined)
    try {
      setPrepared(await props.onPreparePush())
    }
    finally {
      setPreparing(false)
    }
  }
  const push = async (selection: TabCloseReviewedPush) => {
    await props.onPush(selection)
    // The Worker accepts a selection once.
    setPrepared(undefined)
  }
  const worktree = () => review().target === LastTabCloseTarget.WORKTREE
  const inUse = () => review().disposition === TabCloseCheckoutDisposition.STILL_IN_USE
  const forceReasons = () => worktreeRemovalForceReasons(review().worktreeRemovalVerdict)
  const requiresForce = () => worktree() && !inUse() && Boolean(review().removalSelectionId) && forceReasons().length > 0
  const contentReasons = () => contentForceReasons(forceReasons(), worktreeRemovalCommitLoss(review().worktreeRemovalVerdict))
  const deleteSelected = () => Boolean(review().removalSelectionId) && props.selectedToken === review().removalSelectionId
  // Keep deletes no commit, so the card states the loss only for a worktree
  // that is set to Force delete.
  const commitLoss = () => (deleteSelected()
    ? worktreeRemovalCommitLoss(review().worktreeRemovalVerdict)
    : undefined)
  const blocked = () => worktreeRemovalBlockedReason(review().worktreeRemovalVerdict) || review().errorHint || 'Worktree deletion is unavailable for this checkout.'
  const isHardBlocked = () => worktree() && !inUse() && !review().removalSelectionId
  const hardBlockReason = () => {
    if (!isHardBlocked())
      return undefined
    const reason = blocked()
    // An unverified row states its verification error above already.
    return review().disposition === TabCloseCheckoutDisposition.UNVERIFIED && reason === review().errorHint
      ? undefined
      : reason
  }
  const deleteConsequenceNote = () => {
    if (!review().removalSelectionId)
      return undefined
    if (contentReasons().length > 0 && deleteSelected())
      return 'Force deleting removes this worktree, discards uncommitted or uninspected contents, and deletes its branch.'
    return 'Deleting the worktree also deletes its branch.'
  }
  const activeChoices = () => (requiresForce()
    ? forceChoices
    : choices)

  return (
    <section class={styles.checkoutCard} role="group" aria-labelledby={headingId}>
      <div class={styles.checkoutHeader}>
        <div class={styles.checkoutTitle}>
          <CheckoutRefIcons
            kind={worktree()
              ? 'worktree'
              : 'branch'}
            workerId={props.row.workerId}
            size="xs"
            iconLabel={workingTreeKindLabel(worktree())}
          />
          <h4 id={headingId} class={styles.checkoutHeading}>{props.label}</h4>
        </div>
        <Show when={review().tabs.length}>
          {count => (
            <span class="badge compact" data-variant="secondary">
              {count() === 1
                ? '1 tab uses this checkout'
                : `${count()} tabs use this checkout`}
            </span>
          )}
        </Show>
      </div>
      <p class={styles.path}>{review().checkoutPath}</p>
      <Show when={review().gitState} keyed>
        {state => (
          <BranchGitStatusLines
            gitState={state}
            uninspectedWorkingTree={requiresForce() && contentReasons().length > 0}
            commitLoss={commitLoss()}
          />
        )}
      </Show>
      <Show when={review().disposition === TabCloseCheckoutDisposition.UNVERIFIED && review().errorHint}>
        {reason => <p class={styles.note}>{reason()}</p>}
      </Show>
      <Show when={requiresForce()}>
        <ForceDeleteWarning
          isWorktree
          reasons={commitLoss()
            ? forceReasons()
            : contentReasons()}
          commitLoss={commitLoss()}
          heading="Requires force delete:"
        />
      </Show>
      <Show when={hardBlockReason()}>
        {reason => (
          <Alert variant="danger" class={styles.blockedAlert}>
            {reason()}
          </Alert>
        )}
      </Show>
      <Show when={inUse()}>
        <span class={styles.note}>Still in use by other tabs</span>
      </Show>
      <Show when={asksAboutWorktree(review())}>
        <PillGroup
          label={`Worktree action for ${review().checkoutPath}`}
          options={[
            activeChoices()[0],
            review().removalSelectionId
              ? activeChoices()[1]
              : {
                  ...activeChoices()[1],
                  disabledReason: blocked(),
                },
          ]}
          selectedKey={deleteSelected()
            ? 'delete'
            : 'keep'}
          disabled={props.pending}
          onSelect={choice => props.onSelectWorktreeChoice(choice === 'delete'
            ? 'delete'
            : 'keep')}
        />
        <Show when={deleteConsequenceNote()}>
          {note => <p class={styles.note}>{note()}</p>}
        </Show>
      </Show>
      <Show when={review().target === LastTabCloseTarget.BRANCH && !inUse() && (review().disposition === TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED || Boolean(review().pushWorkingDir))}>
        <p class={styles.note}>Keep files</p>
      </Show>
      <Show when={pushUnavailableReason()}>
        {reason => <p class={styles.note}>{reason()}</p>}
      </Show>
      <Show when={review().pushWorkingDir && !preparedPush()}>
        <button
          type="button"
          class="outline"
          aria-label={preparing()
            ? 'Checking Push'
            : undefined}
          disabled={props.pending || preparing()}
          onClick={() => void preparePush()}
        >
          <BusyLabel busy={preparing()}>Push Reviewed Commits…</BusyLabel>
        </button>
      </Show>
      <Show when={preparedPush()} keyed>
        {selection => (
          <>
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
            <button type="button" class="outline" disabled={props.pending} onClick={() => void push(selection)}>Push Commit</button>
          </>
        )}
      </Show>
    </section>
  )
}

export const CloseTabTreeDialog: Component<CloseTabTreeDialogProps> = (props) => {
  const [selected, setSelected] = createSignal(new Map<string, string>())
  const [pending, setPending] = createSignal(false)
  const [message, setMessage] = createSignal('')
  const selectedRows = createMemo(() => props.review.checkouts.filter((row) => {
    const token = row.review.removalSelectionId
    return token && selected().get(closeCheckoutKey(row)) === token
  }))
  const checkoutLabel = (row: CloseCheckout) => {
    const branch = row.review.branchName || 'Checkout'
    return props.review.checkouts.some(other => other.workerId !== row.workerId && other.review.checkoutPath === row.review.checkoutPath)
      ? `${branch} · Worker ${row.workerId}`
      : branch
  }
  const actionText = createMemo(() => {
    const tabCount = props.review.tabs.length
    const rows = selectedRows()
    const forceCount = rows.filter(row => worktreeRemovalForceReasons(row.review.worktreeRemovalVerdict).length > 0).length
    const safeCount = rows.length - forceCount
    const tabPart = `Close ${tabCount} ${tabCount === 1
      ? 'Tab'
      : 'Tabs'}`
    if (safeCount === 0 && forceCount === 0)
      return tabPart
    if (forceCount === 0) {
      return `${tabPart} and Delete ${safeCount} ${safeCount === 1
        ? 'Worktree'
        : 'Worktrees'}`
    }
    if (safeCount === 0) {
      return `${tabPart} and Force Delete ${forceCount} ${forceCount === 1
        ? 'Worktree'
        : 'Worktrees'}`
    }
    return `${tabPart}, Delete ${safeCount} and Force Delete ${forceCount} ${forceCount === 1
      ? 'Worktree'
      : 'Worktrees'}`
  })

  // The present pin, because the user can unpin a tab while this dialog is open. A
  // tab that disappeared blocks nothing.
  const isPinned = (tab: Tab) => Boolean((props.lookupTab
    ? props.lookupTab(tab.type, tab.id)
    : tab)?.pinned)
  const pinnedCount = createMemo(() => props.review.tabs.filter(isPinned).length)

  const submit = async () => {
    if (pending() || pinnedCount() > 0)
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
    }
    catch (err) {
      setMessage(formatErrorMessage(err, 'Could not push the reviewed commit.'))
    }
    finally {
      setPending(false)
    }
  }

  return (
    <Dialog title="Close Tabs" busy={pending()} onClose={() => !pending() && props.onCancel()}>
      <section class={styles.content}>
        <PinnedTabsAlert count={pinnedCount()} canMove={Boolean(props.onMove)} data-testid="close-tab-tree-pinned-alert" />
        <Show when={props.review.tabs.length > 0}>
          <section class={styles.sectionBlock}>
            <h3 class={styles.sectionHeading}>Tabs to close</h3>
            <ul class={styles.tabs}>
              <For each={props.review.tabs}>
                {tab => (
                  <li class={styles.tabListItem}>
                    <span class={styles.tabRow}>
                      <span>{tabDisplayLabel(props.lookupTab?.(tab.type, tab.id) ?? tab)}</span>
                      <Show when={isPinned(tab)}>
                        <span class="badge compact" data-variant="secondary">Pinned</span>
                      </Show>
                    </span>
                  </li>
                )}
              </For>
            </ul>
          </section>
        </Show>
        <Show when={props.review.tabs.some(tab => isArtifactViewerTabType(tab.type))}>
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
          <section class={styles.sectionBlock}>
            <h3 class={styles.sectionHeading}>Checkouts</h3>
            <div class={styles.sectionBlock}>
              <For each={props.review.checkouts}>
                {(row) => {
                  const key = closeCheckoutKey(row)
                  return (
                    <CheckoutReviewCard
                      row={row}
                      label={checkoutLabel(row)}
                      selectedToken={selected().get(key)}
                      pending={pending()}
                      onSelectWorktreeChoice={(choice) => {
                        const replacement = new Map(selected())
                        if (choice === 'delete' && row.review.removalSelectionId)
                          replacement.set(key, row.review.removalSelectionId)
                        else
                          replacement.delete(key)
                        setSelected(replacement)
                      }}
                      onPreparePush={() => props.onPreparePush(row)}
                      onPush={selection => push(row, selection)}
                    />
                  )
                }}
              </For>
            </div>
          </section>
        </Show>
        <Show when={message()}>
          <p role="status">{message()}</p>
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={pending()} onClick={() => props.onCancel()}>Cancel</button>
        <Show when={props.onMove}>
          {move => <button type="button" class="outline" disabled={pending()} onClick={() => move()()}>Move Tabs</button>}
        </Show>
        <Show
          when={selectedRows().length > 0}
          fallback={(
            <button type="button" disabled={pending() || pinnedCount() > 0} onClick={() => void submit()}>{actionText()}</button>
          )}
        >
          <ConfirmButton disabled={pending() || pinnedCount() > 0} confirmLabel={`Confirm ${actionText()}`} onClick={() => void submit()}>
            {actionText()}
          </ConfirmButton>
        </Show>
      </footer>
    </Dialog>
  )
}
