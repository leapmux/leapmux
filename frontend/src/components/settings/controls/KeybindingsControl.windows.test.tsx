// @vitest-environment jsdom
// jsdom, because happy-dom answers `getModifierState('AltGraph')` with `altKey`.
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { registerCommand, resetCommands } from '~/lib/shortcuts/commands'
import { chordFromEvent, KeybindingsControl } from './KeybindingsControl'

await vi.hoisted(async () => {
  const { stubKeyboardPlatform } = await import('~/test-support/keyboardPlatform')
  stubKeyboardPlatform('windows')
})

const updateUserSetting = vi.hoisted(() => vi.fn().mockResolvedValue({}))

vi.mock('~/api/clients', () => ({
  userClient: {
    listUserSettings: vi.fn().mockResolvedValue({ descriptors: [], values: [] }),
    updateUserSetting,
    resetUserSetting: vi.fn().mockResolvedValue({}),
  },
  authClient: {},
}))

function keydown(init: KeyboardEventInit): void {
  fireEvent(window, new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init }))
}

afterEach(() => {
  window.dispatchEvent(new Event('blur'))
})

describe('chordFromEvent on Windows', () => {
  it('returns null for AltGr with a key, and for the AltGr key', () => {
    expect(chordFromEvent(new KeyboardEvent('keydown', { key: '€', code: 'KeyE', modifierAltGraph: true }))).toBeNull()
    expect(chordFromEvent(new KeyboardEvent('keydown', { key: 'AltGraph', code: 'AltRight', modifierAltGraph: true }))).toBeNull()
  })

  it('records Ctrl with the left Alt', () => {
    expect(chordFromEvent(new KeyboardEvent('keydown', {
      key: 'o',
      code: 'KeyO',
      ctrlKey: true,
      altKey: true,
    }))).toBe('$mod+Alt+o')
  })

  // The browser reports this press as AltGraph, because Windows types the euro sign for it also.
  it('records Ctrl with the left Alt for a key that types a character with AltGr', () => {
    keydown({
      key: 'Alt',
      code: 'AltLeft',
      ctrlKey: true,
      altKey: true,
    })
    expect(chordFromEvent(new KeyboardEvent('keydown', { key: '€', code: 'KeyE', modifierAltGraph: true }))).toBe('$mod+Alt+e')
  })
})

describe('KeybindingsControl on Windows', () => {
  beforeEach(() => {
    updateUserSetting.mockClear()
    registerCommand({
      id: 'app.newAgent',
      title: 'New Agent',
      category: 'App',
      handler: () => {},
    })
  })

  afterEach(() => {
    cleanup()
    resetCommands()
  })

  it('refuses AltGr, says why, and still records the next combination', async () => {
    render(() => (
      <PreferencesProvider>
        <KeybindingsControl />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(screen.getByText('New Agent')).toBeTruthy())
    fireEvent.click(screen.getByTestId('keybinding-app.newAgent'))

    // Windows sends a Ctrl press before the AltGr press.
    keydown({ key: 'Control', code: 'ControlLeft', ctrlKey: true })
    keydown({ key: 'AltGraph', code: 'AltRight', modifierAltGraph: true })
    expect(screen.queryByTestId('keybinding-error')).toBeNull()
    keydown({ key: '€', code: 'KeyE', modifierAltGraph: true })
    expect(screen.getByTestId('keybinding-error').textContent).toContain('AltGr')
    expect(updateUserSetting).not.toHaveBeenCalled()

    keydown({
      key: 'y',
      code: 'KeyY',
      ctrlKey: true,
      altKey: true,
    })
    await waitFor(() => expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({
      partialJson: JSON.stringify([
        { key: '$mod+Alt+y', command: 'app.newAgent', when: '!dialogOpen' },
      ]),
    })))
    expect(screen.queryByTestId('keybinding-error')).toBeNull()
  })
})
