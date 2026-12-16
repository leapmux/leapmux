import type { Accessor, Component, Setter } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import { createSignal } from 'solid-js'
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
  // Defer mounting the language list until the first open so closed editors pay
  // zero row-creation cost, then keep it mounted once opened so subsequent
  // opens measure and position synchronously without an empty-frame flash.
  const [everOpened, setEverOpened] = createSignal(false)

  return (
    <DropdownMenu
      as="div"
      structured
      anchorRef={props.anchorRef}
      open={props.open}
      popoverRef={(el) => { popoverRef = el }}
      class={styles.codeLangPopoverContent}
      data-testid="code-lang-popover"
      onBeforeToggle={(opening) => {
        if (opening) {
          setEverOpened(true)
          props.setFilter('')
        }
      }}
      onToggle={(open) => {
        if (open)
          setEverOpened(true)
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
        rowsMounted={everOpened() || props.open()}
        open={props.open}
        autoFocus
        onSelect={langId => props.onApply(langId === 'plaintext'
          ? ''
          : langId)}
        onEscape={() => {
          if (popoverRef?.matches(':popover-open'))
            popoverRef.hidePopover()
        }}
        query={props.filter}
        setQuery={props.setFilter}
      />
    </DropdownMenu>
  )
}
