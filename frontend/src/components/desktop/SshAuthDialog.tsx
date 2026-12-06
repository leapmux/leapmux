import type { Component } from 'solid-js'
import type { SshAuthPromptEvent, SshCredentialPersistence } from '~/api/platformBridge'
import type { PillOptions } from '~/components/common/pillOptions'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import KeyRound from 'lucide-solid/icons/key-round'
import Lock from 'lucide-solid/icons/lock'
import ShieldCheck from 'lucide-solid/icons/shield-check'
import { createEffect, createMemo, createSignal, createUniqueId, onMount, Show, untrack } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { KeyMaterialValue } from '~/components/common/KeyMaterial'
import { PillGroup } from '~/components/common/PillGroup'
import { isPillOptions } from '~/components/common/pillOptions'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import {
  SSH_AUTH_PROMPT_KIND_HARDWARE_PIN,
  SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE,
  SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE,
  SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH,
  SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD,
  SSH_CREDENTIAL_PERSISTENCE_ONCE,
  SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING,
  SSH_CREDENTIAL_PERSISTENCE_SESSION,
} from '~/generated/contracts/desktop'
import * as styles from './SshAuthDialog.css'

export interface SshAuthDialogProps {
  prompt: SshAuthPromptEvent
  busy?: boolean
  onSubmit: (secret: string, persistence: SshCredentialPersistence) => void | Promise<void>
  onCancel: () => void
}

function resolveInitialPersistence(prompt: SshAuthPromptEvent): SshCredentialPersistence {
  if (prompt.defaultPersistence === SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING && prompt.allowKeyringPersistence)
    return SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING
  if (prompt.defaultPersistence === SSH_CREDENTIAL_PERSISTENCE_SESSION && prompt.allowSessionPersistence)
    return SSH_CREDENTIAL_PERSISTENCE_SESSION
  return SSH_CREDENTIAL_PERSISTENCE_ONCE
}

export const SshAuthDialog: Component<SshAuthDialogProps> = (props) => {
  const inputId = createUniqueId()
  const [secret, setSecret] = createSignal('')
  const [revealed, setRevealed] = createSignal(false)
  const [persistence, setPersistence] = createSignal<SshCredentialPersistence>(
    untrack(() => resolveInitialPersistence(props.prompt)),
  )
  let secretInputRef: HTMLInputElement | undefined

  // Reset secret and persistence whenever a new prompt ID mounts or replaces the active prompt.
  createEffect(() => {
    const p = props.prompt
    setSecret('')
    setRevealed(false)
    setPersistence(resolveInitialPersistence(p))
  })

  onMount(() => {
    secretInputRef?.focus()
  })

  const isKeyPassphrase = () => props.prompt.kind === SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE
  const isSecurityKeyTouch = () => props.prompt.kind === SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH
  const isHardwarePin = () => props.prompt.kind === SSH_AUTH_PROMPT_KIND_HARDWARE_PIN
  const isServerSecret = () =>
    props.prompt.kind === SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD
    || props.prompt.kind === SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE

  const title = createMemo(() => {
    if (isKeyPassphrase())
      return 'Unlock SSH key'
    if (isSecurityKeyTouch())
      return 'Security key required'
    if (isHardwarePin())
      return 'Security key PIN required'
    return props.prompt.hostLabel
      ? `Sign in to ${props.prompt.hostLabel}`
      : 'Sign in via SSH'
  })

  const primaryLabel = createMemo(() => {
    if (isKeyPassphrase())
      return 'Unlock'
    if (isHardwarePin())
      return 'Continue'
    return 'Sign in'
  })

  const hostSummary = createMemo(() => {
    const host = props.prompt.hostLabel.trim()
    const hop = props.prompt.hopLabel.trim()
    if (host && hop && host !== hop)
      return `${host} (${hop})`
    return host || hop
  })

  const keyPath = () => (props.prompt.keyPath || props.prompt.promptText).trim()
  const keyFingerprint = () => props.prompt.keyFingerprint.trim()

  const inputLabel = createMemo(() => {
    if (isKeyPassphrase())
      return 'Passphrase'
    if (isHardwarePin())
      return props.prompt.promptText.trim() || 'Enter PIN'
    const raw = props.prompt.promptText.trim()
    return raw
      ? `Remote server prompt: ${raw}`
      : 'Password'
  })

  const persistenceOptions = createMemo<PillOptions<SshCredentialPersistence> | null>(() => {
    if (isSecurityKeyTouch() || isHardwarePin())
      return null
    if (!props.prompt.allowSessionPersistence && !props.prompt.allowKeyringPersistence)
      return null
    const opts: Array<{ key: SshCredentialPersistence, label: string }> = [
      { key: SSH_CREDENTIAL_PERSISTENCE_ONCE, label: 'Use once' },
    ]
    if (props.prompt.allowSessionPersistence) {
      opts.push({
        key: SSH_CREDENTIAL_PERSISTENCE_SESSION,
        label: isKeyPassphrase()
          ? 'Until LeapMux quits'
          : 'This session',
      })
    }
    if (props.prompt.allowKeyringPersistence) {
      opts.push({
        key: SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING,
        label: props.prompt.keyringLabel.trim() || 'OS Keyring',
      })
    }
    return isPillOptions(opts)
      ? opts
      : null
  })

  const handleCancel = () => {
    setSecret('')
    setRevealed(false)
    props.onCancel()
  }

  const handleSubmit = async (e: SubmitEvent) => {
    e.preventDefault()
    if (props.busy || isSecurityKeyTouch())
      return
    const currentSecret = secret()
    const currentPersistence = persistenceOptions()
      ? persistence()
      : SSH_CREDENTIAL_PERSISTENCE_ONCE
    try {
      await props.onSubmit(currentSecret, currentPersistence)
    }
    finally {
      setSecret('')
      setRevealed(false)
    }
  }

  return (
    <Dialog
      title={title()}
      class={styles.dialog}
      busy={Boolean(props.busy)}
      data-testid="ssh-auth-dialog"
      onClose={handleCancel}
    >
      <form class={styles.form} onSubmit={e => void handleSubmit(e)}>
        <div class={styles.contextBox} data-testid="ssh-auth-context">
          <Show when={isServerSecret() && props.prompt.hopLabel.trim()}>
            <div class={styles.contextRow}>
              <Icon icon={ShieldCheck} size="sm" />
              <span class={styles.contextLabel}>Verified hop:</span>
              <span class={styles.contextValue}>{props.prompt.hopLabel.trim()}</span>
            </div>
          </Show>
          <Show when={!isServerSecret() && hostSummary()}>
            <div class={styles.contextRow}>
              <Icon icon={Lock} size="sm" />
              <span class={styles.contextLabel}>Host:</span>
              <span class={styles.contextValue}>{hostSummary()}</span>
            </div>
          </Show>
          <Show when={isKeyPassphrase() && keyPath()}>
            <div class={styles.contextRow}>
              <Icon icon={KeyRound} size="sm" />
              <span class={styles.contextLabel}>Key:</span>
              <span class={styles.contextValue}>
                {keyPath()}
                <Show when={keyFingerprint()}>
                  {fingerprint => (
                    <>
                      {' '}
                      (
                      <KeyMaterialValue value={fingerprint()} />
                      )
                    </>
                  )}
                </Show>
              </span>
            </div>
          </Show>
        </div>

        <Show when={isServerSecret() && props.prompt.remoteNotice.trim()}>
          <div class={styles.remoteNoticeBox} data-testid="ssh-auth-remote-notice">
            <div class={styles.remoteNoticeHeader}>Message from remote server</div>
            <pre class={styles.remoteNoticeBody}>{props.prompt.remoteNotice}</pre>
          </div>
        </Show>

        <Show when={isSecurityKeyTouch()}>
          <div class={styles.touchBody} data-testid="ssh-auth-touch-prompt">
            <Spinner size="sm" />
            <div class={styles.touchText}>
              <div>{props.prompt.promptText.trim() || 'Confirm user presence for your security key'}</div>
              <div class={styles.helperNote}>Touch your security key to continue.</div>
            </div>
          </div>
        </Show>

        <Show when={!isSecurityKeyTouch()}>
          <div class={styles.fieldGroup}>
            <label for={inputId} class={styles.fieldLabel}>
              {inputLabel()}
            </label>
            <div class={styles.secretInputRow}>
              <input
                id={inputId}
                ref={secretInputRef}
                class={styles.secretInput}
                type={revealed()
                  ? 'text'
                  : 'password'}
                autocomplete="off"
                spellcheck={false}
                autocapitalize="off"
                autocorrect="off"
                value={secret()}
                disabled={Boolean(props.busy)}
                data-testid="ssh-auth-secret-input"
                onInput={e => setSecret(e.currentTarget.value)}
              />
              <Tooltip
                text={revealed()
                  ? 'Hide value'
                  : 'Show value'}
                ariaLabel={revealed()
                  ? 'Hide value'
                  : 'Show value'}
              >
                <button
                  type="button"
                  class={styles.revealButton}
                  disabled={Boolean(props.busy)}
                  aria-pressed={revealed()}
                  data-testid="ssh-auth-toggle-visibility"
                  onClick={() => setRevealed(prev => !prev)}
                >
                  <Icon
                    icon={revealed()
                      ? EyeOff
                      : Eye}
                    size="sm"
                  />
                </button>
              </Tooltip>
            </div>
          </div>
        </Show>

        <Show when={persistenceOptions()}>
          {options => (
            <div class={styles.fieldGroup} data-testid="ssh-auth-persistence">
              <span class={styles.fieldLabel}>Remember</span>
              <PillGroup
                label="Remember"
                options={options()}
                selectedKey={persistence()}
                disabled={Boolean(props.busy)}
                onSelect={key => setPersistence(key)}
              />
            </div>
          )}
        </Show>

        <Show when={isHardwarePin()}>
          <p class={styles.helperNote} data-testid="ssh-auth-pin-note">
            PINs are used once and never saved.
          </p>
        </Show>

        <Show when={props.prompt.inlineError.trim()}>
          <Alert variant="error" data-testid="ssh-auth-inline-error">
            {props.prompt.inlineError}
          </Alert>
        </Show>

        <footer class={actionsFooter}>
          <button
            type="button"
            class="outline"
            disabled={Boolean(props.busy)}
            data-testid="ssh-auth-cancel"
            onClick={handleCancel}
          >
            Cancel
          </button>
          <Show when={!isSecurityKeyTouch()}>
            <button
              type="submit"
              disabled={Boolean(props.busy)}
              data-testid="ssh-auth-submit"
            >
              <Show when={props.busy}>
                <Spinner size="sm" />
              </Show>
              {primaryLabel()}
            </button>
          </Show>
        </footer>
      </form>
    </Dialog>
  )
}
