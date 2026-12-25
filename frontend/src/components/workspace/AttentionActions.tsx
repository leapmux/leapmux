import type { Component, JSX } from 'solid-js'
import type { ShortAnswer } from './permissionAnswers'
import type { PermissionPresetChoice } from '~/components/chat/controls/permissionPresets'
import type { PermissionOption } from '~/components/chat/model/controlPrompt'
import type { PermissionPresetController } from '~/components/chat/providerSettings'
import type { ControlRequest } from '~/stores/control.store'
import AlarmClock from 'lucide-solid/icons/alarm-clock'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createEffect, createMemo, For, on, Show } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { requestInstanceId } from '~/stores/control.store'
import { permissionSubject } from './attentionQueue'
import * as css from './needsAttentionSection.css'
import { allowOnce, denyOnce, permissionOf, presetChoices } from './permissionAnswers'
import { DEFAULT_SNOOZE, DEFAULT_SNOOZE_NAME, SNOOZE_CHOICES } from './snoozeTimes'

export interface AttentionActionsProps {
  request: ControlRequest
  /** The permission presets of the agent, or `undefined` while nobody knows them. */
  presets: PermissionPresetController | undefined
  /** An answer or a snooze of this entry is on its way. */
  busy: boolean
  /** The entries just moved, so a click can hit an entry that the user did not mean. */
  settling: boolean
  /** The Worker knows no event of the tab yet, so it cannot hide the entry. */
  canSnooze: boolean
  /** Send an option, and select `preset` after the agent has it. */
  onAnswer: (button: HTMLButtonElement, option: PermissionOption, preset: PermissionPresetChoice) => void
  onSnooze: (button: HTMLButtonElement, until: Date) => void
}

interface MoreChoicesProps {
  /** The name of the button and of its menu. */
  label: string
  /** Why the menu is off, or `undefined` when it is on. */
  refusal?: string | undefined
  class?: string
  disabled: boolean
  settling?: boolean
  testId: string
  /** The whole split button, which the menu lines up with. */
  anchor: () => HTMLElement | undefined
  /** The edge of the split button that the menu lines up with, so that the menu does not cover the chat beside the sidebar. */
  align: 'start' | 'end'
  /** The menu closes when this changes, because its entries then act on something else. */
  subject?: string
  children: JSX.Element
}

/** The second half of a split button: a chevron that opens the other forms of the action. */
const MoreChoices: Component<MoreChoicesProps> = (props) => {
  let menu: HTMLElement | undefined
  createEffect(on(() => props.subject, () => {
    if (menu?.matches(':popover-open'))
      menu.hidePopover()
  }, { defer: true }))

  return (
    <DropdownMenu
      aria-label={props.label}
      data-testid={`${props.testId}-menu`}
      anchorRef={props.anchor}
      placement={{ align: props.align }}
      popoverRef={(element) => { menu = element }}
      trigger={trigger => (
        <Tooltip text={props.refusal ?? props.label} ariaLabel={props.label}>
          <button
            ref={trigger.ref}
            type="button"
            class={`${props.class ?? ''} ${css.action} ${css.splitChevron}`}
            aria-haspopup="menu"
            aria-expanded={trigger['aria-expanded']}
            disabled={props.disabled || props.refusal !== undefined}
            aria-disabled={props.settling || undefined}
            data-testid={`${props.testId}-choose`}
            onPointerDown={() => {
              if (!props.settling)
                trigger.onPointerDown()
            }}
            onClick={() => {
              if (!props.settling)
                trigger.onClick()
            }}
          >
            <Icon icon={ChevronDown} size="xs" />
          </button>
        </Tooltip>
      )}
    >
      {props.children}
    </DropdownMenu>
  )
}

/** What an entry of the queue asks, and the answers that need no look at the chat. */
export const AttentionActions: Component<AttentionActionsProps> = (props) => {
  const permission = () => permissionOf(props.request)
  const subject = createMemo(() => {
    const shown = permission()
    return shown && permissionSubject(shown)
  })
  const allow = createMemo(() => allowOnce(props.request))
  const deny = createMemo(() => denyOnce(props.request))
  const choices = createMemo(() => presetChoices(props.request, props.presets))
  // A refusal that also ends the turn of the agent has another name in the chat also.
  const denyLabel = () => deny().option?.endsTurn
    ? 'Cancel'
    : 'Deny'
  let snoozeButton: HTMLElement | undefined
  let allowButton: HTMLElement | undefined

  /** The one way to answer, so that each guard holds for the buttons and for the menu. */
  const send = (button: HTMLButtonElement, { option }: ShortAnswer, preset: PermissionPresetChoice = 'unspecified') => {
    if (option && !props.busy && !props.settling)
      props.onAnswer(button, option, preset)
  }

  const answerButton = (options: {
    label: () => string
    /** What the tooltip says while the button is on. */
    hint?: string
    answer: () => ShortAnswer
    class: () => string
    danger?: boolean
    testId: string
  }) => (
    <Tooltip text={options.answer().refusal ?? options.hint}>
      <button
        type="button"
        class={`${options.class()} ${css.action}`}
        data-variant={options.danger
          ? 'danger'
          : undefined}
        disabled={props.busy || options.answer().refusal !== undefined}
        aria-disabled={props.settling || undefined}
        data-testid={options.testId}
        onClick={event => send(event.currentTarget, options.answer())}
      >
        {options.label()}
      </button>
    </Tooltip>
  )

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
        <Show when={props.canSnooze}>
          <div ref={(element) => { snoozeButton = element }} class={css.splitStart} role="group" aria-label="Snooze">
            <Tooltip text={DEFAULT_SNOOZE_NAME} ariaLabel>
              <button
                type="button"
                class={`outline ${css.action} ${css.iconAction} ${css.splitLabel}`}
                disabled={props.busy}
                data-testid="needs-attention-snooze"
                onClick={event => props.onSnooze(event.currentTarget, DEFAULT_SNOOZE.until(new Date()))}
              >
                <Icon icon={AlarmClock} size="xs" />
              </button>
            </Tooltip>
            <MoreChoices
              label="Choose How Long"
              class="outline"
              disabled={props.busy}
              testId="needs-attention-snooze"
              anchor={() => snoozeButton}
              align="start"
            >
              <For each={SNOOZE_CHOICES}>
                {choice => (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={event => props.onSnooze(event.currentTarget, choice.until(new Date()))}
                  >
                    {choice.label}
                  </button>
                )}
              </For>
            </MoreChoices>
          </div>
        </Show>
        <Show when={permission()}>
          {answerButton({ label: denyLabel, answer: deny, class: () => 'outline', danger: true, testId: 'needs-attention-deny' })}
          {/* The button stays the same element when the presets arrive, so it keeps the focus. */}
          <div ref={(element) => { allowButton = element }} class={css.split} role="group" aria-label="Allow">
            {answerButton({
              label: () => 'Allow',
              hint: 'Allow only this request',
              answer: allow,
              class: () => choices().length > 0
                ? css.splitLabel
                : '',
              testId: 'needs-attention-allow',
            })}
            <Show when={choices().length > 0}>
              <MoreChoices
                label="More Ways to Allow"
                refusal={allow().refusal}
                disabled={props.busy}
                settling={props.settling}
                testId="needs-attention-allow"
                anchor={() => allowButton}
                align="end"
                subject={requestInstanceId(props.request)}
              >
                <For each={choices()}>
                  {choice => (
                    <button type="button" role="menuitem" onClick={event => send(event.currentTarget, allow(), choice.preset)}>
                      {choice.label}
                    </button>
                  )}
                </For>
              </MoreChoices>
            </Show>
          </div>
        </Show>
      </div>
    </div>
  )
}
