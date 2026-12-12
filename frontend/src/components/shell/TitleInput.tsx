import type { Component } from 'solid-js'
import type { TitleState } from '~/hooks/createTitleState'
import { createUniqueId } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { RefreshButton } from '~/components/common/RefreshButton'

interface TitleInputProps {
  state: TitleState
  inputRef?: (input: HTMLInputElement) => void
}

/**
 * What the field says while it is EMPTY.
 *
 * A hint, not a sample value. It used to read "New Agent" / "New Terminal" /
 * "New Workspace", which look like titles the field would accept -- and the
 * field is empty only when submit is DISABLED, so the placeholder appeared
 * exactly when it offered a value the dialog refuses. It also had to be
 * threaded per dialog, which made ChangeBranchDialog write its Open-as
 * conditional a second time just to pick between two of them.
 */
const TITLE_PLACEHOLDER = 'Type a name'

/**
 * Workspace creation, branch changes and the Agent and Terminal launchers
 * share the generated title and its validation. Several launchers can show
 * errors at once. Each input must describe only its own error.
 *
 * LabeledField draws the frame and states why the label is a plain `div`. That
 * div gives the input no accessible name, so it carries an explicit
 * `aria-label` -- the same answer LoadingMenu's `ariaLabel` gives for the menus
 * beside it.
 *
 * An invalid title disables submission. The link to the error lets a screen
 * reader announce the reason when the user focuses the field.
 */
export const TitleInput: Component<TitleInputProps> = (props) => {
  const errorId = `title-input-error-${createUniqueId()}`
  return (
    <LabeledField
      label="Title"
      actions={(
        <RefreshButton
          onClick={() => props.state.regenerate()}
          title="Generate random name"
          data-testid="title-regenerate"
        />
      )}
      error={props.state.error()}
      errorId={errorId}
    >
      <input
        ref={el => props.inputRef?.(el)}
        type="text"
        aria-label="Title"
        aria-invalid={props.state.error()
          ? 'true'
          : undefined}
        aria-describedby={props.state.error()
          ? errorId
          : undefined}
        data-testid="title-input"
        value={props.state.value()}
        onInput={e => props.state.setValue(e.currentTarget.value)}
        placeholder={TITLE_PLACEHOLDER}
      />
    </LabeledField>
  )
}
