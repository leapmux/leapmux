/** The `keyCode` that a browser reports for a keystroke that an input method consumed. */
const KEY_CODE_IME_PROCESS = 229

/**
 * Whether an input method consumed this key event, so that the app must leave it alone.
 *
 * `isComposing` alone misses one keystroke. WebKit ends a composition before it reports the
 * Enter that commits the text, so that Enter carries `isComposing: false`. Only the
 * deprecated `keyCode` still marks it, and no newer property replaces that value.
 */
export function isImeKeyEvent(event: KeyboardEvent): boolean {
  // oxlint-disable-next-line typescript/no-deprecated -- see above: no other property marks the Enter that commits a composition in WebKit
  return event.isComposing || event.keyCode === KEY_CODE_IME_PROCESS
}
