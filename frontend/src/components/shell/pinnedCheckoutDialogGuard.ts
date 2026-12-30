import type { DialogState } from '~/hooks/createDialogState'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createEffect } from 'solid-js'

export interface PinnedDialogTarget {
  checkoutPinId?: string | undefined
}

export const PINNED_CHECKOUT_CHANGED_MESSAGE = 'This pinned checkout changed. Select the checkout again.'

/**
 * Open a checkout-scoped dialog and verify its pin on demand when the cached
 * state is `'unknown'` or idle `'loading'` (for example after a transient probe
 * failure or while the workspace is collapsed).
 */
export function openPinnedCheckoutDialog<T extends PinnedDialogTarget>(
  dialog: DialogState<T>,
  pins: Pick<CheckoutPinsStore, 'ensureResolved'>,
  payload: T,
): void {
  if (payload.checkoutPinId)
    void pins.ensureResolved(payload.checkoutPinId)
  dialog.open(payload)
}

/**
 * Close a checkout-scoped dialog whenever its pin is neither ready nor actively
 * verifying. Wait while verification is in flight so a transient `'unknown'` or
 * invalidated `'loading'` pin can recover instead of closing immediately.
 */
export function usePinnedCheckoutDialogGuard(
  dialogs: readonly Pick<DialogState<PinnedDialogTarget>, 'value' | 'close'>[],
  pins: Pick<CheckoutPinsStore, 'ready' | 'isResolving'>,
  onUnavailable: (message: string) => void,
): void {
  createEffect(() => {
    for (const dialog of dialogs) {
      const pinId = dialog.value()?.checkoutPinId
      if (pinId && !pins.ready(pinId) && !pins.isResolving(pinId)) {
        dialog.close()
        onUnavailable(PINNED_CHECKOUT_CHANGED_MESSAGE)
      }
    }
  })
}
