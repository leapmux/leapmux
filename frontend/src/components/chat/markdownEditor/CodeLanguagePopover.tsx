import type { Accessor, Component, Setter } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import { createEffect } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { SelectMenuPanel } from '~/components/common/SelectMenu'
import { LANGUAGES } from '~/lib/languages'
import * as styles from './MarkdownEditor.css'

export interface CodeLanguagePopoverProps {
  open: Accessor<boolean>
  setOpen: Setter<boolean>
  nodePos: Accessor<number>
  setNodePos: Setter<number>
  filter: Accessor<string>
  setFilter: Setter<string>
  anchorRef: Accessor<HTMLElement | undefined>
  onApply: (langId: string) => void
}

/** Map languages to SelectMenuOption shape. */
const LANGUAGE_OPTIONS: readonly SelectMenuOption[] = LANGUAGES.map(lang => ({
  label: lang.label,
  value: lang.id,
  detail: {
    text: () => lang.id,
    mono: true,
  },
}))

export const CodeLanguagePopover: Component<CodeLanguagePopoverProps> = (props) => {
  let popoverRef: HTMLElement | undefined

  // The panel stays mounted (NOT gated on `open`) so the popover always has its
  // content in the DOM. That removes the race where the popover was shown/measured
  // before the (open-gated) list had rendered -- which positioned an empty/wrong-
  // sized box that only corrected on a later event, showing as an empty/misplaced
  // popover or one that "appeared" only after a mouse move. Because it no longer
  // remounts per open, reset the filter and focus the input on open here instead of
  // via mount-time autofocus.
  createEffect(() => {
    if (!props.open())
      return
    props.setFilter('')
    requestAnimationFrame(() => {
      // Bail if the popover closed again before this frame (rapid open->close): the
      // panel stays mounted, so the input still resolves, and focusing it would pull
      // focus/caret onto a now-hidden popover.
      if (!props.open())
        return
      const input = popoverRef?.querySelector<HTMLInputElement>('input')
      input?.focus()
      input?.select()
    })
  })

  return (
    <DropdownMenu
      as="div"
      structured
      anchorRef={props.anchorRef}
      open={props.open}
      popoverRef={(el) => { popoverRef = el }}
      class={styles.codeLangPopoverContent}
      data-testid="code-lang-popover"
      onToggle={(open) => {
        // Sync the open signal to the NATIVE popover state in both directions, so a
        // native light-dismiss (click-outside) keeps the signal accurate and the
        // pointerdown-captured "was open" check (toggle-on-reclick) stays reliable.
        props.setOpen(open)
        if (!open) {
          props.setNodePos(-1)
          props.setFilter('')
        }
      }}
    >
      <SelectMenuPanel
        options={LANGUAGE_OPTIONS}
        value=""
        ariaLabel="Code language"
        filter
        filterPlaceholder="Filter languages..."
        filterTestId="code-lang-filter"
        optionTestIdPrefix="code-lang"
        revealClippedLabel={false}
        onSelect={langId => props.onApply(langId === 'plaintext'
          ? ''
          : langId)}
        onEscape={() => popoverRef?.hidePopover()}
        query={props.filter}
        setQuery={props.setFilter}
        resetKey={props.open}
      />
    </DropdownMenu>
  )
}
