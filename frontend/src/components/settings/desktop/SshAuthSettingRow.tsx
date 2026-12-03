import type { Component } from 'solid-js'
import type {
  SshAgentSource,
  SshAuthDiagnostics,
  SshAuthSettings,
  SshKeyIdleTimeout,
  SshKeyMaxLifetime,
} from '~/api/platformBridge'
import type { PillOptions } from '~/components/common/pillOptions'
import Lock from 'lucide-solid/icons/lock'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { createSignal, onCleanup, onMount, Show } from 'solid-js'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { PillGroup } from '~/components/common/PillGroup'
import { Spinner } from '~/components/common/Spinner'
import {
  SSH_AGENT_SOURCE_LOGIN_SHELL,
  SSH_AGENT_SOURCE_NONE,
  SSH_AGENT_SOURCE_OS_DEFAULT,
  SSH_AGENT_SOURCE_PROCESS_ENV,
  SSH_AGENT_SOURCE_SSH_CONFIG,
  SSH_KEY_IDLE_TIMEOUT_1H,
  SSH_KEY_IDLE_TIMEOUT_4H,
  SSH_KEY_IDLE_TIMEOUT_15M,
  SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT,
  SSH_KEY_MAX_LIFETIME_4H,
  SSH_KEY_MAX_LIFETIME_8H,
  SSH_KEY_MAX_LIFETIME_12H,
  SSH_KEY_MAX_LIFETIME_UNTIL_QUIT,
} from '~/generated/contracts/desktop'
import { formatErrorMessage } from '~/lib/errors'
import { errorText } from '~/styles/shared.css'
import * as styles from './SshAuthSettingRow.css'

const IDLE_TIMEOUT_OPTIONS: PillOptions<SshKeyIdleTimeout> = [
  { key: SSH_KEY_IDLE_TIMEOUT_15M, label: '15 min' },
  { key: SSH_KEY_IDLE_TIMEOUT_1H, label: '1 hour' },
  { key: SSH_KEY_IDLE_TIMEOUT_4H, label: '4 hours' },
  { key: SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT, label: 'Until quit' },
]

const MAX_LIFETIME_OPTIONS: PillOptions<SshKeyMaxLifetime> = [
  { key: SSH_KEY_MAX_LIFETIME_4H, label: '4 hours' },
  { key: SSH_KEY_MAX_LIFETIME_8H, label: '8 hours' },
  { key: SSH_KEY_MAX_LIFETIME_12H, label: '12 hours' },
  { key: SSH_KEY_MAX_LIFETIME_UNTIL_QUIT, label: 'Until quit' },
]

const AGENT_SOURCE_LABELS: Record<SshAgentSource, string> = {
  [SSH_AGENT_SOURCE_NONE]: 'Not detected',
  [SSH_AGENT_SOURCE_SSH_CONFIG]: 'SSH config IdentityAgent',
  [SSH_AGENT_SOURCE_LOGIN_SHELL]: 'Login shell SSH_AUTH_SOCK',
  [SSH_AGENT_SOURCE_PROCESS_ENV]: 'Process SSH_AUTH_SOCK',
  [SSH_AGENT_SOURCE_OS_DEFAULT]: 'OS default SSH agent',
}

function formatOpenSshStatus(diag: SshAuthDiagnostics): string {
  if (!diag.sshAvailable)
    return 'Not found in PATH'
  const version = diag.sshVersion || 'OpenSSH'
  return diag.interactiveSupported
    ? `${version} (interactive supported)`
    : `${version} (requires OpenSSH 8.5+)`
}

function formatAgentSourceLabel(diag: SshAuthDiagnostics): string {
  return AGENT_SOURCE_LABELS[diag.agentSource] ?? 'Not detected'
}

function formatKeyringStatus(diag: SshAuthDiagnostics): string {
  const label = diag.keyringLabel || 'OS keyring'
  if (diag.keyringAvailable)
    return `${label} (available)`
  return diag.keyringUnavailableReason
    ? `${label} (unavailable: ${diag.keyringUnavailableReason})`
    : `${label} (unavailable)`
}

function formatUnlockedSummary(diag: SshAuthDiagnostics | null): string {
  const keys = diag?.unlockedKeyCount ?? 0
  const passwords = diag?.sessionPasswordCount ?? 0
  const keyWord = keys === 1
    ? 'key'
    : 'keys'
  const passwordWord = passwords === 1
    ? 'password'
    : 'passwords'
  return `Unlocked: ${keys} ${keyWord} \u00B7 ${passwords} ${passwordWord}`
}

/**
 * Custom Preferences -> Desktop row for device-local interactive SSH
 * authentication settings, live unlocked credential status, and SSH
 * diagnostics.
 */
export const SshAuthSettingRow: Component = () => {
  const available = () => getCapabilities().sshInteractiveAuth
  const [settings, setSettings] = createSignal<SshAuthSettings | null>(null)
  const [diagnostics, setDiagnostics] = createSignal<SshAuthDiagnostics | null>(null)
  const [busy, setBusy] = createSignal(false)
  const [refreshing, setRefreshing] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)

  let disposed = false
  let settingsSeq = 0
  let activeRefreshes = 0
  let activeMutations = 0
  let unlistenState: (() => void) | undefined

  async function loadSettings(refreshDiagnostics: boolean): Promise<void> {
    const seq = ++settingsSeq
    if (refreshDiagnostics) {
      activeRefreshes++
      setRefreshing(true)
    }
    setError(null)
    try {
      const state = await platformBridge.getSshAuthSettings(refreshDiagnostics)
      if (disposed || seq !== settingsSeq)
        return
      setSettings(state.settings)
      setDiagnostics(state.diagnostics)
    }
    catch (err) {
      if (!disposed && seq === settingsSeq)
        setError(formatErrorMessage(err, 'Failed to load SSH authentication settings.'))
    }
    finally {
      if (refreshDiagnostics) {
        activeRefreshes--
        if (!disposed && activeRefreshes === 0)
          setRefreshing(false)
      }
    }
  }

  async function applySettings(next: SshAuthSettings): Promise<void> {
    const seq = ++settingsSeq
    activeMutations++
    setBusy(true)
    setError(null)
    try {
      const state = await platformBridge.updateSshAuthSettings(next)
      if (disposed || seq !== settingsSeq)
        return
      setSettings(state.settings)
      setDiagnostics(state.diagnostics)
    }
    catch (err) {
      if (!disposed && seq === settingsSeq)
        setError(formatErrorMessage(err, 'Failed to update SSH authentication settings.'))
    }
    finally {
      activeMutations--
      if (!disposed && activeMutations === 0)
        setBusy(false)
    }
  }

  async function handleLockNow(): Promise<void> {
    const seq = ++settingsSeq
    activeMutations++
    setBusy(true)
    setError(null)
    try {
      const nextDiag = await platformBridge.lockSshCredentials()
      if (!disposed && seq === settingsSeq)
        setDiagnostics(nextDiag)
    }
    catch (err) {
      if (!disposed && seq === settingsSeq)
        setError(formatErrorMessage(err, 'Failed to lock SSH credentials.'))
    }
    finally {
      activeMutations--
      if (!disposed && activeMutations === 0)
        setBusy(false)
    }
  }

  function toggleBooleanSetting(
    key: 'interactiveAuthEnabled' | 'lockOnSleepOrScreenLock',
    input: HTMLInputElement,
  ): void {
    const current = settings()
    if (!current)
      return
    const nextValue = input.checked
    void applySettings({
      ...current,
      [key]: nextValue,
    }).finally(() => {
      if (!disposed)
        input.checked = settings()?.[key] ?? current[key]
    })
  }

  onMount(() => {
    if (!available())
      return
    void loadSettings(false)
    void platformBridge.onSshAuthStateChanged((nextDiag) => {
      if (!disposed)
        setDiagnostics(nextDiag)
    })
      .then((unlisten) => {
        if (disposed)
          unlisten()
        else
          unlistenState = unlisten
      })
      .catch(() => {})
  })

  onCleanup(() => {
    disposed = true
    unlistenState?.()
    unlistenState = undefined
  })

  return (
    <Show when={available()}>
      <div class={styles.container} data-testid="ssh-auth-setting">
        <div class={styles.switchRow}>
          <span class={styles.switchLabel}>Enable interactive SSH prompts</span>
          <input
            type="checkbox"
            role="switch"
            aria-label="Interactive SSH authentication"
            data-testid="ssh-auth-enabled-toggle"
            checked={settings()?.interactiveAuthEnabled ?? true}
            disabled={busy() || settings() === null}
            onChange={e => toggleBooleanSetting('interactiveAuthEnabled', e.currentTarget)}
          />
        </div>

        <Show when={settings()?.interactiveAuthEnabled}>
          <div class={styles.sectionGroup} data-testid="ssh-auth-active-controls">
            <div class={styles.fieldBlock}>
              <span class={styles.fieldLabel}>Idle timeout</span>
              <span class={styles.fieldHelp}>Expires unlocked keys after this period with no connected host using them.</span>
              <PillGroup
                label="Idle timeout"
                options={IDLE_TIMEOUT_OPTIONS}
                selectedKey={settings()!.idleTimeout}
                disabled={busy()}
                small
                onSelect={(idleTimeout) => {
                  const current = settings()
                  if (!current || current.idleTimeout === idleTimeout)
                    return
                  void applySettings({ ...current, idleTimeout })
                }}
              />
            </div>

            <div class={styles.fieldBlock}>
              <span class={styles.fieldLabel}>Maximum key lifetime</span>
              <PillGroup
                label="Maximum key lifetime"
                options={MAX_LIFETIME_OPTIONS}
                selectedKey={settings()!.maxLifetime}
                disabled={busy()}
                small
                onSelect={(maxLifetime) => {
                  const current = settings()
                  if (!current || current.maxLifetime === maxLifetime)
                    return
                  void applySettings({ ...current, maxLifetime })
                }}
              />
            </div>

            <div class={styles.switchRow}>
              <span class={styles.switchLabel}>Lock on sleep or screen lock</span>
              <input
                type="checkbox"
                role="switch"
                aria-label="Lock on sleep or screen lock"
                data-testid="ssh-auth-lock-on-sleep-toggle"
                checked={settings()!.lockOnSleepOrScreenLock}
                disabled={busy()}
                onChange={e => toggleBooleanSetting('lockOnSleepOrScreenLock', e.currentTarget)}
              />
            </div>

            <div class={styles.summaryRow}>
              <span class={styles.summaryText} data-testid="ssh-auth-unlocked-summary">
                {formatUnlockedSummary(diagnostics())}
              </span>
              <button
                type="button"
                class="outline"
                disabled={busy()}
                data-testid="ssh-auth-lock-now"
                onClick={() => void handleLockNow()}
              >
                <span class={styles.buttonContent}>
                  <Icon icon={Lock} size="xs" aria-hidden="true" />
                  <span>Lock now</span>
                </span>
              </button>
            </div>
          </div>
        </Show>

        <div class={styles.diagnosticsCard} data-testid="ssh-auth-diagnostics">
          <div class={styles.diagnosticsHeader}>
            <span class={styles.diagnosticsTitle}>Diagnostics</span>
            <button
              type="button"
              class="outline"
              disabled={refreshing() || busy()}
              data-testid="ssh-auth-refresh-diagnostics"
              onClick={() => void loadSettings(true)}
            >
              <span class={styles.buttonContent}>
                <Show
                  when={refreshing()}
                  fallback={<Icon icon={RefreshCw} size="xs" aria-hidden="true" />}
                >
                  <Spinner size="xs" />
                </Show>
                <span>Refresh</span>
              </span>
            </button>
          </div>

          <Show when={diagnostics()?.sshAvailable && !diagnostics()?.interactiveSupported}>
            <Alert variant="warning" data-testid="ssh-auth-openssh-warning">
              <div class={styles.alertRow}>
                <Icon icon={ShieldAlert} size="sm" aria-hidden="true" />
                <span>
                  {`${diagnostics()?.sshVersion || 'OpenSSH'} is older than OpenSSH 8.5. Interactive SSH prompts require OpenSSH 8.5 or newer; connections currently run in BatchMode=yes.`}
                </span>
              </div>
            </Alert>
          </Show>

          <Show
            when={diagnostics()}
            fallback={<span class={styles.fieldHelp}>Loading SSH diagnostics...</span>}
          >
            {diag => (
              <ul class={styles.diagnosticsList}>
                <li data-testid="ssh-auth-diag-openssh">
                  <span class={styles.diagnosticKey}>OpenSSH: </span>
                  <span>{formatOpenSshStatus(diag())}</span>
                </li>
                <li data-testid="ssh-auth-diag-agent">
                  <span class={styles.diagnosticKey}>SSH agent: </span>
                  <span>{formatAgentSourceLabel(diag())}</span>
                  <Show when={diag().agentDetail}>
                    {' ('}
                    <code class={styles.diagnosticCode}>{diag().agentDetail}</code>
                    )
                  </Show>
                </li>
                <li data-testid="ssh-auth-diag-keyring">
                  <span class={styles.diagnosticKey}>OS keyring: </span>
                  <span>{formatKeyringStatus(diag())}</span>
                </li>
              </ul>
            )}
          </Show>
        </div>

        <Show when={error()}>
          {msg => <div class={errorText} role="alert" data-testid="ssh-auth-error">{msg()}</div>}
        </Show>
      </div>
    </Show>
  )
}
