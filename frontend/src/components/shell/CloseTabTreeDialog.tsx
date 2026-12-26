import type { Component } from 'solid-js'
import type { BusyTab } from './tabBusyProbe'
import type { TabCloseCheckoutReview, TabCloseReviewedPush } from '~/generated/proto/leapmux/v1/git_pb'
import type { Tab } from '~/stores/tab.types'
import { Pin } from 'lucide-solid'
import { createMemo, createSignal, createUniqueId, For, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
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
  pushOpen: boolean
  pending: boolean
  onSelectWorktreeChoice: (choice: 'keep' | 'delete') => void
  onOpenPush: () => void
  onPush: (selection: TabCloseReviewedPush) => void
}

const CheckoutReviewCard: Component<CheckoutReviewCardProps> = (props) => {
  const headingId = `close-checkout-heading-${createUniqueId()}`
  const review = () => props.row.review
  const reviewed = () => {
    const selection = review().reviewedPush
    return selection?.selectionId ? selection : undefined
  }
  const pushUnavailableReason = () => {
    const reason = review().reviewedPushUnavailableReason
    if (reason)
      return reason
    // A selection without a token identifies no reviewed commit.
    return review().reviewedPush?.selectionId === ''
      ? 'Review the commit and Push destination again before pushing.'
      : undefined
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
      <Show when={worktree() && !inUse()}>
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
      <Show when={review().target === LastTabCloseTarget.BRANCH && !inUse() && (review().disposition === TabCloseCheckoutDisposition.LAST_REVIEW_REQUIRED || reviewed())}>
        <p class={styles.note}>Keep files</p>
      </Show>
      <Show when={!reviewed() && pushUnavailableReason()}>
        {reason => <p class={styles.note}>{reason()}</p>}
      </Show>
      <Show when={reviewed()} keyed>
        {selection => (
          <Show
            when={props.pushOpen}
            fallback={(
              <button type="button" class="outline" disabled={props.pending} onClick={() => props.onOpenPush()}>Push Reviewed Commits…</button>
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
            <button type="button" class="outline" disabled={props.pending} onClick={() => props.onPush(selection)}>Push Commit</button>
          </Show>
        )}
      </Show>
    </section>
  )
}

export const CloseTabTreeDialog: Component<CloseTabTreeDialogProps> = (props) => {
  const [selected, setSelected] = createSignal(new Map<string, string>())
  const [pending, setPending] = createSignal(false)
  const [message, setMessage] = createSignal('')
  const [pushRow, setPushRow] = createSignal<string>()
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

  const pinnedTabs = createMemo(() => props.review.tabs.filter(tab => tab.pinned))
  const hasPinnedTabs = () => pinnedTabs().length > 0
  const pinnedAlertText = createMemo(() => {
    const count = pinnedTabs().length
    if (count === 0)
      return ''
    const suffix = props.onMove
      ? ', or move all tabs to another tile.'
      : '.'
    return count === 1
      ? `1 pinned tab cannot be closed. Unpin it first${suffix}`
      : `${count} pinned tabs cannot be closed. Unpin them first${suffix}`
  })

  const submit = async () => {
    if (pending() || hasPinnedTabs())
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
    <Dialog title="Close Tabs" busy={pending()} onClose={() => !pending() && props.onCancel()}>
      <div class={styles.content}>
        <Show when={hasPinnedTabs()}>
          <Alert variant="warning" class={styles.pinnedAlert} data-testid="close-tab-tree-pinned-alert">
            <span class={styles.pinnedAlertBody}>
              <Pin size={14} class={styles.pinnedAlertIcon} aria-hidden="true" />
              <span>{pinnedAlertText()}</span>
            </span>
          </Alert>
        </Show>
        <Show when={props.review.tabs.length > 0}>
          <section class={styles.sectionBlock}>
            <h3 class={styles.sectionHeading}>Tabs to close</h3>
            <ul class={styles.tabs}>
              <For each={props.review.tabs}>
                {tab => (
                  <li class={styles.tabListItem}>
                    <span class={styles.tabRow}>
                      <span>{tabDisplayLabel(props.lookupTab?.(tab.type, tab.id) ?? tab)}</span>
                      <Show when={tab.pinned}>
                        <span class="badge compact" data-variant="secondary">Pinned</span>
                      </Show>
                    </span>
                  </li>
                )}
              </For>
            </ul>
          </section>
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
                      pushOpen={pushRow() === key}
                      pending={pending()}
                      onSelectWorktreeChoice={(choice) => {
                        const replacement = new Map(selected())
                        if (choice === 'delete' && row.review.removalSelectionId)
                          replacement.set(key, row.review.removalSelectionId)
                        else
                          replacement.delete(key)
                        setSelected(replacement)
                      }}
                      onOpenPush={() => setPushRow(key)}
                      onPush={selection => void push(row, selection)}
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
      </div>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={pending()} onClick={() => props.onCancel()}>Cancel</button>
        <Show when={props.onMove}>
          {move => <button type="button" class="outline" disabled={pending()} onClick={() => move()()}>Move Tabs</button>}
        </Show>
        <Show
          when={selectedRows().length > 0}
          fallback={(
            <button type="button" disabled={pending() || hasPinnedTabs()} onClick={() => void submit()}>{actionText()}</button>
          )}
        >
          <ConfirmButton disabled={pending() || hasPinnedTabs()} confirmLabel={`Confirm ${actionText()}`} onClick={() => void submit()}>
            {actionText()}
          </ConfirmButton>
        </Show>
      </footer>
    </Dialog>
  )
}
