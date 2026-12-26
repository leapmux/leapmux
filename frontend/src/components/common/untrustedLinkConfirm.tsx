import type { ContextProviderComponent } from 'solid-js'
import type { UntrustedLinkConfirm, UntrustedLinkHandler } from '~/lib/untrustedLinks'
import { useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'
import { STRICT_UNTRUSTED_LINK_POLICY } from '~/lib/untrustedLinks'

const failClosedConfirm: UntrustedLinkConfirm = async () => false

const failClosedHandler: UntrustedLinkHandler = {
  confirm: failClosedConfirm,
  policy: () => STRICT_UNTRUSTED_LINK_POLICY,
}

const UntrustedLinkConfirmContext = createStableContext<UntrustedLinkHandler>(
  'common/untrustedLinkConfirm',
  failClosedHandler,
)

/**
 * Provide the app's untrusted-link confirmation handler and live policy to
 * descendant surfaces (terminals, Mermaid diagrams, and HTML artifact previews).
 */
export const UntrustedLinkConfirmProvider: ContextProviderComponent<UntrustedLinkHandler>
  = UntrustedLinkConfirmContext.Provider

/**
 * Read the ambient untrusted-link confirmation handler and policy.
 *
 * Defaults to a fail-closed handler outside `AppShell` so an external link
 * whose risk cannot be disclosed to the user never opens.
 */
export function useUntrustedLinkConfirm(): UntrustedLinkHandler {
  return useContext(UntrustedLinkConfirmContext)
}
