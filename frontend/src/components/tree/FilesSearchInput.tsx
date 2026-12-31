import type { Component } from 'solid-js'
import Search from 'lucide-solid/icons/search'
import X from 'lucide-solid/icons/x'
import { For, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { splitHighlightSegments } from './filesFilter'
import * as styles from './FilesSection.css'

/** Render `text` with literal case-insensitive occurrences of `query` highlighted. */
export const HighlightedFileText: Component<{ text: string, query?: string | undefined }> = (props) => {
  const segments = () => (props.query?.trim()
    ? splitHighlightSegments(props.text, props.query)
    : null)
  return (
    <Show when={segments()} fallback={props.text}>
      {parts => (
        <For each={parts()}>
          {part => (part.matched
            ? <span class={styles.searchMatch} data-testid="files-search-match">{part.text}</span>
            : part.text)}
        </For>
      )}
    </Show>
  )
}

export interface FilesSearchInputProps {
  value: string
  placeholder: string
  /** Optional match count label displayed before the clear button (e.g. "2 / 12"). */
  countLabel?: string | undefined
  loading?: boolean | undefined
  onInput: (value: string) => void
  onFocusFirstResult?: (() => void) | undefined
}

/**
 * Inline search field displayed below the Files filter tabs.
 * `Escape` clears a non-empty query; `ArrowDown` moves focus to the first result row.
 */
export const FilesSearchInput: Component<FilesSearchInputProps> = (props) => {
  let inputRef: HTMLInputElement | undefined

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === 'Escape' && props.value) {
      event.preventDefault()
      event.stopPropagation()
      props.onInput('')
      return
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      props.onFocusFirstResult?.()
    }
  }

  return (
    <div class={styles.searchWrap}>
      <div class={styles.searchBox}>
        <Icon icon={Search} size="xs" class={styles.searchIcon} />
        <input
          ref={inputRef}
          type="text"
          class={styles.searchInput}
          value={props.value}
          placeholder={props.placeholder}
          aria-label="Search files"
          spellcheck={false}
          autocomplete="off"
          data-testid="files-search-input"
          onInput={e => props.onInput(e.currentTarget.value)}
          onKeyDown={onKeyDown}
        />
        <Show when={props.loading}>
          <span class={styles.searchCount} data-testid="files-search-loading">…</span>
        </Show>
        <Show when={!props.loading && props.countLabel}>
          {label => <span class={styles.searchCount} data-testid="files-search-count">{label()}</span>}
        </Show>
        <Show when={props.value}>
          <Tooltip text="Clear Search" ariaLabel>
            <button
              type="button"
              class={styles.searchClear}
              data-testid="files-search-clear"
              onClick={() => {
                props.onInput('')
                inputRef?.focus()
              }}
            >
              <Icon icon={X} size="xs" />
            </button>
          </Tooltip>
        </Show>
      </div>
    </div>
  )
}
