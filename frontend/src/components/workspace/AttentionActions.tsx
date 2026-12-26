import type { Component } from 'solid-js'
import type { AttentionQueueActions, TabAttentionItem } from './attentionQueue'
import type { AttentionRow } from './attentionRow'
import type { ShortAnswer } from './permissionAnswers'
import type { PermissionPresetChoice } from '~/components/chat/controls/permissionPresets'
import type { ControlRequest } from '~/stores/control.store'
import { createMemo, For, Show } from 'solid-js'
import { controlResponseErrorMessage, invokeControlAction } from '~/components/chat/controls/controlResponseError'
import { respondThenApplyPermissionPreset } from '~/components/chat/controls/permissionPresets'
import { split, splitLabel } from '~/components/common/splitButton.css'
import { Tooltip } from '~/components/common/Tooltip'
import { requestInstanceId } from '~/stores/control.store'
import { AttentionButton } from './AttentionButton'
import { AttentionChoice, AttentionMoreChoices } from './AttentionMoreChoices'
import { permissionSubject } from './attentionQueue'
import { AttentionSnooze } from './AttentionSnooze'
import * as css from './needsAttentionSection.css'
import { allowOnce, denyOnce, permissionOf, presetChoices } from './permissionAnswers'

export interface AttentionActionsProps {
  item: TabAttentionItem
  request: ControlRequest
  row: AttentionRow
  actions: AttentionQueueActions
}

/** What a prompt of an agent asks, and the answers that need no look at the chat. */
export const AttentionActions: Component<AttentionActionsProps> = (props) => {
  const permission = () => permissionOf(props.request)
  const subject = createMemo(() => {
    const shown = permission()
    return shown && permissionSubject(shown)
  })
  /** The permission presets of the agent, or `undefined` while nobody knows them. */
  const presets = createMemo(() => props.actions.permissionPresets(props.request))
  const allow = createMemo(() => allowOnce(props.request))
  const deny = createMemo(() => denyOnce(props.request))
  const choices = createMemo(() => presetChoices(props.request, presets()))
  // A refusal that also ends the turn of the agent has another name in the chat also.
  const denyLabel = () => deny().option?.endsTurn
    ? 'Cancel'
    : 'Deny'
  let allowButton: HTMLElement | undefined

  /** The one way to answer, so that each guard holds for the buttons and for the menu. */
  const send = (button: HTMLButtonElement, id: string, { option }: ShortAnswer, preset: PermissionPresetChoice = 'unspecified') => {
    if (!option)
      return
    const { actions, request } = props
    const controller = presets()
    const delivery = props.row.run(button, id, async () => {
      try {
        return await actions.answer(request, option)
      }
      catch (error) {
        throw new Error(controlResponseErrorMessage(error), { cause: error })
      }
    })
    // The entry is free again when the agent has the answer. The preset can take a restart of the
    // agent, and the next prompt must not wait for it.
    if (delivery)
      invokeControlAction(() => respondThenApplyPermissionPreset(delivery, controller, preset))
  }

  return (
    <div class={css.request}>
      <Show when={subject()}>
        {text => (
          <Tooltip text={text()} showWhen="clipped">
            <code class={css.subject} data-testid="needs-attention-subject">{text()}</code>
          </Tooltip>
        )}
      </Show>
      <div class={css.actions} data-testid="needs-attention-actions">
        {/* Without an event of the tab, the Worker cannot hide the entry. */}
        <Show when={(props.item.tab.attentionSeq ?? 0n) > 0n}>
          <AttentionSnooze row={props.row} onSnooze={until => props.actions.snooze(props.item, until)} />
        </Show>
        <Show when={permission()}>
          <AttentionButton id="deny" row={props.row} label={denyLabel()} refusal={deny().refusal} look="danger" onPress={button => send(button, 'deny', deny())} />
          {/* The button stays the same element when the presets arrive, so it keeps the focus. */}
          <div ref={(element) => { allowButton = element }} class={split} role="group" aria-label="Allow">
            <AttentionButton
              id="allow"
              row={props.row}
              label="Allow"
              hint="Allow only this request"
              refusal={allow().refusal}
              class={choices().length > 0
                ? splitLabel
                : undefined}
              onPress={button => send(button, 'allow', allow())}
            />
            <Show when={choices().length > 0}>
              <AttentionMoreChoices
                label="More Ways to Allow"
                refusal={allow().refusal}
                class={css.action}
                disabled={props.row.pressed() !== undefined}
                settling={props.row.settling()}
                testId="needs-attention-allow"
                anchor={() => allowButton}
                align="end"
                subject={requestInstanceId(props.request)}
              >
                <For each={choices()}>
                  {choice => (
                    <AttentionChoice row={props.row} onChoose={button => send(button, 'allow', allow(), choice.preset)}>{choice.label}</AttentionChoice>
                  )}
                </For>
              </AttentionMoreChoices>
            </Show>
          </div>
        </Show>
      </div>
    </div>
  )
}
