import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPaneRegistry } from './paneRegistry'

const ATTRIBUTE = 'data-test-pane'

function pane(tabId?: string) {
  const root = document.createElement('div')
  root.setAttribute(ATTRIBUTE, '')
  if (tabId)
    root.dataset.tabId = tabId
  const button = document.createElement('button')
  root.append(button)
  document.body.append(root)
  return { root, button }
}

afterEach(() => {
  document.body.replaceChildren()
})

describe('createPaneRegistry', () => {
  it('finds a pane by an element in it, by the focus, and by the ID of its tab', () => {
    const registry = createPaneRegistry(ATTRIBUTE)
    const { root, button } = pane('t1')
    const handle = { focusPane: vi.fn(() => true) }
    registry.register(root, handle)
    expect(registry.forElement(button)).toBe(handle)
    expect(registry.forElement(null)).toBeUndefined()
    expect(registry.focused()).toBeUndefined()
    button.focus()
    expect(registry.focused()).toBe(handle)
    expect(registry.focusTab('t1')).toBe(true)
    expect(registry.focusTab('t2')).toBe(false)
    expect(registry.focusTab('')).toBe(false)
    expect(handle.focusPane).toHaveBeenCalledOnce()
  })

  it('reports no focus for a pane that refuses it or cannot take it', () => {
    const registry = createPaneRegistry(ATTRIBUTE)
    registry.register(pane().root, { focusPane: () => false }, 'refuses')
    registry.register(pane().root, {}, 'cannot')
    expect(registry.focusTab('refuses')).toBe(false)
    expect(registry.focusTab('cannot')).toBe(false)
  })

  it('keeps a newer registration when an older one of the same pane ends', () => {
    const registry = createPaneRegistry(ATTRIBUTE)
    const { root, button } = pane('t1')
    const endOld = registry.register(root, {})
    const newer = { focusPane: vi.fn(() => true) }
    const endNew = registry.register(root, newer)
    endOld()
    expect(registry.forElement(button)).toBe(newer)
    expect(registry.focusTab('t1')).toBe(true)
    endNew()
    expect(registry.forElement(button)).toBeUndefined()
    expect(registry.focusTab('t1')).toBe(false)
  })

  it('keeps two registries apart', () => {
    const first = createPaneRegistry(ATTRIBUTE)
    const second = createPaneRegistry('data-other-pane')
    first.register(pane('t1').root, { focusPane: () => true })
    expect(second.focusTab('t1')).toBe(false)
  })
})
