import type { AttentionQueueActions } from './attentionQueue'
import type { PresetChoice, ShortAnswer } from './permissionAnswers'
import type { PermissionPresetChoice } from '~/components/chat/controls/permissionPresets'
import type { ControlAnswerResult } from '~/components/chat/controls/types'
import type { ControlRequest } from '~/stores/control.store'
import { createMemo } from 'solid-js'
import { controlResponseErrorMessage, invokeControlAction } from '~/components/chat/controls/controlResponseError'
import { respondThenApplyPermissionPreset } from '~/components/chat/controls/permissionPresets'
import { allowOnce, approvalHint, denyOnce, presetChoices } from './permissionAnswers'

export interface PromptAnswers {
  allow: () => ShortAnswer
  /** What the approval does. Empty while nobody can approve here. */
  allowHint: () => string
  deny: () => ShortAnswer
  denyLabel: () => string
  /** What the refusal does beside refusing, or `undefined` when the agent goes on after it. */
  denyHint: () => string | undefined
  /** The approvals that also change the mode of the session. */
  choices: () => PresetChoice[]
  /** The one way to answer, so that each guard holds for the buttons and for the menu. */
  send: (button: HTMLButtonElement, id: 'allow' | 'deny', preset?: PermissionPresetChoice) => Promise<ControlAnswerResult> | undefined
}

/** The short answers of a permission prompt. The sidebar and the dialog with the whole text offer the same ones. */
export function createPromptAnswers(
  request: () => ControlRequest,
  actions: () => Pick<AttentionQueueActions, 'answer' | 'permissionPresets'>,
  /** Runs an answer. It returns `undefined` when no answer may go out now. */
  run: (button: HTMLButtonElement, id: string, action: () => Promise<ControlAnswerResult>) => Promise<ControlAnswerResult> | undefined,
): PromptAnswers {
  /** The permission presets of the agent, or `undefined` while nobody knows them. */
  const presets = createMemo(() => actions().permissionPresets(request()))
  const allow = createMemo(() => allowOnce(request()))
  const deny = createMemo(() => denyOnce(request()))
  // A short answer has no place for feedback.
  const endsTurn = () => Boolean(deny().option?.endsTurn || deny().option?.endsTurnWithoutFeedback)
  return {
    allow,
    allowHint: () => {
      const { option } = allow()
      return option
        ? approvalHint(option)
        : ''
    },
    deny,
    // The chat calls some of these refusals "Cancel", as their programs do. Here, that name would read as a way to close
    // the dialog without an answer.
    denyLabel: () => endsTurn()
      ? 'Deny & Stop'
      : 'Deny',
    denyHint: () => endsTurn()
      ? 'Refuses this request and ends the turn. The agent then waits for your next message.'
      : undefined,
    choices: createMemo(
      () => presetChoices(request(), presets()),
      undefined,
      { equals: (a, b) => a.length === b.length && a.every((choice, i) => choice.preset === b[i]?.preset && choice.label === b[i]?.label) },
    ),
    send: (button, id, preset = 'unspecified') => {
      const { option } = id === 'allow'
        ? allow()
        : deny()
      if (!option)
        return undefined
      const [asked, { answer }, controller] = [request(), actions(), presets()]
      const delivery = run(button, id, async () => {
        try {
          return await answer(asked, option)
        }
        catch (error) {
          throw new Error(controlResponseErrorMessage(error), { cause: error })
        }
      })
      // The buttons are free again when the agent has the answer. The preset can take a restart of the agent, and the
      // next prompt must not wait for it.
      if (delivery)
        invokeControlAction(() => respondThenApplyPermissionPreset(delivery, controller, preset))
      return delivery
    },
  }
}
