import type { Component } from 'solid-js'
import type { SshTestController } from './createSshTestController'
import type { SshTestResult } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import Check from 'lucide-solid/icons/check'
import CircleCheck from 'lucide-solid/icons/circle-check'
import Copy from 'lucide-solid/icons/copy'
import ExternalLink from 'lucide-solid/icons/external-link'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { useCopyButton } from '~/hooks/useCopyButton'
import { errorText } from '~/styles/shared.css'
import * as styles from './SshHostDialog.css'

export interface SshTestSectionProps {
  controller: SshTestController
  disabled: boolean
}

function remoteProbeSummary(res: SshTestResult): string {
  return [
    [res.remoteOs, res.remoteArch].filter(Boolean).join(' '),
    res.existingWorkerVersion
      ? `leapmux ${res.existingWorkerVersion} installed`
      : 'leapmux not installed (will bootstrap)',
  ].filter(Boolean).join(' \u00B7 ')
}

export const SshTestSection: Component<SshTestSectionProps> = (props) => {
  const { copied: agentSnippetCopied, copy: copyAgentSnippet } = useCopyButton(
    () => props.controller.agentHintSnippet(),
  )

  return (
    <div class={styles.testSection}>
      <Show when={props.controller.showOpenSshUnsupportedWarning()}>
        <Alert variant="warning" data-testid="ssh-openssh-unsupported-warning">
          <div class={styles.alertRow}>
            <Icon icon={ShieldAlert} size="md" aria-hidden="true" />
            <span>
              {`${props.controller.authDiagnostics()?.sshVersion || 'OpenSSH'} does not support interactive SSH authentication (requires OpenSSH 8.5 or newer). Connections run in non-interactive BatchMode=yes.`}
            </span>
          </div>
        </Alert>
      </Show>

      <div class={styles.testActions}>
        <button
          type="button"
          class="outline"
          disabled={props.controller.testing() || props.disabled}
          data-testid="ssh-host-test-button"
          onClick={() => void props.controller.runTest()}
        >
          <Show when={props.controller.testing()}>
            <Spinner />
          </Show>
          Test Connection
        </button>
      </div>

      <Show when={props.controller.testResult()}>
        {res => (
          <div class={styles.testSuccess} data-testid="ssh-host-test-result">
            <Show
              when={props.controller.parkedReady()}
              fallback={(
                <div class={styles.testSuccessHeader}>
                  <Icon icon={CircleCheck} size="sm" aria-hidden="true" />
                  <span>{remoteProbeSummary(res())}</span>
                </div>
              )}
            >
              <div class={`badge compact ${styles.parkedReadyBadge}`} data-variant="success" data-testid="ssh-host-parked-ready">
                <Icon icon={CircleCheck} size="sm" aria-hidden="true" />
                <span>{`Test passed \u00B7 Ready to connect (${props.controller.parkedRemainingSec()}s)`}</span>
              </div>
              <div class={styles.testAgents}>{remoteProbeSummary(res())}</div>
            </Show>
            <Show when={res().detectedAgents.length > 0}>
              <div class={styles.testAgents} data-testid="ssh-host-detected-agents">
                {`Detected agents: ${res().detectedAgents.join(', ')}`}
              </div>
            </Show>
          </div>
        )}
      </Show>

      <Show when={props.controller.testError()}>
        {msg => <div class={errorText} role="alert" data-testid="ssh-host-test-error">{msg()}</div>}
      </Show>

      <Show when={props.controller.showAgentHint()}>
        <div class={styles.agentHintBox} data-testid="ssh-host-agent-hint">
          <span>
            No SSH agent was detected. If your keys live in a password manager (such as 1Password or Secretive), add an
            {' '}
            <code>IdentityAgent</code>
            {' '}
            entry to
            {' '}
            <code>~/.ssh/config</code>
            :
          </span>
          <pre class={styles.agentHintCode} data-testid="ssh-host-agent-hint-code">{props.controller.agentHintSnippet()}</pre>
          <div class={styles.agentHintActions}>
            <button
              type="button"
              class="outline"
              data-testid="ssh-host-copy-agent-snippet"
              onClick={() => void copyAgentSnippet()}
            >
              <Icon
                icon={agentSnippetCopied()
                  ? Check
                  : Copy}
                size="xs"
                aria-hidden="true"
              />
              <span>
                {agentSnippetCopied()
                  ? 'Copied'
                  : 'Copy Snippet'}
              </span>
            </button>
            <button
              type="button"
              class="outline"
              data-testid="ssh-host-open-config"
              onClick={() => void props.controller.openSshConfig()}
            >
              <Icon icon={ExternalLink} size="xs" aria-hidden="true" />
              <span>Open ~/.ssh/config</span>
            </button>
          </div>
        </div>
      </Show>
    </div>
  )
}
