import type { ContextProviderComponent } from 'solid-js'
import type { UntrustedLinkConfirm } from '~/lib/untrustedLinks'
import { useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'

const failClosedConfirm: UntrustedLinkConfirm = async () => false

const UntrustedLinkConfirmContext = createStableContext<UntrustedLinkConfirm>(
  'common/untrustedLinkConfirm',
  failClosedConfirm,
)

/**
 * Provide the app's untrusted-link confirmation dialog handler to descendant
 * surfaces (such as Mermaid diagrams rendered inside chat rows or file views).
 */
export const UntrustedLinkConfirmProvider: ContextProviderComponent<UntrustedLinkConfirm>
  = UntrustedLinkConfirmContext.Provider

/**
 * Read the ambient untrusted-link confirmation handler.
 *
 * Defaults to a fail-closed `async () => false` outside `AppShell` so an
 * external link whose risk cannot be disclosed to the user never opens.
 */
export function useUntrustedLinkConfirm(): UntrustedLinkConfirm {
  return useContext(UntrustedLinkConfirmContext)
}
