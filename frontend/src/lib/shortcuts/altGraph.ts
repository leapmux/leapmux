// Tells a key press with AltGr from a key press with Ctrl and Alt.
//
// AltGr is the right Alt key of a layout that types a third character with it,
// such as the euro sign with AltGr+E on a German keyboard. It types, so it must
// run no shortcut. Windows itself handles AltGr as Ctrl+Alt, and tinykeys reads
// the `AltGraph` state as Ctrl+Alt on Windows and as Alt on Linux. Without the
// functions of this module, AltGr+E is therefore the shortcut `$mod+Alt+e`.
//
// What a browser reports in a `keydown`:
//
// | Keys                                          | ctrlKey | altKey | AltGraph |
// | --------------------------------------------- | ------- | ------ | -------- |
// | AltGr + key, Windows and Linux                | false   | false  | true     |
// | Ctrl + left Alt + key, no AltGr character     | true    | true   | false    |
// | Ctrl + left Alt + key, AltGr character exists | false   | false  | true     |
// | Option + key, macOS                           | false   | true   | either   |
//
// Chromium (also WebView2), Firefox, and WebKitGTK agree on the first row, and
// Chromium and Firefox on the third. The third row exists on Windows only,
// because Windows types the AltGr character for Ctrl+Alt also. The first and the
// third row are the same event, so this module follows the left Alt key.

/** Whether the left Alt key went down and did not go up yet. */
let leftAltDown = false

function altGraphActive(e: KeyboardEvent): boolean {
  // Autofill dispatches a plain `Event` of type `keydown`, which has no such method.
  return typeof e.getModifierState === 'function' && e.getModifierState('AltGraph')
}

function trackLeftAlt(e: KeyboardEvent): void {
  if (e.code === 'AltLeft')
    leftAltDown = e.type === 'keydown'
  // The `keyup` is lost when another window takes the focus. Each later press
  // that reports no Alt then proves that the key is up.
  else if (!e.altKey && !altGraphActive(e))
    leftAltDown = false
}

if (typeof window !== 'undefined') {
  window.addEventListener('keydown', trackLeftAlt, true)
  window.addEventListener('keyup', trackLeftAlt, true)
  window.addEventListener('blur', () => {
    leftAltDown = false
  })
}

/** Whether `e` reports `AltGraph` in place of the Alt key that the person holds. */
function altGraphReplacesAlt(e: KeyboardEvent): boolean {
  return altGraphActive(e) && !e.altKey
}

/** Whether the person pressed this key with AltGr. */
export function isAltGrPress(e: KeyboardEvent): boolean {
  return altGraphReplacesAlt(e) && !leftAltDown
}

/** Whether the person holds Ctrl, also where the browser reports Ctrl+Alt as `AltGraph`. */
export function holdsCtrl(e: KeyboardEvent): boolean {
  return e.ctrlKey || (altGraphReplacesAlt(e) && leftAltDown)
}

/** Whether the person holds Alt, also where the browser reports Ctrl+Alt as `AltGraph`. */
export function holdsAlt(e: KeyboardEvent): boolean {
  return e.altKey || (altGraphReplacesAlt(e) && leftAltDown)
}
