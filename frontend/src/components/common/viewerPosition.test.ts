import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { createViewerPosition } from './viewerPosition'

describe('createViewerPosition', () => {
  it('returns undefined from readCurrent while unmeasured under an active navigation target', () => {
    const root = document.createElement('div')
    document.body.append(root)
    try {
      const [navigating, setNavigating] = createSignal(true)
      const [measurable, setMeasurable] = createSignal(false)
      let pos!: ReturnType<typeof createViewerPosition>
      const dispose = createRoot((d) => {
        pos = createViewerPosition({
          identity: () => 'doc-1',
          key: () => 'key-1',
          visible: () => true,
          measurable,
          navigating,
          root: () => root,
          readPosition: () => undefined,
          writePosition: () => {},
        })
        return d
      })
      try {
        // While navigating=true and measurable=false, restoring() is false but measured is false.
        expect(pos.restoring()).toBe(false)
        expect(pos.readCurrent()).toBeUndefined()

        // Once navigation completes and layout becomes measurable, readCurrent returns live offsets.
        root.scrollTop = 120
        setNavigating(false)
        setMeasurable(true)
        expect(pos.readCurrent()).toEqual({ outer: { top: 120, left: 0 } })
      }
      finally {
        dispose()
      }
    }
    finally {
      root.remove()
    }
  })
})
