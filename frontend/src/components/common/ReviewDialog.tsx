import type { Accessor, Component, JSX } from 'solid-js'
import { createEffect, createMemo, For, onCleanup, Show } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { ignoreRepeatsUntilRelease } from '~/lib/heldKey'
import { showHiddenCharacters } from '~/lib/hiddenCharacters'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { createSettling } from '~/lib/settling'
import { actionsFooter } from './actionsFooter.css'
import { BusyLabel } from './BusyLabel'
import { Dialog } from './Dialog'
import { MoreChoices } from './MoreChoices'
import { NoticeBox } from './NoticeBox'
import * as styles from './ReviewDialog.css'
import { age, source } from './sourceLine.css'
import { split, splitLabel } from './splitButton.css'
import { Tooltip } from './Tooltip'

/** Another form of the approval, in the menu beside it. */
export interface ReviewChoice {
  'label': JSX.Element
  'aria-label'?: string | undefined
  'aria-description'?: string | undefined
  'onChoose': (button: HTMLButtonElement) => void
  /** It works also while the approval is refused. It then stands beside the approval, and not in its menu. */
  'worksAlone'?: boolean | undefined
}

/** One button of a dialog. */
export interface ReviewButton {
  /** Identifies the button, also after its label changed. */
  id: string
  label: string
  /** Why nobody can press it now, or `undefined`. */
  refusal?: string | undefined
  /** What the tooltip says while the button is on. */
  hint?: string | undefined
  /** Without a look, it is the main button. */
  look?: 'outline' | 'danger' | undefined
  onPress: (button: HTMLButtonElement) => void
  /** Other forms of an approval. It is then a split button, with a menu for them. */
  choices?: readonly ReviewChoice[] | undefined
}

export interface ReviewDialogProps {
  title: string
  /** Who asks, such as an agent and its workspace. */
  source: JSX.Element
  /** When it asked, in epoch milliseconds. 0 when nobody knows it. */
  askedAt: number
  /** Why it asks, in its own words. */
  reason?: string | undefined
  /**
   * Everything that an approval approves, with the other forms of the approval, as one text. After it changes, the menu
   * closes, and the answers wait a moment.
   */
  subject: string
  /** The content is not on the screen yet, so nobody can approve it. */
  isLoading?: boolean
  /** The answers, with the main one last. */
  buttons: readonly ReviewButton[]
  /** The ID of the button whose answer is on its way. */
  busy: string | undefined
  /** Why the question waits no longer. The dialog then says so, and it offers only **Close**. */
  over?: string | undefined
  /** What stands at the other end of the footer: a button that is no answer, or a sentence about the answers. */
  aside?: JSX.Element
  /** Optional handle letting callers trigger a footer button by ID while honoring settling, busy, refusal, and over guards. */
  pressRef?: ((pressById: (id: string) => void) => void) | undefined
  onClose: () => void
  testId: string
  children: JSX.Element
}

/**
 * The frame of a dialog in which the user sees everything before an answer: who asks and why, the content, and the
 * answers. The body scrolls, and the answers stay in view.
 */
export const ReviewDialog: Component<ReviewDialogProps> = (props) => {
  // A text on the screen is new, so an answer can still mean the one before. At the start, the second click of a double
  // click on the button that opened the dialog can hit a button here. A button that comes or goes moves the other ones, and so
  // does a choice that stands alone.
  const standsAlone = ({ refusal }: ReviewButton, choice: ReviewChoice) => refusal !== undefined && choice.worksAlone === true
  const placesOfButtons = () => props.buttons.map(button => [button.id, ...(button.choices ?? []).map(choice => standsAlone(button, choice))].join(',')).join(';')
  const isNew = createSettling(createMemo(() => `${Boolean(props.isLoading)}:${placesOfButtons()}:${props.subject}`))
  const settling = () => props.isLoading || isNew()
  const press = (button: HTMLButtonElement, action: (button: HTMLButtonElement) => void) => {
    if (!settling())
      action(button)
  }
  const isBusy = () => props.busy !== undefined
  // One element for each button, so that a new label or a new refusal takes no focus away.
  const { keys, byKey } = createKeyedRows(() => props.buttons, ({ id }) => id)
  const buttonElements = new Map<string, HTMLButtonElement>()
  createEffect(() => {
    const ref = props.pressRef
    if (!ref)
      return
    ref((id: string) => {
      if (settling() || isBusy() || props.over !== undefined)
        return
      const button = byKey().get(id)
      const el = buttonElements.get(id)
      if (!button || button.refusal !== undefined || !el)
        return
      button.onPress(el)
    })
    onCleanup(() => ref(() => {}))
  })

  const pressable = (button: Accessor<ReviewButton>, hasMenu: () => boolean) => (
    <Tooltip text={button().refusal ?? button().hint}>
      <button
        ref={(el) => {
          const id = button().id
          buttonElements.set(id, el)
          onCleanup(() => {
            if (buttonElements.get(id) === el)
              buttonElements.delete(id)
          })
        }}
        type="button"
        class={[button().look && 'outline', hasMenu() && splitLabel].filter(Boolean).join(' ') || undefined}
        data-variant={button().look === 'danger' ? 'danger' : undefined}
        aria-label={props.busy === button().id ? button().label : undefined}
        aria-description={button().look && button().refusal === undefined ? button().hint : undefined}
        aria-disabled={settling() || undefined}
        disabled={isBusy() || button().refusal !== undefined}
        onClick={event => press(event.currentTarget, button().onPress)}
      >
        <BusyLabel busy={props.busy === button().id}>{button().label}</BusyLabel>
      </button>
    </Tooltip>
  )

  /** An approval with its other forms. */
  const Split: Component<{ button: ReviewButton, choices: readonly ReviewChoice[] }> = (split_) => {
    let element: HTMLElement | undefined
    const alone = () => split_.choices.filter(choice => standsAlone(split_.button, choice))
    const menu = () => split_.choices.filter(choice => !standsAlone(split_.button, choice))
    return (
      <>
        <For each={alone()}>
          {choice => (
            <Tooltip text={choice['aria-description']}>
              <button
                type="button"
                class="outline"
                aria-description={choice['aria-description']}
                aria-disabled={settling() || undefined}
                disabled={isBusy()}
                onClick={event => press(event.currentTarget, choice.onChoose)}
              >
                {choice['aria-label'] ?? choice.label}
              </button>
            </Tooltip>
          )}
        </For>
        <div ref={(div) => { element = div }} class={split} role="group" aria-label={split_.button.label}>
          {pressable(() => split_.button, () => menu().length > 0)}
          <Show when={menu().length > 0}>
            {/* Nobody can choose one of these when the approval is off. */}
            <MoreChoices
              label="More Ways to Allow"
              refusal={split_.button.refusal}
              disabled={isBusy()}
              settling={settling()}
              testId={`${props.testId}-allow`}
              anchor={() => element}
              align="end"
              subject={props.subject}
            >
              <For each={menu()}>
                {choice => (
                  <button
                    type="button"
                    role="menuitem"
                    aria-label={choice['aria-label']}
                    aria-description={choice['aria-description']}
                    onClick={event => press(event.currentTarget, choice.onChoose)}
                  >
                    {choice.label}
                  </button>
                )}
              </For>
            </MoreChoices>
          </Show>
        </div>
      </>
    )
  }

  return (
    <Dialog
      title={props.title}
      class={styles.dialog}
      busy={isBusy()}
      onClose={() => props.onClose()}
      // Every button here can close the dialog, and the focus then goes to a button or a field that can answer the next
      // question. So a held key must not press it.
      onKeyDown={(event) => {
        if (event.key === 'Enter' && !event.repeat && event.target instanceof HTMLButtonElement)
          ignoreRepeatsUntilRelease(event)
      }}
      data-testid={props.testId}
    >
      {/* `Dialog` scrolls a section, and keeps the footer in view. */}
      <section class={styles.body}>
        <div class={source}>
          {props.source}
          <Show when={props.askedAt > 0}>
            <RelativeTime class={age} timestamp={props.askedAt} />
          </Show>
        </div>
        <Show when={props.reason}>
          {reason => (
            <NoticeBox data-testid={`${props.testId}-reason`}>
              <strong>Why it asks:</strong>
              {' '}
              {showHiddenCharacters(reason())}
            </NoticeBox>
          )}
        </Show>
        {props.children}
        <Show when={props.over}>
          {over => <NoticeBox warning>{over()}</NoticeBox>}
        </Show>
      </section>
      <footer class={actionsFooter}>
        <Show when={props.over === undefined} fallback={<button type="button" onClick={() => props.onClose()}>Close</button>}>
          {props.aside}
          <KeyedFor each={keys()} lookup={key => byKey().get(key)}>
            {button => (
              <Show when={button().choices} fallback={pressable(button, () => false)}>
                {choices => <Split button={button()} choices={choices()} />}
              </Show>
            )}
          </KeyedFor>
        </Show>
      </footer>
    </Dialog>
  )
}
