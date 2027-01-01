import type { Component } from 'solid-js'
import type { AgentRestartAction, StartupCloseAction } from '~/stores/tab.types'
import { Match, Show, Switch } from 'solid-js'
import { StartupCloseButton, StartupErrorBody, StartupSpinner } from '~/components/common/StartupPanel'
import * as startupPanelStyles from '~/components/common/StartupPanel.css'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'

export interface AgentStartupBannerProps {
  restartAction?: AgentRestartAction | undefined
  closeAction?: StartupCloseAction | undefined
  status: AgentStatus | undefined
  providerLabel: string | undefined
  startupError: string | undefined
  startupMessage: string | undefined
  onOpenStartupPrompt?: (() => void) | undefined
  containerClass: string
}

export const AgentStartupBanner: Component<AgentStartupBannerProps> = (props) => {
  const startupLabel = () => props.startupMessage || `Starting ${props.providerLabel ?? 'agent'}…`
  return (
    <Switch>
      <Match when={props.status === AgentStatus.STARTING}>
        <div class={props.containerClass} data-testid="agent-startup-overlay">
          <Show
            when={props.onOpenStartupPrompt}
            fallback={<StartupSpinner label={startupLabel()} />}
          >
            {onOpen => (
              <div class={startupPanelStyles.startupBody}>
                <div class={startupPanelStyles.startupActions}>
                  <StartupSpinner label={startupLabel()} />
                </div>
                <div class={startupPanelStyles.startupActions}>
                  <button
                    type="button"
                    class="outline"
                    data-testid="agent-startup-prompt-open"
                    onClick={() => onOpen()()}
                  >
                    Review Instructions
                  </button>
                </div>
              </div>
            )}
          </Show>
        </div>
      </Match>
      <Match when={props.status === AgentStatus.STARTUP_FAILED}>
        <div
          class={props.containerClass}
          data-testid="agent-startup-error"
          style={{ color: 'var(--danger-text)' }}
        >
          <StartupErrorBody
            title={`${props.providerLabel ?? 'Agent'} failed to start`}
            error={props.startupError ?? ''}
          >
            <Show when={props.restartAction}>
              {action => (
                <button type="button" class="outline" disabled={action().disabled} onClick={() => action().run()}>
                  {action().label}
                </button>
              )}
            </Show>
            <StartupCloseButton action={props.closeAction} />
          </StartupErrorBody>
        </div>
      </Match>
    </Switch>
  )
}
