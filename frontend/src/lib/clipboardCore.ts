// Framework-free temporary-textarea clipboard fallback shared by the SolidJS
// app (`clipboard.ts`), the site Mermaid card bundle (`mermaidCard.ts`), and
// the site copy-prompt script (`site/assets/js/copy-prompt.js` via Hugo mount).
// Relative/DOM-only with zero `~/` aliases or UI framework imports.

export interface TemporaryTextAreaCopyOptions {
  /**
   * Element receiving the temporary `<textarea>`. Pass the enclosing `<dialog>`
   * when copying from inside a top-layer modal dialog so inertness does not
   * block selection; defaults to `document.body`.
   */
  container?: Element | null | undefined
  /**
   * Optional hook invoked before mounting the temporary `<textarea>`. May
   * return a cleanup callback invoked inside `finally` after the `<textarea>`
   * is removed (for example, saving and restoring a live DOM/Shadow DOM
   * selection).
   */
  beforeCopy?: (() => (() => void) | void) | undefined
  /**
   * Element to restore keyboard focus to after removing the temporary
   * `<textarea>`. Defaults to `document.activeElement` captured before mount.
   */
  restoreFocusTo?: Element | null | undefined
}

/**
 * Copy `text` through a temporary off-screen readonly `<textarea>` and
 * `document.execCommand('copy')`, removing the element and restoring focus
 * (and any caller-saved state) inside `finally`.
 *
 * `focus()` + `select()` + `setSelectionRange()` is used rather than a
 * `contentEditable` Range so both Blink and iOS WebKit copy reliably, while
 * `readOnly` prevents iOS from raising the on-screen keyboard.
 *
 * Returns `false` without throwing when `document` or `document.execCommand`
 * is unavailable or refuses the copy.
 */
export function copyWithTemporaryTextArea(
  text: string,
  options: TemporaryTextAreaCopyOptions = {},
): boolean {
  // oxlint-disable-next-line typescript/no-deprecated -- a page without a secure context has no Clipboard API, and this is its only way to copy
  if (typeof document === 'undefined' || typeof document.execCommand !== 'function')
    return false
  const host = options.container ?? document.body
  if (!host)
    return false

  const activeElement = options.restoreFocusTo !== undefined
    ? options.restoreFocusTo
    : document.activeElement
  const captureBeforeCopy = (): (() => void) | void => {
    try {
      return options.beforeCopy?.()
    }
    catch {
      // Caller state capture must not block copying.
      return undefined
    }
  }
  const afterCopy = captureBeforeCopy()

  const holder = document.createElement('textarea')
  holder.value = text
  holder.readOnly = true
  holder.setAttribute('aria-hidden', 'true')
  // Off-screen yet rendered with non-zero dimensions so selection succeeds.
  holder.style.cssText = 'position:fixed;top:0;left:0;width:1px;height:1px;padding:0;border:0;margin:0;opacity:0'
  host.appendChild(holder)

  try {
    holder.focus({ preventScroll: true })
    holder.select()
    holder.setSelectionRange(0, text.length)
    // oxlint-disable-next-line typescript/no-deprecated -- see the check above
    return document.execCommand('copy')
  }
  catch {
    return false
  }
  finally {
    holder.remove()
    try {
      afterCopy?.()
      if (activeElement instanceof HTMLElement && activeElement.isConnected)
        activeElement.focus({ preventScroll: true })
    }
    catch {
      // Never replace a completed copy result with a restore failure.
    }
  }
}
