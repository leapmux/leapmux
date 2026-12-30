import { hasOpenMenuPopover, INPUT_OR_EDITABLE_SELECTOR, isTypingElement } from '~/lib/textInputBehavior'

/** Return the direction of a slide or artifact shortcut, or zero for an unrelated key. */
export function viewerStep(event: KeyboardEvent, allowAltArrows = false): -1 | 0 | 1 {
  if (event.key !== '[' && event.key !== ']' && !(allowAltArrows && event.altKey))
    return 0
  const { target } = event
  if (event.metaKey || event.defaultPrevented || event.isComposing || !(target instanceof Element)
    || isTypingElement(target) || target.closest(`${INPUT_OR_EDITABLE_SELECTOR}, [role="menu"], [role="tree"]`) || hasOpenMenuPopover()) {
    return 0
  }
  // Some keyboard layouts type a bracket with AltGr or with Option.
  if (!event.ctrlKey || event.getModifierState('AltGraph')) {
    if (event.key === '[')
      return -1
    if (event.key === ']')
      return 1
  }
  if (allowAltArrows && event.altKey && !event.ctrlKey && !event.shiftKey) {
    if (event.key === 'ArrowLeft')
      return -1
    if (event.key === 'ArrowRight')
      return 1
  }
  return 0
}
