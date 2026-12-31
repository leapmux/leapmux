import type { Component } from 'solid-js'
import type { RoleForm } from './roleForm'
import type { RoleAgentDraft } from '~/components/shell/agentChoices'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { closestCenter, DragDropProvider, SortableProvider } from '@thisbeyond/solid-dnd'
import { createMemo, createSignal, createUniqueId, For, Show, useContext } from 'solid-js'
import { NoticeBox } from '~/components/common/NoticeBox'
import { textLabel } from '~/components/common/textParts.css'
import { Tooltip } from '~/components/common/Tooltip'
import { createDragCancelGuard, GuardedPointerSensor } from '~/components/shell/guardedPointerSensor'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import { errorText } from '~/styles/shared.css'
import * as styles from './memory.css'
import { MemoryTextEditor, resolveMemoryCompletionTarget } from './MemoryTextEditor'
import { MemoryViewContext } from './memoryView'
import { RoleAgentRow } from './RoleAgentRow'
import * as rowStyles from './RoleAgentRow.css'

export interface RoleFormFieldsProps {
  form: RoleForm
  workerId: () => string
  workers: readonly Worker[]
  readOnly: boolean
  onSave?: () => void
  /** Also warn when an agent row sets a custom raw permission mode or extra provider options. */
  warnCustomPermissions?: boolean
}

/** Shared Name, When to use it, Instructions, and Starts with fields for RoleDialog and inline role approval editing. */
export const RoleFormFields: Component<RoleFormFieldsProps> = (props) => {
  const id = createUniqueId()
  const view = useContext(MemoryViewContext)
  const machine = useAvailableProviders(() => props.workerId())
  const [whenEl, setWhenEl] = createSignal<HTMLInputElement | undefined>(undefined)
  const whenCompletion = useTextareaCompletion({
    element: whenEl,
    value: () => props.form.whenToUse(),
    setValue: next => props.form.setWhenToUse(next),
    config: () => (props.readOnly
      ? undefined
      : {
          triggers: ['mention', 'emoji', 'character'],
          getTarget: () => resolveMemoryCompletionTarget({ workerId: props.workerId() || undefined }, view),
          prioritizeDurableMentions: true,
          placement: 'below',
        }),
  })

  return (
    <>
      <div>
        <label class={textLabel} for={`${id}-name`}>Name</label>
        <input
          id={`${id}-name`}
          type="text"
          class={styles.field}
          value={props.form.name()}
          readOnly={props.readOnly}
          aria-invalid={props.form.nameTooLong()}
          onInput={e => props.form.setName(e.currentTarget.value)}
        />
        <Show when={props.form.nameTooLong()}>
          <div role="alert" class={errorText}>{`The name is longer than ${MEMORY_LIMITS.roleNameMaxBytes} bytes.`}</div>
        </Show>
      </div>
      <div>
        <label class={textLabel} for={`${id}-when`}>When to use it</label>
        <input
          ref={setWhenEl}
          id={`${id}-when`}
          type="text"
          class={styles.field}
          value={props.form.whenToUse()}
          readOnly={props.readOnly}
          aria-invalid={props.form.whenTooLong()}
          data-testid="role-when-input"
          onInput={e => props.form.setWhenToUse(e.currentTarget.value)}
        />
        <whenCompletion.Popover />
        <p class={styles.muted}>Agents read this when they choose a role for their work.</p>
        <Show when={props.form.whenTooLong()}>
          <div role="alert" class={errorText}>{`This text is longer than ${MEMORY_LIMITS.roleWhenToUseMaxBytes} bytes.`}</div>
        </Show>
      </div>
      <MemoryTextEditor
        label="Instructions"
        initialText={props.form.instructions()}
        maxBytes={MEMORY_LIMITS.instructionsMaxBytes}
        readOnly={props.readOnly}
        autoFocus={false}
        completionTarget={() => ({ workerId: props.workerId() || undefined })}
        onChange={props.form.setInstructions}
        onSave={() => props.onSave?.()}
      />
      <fieldset class={rowStyles.fieldset} disabled={props.readOnly}>
        <legend class={rowStyles.legend}>Starts with</legend>
        {(() => {
          const cancelGuard = createDragCancelGuard()
          return (
            <DragDropProvider
              onDragStart={cancelGuard.onDragStart}
              onDragEnd={cancelGuard.onDragEnd(props.form.handleDragEnd)}
              collisionDetector={closestCenter}
            >
              <GuardedPointerSensor onCancel={cancelGuard.onCancel} />
              <SortableProvider ids={props.form.rowKeys()}>
                <div class={rowStyles.list} data-testid="role-agents-list">
                  <For each={props.form.rowKeys()}>
                    {(key, index) => {
                      const row = createMemo<RoleAgentDraft>(last => props.form.rowByKey().get(key) ?? last!)
                      return (
                        <RoleAgentRow
                          draft={row()}
                          index={index()}
                          total={props.form.rows().length}
                          workerId={props.workerId}
                          machine={machine}
                          workers={props.workers}
                          disabled={props.readOnly}
                          onChange={next => props.form.updateRow(key, next)}
                          onRemove={() => props.form.removeRow(key)}
                          onMove={delta => props.form.moveRow(index(), index() + delta)}
                        />
                      )
                    }}
                  </For>
                </div>
              </SortableProvider>
            </DragDropProvider>
          )
        })()}
        <div class={rowStyles.addButtonWrap}>
          <Tooltip text={props.form.atAgentLimit() ? `A role can have at most ${MEMORY_LIMITS.roleAgentsMax} agents.` : undefined}>
            <button
              type="button"
              class="outline small"
              disabled={props.readOnly || props.form.atAgentLimit()}
              data-testid="role-add-agent"
              onClick={() => props.form.addRow(props.readOnly)}
            >
              Add Agent
            </button>
          </Tooltip>
        </div>
      </fieldset>
      <Show when={props.form.hasBypass()}>
        <NoticeBox warning>With Bypass, the agent runs commands and changes files without a question.</NoticeBox>
      </Show>
      <Show when={props.warnCustomPermissions && !props.form.hasBypass() && props.form.hasCustomPermissions()}>
        <NoticeBox warning>This role sets custom permission modes or agent options. Review them before allowing.</NoticeBox>
      </Show>
      <p class={styles.muted}>
        {props.form.rows().length >= 2
          ? 'One agent: LeapMux takes the first that works on the machine. A council takes them all.'
          : 'Leave a choice on “Not set” to use the last one of the launcher.'}
      </p>
    </>
  )
}
