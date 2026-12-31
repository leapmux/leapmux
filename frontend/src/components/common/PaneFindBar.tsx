import type { JSX } from 'solid-js'
import ArrowDown from 'lucide-solid/icons/arrow-down'
import ArrowUp from 'lucide-solid/icons/arrow-up'
import Search from 'lucide-solid/icons/search'
import X from 'lucide-solid/icons/x'
import { createEffect, createSignal, on, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import * as styles from './PaneFindBar.css'

export interface PaneFindBarProps {
  /** Prefix for `data-testid` attributes (e.g. `'chat-find'`, `'file-find'`, `'artifact-find'`, `'terminal-find'`). */
  readonly testIdPrefix: string
  readonly ariaLabel: string
  readonly placeholder: string
  readonly query: string
  readonly onQueryChange: (value: string) => void
  readonly onComposingChange?: ((composing: boolean) => void) | undefined
  readonly countLabel: string
  readonly caseSensitive: boolean
  readonly onToggleCaseSensitive: () => void
  readonly wholeWord: boolean
  readonly onToggleWholeWord: () => void
  readonly regexMode: boolean
  readonly onToggleRegexMode: () => void
  readonly hasMatches: boolean
  readonly onPrevious: () => void
  readonly onNext: () => void
  readonly onClose: () => void
  readonly focusNonce?: number | undefined
  readonly sticky?: boolean | undefined
  readonly style?: JSX.CSSProperties | undefined
  readonly inputRef?: ((el: HTMLInputElement) => void) | undefined
  readonly extraAction?: JSX.Element | undefined
}

/**
 * Shared floating contextual Find bar for Chat, FileViewer, ArtifactTabView, and TerminalView.
 * Uses frosted `--overlay-*` surface tokens and uniform IME composition guards.
 */
export function PaneFindBar(props: PaneFindBarProps) {
  const [composing, setComposing] = createSignal(false)
  let inputEl: HTMLInputElement | undefined

  const updateComposing = (next: boolean): void => {
    setComposing(next)
    props.onComposingChange?.(next)
  }

  createEffect(on(() => props.focusNonce, () => {
    queueMicrotask(() => {
      inputEl?.focus()
      inputEl?.select()
    })
  }))

  const handleKeyDown = (e: KeyboardEvent): void => {
    if (composing() || e.isComposing)
      return
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      props.onClose()
      return
    }
    if (e.key === 'Enter') {
      e.preventDefault()
      if (props.hasMatches) {
        if (e.shiftKey)
          props.onPrevious()
        else
          props.onNext()
      }
    }
  }

  return (
    <div
      class={styles.findBar}
      classList={{ [styles.findBarSticky]: Boolean(props.sticky) }}
      style={props.style}
      role="search"
      aria-label={props.ariaLabel}
      data-testid={`${props.testIdPrefix}-bar`}
    >
      <div class={styles.inputGroup}>
        <span class={styles.leadingIcon} aria-hidden="true">
          <Icon icon={Search} size="xs" />
        </span>
        <input
          ref={(el) => {
            inputEl = el
            props.inputRef?.(el)
          }}
          type="text"
          class={styles.input}
          data-testid={`${props.testIdPrefix}-input`}
          placeholder={props.placeholder}
          aria-label={props.ariaLabel}
          value={props.query}
          onInput={e => props.onQueryChange(e.currentTarget.value)}
          onCompositionStart={() => updateComposing(true)}
          onCompositionEnd={(e) => {
            updateComposing(false)
            props.onQueryChange(e.currentTarget.value)
          }}
          onKeyDown={handleKeyDown}
        />
        <span class={styles.countBadge} data-testid={`${props.testIdPrefix}-count`}>
          {props.countLabel}
        </span>
      </div>

      <div class={styles.toggleGroup}>
        <Tooltip text="Match Case" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            classList={{ [styles.toggleButtonActive]: props.caseSensitive }}
            data-testid={`${props.testIdPrefix}-case`}
            aria-pressed={props.caseSensitive}
            onClick={() => props.onToggleCaseSensitive()}
          >
            Aa
          </button>
        </Tooltip>
        <Tooltip text="Match Whole Word" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            classList={{ [styles.toggleButtonActive]: props.wholeWord }}
            data-testid={`${props.testIdPrefix}-word`}
            aria-pressed={props.wholeWord}
            onClick={() => props.onToggleWholeWord()}
          >
            ab
          </button>
        </Tooltip>
        <Tooltip text="Use Regular Expression" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            classList={{ [styles.toggleButtonActive]: props.regexMode }}
            data-testid={`${props.testIdPrefix}-regex`}
            aria-pressed={props.regexMode}
            onClick={() => props.onToggleRegexMode()}
          >
            .*
          </button>
        </Tooltip>
      </div>

      <span class={styles.divider} aria-hidden="true" />

      <div class={styles.toggleGroup}>
        <Tooltip text="Previous Match" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            data-testid={`${props.testIdPrefix}-prev`}
            disabled={!props.hasMatches}
            onClick={() => props.onPrevious()}
          >
            <Icon icon={ArrowUp} size="xs" />
          </button>
        </Tooltip>
        <Tooltip text="Next Match" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            data-testid={`${props.testIdPrefix}-next`}
            disabled={!props.hasMatches}
            onClick={() => props.onNext()}
          >
            <Icon icon={ArrowDown} size="xs" />
          </button>
        </Tooltip>
      </div>

      <Show when={props.extraAction}>
        <span class={styles.divider} aria-hidden="true" />
        {props.extraAction}
      </Show>

      <Tooltip text="Close Find" ariaLabel>
        <button
          type="button"
          class={styles.toggleButton}
          data-testid={`${props.testIdPrefix}-close`}
          onClick={() => props.onClose()}
        >
          <Icon icon={X} size="xs" />
        </button>
      </Tooltip>
    </div>
  )
}

export { textActionButton as paneFindBarTextActionButton } from './PaneFindBar.css'
