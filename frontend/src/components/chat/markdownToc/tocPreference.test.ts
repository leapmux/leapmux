import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import {
  getMarkdownTocExpandedPreference,
  resetMarkdownTocExpandedPreferenceForTests,
  setMarkdownTocExpandedPreference,
} from '~/components/chat/markdownToc/tocPreference'
import {
  deliverStorageChangeForTests,
  KEY_MARKDOWN_TOC_EXPANDED,
  localStorageGet,
  localStorageSet,
  resetStorageAccountForTests,
  setStorageAccountForTests,
  storedKeyFor,
} from '~/lib/browserStorage'

describe('tocPreference', () => {
  it('never throws when no storage account is active and returns undefined when absent', () => {
    resetStorageAccountForTests()
    resetMarkdownTocExpandedPreferenceForTests()

    expect(() => getMarkdownTocExpandedPreference()).not.toThrow()
    expect(getMarkdownTocExpandedPreference()).toBeUndefined()

    expect(() => setMarkdownTocExpandedPreference(false)).not.toThrow()
    expect(getMarkdownTocExpandedPreference()).toBe(false)
  })

  it('persists booleans, rejects corrupt stored values, isolates accounts, and syncs peer broadcasts', () => {
    setStorageAccountForTests('user-a')
    resetMarkdownTocExpandedPreferenceForTests()

    expect(getMarkdownTocExpandedPreference()).toBeUndefined()

    // Corrupt non-boolean values decode as undefined.
    localStorageSet(KEY_MARKDOWN_TOC_EXPANDED, 'not-a-boolean')
    resetMarkdownTocExpandedPreferenceForTests()
    expect(getMarkdownTocExpandedPreference()).toBeUndefined()

    // Reactive reads update immediately on write.
    const seen: Array<boolean | undefined> = []
    const dispose = createRoot((cleanup) => {
      seen.push(getMarkdownTocExpandedPreference())
      setMarkdownTocExpandedPreference(false)
      seen.push(getMarkdownTocExpandedPreference())
      expect(localStorageGet(KEY_MARKDOWN_TOC_EXPANDED)).toBe(false)

      setMarkdownTocExpandedPreference(true)
      seen.push(getMarkdownTocExpandedPreference())
      expect(localStorageGet(KEY_MARKDOWN_TOC_EXPANDED)).toBe(true)

      // Account switch isolates preferences per account.
      setStorageAccountForTests('user-b')
      seen.push(getMarkdownTocExpandedPreference())
      setMarkdownTocExpandedPreference(false)
      seen.push(getMarkdownTocExpandedPreference())

      // Switching back to user-a restores user-a's saved true value.
      setStorageAccountForTests('user-a')
      seen.push(getMarkdownTocExpandedPreference())

      // Peer-tab broadcasts: unrelated key does not disturb value; matching key and null resync.
      const ownKey = storedKeyFor(KEY_MARKDOWN_TOC_EXPANDED)!
      localStorageSet(KEY_MARKDOWN_TOC_EXPANDED, false)
      deliverStorageChangeForTests(new Set(['leapmux:u:other:unrelated']))
      expect(getMarkdownTocExpandedPreference()).toBe(true)

      deliverStorageChangeForTests(new Set([ownKey]))
      expect(getMarkdownTocExpandedPreference()).toBe(false)

      localStorageSet(KEY_MARKDOWN_TOC_EXPANDED, true)
      deliverStorageChangeForTests(null)
      expect(getMarkdownTocExpandedPreference()).toBe(true)

      return cleanup
    })
    dispose()

    expect(seen).toEqual([undefined, false, true, undefined, false, true])
  })
})
