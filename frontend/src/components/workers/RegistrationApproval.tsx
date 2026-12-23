import type { Component } from 'solid-js'
import type { GetRegistrationApprovalResponse } from '~/generated/proto/leapmux/v1/worker_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import Check from 'lucide-solid/icons/check'
import { createSignal, Match, onCleanup, onMount, Show, Switch } from 'solid-js'
import { workerClient } from '~/api/clients'
import { Icon } from '~/components/common/Icon'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { formatErrorMessage } from '~/lib/errors'
import { normalizeUserCode, USER_CODE_LENGTH } from '~/lib/userCode'
import { errorText } from '~/styles/shared.css'
import * as styles from './RegisterWorkerDialog.css'

interface RegistrationApprovalProps {
  /** The code of the link that the user followed. */
  initialCode?: string | undefined
}

type Decision = 'approved' | 'denied'

/** What the component shows for the code in the input. */
type View
  /** The code is incomplete, or its lookup runs. */
  = | { kind: 'entering' }
    /** `retry` says that the failure is no answer about the code. */
    | { kind: 'lookupFailed', message: string, retry: boolean }
    /** `error` is the reason why the last decision failed. The user can decide again. */
    | { kind: 'found', machine: GetRegistrationApprovalResponse, error: string | null }
    | { kind: 'decided', decision: Decision }

/** The sentence that states which machine asked, and when. */
function originOf(machine: GetRegistrationApprovalResponse): string {
  const asked = machine.requestedAt
    ? `asked at ${formatLocalDateTime(timestampDate(machine.requestedAt))}`
    : 'asked'
  if (machine.ipAddress)
    return `A machine at ${machine.ipAddress} ${asked}.`
  if (machine.fromHubComputer)
    return `The computer that runs the Hub ${asked}.`
  // The Hub knows the address of every other peer, so only a proxy can hide it.
  return `A machine at an unknown address ${asked}. A reverse proxy forwarded the request, and the Hub cannot read the address of the machine.`
}

/**
 * Approves the code that `leapmux daemon worker register` prints. The machine that shows
 * the code then becomes a Worker of this account.
 */
export const RegistrationApproval: Component<RegistrationApprovalProps> = (props) => {
  const [code, setCode] = createSignal('')
  const [view, setView] = createSignal<View>({ kind: 'entering' })
  const [busy, setBusy] = createSignal(false)

  /** The view when it is of ONE kind. */
  function viewOf<K extends View['kind']>(kind: K): Extract<View, { kind: K }> | undefined {
    const current = view()
    return current.kind === kind
      ? current as Extract<View, { kind: K }>
      : undefined
  }

  // Identifies the newest code, so that a slow answer for an earlier one changes nothing.
  let lookup = 0
  onCleanup(() => lookup++)

  function enter(input: string) {
    const previous = normalizeUserCode(code())
    setCode(input)
    const userCode = normalizeUserCode(input)
    // A change of the case or of the hyphen is no new code. The Hub counts wrong codes, so
    // each wrong code goes to it once.
    if (userCode !== previous)
      void lookUp(userCode)
  }

  async function lookUp(userCode: string) {
    const current = ++lookup
    setView({ kind: 'entering' })
    if (userCode.length !== USER_CODE_LENGTH)
      return
    try {
      const machine = await workerClient.getRegistrationApproval({ userCode })
      if (current === lookup)
        setView({ kind: 'found', machine, error: null })
    }
    catch (err) {
      if (current === lookup) {
        setView({
          kind: 'lookupFailed',
          message: formatErrorMessage(err, 'Could not look up the code.'),
          retry: !(err instanceof ConnectError && err.code === Code.NotFound),
        })
      }
    }
  }

  onMount(() => {
    if (props.initialCode)
      enter(props.initialCode)
  })

  async function decide(machine: GetRegistrationApprovalResponse, decision: Decision) {
    const current = lookup
    const userCode = normalizeUserCode(code())
    setBusy(true)
    setView({ kind: 'found', machine, error: null })
    try {
      await (decision === 'approved'
        ? workerClient.approveRegistration({ userCode })
        : workerClient.denyRegistration({ userCode }))
      if (current === lookup)
        setView({ kind: 'decided', decision })
    }
    catch (err) {
      if (current === lookup) {
        setView({
          kind: 'found',
          machine,
          error: formatErrorMessage(err, decision === 'approved'
            ? 'Could not approve the machine.'
            : 'Could not deny the machine.'),
        })
      }
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <div class={styles.approval}>
      <input
        type="text"
        class={styles.codeInput}
        aria-label="Registration code"
        placeholder="ABC-234"
        autocomplete="off"
        autocapitalize="characters"
        spellcheck={false}
        disabled={busy()}
        value={code()}
        data-testid="registration-code-input"
        onInput={e => enter(e.currentTarget.value)}
      />
      <Switch>
        <Match when={viewOf('lookupFailed')}>
          {failed => (
            <div class={styles.failedLookup}>
              <span class={errorText} data-testid="registration-code-error">{failed().message}</span>
              <Show when={failed().retry}>
                <button type="button" class="outline" onClick={() => void lookUp(normalizeUserCode(code()))}>
                  Retry
                </button>
              </Show>
            </div>
          )}
        </Match>
        <Match when={viewOf('found')}>
          {found => (
            <>
              <div class={styles.approvalRequest} data-testid="registration-approval">
                <p class={styles.lead}>{originOf(found().machine)}</p>
                <p class={styles.hint}>
                  Approve only a command that you ran yourself. The machine becomes your Worker,
                  and it can reach your workspaces and your other Workers.
                </p>
                <div class={styles.approvalActions}>
                  <button type="button" class="outline" disabled={busy()} data-testid="deny-registration" onClick={() => void decide(found().machine, 'denied')}>
                    Deny
                  </button>
                  <button type="button" disabled={busy()} data-testid="approve-registration" onClick={() => void decide(found().machine, 'approved')}>
                    Approve
                  </button>
                </div>
              </div>
              <Show when={found().error}>
                {msg => <p class={errorText} data-testid="registration-code-error">{msg()}</p>}
              </Show>
            </>
          )}
        </Match>
        <Match when={viewOf('decided')}>
          {decided => (
            <p class={styles.notice} role="status" data-testid="registration-decision">
              <Show when={decided().decision === 'approved'} fallback="Denied. The machine cannot register with this code.">
                <Icon icon={Check} size="xs" />
                <span>Approved. The command on the machine now finishes the registration.</span>
              </Show>
            </p>
          )}
        </Match>
      </Switch>
    </div>
  )
}
