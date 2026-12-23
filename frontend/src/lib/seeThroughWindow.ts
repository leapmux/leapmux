/**
 * What shows behind the window of LeapMux Desktop.
 *
 * The desktop shell creates its window transparent, so the page alone decides
 * what the user sees through: a pixel that the page leaves unpainted shows the
 * windows and the desktop picture behind LeapMux. A web browser paints its own
 * surface behind every page, so nothing shows through there.
 *
 * The page keeps its opaque background until a tile needs it open. Every other
 * surface of the shell paints its own background, but a screen without tiles
 * (the start screen, a sign-in page, a loading state) relies on the one of the
 * page.
 */
import { getCapabilities } from '~/api/platformBridge'

/** On `<html>` while the page background is open. `~/styles/global.css.ts` reads it. */
export const SEE_THROUGH_ATTRIBUTE = 'data-see-through'

let holders = 0

/** Whether the window of this app can show what is behind it. */
export function canSeeThroughWindow(): boolean {
  return getCapabilities().seeThroughWindow
}

/**
 * Open the page background, and return the function that lets go of it.
 *
 * The background closes when the last holder lets go. A second call of one
 * release function does nothing.
 */
export function holdPageSeeThrough(): () => void {
  let held = true
  holders++
  document.documentElement.setAttribute(SEE_THROUGH_ATTRIBUTE, '')
  return () => {
    if (!held)
      return
    held = false
    holders--
    if (holders === 0)
      document.documentElement.removeAttribute(SEE_THROUGH_ATTRIBUTE)
  }
}
