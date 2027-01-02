import type { JSX } from 'solid-js'
import { useWindowPointerDrag } from '~/components/shell/windowPointerDrag'
import { clamp } from '~/lib/clamp'
import * as styles from './PaneSplitter.css'

const KEY_STEP_PX = 16

/** A vertical splitter that sets the width of the pane on its left, by drag or by the arrow keys, Home, and End. */
export function PaneSplitter(props: {
  'aria-label': string
  /** The width that the pane shows now. */
  'width': number
  'min': number
  'max': number
  'onWidthChange': (width: number) => void
  /** The user changed the width. A drag reports the last width once, at its end. */
  'onCommit': (width: number) => void
}): JSX.Element {
  const drag = useWindowPointerDrag()

  function startResize(event: PointerEvent) {
    event.preventDefault()
    const startX = event.clientX
    const startWidth = props.width
    let latest = startWidth
    let changed = false
    drag.start({
      onMove: (move) => {
        const next = clamp(startWidth + move.clientX - startX, props.min, props.max)
        if (next !== latest) {
          latest = next
          changed = true
          props.onWidthChange(next)
        }
      },
      onUp: () => {
        // `width` can be less than the saved width, because a narrow tab limits it. A drag that
        // changed nothing must not replace the saved width with the limited one.
        if (changed)
          props.onCommit(latest)
      },
      coalesce: true,
    })
  }

  function resizeByKey(event: KeyboardEvent) {
    const raw = {
      ArrowLeft: props.width - KEY_STEP_PX,
      ArrowRight: props.width + KEY_STEP_PX,
      Home: props.min,
      End: props.max,
    }[event.key]
    if (raw === undefined || event.altKey || event.ctrlKey || event.metaKey)
      return
    event.preventDefault()
    const next = clamp(raw, props.min, props.max)
    if (next !== props.width) {
      props.onWidthChange(next)
      props.onCommit(next)
    }
  }

  return (
    <div
      class={styles.splitter}
      role="separator"
      tabIndex={0}
      aria-orientation="vertical"
      aria-label={props['aria-label']}
      aria-valuemin={props.min}
      aria-valuemax={props.max}
      aria-valuenow={Math.round(props.width)}
      onPointerDown={startResize}
      onKeyDown={resizeByKey}
    />
  )
}
