import type { Accessor, Setter } from 'solid-js'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { createReaderCountedMap } from './readerCountedMap'

interface Row {
  text: Accessor<string>
  setText: Setter<string>
}

function setup() {
  return createReaderCountedMap<Row>(() => {
    const [text, setText] = createSignal('')
    return { text, setText }
  }, row => row.setText(''))
}

describe('createReaderCountedMap', () => {
  it('creates no value for a read outside a reactive scope', () => {
    const map = setup()
    expect(map.read('a')).toBeUndefined()
    expect(map.size()).toBe(0)
  })

  it('subscribes a reader that came before the first write, and deletes the value with the last reader', () => {
    const map = setup()
    const seen: string[] = []
    const disposers = [0, 1].map(() => createRoot((dispose) => {
      createEffect(() => seen.push(map.read('a')!.text()))
      return dispose
    }))
    expect(map.size()).toBe(1)
    map.write('a').setText('live')
    expect(seen).toEqual(['', '', 'live', 'live'])
    map.drop(['a', 'absent'])
    expect(seen.slice(4)).toEqual(['', ''])
    disposers[0]!()
    expect(map.size()).toBe(1)
    disposers[1]!()
    expect(map.size()).toBe(0)
  })

  it('keeps a written value without a reader until it is dropped', () => {
    const map = setup()
    const dispose = createRoot((d) => {
      createEffect(() => map.read('a'))
      return d
    })
    map.write('a').setText('live')
    dispose()
    expect(map.read('a')?.text()).toBe('live')
    map.write('b')
    map.dropAll()
    expect(map.size()).toBe(0)
  })
})
