import { isImeKeyEvent } from '~/lib/imeKeyEvent'

/**
 * Cmd/Ctrl+Enter in a field saves. Enter alone never does, also not in a field of a form inside the dialog, which a
 * browser would submit. An open menu and a dialog above this one own their keys.
 */
export function onSaveKey(event: KeyboardEvent & { currentTarget: HTMLElement, target: Element }, save: () => void): void {
  const { currentTarget, target } = event
  if (event.key !== 'Enter' || event.defaultPrevented || isImeKeyEvent(event) || target.closest('[popover]') || target.closest('dialog') !== currentTarget.closest('dialog'))
    return
  if (event.metaKey || event.ctrlKey) {
    event.preventDefault()
    save()
  }
  else if (target instanceof HTMLInputElement) {
    event.preventDefault()
  }
}
