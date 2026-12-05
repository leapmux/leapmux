import type { Component } from 'solid-js'
import type { BrowserApproval } from '~/generated/proto/leapmux/v1/browser_pb'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { BrowserApprovalDecision, BrowserApprovalKind } from '~/generated/proto/leapmux/v1/browser_pb'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import * as styles from './BrowserPane.css'

export interface BrowserApprovalBannerProps {
  /** The approvals that wait, as the Worker's state lists them. */
  approvals: readonly BrowserApproval[]
  /** The name of the agent tab that asks; undefined when this client does not know the tab. */
  agentName: (agentId: string) => string | undefined
  /** Why no button can answer, such as an archived workspace. Undefined while they can. */
  disabledReason: string | undefined
  /** Send the user's answer. Rejects when the Worker did not take it. */
  onAnswer: (approvalId: string, decision: BrowserApprovalDecision) => Promise<void>
}

/**
 * The host of an origin as the pane names a site, such as `github.com` or
 * `localhost:5173`; the origin itself when it does not parse.
 */
export function hostOfOrigin(origin: string): string {
  try {
    return new URL(origin).host || origin
  }
  catch {
    return origin
  }
}

/** One answer button of an approval. */
interface ApprovalChoice {
  label: string
  decision: BrowserApprovalDecision
  testId: string
}

/**
 * The answers that an approval offers. An OPEN approval admits the agent to
 * the tab until the tab closes, whichever Allow the user gives, so it offers
 * one Allow. An ORIGIN_WRITE approval with no origin acts on a frame whose
 * site the Worker cannot tell, such as a `data:` frame: there is no site to
 * allow, and the Worker refuses ALLOW_ORIGIN for it.
 */
function choicesFor(approval: BrowserApproval): ApprovalChoice[] {
  const deny = { label: 'Deny', decision: BrowserApprovalDecision.DENY, testId: 'browser-approval-deny' }
  if (approval.kind === BrowserApprovalKind.OPEN) {
    return [
      deny,
      { label: 'Allow', decision: BrowserApprovalDecision.ALLOW_ONCE, testId: 'browser-approval-allow' },
    ]
  }
  const once = { label: 'Allow once', decision: BrowserApprovalDecision.ALLOW_ONCE, testId: 'browser-approval-allow-once' }
  if (approval.origin === '')
    return [deny, once]
  return [
    deny,
    once,
    { label: `Allow ${hostOfOrigin(approval.origin)}`, decision: BrowserApprovalDecision.ALLOW_ORIGIN, testId: 'browser-approval-allow-origin' },
  ]
}

/** The first line of an approval: who asks, and for what. */
function approvalTitle(approval: BrowserApproval, agent: string): string {
  if (approval.kind === BrowserApprovalKind.OPEN)
    return `${agent} wants to use this browser`
  if (approval.origin === '')
    return `${agent} wants to act on a frame whose site is unknown`
  return `${agent} wants to act on ${hostOfOrigin(approval.origin)} (outside the app)`
}

/** One approval: what waits, and its answers. */
const ApprovalAlert: Component<{
  approval: BrowserApproval
  agentName: string
  disabledReason: string | undefined
  onAnswer: (decision: BrowserApprovalDecision) => Promise<void>
}> = (props) => {
  // The decision on its way, or taken. Every button waits for it, and the one
  // that sent it shows the spinner. The Worker drops the approval from the
  // state when it takes the answer, and the alert leaves with the next state
  // event; until then nothing may answer twice. A refused answer frees the
  // buttons again.
  const [sending, setSending] = createSignal<BrowserApprovalDecision>()
  const answer = (decision: BrowserApprovalDecision) => {
    if (sending() !== undefined)
      return
    setSending(decision)
    props.onAnswer(decision).catch((err) => {
      showWarnToast('Cannot answer the approval', err)
      setSending(undefined)
    })
  }
  return (
    <div
      class={`${styles.banner} ${styles.bannerWarning}`}
      role="alert"
      data-testid="browser-approval"
      data-approval-id={props.approval.approvalId}
      data-kind={props.approval.kind === BrowserApprovalKind.OPEN
        ? 'open'
        : 'origin-write'}
    >
      <div class={styles.approvalTitle}>
        <Icon icon={TriangleExclamationPoint} size="sm" class={styles.approvalIcon} aria-hidden="true" />
        <span data-testid="browser-approval-title">{approvalTitle(props.approval, props.agentName)}</span>
      </div>
      <Show when={props.approval.summary}>
        {summary => <div class={styles.approvalSummary} data-testid="browser-approval-summary">{summary()}</div>}
      </Show>
      <Show when={props.approval.kind === BrowserApprovalKind.ORIGIN_WRITE}>
        <div class={styles.approvalSummary} data-testid="browser-approval-scope">
          {props.approval.origin
            ? `Allow once approves this action on ${props.approval.origin}. The element shown may change.`
            : 'Allow once approves this action on a frame whose site is unknown.'}
        </div>
      </Show>
      <div class={styles.approvalActions}>
        <For each={choicesFor(props.approval)}>
          {choice => (
            // `''` rather than undefined: `Tooltip` decides by truthiness, and
            // the empty string is its spelling for "nothing to show".
            <Tooltip text={props.disabledReason ?? ''}>
              <button
                type="button"
                class={`outline small ${styles.labeledButton}`}
                data-testid={choice.testId}
                disabled={props.disabledReason !== undefined || sending() !== undefined}
                onClick={() => answer(choice.decision)}
              >
                <Show when={sending() === choice.decision}>
                  <Spinner size="sm" />
                </Show>
                {choice.label}
              </button>
            </Tooltip>
          )}
        </For>
      </div>
    </div>
  )
}

/**
 * The approvals that wait for the user in a Browser tab, one alert each, above
 * the control banner.
 *
 * - An agent's input action on an origin outside the app (`ORIGIN_WRITE`):
 *   **Deny**, **Allow once**, and **Allow <site>**, which allows the site in
 *   this tab until the tab closes. An action on a frame whose site is unknown
 *   offers no **Allow <site>**.
 * - An agent's first call under the agent policy **Ask** (`OPEN`): **Deny**
 *   and **Allow**.
 *
 * These buttons are the only way to answer. They sit outside the page area,
 * so nothing that the page draws can show them or press them.
 */
export const BrowserApprovalBanner: Component<BrowserApprovalBannerProps> = (props) => {
  // Keyed by id: every state event carries new approval messages, and an
  // alert that remounted for each one would forget the answer on its way.
  const ids = createMemo(() => props.approvals.map(approval => approval.approvalId), [], {
    equals: shallowEqualArrays,
  })
  const approvalOf = (id: string) => props.approvals.find(approval => approval.approvalId === id)
  return (
    <For each={ids()}>
      {id => (
        <Show when={approvalOf(id)}>
          {approval => (
            <ApprovalAlert
              approval={approval()}
              agentName={props.agentName(approval().agentId) ?? 'An agent'}
              disabledReason={props.disabledReason}
              onAnswer={decision => props.onAnswer(id, decision)}
            />
          )}
        </Show>
      )}
    </For>
  )
}
