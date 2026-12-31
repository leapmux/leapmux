import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createViewerPosition } from './viewerPosition'

describe('createViewerPosition', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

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

  it('promotes a deferred override across key arrival and identity changes, then falls back to saved position', () => {
    const rafCallbacks: FrameRequestCallback[] = []
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb) => {
      rafCallbacks.push(cb)
      return rafCallbacks.length
    })
    vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(() => {})

    const root = document.createElement('div')
    document.body.append(root)
    try {
      const [key, setKey] = createSignal<string | undefined>(undefined)
      const [identity, setIdentity] = createSignal('v1')
      const [measurable, setMeasurable] = createSignal(false)
      const onRestored = vi.fn()
      const initial = vi.fn()
      let savedTop = 55
      let pos!: ReturnType<typeof createViewerPosition<string>>
      const dispose = createRoot((d) => {
        pos = createViewerPosition({
          identity,
          key,
          visible: () => true,
          measurable,
          root: () => root,
          readPosition: () => ({ outer: { top: savedTop, left: 0 } }),
          onRestored,
          writePosition: () => {},
          initial,
        })
        return d
      })
      try {
        // Queued before key exists -> stays deferred until key arrives.
        pos.restoreNow({ outer: { top: 320, left: 10 } })
        expect(pos.restoring()).toBe(false)

        // Key arrives and identity refreshes on the same key before measurement completes.
        setKey('doc-a')
        expect(pos.restoring()).toBe(true)
        setIdentity('v2')
        expect(pos.restoring()).toBe(true)

        // Measurable triggers rAF applying override without firing onRestored.
        setMeasurable(true)
        expect(rafCallbacks).toHaveLength(1)
        rafCallbacks.shift()!(16)
        expect(root.scrollTop).toBe(320)
        expect(root.scrollLeft).toBe(10)
        expect(onRestored).not.toHaveBeenCalled()
        expect(initial).not.toHaveBeenCalled()
        expect(pos.restoring()).toBe(false)

        // After override finishes, the next identity change reads the saved position and calls onRestored.
        savedTop = 88
        setIdentity('v3')
        expect(rafCallbacks).toHaveLength(1)
        rafCallbacks.shift()!(32)
        expect(root.scrollTop).toBe(88)
        expect(onRestored).toHaveBeenCalledExactlyOnceWith('doc-a', { outer: { top: 88, left: 0 } })
      }
      finally {
        dispose()
      }
    }
    finally {
      root.remove()
    }
  })

  it('clears a pending override on key change, hide, cancelRestore, or navigating and runs initial when no saved position exists', () => {
    const rafCallbacks: FrameRequestCallback[] = []
    vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb) => {
      rafCallbacks.push(cb)
      return rafCallbacks.length
    })
    vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(() => {})

    const root = document.createElement('div')
    document.body.append(root)
    try {
      const [key, setKey] = createSignal<string | undefined>('doc-a')
      const [identity, setIdentity] = createSignal('v1')
      const [visible, setVisible] = createSignal(true)
      const [measurable, setMeasurable] = createSignal(false)
      const [navigating, setNavigating] = createSignal(false)
      const initial = vi.fn()
      let pos!: ReturnType<typeof createViewerPosition<string>>
      const dispose = createRoot((d) => {
        pos = createViewerPosition({
          identity,
          key,
          visible,
          measurable,
          navigating,
          root: () => root,
          readPosition: () => undefined,
          writePosition: () => {},
          initial,
        })
        return d
      })
      try {
        // Key change drops pending override and falls back to initial().
        pos.restoreNow({ outer: { top: 200, left: 0 } })
        setKey('doc-b')
        setMeasurable(true)
        rafCallbacks.pop()!(16)
        expect(root.scrollTop).toBe(0)
        expect(initial).toHaveBeenCalledTimes(1)

        // Hide drops deferred/pending override so re-showing runs initial().
        setMeasurable(false)
        pos.restoreNow({ outer: { top: 250, left: 0 } })
        setVisible(false)
        setVisible(true)
        setMeasurable(true)
        rafCallbacks.pop()!(32)
        expect(root.scrollTop).toBe(0)
        expect(initial).toHaveBeenCalledTimes(2)

        // cancelRestore clears override before measurement.
        setMeasurable(false)
        pos.restoreNow({ outer: { top: 300, left: 0 } })
        pos.cancelRestore()
        expect(pos.restoring()).toBe(false)

        // navigating=true clears override so leaving navigation does not resurrect it.
        pos.restoreNow({ outer: { top: 350, left: 0 } })
        setNavigating(true)
        expect(pos.restoring()).toBe(false)
        setNavigating(false)
        setIdentity('v2')
        setMeasurable(true)
        rafCallbacks.pop()!(48)
        expect(root.scrollTop).toBe(0)
        expect(initial).toHaveBeenCalledTimes(3)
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
