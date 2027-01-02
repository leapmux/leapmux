import type { Component } from 'solid-js'
import { onCleanup, onMount } from 'solid-js'
import { isTypingContext } from '~/lib/textInputBehavior'
import * as styles from './PreferencesDialog.css'

export interface PreferencesSearchProps {
  query: string
  onQuery: (query: string) => void
}

/**
 * The preferences search box.
 *
 * Inside Preferences, `/` focuses search unless the user is typing.
 * Escape clears the query before it closes Preferences.
 */
export const PreferencesSearch: Component<PreferencesSearchProps> = (props) => {
  let inputRef: HTMLInputElement | undefined

  const handleGlobalKeydown = (e: KeyboardEvent) => {
    const tab = inputRef?.closest('[data-testid="preferences-tab"]')
    if (tab && !tab.contains(document.activeElement))
      return
    if (e.key === '/' && !isTypingContext() && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault()
      inputRef?.focus()
    }
  }

  onMount(() => {
    document.addEventListener('keydown', handleGlobalKeydown)
    onCleanup(() => document.removeEventListener('keydown', handleGlobalKeydown))
  })

  return (
    <input
      ref={inputRef}
      type="search"
      class={styles.searchInput}
      placeholder="Search settings (press /)"
      aria-label="Search settings"
      data-testid="preferences-search"
      value={props.query}
      onInput={e => props.onQuery(e.currentTarget.value)}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && props.query !== '') {
          // Only an empty query lets Escape reach the close handler.
          e.preventDefault()
          e.stopPropagation()
          props.onQuery('')
        }
      }}
    />
  )
}
