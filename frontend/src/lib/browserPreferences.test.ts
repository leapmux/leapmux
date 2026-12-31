import { beforeEach, describe, expect, it } from 'vitest'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT } from '~/test-support/testAccount'
import { loadBrowserPrefs, updateBrowserPref } from './browserPreferences'
import { setStorageAccountForTests } from './browserStorage'

useTestStorage()

describe('browserPreferences autoReplaceShortcodes', () => {
  beforeEach(() => {
    setStorageAccountForTests(TEST_ACCOUNT)
  })

  it('leaves autoReplaceShortcodes undefined by default (PreferencesContext defaults to true) and persists false/true overrides', () => {
    expect(loadBrowserPrefs().autoReplaceShortcodes).toBeUndefined()

    updateBrowserPref('autoReplaceShortcodes', false)
    expect(loadBrowserPrefs().autoReplaceShortcodes).toBe(false)

    updateBrowserPref('autoReplaceShortcodes', true)
    expect(loadBrowserPrefs().autoReplaceShortcodes).toBe(true)

    updateBrowserPref('autoReplaceShortcodes', undefined)
    expect(loadBrowserPrefs().autoReplaceShortcodes).toBeUndefined()
  })
})
