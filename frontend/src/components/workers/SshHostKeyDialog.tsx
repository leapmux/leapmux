import type { Component } from 'solid-js'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { createMemo, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { errorText } from '~/styles/shared.css'
import * as styles from './SshHostKeyDialog.css'

export interface SshHostKeyDialogProps {
  mode: 'unknown' | 'changed'
  hostLabel: string
  hostEndpoint: string
  keyType: string
  fingerprint: string
  busy?: boolean
  error?: string | null
  onTrust?: (fingerprint: string) => void
  onClose: () => void
}

const IPV6_BRACKETED_PORT_RE = /^\[([^\]]+)\]:(\d+)$/
const HOST_PORT_RE = /^([^:]+):(\d+)$/
const SAFE_HOST_TOKEN_RE = /^[\w.:\-[\]]+$/

/**
 * Formats an `ssh-keygen -R <entry>` command for a host endpoint, stripping any
 * `ssh://` scheme or `user@` prefix and bracketing non-22 ports the way OpenSSH
 * stores them in `known_hosts`.
 */
export function formatKeygenRemoveCommand(hostEndpoint: string): string {
  let raw = hostEndpoint.trim()
  if (raw.startsWith('ssh://'))
    raw = raw.slice('ssh://'.length)
  const slashIdx = raw.indexOf('/')
  if (slashIdx >= 0)
    raw = raw.slice(0, slashIdx)
  const atIdx = raw.lastIndexOf('@')
  if (atIdx >= 0)
    raw = raw.slice(atIdx + 1)

  let entry = raw
  const v6Match = IPV6_BRACKETED_PORT_RE.exec(raw)
  if (v6Match) {
    const host = v6Match[1]!
    const port = Number.parseInt(v6Match[2]!, 10)
    entry = port === 22
      ? host
      : `[${host}]:${port}`
  }
  else {
    const hpMatch = HOST_PORT_RE.exec(raw)
    if (hpMatch) {
      const host = hpMatch[1]!
      const port = Number.parseInt(hpMatch[2]!, 10)
      entry = port === 22
        ? host
        : `[${host}]:${port}`
    }
  }

  if (!entry)
    return 'ssh-keygen -R <host>'
  const needsQuoting = entry.includes('[') || !SAFE_HOST_TOKEN_RE.test(entry)
  if (!needsQuoting)
    return `ssh-keygen -R ${entry}`
  return `ssh-keygen -R '${entry.replaceAll('\'', '\'\\\'\'')}'`
}

export const SshHostKeyDialog: Component<SshHostKeyDialogProps> = (props) => {
  const isChanged = () => props.mode === 'changed'
  const title = () => (isChanged()
    ? 'SSH host key changed'
    : 'Verify SSH host key')
  const presentedSummary = createMemo(() =>
    [props.keyType, props.fingerprint].filter(Boolean).join(' '),
  )
  const resetCommand = createMemo(() => formatKeygenRemoveCommand(props.hostEndpoint || props.hostLabel))

  return (
    <Dialog
      title={title()}
      class={styles.dialog}
      busy={props.busy ?? false}
      data-testid="ssh-host-key-dialog"
      onClose={props.onClose}
    >
      <section class={styles.body}>
        <Show
          when={isChanged()}
          fallback={(
            <>
              <p>
                {`First time connecting to "${props.hostLabel}". Confirm the server fingerprint before trusting this host.`}
              </p>
              <div class={styles.detailsList}>
                <span class={styles.detailLabel}>Host</span>
                <span class={styles.detailValue} data-testid="ssh-host-key-host">
                  {props.hostEndpoint || props.hostLabel}
                </span>
                <span class={styles.detailLabel}>Key type</span>
                <span class={styles.detailValue} data-testid="ssh-host-key-type">
                  {props.keyType || 'unknown'}
                </span>
                <span class={styles.detailLabel}>Fingerprint</span>
                <code class={styles.detailValue} data-testid="ssh-host-key-fingerprint">
                  {props.fingerprint}
                </code>
              </div>
            </>
          )}
        >
          <div class={styles.dangerCallout} role="alert" data-testid="ssh-host-key-changed-warning">
            <Icon icon={ShieldAlert} size="md" aria-hidden="true" />
            <div>
              <strong>{`WARNING: The host key for "${props.hostLabel}" has changed.`}</strong>
              {' '}
              This may indicate a man-in-the-middle attack or a rebuilt server. Connection was refused.
            </div>
          </div>

          <Show when={presentedSummary()}>
            <div class={styles.detailsList}>
              <span class={styles.detailLabel}>Presented</span>
              <code class={styles.detailValue} data-testid="ssh-host-key-presented">
                {presentedSummary()}
              </code>
            </div>
          </Show>

          <div class={styles.resetSection}>
            <span>To reset after verifying the server administrator&apos;s key:</span>
            <pre class={styles.command} data-testid="ssh-host-key-reset-command">{resetCommand()}</pre>
          </div>
        </Show>

        <Show when={props.error}>
          {msg => <p class={errorText} role="alert" data-testid="ssh-host-key-error">{msg()}</p>}
        </Show>
      </section>

      <footer class={actionsFooter}>
        <Show
          when={isChanged()}
          fallback={(
            <>
              <button
                type="button"
                class="outline"
                disabled={props.busy}
                data-testid="ssh-host-key-cancel"
                onClick={() => props.onClose()}
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={props.busy || !props.fingerprint}
                data-testid="ssh-host-key-trust"
                onClick={() => props.onTrust?.(props.fingerprint)}
              >
                <Show when={props.busy}>
                  <Spinner />
                </Show>
                Trust &amp; connect
              </button>
            </>
          )}
        >
          <button
            type="button"
            class="outline"
            data-testid="ssh-host-key-close"
            onClick={() => props.onClose()}
          >
            Close
          </button>
        </Show>
      </footer>
    </Dialog>
  )
}
