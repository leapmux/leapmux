import type { Component, JSX } from 'solid-js'
import { createEffect, createSignal, on, onCleanup } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as css from './needsAttentionSection.css'

/** The browser rounds both sizes, each one for itself. A hidden line takes far more than this. */
const SLACK_PX = 1

/** The exact sizes of a line and of its text differ by less than this, because the browser adds them up in another order. */
const LINE_SLACK_PX = 0.05

/** Undefined for a box without a size, such as the one of a closed sidebar, because nobody knows it then. */
function showsEverything(box: HTMLElement): boolean | undefined {
  return box.clientWidth === 0
    ? undefined
    : box.scrollHeight - box.clientHeight <= SLACK_PX && box.scrollWidth - box.clientWidth <= SLACK_PX
}

/**
 * The same for a text on one line that ends with "…" when it is cut. A text that is too long by a part of a pixel loses a
 * letter already, and the rounded sizes do not show this.
 */
function showsWholeLine(part: Element): boolean | undefined {
  if (part.clientWidth === 0)
    return undefined
  const text = document.createRange()
  text.selectNodeContents(part)
  return text.getBoundingClientRect().width - part.getBoundingClientRect().width <= LINE_SLACK_PX
}

/**
 * The box with the text that an answer in the sidebar approves. It has room for three lines, and it says whether the
 * whole text fits: a hidden part, such as a second command, must not be approved from here.
 */
export const AttentionText: Component<{
  /** Everything that the box says. */
  text: string
  /** What the tooltip says while the box cuts the text. */
  tooltip: string
  /** The text is a command or a path, and not prose. */
  code?: boolean
  /** A text on one line above the box, when the answer approves it also. `text` has its words then. */
  place?: HTMLElement | undefined
  /** The box and `place` show everything. Undefined while nobody knows it. */
  onFits: (fits: boolean | undefined) => void
  children: JSX.Element
}> = (props) => {
  const [box, setBox] = createSignal<HTMLElement>()
  let probe!: HTMLSpanElement
  const measure = () => {
    const element = box()
    if (!element)
      return
    const shown = [showsEverything(element), ...(props.place ? [showsWholeLine(props.place)] : [])]
    props.onFits(shown.includes(undefined)
      ? undefined
      : shown.every(Boolean))
  }
  // An effect, because the elements have their new text only after the render.
  createEffect(on(() => [box(), props.place, props.text], measure))
  createEffect(() => {
    const observer = createRafResizeObserver(measure)
    // Another font changes the width of the probe also when the full box keeps its size.
    for (const element of [box(), probe, props.place]) {
      if (element)
        observer?.observe(element)
    }
    onCleanup(() => observer?.disconnect())
  })
  return (
    <div class={css.subjectFrame}>
      <span ref={probe} class={props.code ? css.codeProbe : css.probe} aria-hidden="true" />
      <Tooltip text={props.tooltip} showWhen="clipped">
        <div ref={setBox} class={props.code ? `${css.subject} ${css.code}` : css.subject} data-testid="needs-attention-subject">{props.children}</div>
      </Tooltip>
    </div>
  )
}
