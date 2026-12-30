import type { Component } from 'solid-js'
import type { AgentChoices, RoleAgentDraft } from '~/components/shell/agentChoices'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { useAvailableProviders } from '~/hooks/useAvailableProviders'
import Trash from 'lucide-solid/icons/trash'
import { createMemo, Show } from 'solid-js'
import { DragHandle } from '~/components/common/DragHandle'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { agentLimitAndOptionsSummary, isRoleAgentDraftEmpty } from '~/components/shell/agentChoices'
import { OptionalAgentChoices } from '~/components/shell/OptionalAgentChoices'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { RoleAgentMenu } from './RoleAgentMenu'
import * as styles from './RoleAgentRow.css'

export interface RoleAgentRowProps {
  draft: RoleAgentDraft
  index: number
  total: number
  workerId: () => string
  machine: ReturnType<typeof useAvailableProviders>
  workers: readonly Worker[]
  disabled?: boolean | undefined
  onChange: (next: RoleAgentDraft) => void
  onRemove: () => void
  onMove: (delta: -1 | 1) => void
}

/** One agent row inside **Starts with** in the Role dialog. */
export const RoleAgentRow: Component<RoleAgentRowProps> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- Row identity stays constant for its lifetime.
  const dragRow = createGuardedSortableRow(props.draft.key, undefined, 'y')
  const canReorder = () => props.total >= 2 && !props.disabled
  const catalog = createMemo(() => props.machine.records()?.find(record => record.provider === props.draft.provider))
  const summary = createMemo(() => agentLimitAndOptionsSummary(props.draft, catalog()))
  const canRemove = () => !props.disabled && (props.total > 1 || !isRoleAgentDraftEmpty(props.draft))

  const handleChoicesChange = (next: AgentChoices) => {
    const switchedProvider = next.provider !== props.draft.provider
    props.onChange({
      ...props.draft,
      ...next,
      // Provider-specific extra options belong to the old program.
      options: switchedProvider ? {} : props.draft.options,
    })
  }

  const handleOptionChange = (optionId: string, value: string) => {
    const nextOptions = { ...props.draft.options }
    if (value === '')
      delete nextOptions[optionId]
    else
      nextOptions[optionId] = value
    props.onChange({ ...props.draft, options: nextOptions })
  }

  return (
    <div
      ref={dragRow.ref}
      class={styles.row}
      classList={{ [styles.rowDragging]: dragRow.isActiveDraggable }}
      style={dragRow.style()}
      data-testid={`role-agent-row-${props.index}`}
    >
      <div class={styles.rowTop}>
        <Show when={props.total >= 2}>
          <DragHandle
            visibility="always"
            activators={() => (canReorder() ? dragRow.gripActivators() : undefined)}
            class={styles.handle}
            testId={`role-agent-handle-${props.index}`}
          />
        </Show>
        <OptionalAgentChoices
          choices={props.draft}
          onChange={handleChoicesChange}
          workerId={props.workerId}
          machine={props.machine}
          disabled={props.disabled}
          testIdPrefix={props.total === 1 ? 'agent-choice' : `agent-choice-${props.index}`}
        />
        <div class={styles.rowActions}>
          <RoleAgentMenu
            draft={props.draft}
            index={props.index}
            total={props.total}
            catalog={catalog()}
            workers={props.workers}
            disabled={props.disabled}
            onChangeOption={handleOptionChange}
            onChangeWorkers={workers => props.onChange({ ...props.draft, workers })}
            onChangeSystems={systems => props.onChange({ ...props.draft, systems })}
            onMove={props.onMove}
          />
          <Tooltip text="Remove Agent" ariaLabel>
            <button
              type="button"
              class={styles.removeButton}
              disabled={!canRemove()}
              data-testid={`role-agent-remove-${props.index}`}
              onClick={() => props.onRemove()}
            >
              <Icon icon={Trash} size="xs" />
            </button>
          </Tooltip>
        </div>
      </div>
      <Show when={summary()}>
        {text => (
          <p class={props.total >= 2 ? styles.summaryWithHandle : styles.summary} data-testid={`role-agent-summary-${props.index}`}>
            {text()}
          </p>
        )}
      </Show>
    </div>
  )
}
