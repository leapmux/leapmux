import type { Component, JSX } from 'solid-js'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import { createSignal } from 'solid-js'
import { Icon } from './Icon'
import * as styles from './SecretInput.css'
import { Tooltip } from './Tooltip'

export interface SecretInputProps {
  value: string
  onInput: (value: string) => void
  ariaLabel: string
  id?: string | undefined
  placeholder?: string | undefined
  disabled?: boolean | undefined
  /** Runs when the reader presses Enter, such as the send of an answer. */
  onEnter?: (() => void) | undefined
  /** The test id of the input. The reveal button takes it with `-reveal` after it. */
  testId?: string | undefined
  style?: JSX.CSSProperties | undefined
  /** Receives the input element, for example to focus it. */
  ref?: ((input: HTMLInputElement) => void) | undefined
  /**
   * Whether the value shows. A caller that passes it owns the state, and
   * `onRevealedChange` receives each toggle, for example to hide the value again
   * for a new prompt while the same input stays focused. Without it the input
   * owns the state.
   */
  revealed?: boolean | undefined
  onRevealedChange?: ((revealed: boolean) => void) | undefined
}

/**
 * One line of a secret, such as a password, masked until the reader shows it.
 *
 * No spell checker and no autocorrection reads it, and the browser offers no saved
 * value for it: a password that the browser keeps for LeapMux must not reach an
 * agent by accident.
 */
export const SecretInput: Component<SecretInputProps> = (props) => {
  const [ownRevealed, setOwnRevealed] = createSignal(false)
  const revealed = () => props.revealed ?? ownRevealed()
  const toggle = () => {
    const next = !revealed()
    if (props.revealed === undefined)
      setOwnRevealed(next)
    props.onRevealedChange?.(next)
  }
  const toggleLabel = () => revealed()
    ? 'Hide Value'
    : 'Show Value'
  return (
    <span class={styles.row} style={props.style}>
      <input
        ref={input => props.ref?.(input)}
        id={props.id}
        class={styles.input}
        type={revealed()
          ? 'text'
          : 'password'}
        aria-label={props.ariaLabel}
        placeholder={props.placeholder}
        autocomplete="off"
        spellcheck={false}
        autocapitalize="off"
        autocorrect="off"
        value={props.value}
        disabled={props.disabled}
        data-testid={props.testId}
        onInput={event => props.onInput(event.currentTarget.value)}
        onKeyDown={(event) => {
          if (event.key === 'Enter' && props.onEnter) {
            event.preventDefault()
            props.onEnter()
          }
        }}
      />
      <Tooltip text={toggleLabel()} ariaLabel={toggleLabel()}>
        <button
          type="button"
          class={styles.revealButton}
          disabled={props.disabled}
          aria-pressed={revealed()}
          data-testid={props.testId
            ? `${props.testId}-reveal`
            : undefined}
          onClick={toggle}
        >
          <Icon
            icon={revealed()
              ? EyeOff
              : Eye}
            size="sm"
          />
        </button>
      </Tooltip>
    </span>
  )
}
