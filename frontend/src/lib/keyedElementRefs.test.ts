import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { bindElementSignal, createKeyedElementRefs } from './keyedElementRefs'

describe('createKeyedElementRefs', () => {
  it('removes an element when its owner is disposed', () => {
    const refs = createKeyedElementRefs<string, HTMLButtonElement>()
    const element = document.createElement('button')
    let dispose!: () => void
    createRoot((rootDispose) => {
      dispose = rootDispose
      refs.register('one', element)
    })

    expect(refs.get('one')).toBe(element)
    dispose()
    expect(refs.get('one')).toBeUndefined()
  })

  it('does not delete a replacement when the old owner is disposed', () => {
    const refs = createKeyedElementRefs<string, HTMLButtonElement>()
    const oldElement = document.createElement('button')
    const newElement = document.createElement('button')
    let disposeOld!: () => void
    let disposeNew!: () => void
    createRoot((dispose) => {
      disposeOld = dispose
      refs.register('one', oldElement)
    })
    createRoot((dispose) => {
      disposeNew = dispose
      refs.register('one', newElement)
    })

    disposeOld()
    expect(refs.get('one')).toBe(newElement)

    disposeNew()
    expect(refs.get('one')).toBeUndefined()
  })
})

describe('bindElementSignal', () => {
  it('stores an element and clears it when its owner is disposed without clobbering a replacement', () => {
    const [el, setEl] = createSignal<HTMLDivElement | undefined>(undefined)
    const bind = bindElementSignal(setEl)
    const first = document.createElement('div')
    const second = document.createElement('div')
    let disposeFirst!: () => void
    let disposeSecond!: () => void

    createRoot((dispose) => {
      disposeFirst = dispose
      bind(first)
    })
    expect(el()).toBe(first)

    createRoot((dispose) => {
      disposeSecond = dispose
      bind(second)
    })
    expect(el()).toBe(second)

    disposeFirst()
    expect(el()).toBe(second)

    disposeSecond()
    expect(el()).toBeUndefined()
  })
})
