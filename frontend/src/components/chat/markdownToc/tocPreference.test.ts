import { createEffect, createRoot } from 'solid-js'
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

    // Subscribe a real Solid effect so every reactive update is verified.
    const seen: Array<boolean | undefined> = []
    const dispose = createRoot((cleanup) => {
      createEffect(() => {
        seen.push(getMarkdownTocExpandedPreference())
      })
      return cleanup
    })
    try {
      expect(seen).toEqual([undefined])

      setMarkdownTocExpandedPreference(false)
      expect(localStorageGet(KEY_MARKDOWN_TOC_EXPANDED)).toBe(false)
      expect(seen).toEqual([undefined, false])

      setMarkdownTocExpandedPreference(true)
      expect(localStorageGet(KEY_MARKDOWN_TOC_EXPANDED)).toBe(true)
      expect(seen).toEqual([undefined, false, true])

      // Account switch isolates preferences per account and notifies reactive readers.
      setStorageAccountForTests('user-b')
      expect(seen).toEqual([undefined, false, true, undefined])
      setMarkdownTocExpandedPreference(false)
      expect(seen).toEqual([undefined, false, true, undefined, false])

      // Switching back to user-a restores user-a's saved true value reactively.
      setStorageAccountForTests('user-a')
      expect(seen).toEqual([undefined, false, true, undefined, false, true])

      // Peer-tab broadcasts: unrelated key does not trigger reactive update; matching key and null resync.
      const ownKey = storedKeyFor(KEY_MARKDOWN_TOC_EXPANDED)!
      localStorageSet(KEY_MARKDOWN_TOC_EXPANDED, false)
      deliverStorageChangeForTests(new Set(['leapmux:u:other:unrelated']))
      expect(seen).toEqual([undefined, false, true, undefined, false, true])

      deliverStorageChangeForTests(new Set([ownKey]))
      expect(seen).toEqual([undefined, false, true, undefined, false, true, false])

      localStorageSet(KEY_MARKDOWN_TOC_EXPANDED, true)
      deliverStorageChangeForTests(null)
      expect(seen).toEqual([undefined, false, true, undefined, false, true, false, true])
    }
    finally {
      dispose()
    }
  })
})
