import type { Accessor, JSX } from 'solid-js'
import type { DraftTab } from '~/stores/draftTabs.store'
import { createEffect, createMemo, createSignal, For, onCleanup, untrack, useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as styles from './DraftLauncherLayer.css'

interface Slot {
  element: HTMLElement
  tileId: string
  activate: () => void
  render: (element: Accessor<HTMLElement>) => JSX.Element
}

const slotsContext = createStableContext<{
  register: (id: string, slot: Slot) => void
  invalidateGeometry: () => void
}>('shell/DraftLauncherLayer')

export function useDraftLauncherGeometry(...tracks: Accessor<unknown>[]) {
  const layer = useContext(slotsContext)
  if (layer) {
    createEffect(() => {
      for (const track of tracks)
        track()
      layer.invalidateGeometry()
    })
  }
}

export function DraftLauncherSlot(props: Omit<Slot, 'element'> & { draft: DraftTab }) {
  const layer = useContext(slotsContext)
  if (!layer)
    throw new Error('A draft launcher needs a layout root.')
  return (
    <div
      class={styles.slot}
      data-launcher-slot={props.draft.id}
      data-launcher-tile-id={props.tileId}
      ref={element => layer.register(props.draft.id, {
        element,
        tileId: props.tileId,
        activate: props.activate,
        render: props.render,
      })}
    />
  )
}

// The editor belongs to the layout root. Only its slot changes when a split collapses.
export function DraftLauncherLayer(props: { children: JSX.Element }) {
  const [slots, setSlots] = createSignal(new Map<string, Slot>())
  let layer!: HTMLDivElement
  const registered = new Map<string, Slot>()
  const [revision, invalidate] = createSignal(0)
  const [geometry, setGeometry] = createSignal(0)
  // Solid runs effects after rendering all leaves. Publish the final set once,
  // so a replacement slot keeps its editor and retired panels disappear together.
  createEffect(() => {
    revision()
    setSlots(new Map(registered))
  })
  function register(id: string, slot: Slot) {
    registered.set(id, slot)
    invalidate(value => value + 1)
    onCleanup(() => {
      if (registered.get(id) === slot) {
        registered.delete(id)
        invalidate(value => value + 1)
      }
    })
  }

  function render(id: string) {
    const slot = createMemo(() => slots().get(id)!)
    let host!: HTMLDivElement
    const measure = () => {
      const target = slot().element
      if (!target.isConnected || !layer?.isConnected)
        return
      const rect = target.getBoundingClientRect()
      if (!rect.width || !rect.height)
        return
      const parent = layer.getBoundingClientRect()
      Object.assign(host.style, {
        left: `${rect.left - parent.left}px`,
        top: `${rect.top - parent.top}px`,
        width: `${rect.width}px`,
        height: `${rect.height}px`,
      })
    }
    createEffect(() => {
      geometry()
      measure()
    })
    createEffect(() => {
      const target = slot().element
      const observer = createRafResizeObserver(measure)
      observer?.observe(target)
      observer?.observe(layer)
      window.addEventListener('scroll', measure, true)
      window.addEventListener('resize', measure)
      onCleanup(() => {
        observer?.disconnect()
        window.removeEventListener('scroll', measure, true)
        window.removeEventListener('resize', measure)
      })
    })
    const draw = untrack(slot).render
    return (
      <div
        class={styles.host}
        ref={host}
        data-draft-id={id}
        data-launcher-tile-id={slot().tileId}
        onPointerDown={() => slot().activate()}
        onFocusIn={() => slot().activate()}
      >
        {draw(() => slot().element)}
      </div>
    )
  }

  return (
    <slotsContext.Provider value={{ register, invalidateGeometry: () => setGeometry(value => value + 1) }}>
      {props.children}
      <div ref={layer} class={styles.layer}>
        <For each={Array.from(slots().keys())}>{render}</For>
      </div>
    </slotsContext.Provider>
  )
}
