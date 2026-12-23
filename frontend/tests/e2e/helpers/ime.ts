import type { CDPSession } from '@playwright/test'

/**
 * What an input method selects while it composes: nothing, with the caret after
 * the text, or the whole text, as the Korean input method of macOS does.
 */
type CompositionSelection = 'caret-at-end' | 'whole-text'

/**
 * Set the text of the current composition with one keystroke, or start a
 * composition with it. Chromium then reports genuine composition events.
 *
 * Every keystroke that an input method consumes carries the legacy keyCode 229.
 * The IME layer of the terminal reads that code to hold the keystroke back from
 * xterm, so this sends it too.
 */
export async function composeText(cdp: CDPSession, text: string, selection: CompositionSelection): Promise<void> {
  await cdp.send('Input.dispatchKeyEvent', {
    type: 'rawKeyDown',
    windowsVirtualKeyCode: 229,
    nativeVirtualKeyCode: 229,
    key: 'Process',
  })
  await cdp.send('Input.imeSetComposition', {
    text,
    selectionStart: selection === 'whole-text'
      ? 0
      : text.length,
    selectionEnd: text.length,
  })
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Process' })
}
