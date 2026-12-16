import { describe, expect, it } from 'vitest'
import { createActiveClientStore } from './activeClient'

describe('activeClientStore', () => {
  it('starts empty', () => {
    const store = createActiveClientStore()
    expect(store.active()).toBe('')
  })

  it('stores the latest active client id', () => {
    const store = createActiveClientStore()
    store.update('clientA')
    expect(store.active()).toBe('clientA')
    store.update('clientB')
    expect(store.active()).toBe('clientB')
  })

  it('clears the active client when updated with empty string or cleared', () => {
    const store = createActiveClientStore()
    store.update('clientA')
    store.update('')
    expect(store.active()).toBe('')
    store.update('clientB')
    store.clear()
    expect(store.active()).toBe('')
  })
})
