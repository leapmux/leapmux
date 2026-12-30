import type { Component } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { TargetAgentOption, WorkspaceDraftComment } from '~/stores/draftComments.store'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createMemo, Show, useContext } from 'solid-js'
import { AgentProviderIcon } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { SelectMenu } from '~/components/common/SelectMenu'
import { StatusDot } from '~/components/common/StatusDot'
import { Tooltip } from '~/components/common/Tooltip'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import * as styles from './TargetAgentPicker.css'

export interface TargetAgentPickerProps {
  /** Optional source context for smart default resolution (e.g. current file's Worker/checkout). */
  source?: { workerId?: string | undefined, workingDir?: string | undefined } | undefined
  /** Drafts to validate attachment compatibility against (defaults to all workspace drafts). */
  drafts?: readonly WorkspaceDraftComment[] | undefined
  disabled?: boolean | undefined
  testId?: string | undefined
}

export const TargetAgentPicker: Component<TargetAgentPickerProps> = (props) => {
  const draftComments = useContext(DraftCommentsContext)

  const agents = createMemo<readonly TargetAgentOption[]>(() => draftComments?.writableAgents() ?? [])
  const resolved = createMemo(() => draftComments?.resolvedTargetAgent(props.source))

  const hasUnsupported = createMemo(() => {
    const target = resolved()
    if (!draftComments || !target)
      return false
    return draftComments.unsupportedAttachmentsFor(target, props.drafts).length > 0
  })

  const options = createMemo<SelectMenuOption[]>(() =>
    agents().map((agent) => {
      const warnings = draftComments?.unsupportedAttachmentsFor(agent, props.drafts) ?? []
      return {
        value: agent.agentId,
        label: agent.title,
        leading: () => (
          <span class={styles.optionLeading}>
            <StatusDot
              class={agent.isBusy ? styles.dotBusy : styles.dotReady}
              label={agent.isBusy ? 'Busy' : 'Ready'}
              status={agent.isBusy ? 'busy' : 'ready'}
            />
            <AgentProviderIcon provider={agent.agentProvider} size={14} />
          </span>
        ),
        ...(agent.branchLabel
          ? {
              detail: {
                text: () => agent.branchLabel,
                mono: true,
              },
            }
          : {}),
        ...(warnings.length > 0
          ? { tooltip: warnings[0] }
          : {}),
        searchText: [agent.title, agent.branchLabel, agent.workingDir].filter(Boolean).join(' '),
      }
    }),
  )

  return (
    <SelectMenu
      variant="chip"
      ariaLabel="Target Agent"
      emptyLabel="No writable agents"
      options={options()}
      value={resolved()?.agentId ?? ''}
      onChange={id => draftComments?.setSelectedTargetAgentId(id)}
      disabled={props.disabled || agents().length === 0}
      disabledReason={agents().length === 0 ? 'No writable agent in this workspace.' : undefined}
      matchTriggerWidth={false}
      data-testid={props.testId ?? 'target-agent-picker'}
      triggerTestId={`${props.testId ?? 'target-agent-picker'}-trigger`}
      optionTestIdPrefix="target-agent-option"
      triggerContent={resolved()
        ? () => (
            <Show when={resolved()}>
              {target => (
                <span class={styles.triggerContent}>
                  <span class={styles.triggerPrefix}>To:</span>
                  <StatusDot
                    class={target().isBusy ? styles.dotBusy : styles.dotReady}
                    label={target().isBusy ? 'Busy' : 'Ready'}
                    status={target().isBusy ? 'busy' : 'ready'}
                  />
                  <AgentProviderIcon provider={target().agentProvider} size={13} />
                  <span class={styles.triggerTitle}>
                    <ClippedText text={target().title} />
                  </span>
                  <Show when={target().branchLabel}>
                    {branch => <ClippedText text={`· ${branch()}`} class={styles.triggerBranch} />}
                  </Show>
                  <Show when={hasUnsupported()}>
                    <Tooltip text="Some attached files are not supported by this agent.">
                      <span class={styles.warningIcon} data-testid="target-agent-attachment-warning">
                        <Icon icon={TriangleExclamationPoint} size="xs" />
                      </span>
                    </Tooltip>
                  </Show>
                </span>
              )}
            </Show>
          )
        : undefined}
    />
  )
}
