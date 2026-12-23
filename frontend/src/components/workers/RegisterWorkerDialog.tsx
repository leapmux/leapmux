import type { Component } from 'solid-js'
import type { ShellKind } from './workerRegistrationCommands'
import type { PillOptions } from '~/components/common/pillOptions'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import ArrowRight from 'lucide-solid/icons/arrow-right'
import Check from 'lucide-solid/icons/check'
import Mail from 'lucide-solid/icons/mail'
import Terminal from 'lucide-solid/icons/terminal'
import { createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { workerClient } from '~/api/clients'
import { getCapabilities } from '~/api/platformBridge'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { Tooltip } from '~/components/common/Tooltip'
import { useAuth } from '~/context/AuthContext'
import { formatErrorMessage } from '~/lib/errors'
import { hubOrigin } from '~/lib/hubSite'
import { getWorkerHubUrl, isEmailEnabled, isSoloMode } from '~/lib/systemInfo'
import { cleanName } from '~/lib/validate'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import { errorText } from '~/styles/shared.css'
import { CommandStep } from './CommandStep'
import * as styles from './RegisterWorkerDialog.css'
import { RegistrationApproval } from './RegistrationApproval'
import { createWorkerArrivalMessage, WorkerArrivalBanner } from './workerArrival'
import { START_COMMAND, workerRegistrationCommand } from './workerRegistrationCommands'
import { LocalWorkerOffer } from './WorkerSetupPanel'

const shellOptions: PillOptions<ShellKind> = [
  { key: 'posix', label: 'POSIX' },
  { key: 'powershell', label: 'PowerShell' },
]

interface RegisterWorkerDialogProps {
  onClose: () => void
  onConnectSsh?: () => void
  /**
   * Live worker list so the dialog can announce newly registered Workers. Undefined until
   * the Workers of the account are known.
   */
  workers?: readonly Worker[] | undefined
  /** Live online SSH-capable gateway Workers for the return-to-SSH handoff. */
  sshGatewayWorkers?: readonly SshGatewayWorker[]
  /**
   * True when opened from zero-gateway `SshHostDialog`. Surfaces an explicit
   * "Continue to SSH" button once an SSH-capable gateway Worker comes online.
   */
  returnToSsh?: boolean
  /** Invoked when the user clicks "Continue to SSH" after a gateway comes online. */
  onContinueToSsh?: () => void
}

export const RegisterWorkerDialog: Component<RegisterWorkerDialogProps> = (props) => {
  let disposed = false
  const auth = useAuth()
  const [error, setError] = createSignal<string | null>(null)
  const [emailing, setEmailing] = createSignal(false)
  const [emailSent, setEmailSent] = createSignal(false)

  const [shell, setShell] = createSignal<ShellKind>('posix')
  const [workerName, setWorkerName] = createSignal('')

  const readySshGateway = createMemo(() => props.sshGatewayWorkers?.[0] ?? null)
  const showSshReady = createMemo(() => Boolean(props.returnToSsh && readySshGateway()))
  const newWorkerMessage = createWorkerArrivalMessage(() => props.workers)
  const arrivalMessage = createMemo(() => {
    const gw = readySshGateway()
    return props.returnToSsh && gw
      ? `${gw.name} is online and ready for SSH.`
      : newWorkerMessage()
  })
  const trustScope = () => auth.workerTrustScope?.() ?? currentWorkerTrustScope()

  const command = createMemo(() => {
    // Prefer the URL the hub advertises (unix:/npipe: in desktop's
    // local-only mode); fall back to the hub origin, which reflects the
    // connected Hub in remote mode and the page origin otherwise.
    const hubUrl = getWorkerHubUrl() || hubOrigin()
    const cleanedName = cleanName(workerName())
    return workerRegistrationCommand({
      hubUrl,
      shell: shell(),
      ...(cleanedName
        ? { workerName: cleanedName }
        : {}),
    })
  })

  const canEmail = createMemo(() => Boolean(auth.user()?.emailVerified))

  onCleanup(() => {
    disposed = true
  })

  async function handleSendEmail() {
    const sent = command()
    if (!sent || !canEmail() || emailing() || emailSent())
      return
    setEmailing(true)
    setError(null)
    try {
      await workerClient.emailRegistrationInstructions({ command: sent })
      if (!disposed && command() === sent)
        setEmailSent(true)
    }
    catch (e) {
      if (!disposed)
        setError(`Failed to send email: ${formatErrorMessage(e)}`)
    }
    finally {
      if (!disposed)
        setEmailing(false)
    }
  }

  return (
    <Dialog title="Register Worker" class={styles.dialog} onClose={props.onClose}>
      <section class={styles.body}>
        <WorkerArrivalBanner message={arrivalMessage()} />

        <Show when={!props.returnToSsh}>
          <LocalWorkerOffer scope={trustScope} />
        </Show>

        <LabeledField label="Worker name">
          <input
            type="text"
            aria-label="Worker name"
            placeholder="Optional (defaults to hostname)"
            maxLength={128}
            value={workerName()}
            data-testid="register-worker-name-input"
            onInput={(e) => {
              setWorkerName(e.currentTarget.value)
              if (emailSent())
                setEmailSent(false)
            }}
          />
        </LabeledField>

        <div class={styles.shellRow} role="radiogroup" aria-label="Shell">
          <PillGroup
            label="Shell"
            selectedKey={shell()}
            onSelect={(next) => {
              setShell(next)
              if (emailSent())
                setEmailSent(false)
            }}
            options={shellOptions}
          />
        </div>
        <Show
          when={command()}
          fallback={(
            <p class={errorText}>
              The Hub address cannot form a safe command. Check the Hub configuration.
            </p>
          )}
        >
          {register => (
            <div class={styles.steps}>
              <CommandStep title="1. Run this command on the machine where the Worker should run." command={register()} copyLabel="Copy the Registration Command" testId="registration-command" />
              <div class={styles.step}>
                <p class={styles.stepTitle}>2. Enter the code that the command prints.</p>
                <RegistrationApproval />
              </div>
              <CommandStep title="3. Start the Worker." command={START_COMMAND} copyLabel="Copy the Start Command" testId="start-command" />
            </div>
          )}
        </Show>

        <Show when={!props.onConnectSsh && !props.returnToSsh && !getCapabilities().localWorker && !isSoloMode() && (props.sshGatewayWorkers?.length ?? 0) === 0}>
          <p class={styles.hint} data-testid="register-worker-ssh-hint">
            Once a Worker is online, you can also connect remote machines over SSH.
          </p>
        </Show>

        <Show when={emailSent()}>
          <p class={styles.notice} data-testid="email-registration-sent" role="status">
            <Icon icon={Check} size="xs" />
            <span>{`Sent to ${auth.user()?.email ?? ''}`}</span>
          </p>
        </Show>

        <Show when={error()}>
          {msg => <p class={errorText}>{msg()}</p>}
        </Show>
      </section>
      <footer class={styles.footer}>
        <Show when={props.onConnectSsh}>
          {onConnectSsh => (
            <button
              type="button"
              class={`outline ${styles.connectSshLink}`}
              data-testid="register-worker-connect-ssh"
              onClick={() => onConnectSsh()()}
            >
              <Icon icon={Terminal} size="xs" />
              <span>Connect over SSH Instead…</span>
            </button>
          )}
        </Show>

        {/* Hide the action when there's no way to send mail: solo mode
            ships without SMTP and the bootstrap user has no email; on
            hub mode, an unconfigured smtp_host means the corresponding
            RPC would return FailedPrecondition. Either way, a
            permanently-disabled button would mislead users — drop it
            entirely. */}
        <Show when={!isSoloMode() && isEmailEnabled()}>
          <Tooltip text={!command()
            ? 'A safe registration command is required before sending email'
            : canEmail()
              ? 'Email this command to your verified address'
              : 'Verify your email to enable this'}
          >
            <button
              type="button"
              class={`outline ${styles.emailButton}`}
              data-testid="email-registration-instructions"
              disabled={!command() || !canEmail() || emailing() || emailSent()}
              onClick={() => void handleSendEmail()}
            >
              <Icon
                icon={emailSent()
                  ? Check
                  : Mail}
                size="xs"
              />
              <span>
                {emailSent()
                  ? 'Sent'
                  : emailing()
                    ? 'Sending…'
                    : 'Send Email'}
              </span>
            </button>
          </Tooltip>
        </Show>

        <button type="button" class="outline" onClick={() => props.onClose()}>
          {arrivalMessage()
            ? 'Close'
            : 'Cancel'}
        </button>

        <Show when={showSshReady() && props.onContinueToSsh}>
          <button
            type="button"
            class={styles.continueSshButton}
            data-testid="register-worker-continue-ssh"
            onClick={() => props.onContinueToSsh?.()}
          >
            <span>Continue to SSH</span>
            <Icon icon={ArrowRight} size="xs" />
          </button>
        </Show>
      </footer>
    </Dialog>
  )
}
