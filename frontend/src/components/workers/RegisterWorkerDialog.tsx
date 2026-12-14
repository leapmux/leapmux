import type { Component } from 'solid-js'
import type { ShellKind } from './workerRegistrationCommands'
import type { PillOptions } from '~/components/common/pillOptions'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import ArrowRight from 'lucide-solid/icons/arrow-right'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import Mail from 'lucide-solid/icons/mail'
import Terminal from 'lucide-solid/icons/terminal'
import { createMemo, createSignal, onCleanup, onMount, Show, untrack } from 'solid-js'
import { workerClient } from '~/api/clients'
import { getCapabilities } from '~/api/platformBridge'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { Tooltip } from '~/components/common/Tooltip'
import { useAuth } from '~/context/AuthContext'
import { useCopyButton } from '~/hooks/useCopyButton'
import { hubOrigin } from '~/lib/hubSite'
import { getWorkerHubUrl, isEmailEnabled, isSoloMode } from '~/lib/systemInfo'
import { cleanName } from '~/lib/validate'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './RegisterWorkerDialog.css'
import { workerRegistrationCommands } from './workerRegistrationCommands'
import { LocalWorkerOffer } from './WorkerSetupPanel'
import { onlineBanner } from './WorkerSetupPanel.css'

const shellOptions: PillOptions<ShellKind> = [
  { key: 'posix', label: 'POSIX' },
  { key: 'powershell', label: 'PowerShell' },
]

interface RegisterWorkerDialogProps {
  onClose: () => void
  onConnectSsh?: () => void
  /** Live worker list so the dialog can announce newly registered Workers. */
  workers?: readonly Worker[]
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

// Cadence (frontend, ms): how often this dialog checks whether the key is
// close enough to expiry to be worth extending. The backend rejects
// extensions while remaining > 2 minutes, so a 30-second tick gives plenty of
// in-window attempts before the 5-minute TTL elapses.
const EXTEND_TICK_MS = 30_000
const EXTEND_THRESHOLD_MS = 2 * 60 * 1000

export const RegisterWorkerDialog: Component<RegisterWorkerDialogProps> = (props) => {
  let disposed = false
  const auth = useAuth()
  const [registrationKey, setRegistrationKey] = createSignal<string | null>(null)
  const [expiresAt, setExpiresAt] = createSignal<Date | null>(null)
  const [error, setError] = createSignal<string | null>(null)
  const [emailing, setEmailing] = createSignal(false)
  const [emailSent, setEmailSent] = createSignal(false)

  const [shell, setShell] = createSignal<ShellKind>('posix')
  const [workerName, setWorkerName] = createSignal('')

  // Capture existing worker IDs once at mount so we announce newly registered
  // Workers coming online without falsely firing for pre-existing reconnects.
  const initialWorkerIds = new Set(untrack(() => (props.workers ?? []).map(w => w.id)))
  const readySshGateway = createMemo(() => props.sshGatewayWorkers?.[0] ?? null)
  const showSshReady = createMemo(() => Boolean(props.returnToSsh && readySshGateway()))
  const newlyOnlineWorker = createMemo(() => (props.workers ?? []).find(w => w.online && !initialWorkerIds.has(w.id)) ?? null)
  const arrivalMessage = createMemo<string | null>(() => {
    const gw = readySshGateway()
    if (props.returnToSsh && gw)
      return `${gw.name} is online and ready for SSH.`
    const added = newlyOnlineWorker()
    if (added) {
      const name = workerInfoStore.getName(added.id)
      return name
        ? `${name} is online.`
        : 'A new Worker is online.'
    }
    return null
  })
  const trustScope = () => auth.workerTrustScope?.() ?? currentWorkerTrustScope()

  const commands = createMemo(() => {
    const k = registrationKey()
    if (!k)
      return null
    // Prefer the URL the hub advertises (unix:/npipe: in desktop's
    // local-only mode); fall back to the hub origin, which reflects the
    // connected Hub in remote mode and the page origin otherwise.
    const hubUrl = getWorkerHubUrl() || hubOrigin()
    const cleanedName = cleanName(workerName())
    return workerRegistrationCommands({
      hubUrl,
      registrationKey: k,
      shell: shell(),
      ...(cleanedName
        ? { workerName: cleanedName }
        : {}),
    })
  })

  // A key or endpoint with characters that cannot form a safe displayed
  // command refuses every clipboard write; the user sees the refusal.
  const { copied: copiedRegister, copy: copyRegister } = useCopyButton(() => commands()?.register ?? '')
  const { copied: copiedStart, copy: copyStart } = useCopyButton(() => commands()?.start ?? '')

  const canEmail = createMemo(() => Boolean(auth.user()?.emailVerified))

  function revokeKey(key: string) {
    // A disconnected Hub can refuse revocation; expiry still releases the key.
    void workerClient.revokeRegistrationKey({ registrationKey: key }).catch(() => {})
  }

  // Cleanup owns a published key. A creation response arriving afterward
  // retains ownership in its continuation and revokes that exact key there.
  onCleanup(() => {
    disposed = true
    const k = registrationKey()
    if (k)
      revokeKey(k)
  })

  // Single onMount with a synchronous timer setup followed by a
  // fire-and-forget IIFE for the key-mint RPC. The shape matters:
  //   - onCleanup(clearInterval) MUST register before any await so it
  //     binds to the component's reactive owner. An `onMount(async …)`
  //     that awaited before onCleanup would lose the binding on
  //     unmount-during-pending and leak the interval.
  //   - The IIFE is fire-and-forget because no other lifecycle work
  //     depends on the create finishing; the timer body checks
  //     registrationKey()/expiresAt() each tick and no-ops until the
  //     signals are populated.
  // Two separate onMount blocks would also work, but combining keeps
  // the timer + the work it depends on (the create that populates the
  // signals it reads) in a single visual unit.
  //
  // Auto-extension loop: only fires inside the last EXTEND_THRESHOLD_MS
  // before expiry. The backend's anti-spam guard refuses earlier calls,
  // so the threshold check on the client only avoids wasted RPCs. The
  // threshold is purposely smaller than the backend's anti-spam buffer
  // — staying inside a single tick avoids alignment edge cases.
  onMount(() => {
    const timer = setInterval(async () => {
      const exp = expiresAt()
      const k = registrationKey()
      if (!exp || !k)
        return
      const remaining = exp.getTime() - Date.now()
      if (remaining > 0 && remaining < EXTEND_THRESHOLD_MS) {
        try {
          const resp = await workerClient.extendRegistrationKey({ registrationKey: k })
          if (!disposed && resp.expiresAt)
            setExpiresAt(timestampDate(resp.expiresAt))
        }
        catch {
          // The next tick will retry. If extension is permanently broken
          // (key was already consumed elsewhere), the user can reopen.
        }
      }
    }, EXTEND_TICK_MS)
    onCleanup(() => clearInterval(timer))

    void (async () => {
      try {
        const resp = await workerClient.createRegistrationKey({})
        if (disposed) {
          if (resp.registrationKey)
            revokeKey(resp.registrationKey)
          return
        }
        if (!resp.registrationKey) {
          setError('The Hub did not return a registration key. Close this dialog and try again.')
          return
        }
        setRegistrationKey(resp.registrationKey)
        if (resp.expiresAt)
          setExpiresAt(timestampDate(resp.expiresAt))
      }
      catch (e) {
        if (!disposed)
          setError(`Failed to create registration key: ${e}`)
      }
    })()
  })

  async function handleSendEmail() {
    const k = registrationKey()
    const command = commands()?.register
    if (!k || !command || !canEmail() || emailing() || emailSent())
      return
    setEmailing(true)
    setError(null)
    try {
      await workerClient.emailRegistrationInstructions({
        registrationKey: k,
        command,
      })
      if (!disposed && commands()?.register === command)
        setEmailSent(true)
    }
    catch (e) {
      if (!disposed)
        setError(`Failed to send email: ${e}`)
    }
    finally {
      if (!disposed)
        setEmailing(false)
    }
  }

  return (
    <Dialog title="Register worker" class={styles.dialog} onClose={props.onClose}>
      <section class={styles.body}>
        <Show when={arrivalMessage()}>
          {msg => (
            <div class={onlineBanner} role="status" data-testid="register-worker-online-banner">
              <Icon icon={Check} size="xs" />
              <span>{msg()}</span>
            </div>
          )}
        </Show>

        <Show when={!props.returnToSsh}>
          <LocalWorkerOffer scope={trustScope} />
        </Show>

        <div class={styles.intro}>
          <p class={styles.lead}>
            Run the command below on the machine where the worker should run.
          </p>
          <p class={styles.hint}>
            Closing this dialog asks the Hub to revoke the key.
            If the Hub cannot be reached, the key expires automatically.
          </p>
        </div>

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

        <Show when={registrationKey()} fallback={<Show when={!error()}><p class={styles.hint}>Generating registration key…</p></Show>}>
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
            when={commands()}
            fallback={(
              <p class={errorText}>
                The Hub address or registration key cannot form a safe command. Check the Hub configuration or generate a new key.
              </p>
            )}
          >
            {cmd => (
              <div class={styles.steps}>
                <div class={styles.step}>
                  <div class={styles.stepHeader}>
                    <p class={styles.stepTitle}>1. Register the worker.</p>
                    <Tooltip text="Copy the registration command" ariaLabel>
                      <button
                        type="button"
                        class={`outline ${styles.copyButton}${copiedRegister()
                          ? ` ${styles.copyButtonCopied}`
                          : ''}`}
                        data-testid="copy-registration-command"
                        onClick={() => void copyRegister()}
                      >
                        <Icon
                          icon={copiedRegister()
                            ? Check
                            : Copy}
                          size="xs"
                        />
                        <span>
                          {copiedRegister()
                            ? 'Copied'
                            : 'Copy'}
                        </span>
                      </button>
                    </Tooltip>
                  </div>
                  <pre class={styles.command} data-testid="registration-command">{cmd().register}</pre>
                </div>

                <div class={styles.step}>
                  <div class={styles.stepHeader}>
                    <p class={styles.stepTitle}>2. After registration succeeds, start the worker.</p>
                    <Tooltip text="Copy the start command" ariaLabel>
                      <button
                        type="button"
                        class={`outline ${styles.copyButton}${copiedStart()
                          ? ` ${styles.copyButtonCopied}`
                          : ''}`}
                        data-testid="copy-start-command"
                        onClick={() => void copyStart()}
                      >
                        <Icon
                          icon={copiedStart()
                            ? Check
                            : Copy}
                          size="xs"
                        />
                        <span>
                          {copiedStart()
                            ? 'Copied'
                            : 'Copy'}
                        </span>
                      </button>
                    </Tooltip>
                  </div>
                  <pre class={styles.command} data-testid="start-command">{cmd().start}</pre>
                </div>

                <p class={styles.hint}>Keep this dialog open until registration completes.</p>
              </div>
            )}
          </Show>
        </Show>

        <Show when={!props.onConnectSsh && !props.returnToSsh && !getCapabilities().localWorker && !isSoloMode() && (props.sshGatewayWorkers?.length ?? 0) === 0}>
          <p class={styles.hint} data-testid="register-worker-ssh-hint">
            Once a worker is online, you can also connect remote machines over SSH.
          </p>
        </Show>

        <Show when={emailSent()}>
          <p class={styles.emailSentNotice} data-testid="email-registration-sent" role="status">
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
              <span>Connect over SSH instead...</span>
            </button>
          )}
        </Show>

        <Show when={registrationKey()}>
          {/* Hide the action when there's no way to send mail: solo mode
              ships without SMTP and the bootstrap user has no email; on
              hub mode, an unconfigured smtp_host means the corresponding
              RPC would return FailedPrecondition. Either way, a
              permanently-disabled button would mislead users — drop it
              entirely. */}
          <Show when={!isSoloMode() && isEmailEnabled()}>
            <Tooltip text={!commands()
              ? 'A safe registration command is required before sending email'
              : canEmail()
                ? 'Email this command to your verified address'
                : 'Verify your email to enable this'}
            >
              <button
                type="button"
                class={`outline ${styles.emailButton}`}
                data-testid="email-registration-instructions"
                disabled={!commands() || !canEmail() || emailing() || emailSent()}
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
                      : 'Send email'}
                </span>
              </button>
            </Tooltip>
          </Show>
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
