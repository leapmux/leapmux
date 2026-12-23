import type { Component } from 'solid-js'
import type { GetRegistrationApprovalResponse } from '~/generated/proto/leapmux/v1/worker_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import Check from 'lucide-solid/icons/check'
import { createSignal, onCleanup, onMount, Show } from 'solid-js'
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

/**
 * Approves the code that `leapmux daemon worker register` prints. The machine that shows
 * the code then becomes a Worker of this account.
 */
export const RegistrationApproval: Component<RegistrationApprovalProps> = (props) => {
  const [code, setCode] = createSignal('')
  const [machine, setMachine] = createSignal<GetRegistrationApprovalResponse | null>(null)
  const [decision, setDecision] = createSignal<'approved' | 'denied' | null>(null)
  const [busy, setBusy] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)

  // Identifies the newest code, so that a slow answer for an earlier one changes nothing.
  let lookup = 0
  onCleanup(() => lookup++)

  async function enter(input: string) {
    const previous = normalizeUserCode(code())
    setCode(input)
    const normalized = normalizeUserCode(input)
    // A change of the case or of the hyphen is no new code. The Hub counts wrong codes, so
    // each code goes to it once.
    if (normalized === previous)
      return
    const current = ++lookup
    setMachine(null)
    setDecision(null)
    setError(null)
    if (normalized.length !== USER_CODE_LENGTH)
      return
    try {
      const found = await workerClient.getRegistrationApproval({ userCode: normalized })
      if (current === lookup)
        setMachine(found)
    }
    catch (err) {
      if (current === lookup)
        setError(formatErrorMessage(err, 'Could not look up the code.'))
    }
  }

  onMount(() => {
    if (props.initialCode)
      void enter(props.initialCode)
  })

  async function decide(next: 'approved' | 'denied') {
    const current = lookup
    const userCode = normalizeUserCode(code())
    setBusy(true)
    setError(null)
    try {
      await (next === 'approved'
        ? workerClient.approveRegistration({ userCode })
        : workerClient.denyRegistration({ userCode }))
      if (current === lookup) {
        setMachine(null)
        setDecision(next)
      }
    }
    catch (err) {
      if (current === lookup) {
        setError(formatErrorMessage(err, next === 'approved'
          ? 'Could not approve the machine.'
          : 'Could not deny the machine.'))
      }
    }
    finally {
      setBusy(false)
    }
  }

  function origin(found: GetRegistrationApprovalResponse): string {
    const address = found.ipAddress || 'the computer of the Hub'
    return found.requestedAt
      ? `A machine at ${address} asked at ${formatLocalDateTime(timestampDate(found.requestedAt))}.`
      : `A machine at ${address} asked.`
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
        onInput={e => void enter(e.currentTarget.value)}
      />
      <Show when={machine()}>
        {found => (
          <div class={styles.approvalRequest} data-testid="registration-approval">
            <p class={styles.lead}>{origin(found())}</p>
            <p class={styles.hint}>
              Approve only a command that you ran yourself. The machine becomes your Worker,
              and it can reach your workspaces and your other Workers.
            </p>
            <div class={styles.approvalActions}>
              <button type="button" class="outline" disabled={busy()} data-testid="deny-registration" onClick={() => void decide('denied')}>
                Deny
              </button>
              <button type="button" disabled={busy()} data-testid="approve-registration" onClick={() => void decide('approved')}>
                Approve
              </button>
            </div>
          </div>
        )}
      </Show>
      <Show when={decision()}>
        {made => (
          <p class={styles.notice} role="status" data-testid="registration-decision">
            <Show when={made() === 'approved'} fallback="Denied. The machine cannot register with this code.">
              <Icon icon={Check} size="xs" />
              <span>Approved. The command on the machine now finishes the registration.</span>
            </Show>
          </p>
        )}
      </Show>
      <Show when={error()}>
        {msg => <p class={errorText} data-testid="registration-code-error">{msg()}</p>}
      </Show>
    </div>
  )
}
