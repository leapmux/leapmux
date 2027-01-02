import type { Component } from 'solid-js'
import type { SshConnectController } from './createSshConnectController'
import type { ManagedSshHost } from '~/api/sshHosts'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { createMemo, Show } from 'solid-js'
import { Portal } from 'solid-js/web'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { KeyMaterialValue } from '~/components/common/KeyMaterial'
import { Spinner } from '~/components/common/Spinner'
import { SshErrorCode } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { errorText } from '~/styles/shared.css'
import {
  formatKeygenRemoveCommand,
  formatKeygenRemoveEntry,
  formatSshTargetSummary,
  sshHostDisplayName,
} from './sshHostFormat'
import * as styles from './SshHostKeyDialog.css'

export interface SshHostKeyDialogProps {
  mode: 'unknown' | 'changed'
  hostLabel: string
  hostEndpoint: string
  knownHostsEntry?: string
  gatewayName?: string
  actionLabel?: string
  keyType: string
  fingerprint: string
  busy?: boolean
  error?: string | null
  onTrust?: (fingerprint: string) => void
  onClose: () => void
}

export const SshHostKeyDialog: Component<SshHostKeyDialogProps> = (props) => {
  const isChanged = () => props.mode === 'changed'
  const title = () => (isChanged()
    ? 'SSH host key changed'
    : 'Verify SSH Host Key')
  const trustLabel = () => props.actionLabel || 'Trust & Connect'
  const resetHint = () => {
    const gw = props.gatewayName?.trim()
    return gw
      ? `After verifying the key with the server administrator, remove the old entry on gateway "${gw}" (pass -f <file> if using a custom known_hosts file):`
      : 'After verifying the key with the server administrator, remove the old entry on the machine running OpenSSH (pass -f <file> if using a custom known_hosts file):'
  }
  const presentedSummary = createMemo(() =>
    [props.keyType, props.fingerprint].filter(Boolean).join(' '),
  )
  const resetCommand = createMemo(() => {
    const resolvedEntry = props.knownHostsEntry?.trim()
    if (resolvedEntry)
      return formatKeygenRemoveEntry(resolvedEntry)
    return formatKeygenRemoveCommand(props.hostEndpoint || props.hostLabel)
  })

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
                <KeyMaterialValue class={styles.detailValue} testId="ssh-host-key-fingerprint" value={props.fingerprint} />
              </div>
            </>
          )}
        >
          <Alert variant="danger" data-testid="ssh-host-key-changed-warning">
            <div class={styles.alertRow}>
              <Icon icon={ShieldAlert} size="md" aria-hidden="true" />
              <div>
                <strong>{`WARNING: The host key for "${props.hostLabel}" has changed.`}</strong>
                {' '}
                This may indicate a man-in-the-middle attack or a rebuilt server. Connection was refused.
              </div>
            </div>
          </Alert>

          <Show when={presentedSummary()}>
            <div class={styles.detailsList}>
              <span class={styles.detailLabel}>Presented</span>
              <span class={styles.detailValue} data-testid="ssh-host-key-presented">
                {props.keyType}
                <Show when={props.keyType && props.fingerprint}>{' '}</Show>
                <KeyMaterialValue value={props.fingerprint} />
              </span>
            </div>
          </Show>

          <div class={styles.resetSection}>
            <span data-testid="ssh-host-key-reset-hint">{resetHint()}</span>
            <CommandSnippet command={resetCommand()} testId="ssh-host-key-reset-command" />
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
                {trustLabel()}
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

export interface SshConnectKeyDialogProps {
  controller: Pick<
    SshConnectController,
    'keyDialogHost' | 'keyDialogBusy' | 'keyDialogError' | 'trustHostKey' | 'closeKeyDialog'
  >
  gatewayNameOf?: (gatewayWorkerId: string) => string | undefined
  portal?: boolean
}

export const SshConnectKeyDialog: Component<SshConnectKeyDialogProps> = (props) => {
  const renderDialog = (entry: ManagedSshHost) => (
    <SshHostKeyDialog
      mode={entry.host.status?.errorCode === SshErrorCode.HOST_KEY_CHANGED
        ? 'changed'
        : 'unknown'}
      hostLabel={sshHostDisplayName(entry.host)}
      hostEndpoint={formatSshTargetSummary(entry.host)}
      knownHostsEntry={entry.host.status?.hostKey?.knownHostsEntry ?? ''}
      gatewayName={props.gatewayNameOf?.(entry.gatewayWorkerId) ?? ''}
      keyType={entry.host.status?.hostKey?.keyType ?? ''}
      fingerprint={entry.host.status?.hostKey?.fingerprint ?? ''}
      busy={props.controller.keyDialogBusy()}
      error={props.controller.keyDialogError()}
      onTrust={fp => void props.controller.trustHostKey(entry, fp)}
      onClose={() => props.controller.closeKeyDialog()}
    />
  )

  return (
    <Show when={props.controller.keyDialogHost()} keyed>
      {entry => (
        <Show when={props.portal} fallback={renderDialog(entry)}>
          <Portal>
            {renderDialog(entry)}
          </Portal>
        </Show>
      )}
    </Show>
  )
}
