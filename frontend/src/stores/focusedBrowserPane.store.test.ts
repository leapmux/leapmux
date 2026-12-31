import { afterEach, describe, expect, it, vi } from 'vitest'
import { BROWSER_PANE_ATTRIBUTE, focusBrowserPane, getBrowserPaneForElement, getFocusedBrowserPane, registerBrowserPane } from './focusedBrowserPane.store'

/** A pane root with one focusable button inside, attached to the document. */
function paneWithButton(): { pane: HTMLElement, button: HTMLButtonElement } {
  const pane = document.createElement('div')
  pane.setAttribute(BROWSER_PANE_ATTRIBUTE, '')
  const button = document.createElement('button')
  pane.append(button)
  document.body.append(pane)
  return { pane, button }
}

afterEach(() => {
  document.body.replaceChildren()
})

describe('getFocusedBrowserPane', () => {
  it('finds the pane that holds focus', () => {
    const first = paneWithButton()
    const second = paneWithButton()
    const firstHandle = {
      toggleElementPicker: vi.fn(),
    }
    const secondHandle = {
      toggleElementPicker: vi.fn(),
    }
    registerBrowserPane(first.pane, firstHandle)
    registerBrowserPane(second.pane, secondHandle)
    second.button.focus()
    expect(getFocusedBrowserPane()).toBe(secondHandle)
    first.button.focus()
    expect(getFocusedBrowserPane()).toBe(firstHandle)
  })

  it('finds no pane while focus is outside every pane', () => {
    const { pane } = paneWithButton()
    registerBrowserPane(pane, {
      toggleElementPicker: vi.fn(),
    })
    const outside = document.createElement('button')
    document.body.append(outside)
    outside.focus()
    expect(getFocusedBrowserPane()).toBeUndefined()
  })

  // The pane renders the attribute before its `onMount` registers the handle,
  // so focus can sit in a marked root that has no handle yet.
  it('finds no pane for a marked root that never registered', () => {
    const { button } = paneWithButton()
    button.focus()
    expect(getFocusedBrowserPane()).toBeUndefined()
  })

  it('finds no pane once the pane unregistered', () => {
    const { pane, button } = paneWithButton()
    const unregister = registerBrowserPane(pane, {
      toggleElementPicker: vi.fn(),
    })
    button.focus()
    unregister()
    expect(getFocusedBrowserPane()).toBeUndefined()
  })

  it('keeps a newer registration of the same element when an older one unregisters', () => {
    const { pane, button } = paneWithButton()
    const unregisterOld = registerBrowserPane(pane, {
      toggleElementPicker: vi.fn(),
    })
    const newer = {
      toggleElementPicker: vi.fn(),
    }
    registerBrowserPane(pane, newer)
    unregisterOld()
    button.focus()
    expect(getFocusedBrowserPane()).toBe(newer)
  })
})

describe('getBrowserPaneForElement', () => {
  it('resolves nested elements inside a registered pane and focuses by tabId', () => {
    const { pane, button } = paneWithButton()
    pane.setAttribute('data-tab-id', 'browser-tab-1')
    const focusPane = vi.fn()
    const handle = {
      tabId: 'browser-tab-1',
      toggleElementPicker: vi.fn(),
      focusPane,
    }
    const unregister = registerBrowserPane(pane, handle)

    expect(getBrowserPaneForElement(button)).toBe(handle)
    expect(getBrowserPaneForElement(pane)).toBe(handle)

    const outside = document.createElement('div')
    document.body.append(outside)
    expect(getBrowserPaneForElement(outside)).toBeUndefined()
    expect(getBrowserPaneForElement(null)).toBeUndefined()

    focusBrowserPane('browser-tab-1')
    expect(focusPane).toHaveBeenCalledTimes(1)

    unregister()
    focusBrowserPane('browser-tab-1')
    expect(focusPane).toHaveBeenCalledTimes(1)
  })
})
