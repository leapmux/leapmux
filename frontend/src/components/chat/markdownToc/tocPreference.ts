import { createAccountScopedSignal } from '~/lib/accountScopedSignal'
import { KEY_MARKDOWN_TOC_EXPANDED } from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

const expandedPreference = createAccountScopedSignal<boolean | undefined>(undefined, {
  storageKey: KEY_MARKDOWN_TOC_EXPANDED,
  decode: raw => (typeof raw === 'boolean'
    ? raw
    : undefined),
})

/**
 * Read the signed-in account's wide-pane viewer preference for the floating
 * Markdown table of contents (`undefined` when unset or before auth resolves).
 * Reactive.
 */
export function getMarkdownTocExpandedPreference(): boolean | undefined {
  return expandedPreference.get()
}

/** Persist the signed-in account's wide-pane viewer preference (`expanded`). */
export function setMarkdownTocExpandedPreference(expanded: boolean): void {
  expandedPreference.set(expanded)
}

/** Drop the in-memory mirror and re-subscribe storage listeners. FOR TESTS ONLY. */
export function resetMarkdownTocExpandedPreferenceForTests(): void {
  expandedPreference.reset()
}

registerTestResetHook(resetMarkdownTocExpandedPreferenceForTests, 'afterStorageAccount')
