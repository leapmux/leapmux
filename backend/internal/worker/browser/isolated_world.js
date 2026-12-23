// LeapMux's script in its isolated world "leapmux" of every page and frame.
// A script of the page runs in another world, so it cannot see or call
// anything here, the binding __leapmuxSelect included.
//
// Headless Chromium draws no native <select> popup. While the user controls
// the tab, this script intercepts the opening of a <select>, keeps a weak
// reference to it under a popup id, and reports its options and its box to
// the Worker, whose viewer draws the popup.
(() => {
  if (globalThis.__leapmuxInstalled)
    return
  globalThis.__leapmuxInstalled = true
  // The Worker sets this when the controller changes.
  globalThis.__leapmuxUserControls = globalThis.__leapmuxUserControls === true

  let popup
  let nextPopup = 0

  // A <select> that renders as a list box takes clicks itself; only one
  // that renders as a drop-down list opens a popup.
  const opensPopup = select => !select.matches(':disabled') && !select.multiple && select.size <= 1

  const report = (select) => {
    const popupId = `select-${++nextPopup}`
    popup = { id: popupId, element: new WeakRef(select) }
    const box = select.getBoundingClientRect()
    __leapmuxSelect(JSON.stringify({
      popupId,
      multiple: select.multiple,
      anchor: { x: box.x, y: box.y, width: box.width, height: box.height },
      options: Array.from(select.options).map((o, index) => ({
        index: typeof o.index === 'number' ? o.index : index,
        value: o.value,
        label: o.label,
        selected: o.selected,
        disabled: o.matches(':disabled'),
        group: o.parentElement instanceof HTMLOptGroupElement ? o.parentElement.label : '',
      })),
    }))
  }

  const selectOf = (event) => {
    const path = event.composedPath()
    for (const node of path) {
      if (node instanceof HTMLSelectElement)
        return node
    }
    return null
  }

  document.addEventListener('mousedown', (event) => {
    if (globalThis.__leapmuxUserControls !== true || event.defaultPrevented || event.button !== 0)
      return
    const select = selectOf(event)
    if (!select || !opensPopup(select))
      return
    event.preventDefault()
    select.focus()
    report(select)
  }, true)

  document.addEventListener('keydown', (event) => {
    if (globalThis.__leapmuxUserControls !== true || event.defaultPrevented)
      return
    if (event.ctrlKey || event.metaKey)
      return
    const select = selectOf(event)
    if (!select || !opensPopup(select))
      return
    const opens = (!event.altKey && (event.key === 'Enter' || event.key === ' '))
      || (event.altKey && event.key === 'ArrowDown')
    if (!opens)
      return
    event.preventDefault()
    report(select)
  }, true)

  // The element of a popup, for the answer; null when it is gone.
  globalThis.__leapmuxPopupElement = (popupId) => {
    if (popup?.id !== popupId)
      return null
    const select = popup.element.deref()
    return select?.isConnected ? select : null
  }

  globalThis.__leapmuxPopupStatus = (popupId, element) => {
    if (!popup || popup.id !== popupId || popup.element.deref() !== element || !element.isConnected)
      return 'gone'
    return popup.answered ? 'answered' : 'open'
  }

  // Record completion before event handlers can open a dialog or another
  // popup. A lost CDP reply must not apply the same answer twice.
  globalThis.__leapmuxMarkPopupAnswered = (popupId) => {
    if (popup && popup.id === popupId)
      popup.answered = true
  }
})()
