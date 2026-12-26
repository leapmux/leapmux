import type { UntrustedLinkConfirm, UntrustedLinkPolicy } from './untrustedLinks'
import { UNTRUSTED_LINK_ATTRIBUTE } from './untrustedLinkAttribute'
import { activateUntrustedLink, classifyUntrustedLink, linkLabelFromText, STRICT_UNTRUSTED_LINK_POLICY } from './untrustedLinks'

/**
 * Route every click on an untrusted anchor under `root` through the same
 * policy a terminal hyperlink takes.
 *
 * Returns the function that removes the listeners.
 *
 * It intercepts NOTHING that the policy would open anyway. That is deliberate
 * on two counts: the existing route stays in charge of the ordinary link (the
 * opener plugin's own listener under the desktop shell, the browser otherwise),
 * and `window.open` keeps the user activation that a popup blocker looks for.
 * Only a link that needs a prompt, or that must not open at all, is taken over
 * -- and `preventDefault` is what takes it over, because the opener plugin's
 * injected listener begins by returning on `event.defaultPrevented`.
 *
 * A modified click (a new tab, a background tab) and a middle click are held
 * to the same rule. Each one is a way to open the link, so each one is a way
 * around the prompt, and `auxclick` is where a browser reports the middle
 * button.
 */
export function interceptUntrustedLinkClicks(
  root: HTMLElement,
  confirm: UntrustedLinkConfirm,
  readPolicy: () => UntrustedLinkPolicy = () => STRICT_UNTRUSTED_LINK_POLICY,
): () => void {
  const onClick = (event: MouseEvent) => {
    if (event.defaultPrevented)
      return
    const anchor = event.composedPath().find(
      (node): node is HTMLAnchorElement => node instanceof HTMLAnchorElement,
    )
    if (!anchor?.hasAttribute(UNTRUSTED_LINK_ATTRIBUTE))
      return
    // `href` over `getAttribute('href')`: the property is already resolved
    // against the document, so a relative address arrives here as the absolute
    // one the click would actually open.
    const uri = anchor.href
    const label = linkLabelFromText(anchor.textContent ?? '')
    const policy = readPolicy()
    if (classifyUntrustedLink(uri, label, policy).kind === 'open')
      return

    event.preventDefault()
    void activateUntrustedLink(uri, label, confirm, policy)
  }

  root.addEventListener('click', onClick, { capture: true })
  root.addEventListener('auxclick', onClick, { capture: true })
  return () => {
    root.removeEventListener('click', onClick, { capture: true })
    root.removeEventListener('auxclick', onClick, { capture: true })
  }
}
