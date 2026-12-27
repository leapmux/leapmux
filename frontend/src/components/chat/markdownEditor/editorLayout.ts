import type { DocStats } from './editorSetup'
import { batch, createComputed, createMemo, createSignal, onCleanup, untrack } from 'solid-js'

/**
 * The right padding the collapsed layout falls back to before the action row is
 * measured. The stylesheet declares the same number as the fallback of
 * `--editor-right-pad`, and both exist only for the frames before the first
 * ResizeObserver callback.
 */
const UNMEASURED_RIGHT_PAD_PX = 96

/**
 * Expand as soon as the text would wrap at the narrow width, and collapse only
 * once it clears the threshold by a wider margin. The asymmetry is hysteresis:
 * the layout switch itself changes the measured width, so equal thresholds let
 * a borderline string oscillate.
 */
const EXPAND_MARGIN_PX = 16
const COLLAPSE_MARGIN_PX = 32

/** The DOM the layout measures. Each getter is a ref that resolves after mount. */
export interface EditorLayoutRefs {
  /** The editor wrapper. Hosts the width probe, so the probe inherits its font. */
  editorRoot: () => HTMLElement | undefined
  /**
   * The document's first RENDERED block, whose inline content the probe clones.
   *
   * Safe to read at measurement time: the notifier fires from ProseMirror's
   * `view().update` hook, which runs after `docView.update()` has already
   * written the new content to the DOM.
   */
  firstBlock: () => Element | null | undefined
  /** The editor row. Its width and left padding bound the collapsed text area. */
  row: () => HTMLElement | undefined
  /** The action-row slot. Its width and height size the collapsed padding and the reservation. */
  actionSlot: () => HTMLElement | undefined
  /**
   * Runs right after a post-mount ResizeObserver measurement forces layout and
   * detects a changed dimension, before the reactive write updates composer
   * height or padding. Lets the transcript record any in-flight clamp first.
   */
  onBeforeLayoutUpdate?: () => void
}

export interface EditorLayout {
  /** Whether the content needs the expanded layout. */
  contentExpanded: () => boolean
  /** The collapsed-mode right padding, in pixels. */
  rightPad: () => number
  /** The action row's measured height in pixels, or 0 before the first measurement. */
  actionsHeight: () => number
  /** Feed the classified document. Called from the ProseMirror transaction hook. */
  setDocStats: (stats: DocStats) => void
  /**
   * Start measuring. Call once from `onMount`, after the refs resolve. Registers
   * its own cleanup on the calling owner, so call it from a LIVE owner — never
   * after an `await`, where the component may already have been disposed.
   */
  observe: () => void
}

/**
 * The composer box's expand/collapse decision, and the measurements it needs.
 *
 * Both EXPAND and COLLAPSE are width-based, never height-based. The layout
 * switch changes the text area's width (expanded is wider — it drops the
 * overlay side padding), so a height check is unstable: borderline text that
 * fits one line at the wide width would collapse, re-narrow the area, re-wrap
 * to two lines, and loop. Instead the text's natural unwrapped width is
 * compared against the available width at the NARROW layout, a value the mode
 * flip does not change.
 *
 * Everything the decision reads lives here: the three measurements, both hidden
 * probe elements, all three ResizeObservers, and their disposal. That is the
 * point of the unit — a fourth measurement cannot end up with its observer torn
 * down in a different place from the other three, and the decision itself is
 * reachable from a test without mounting Milkdown.
 */
export function createEditorLayout(refs: EditorLayoutRefs): EditorLayout {
  const [docStats, setDocStats] = createSignal<DocStats>({ multiLine: false, text: '' })
  const [rightPad, setRightPad] = createSignal(UNMEASURED_RIGHT_PAD_PX)
  const [actionsHeight, setActionsHeight] = createSignal(0)
  // Zero means "not measured yet", which reads as unlimited width below, so the
  // editor starts collapsed instead of flashing expanded before the first
  // measurement lands.
  const [rowWidth, setRowWidth] = createSignal(0)
  const [collapsedLeftPad, setCollapsedLeftPad] = createSignal(0)
  const [contentExpanded, setContentExpanded] = createSignal(false)

  /**
   * Measure the natural (unwrapped) width of the document's first block with a
   * throwaway element.
   *
   * The probe clones the block's RENDERED inline content rather than carrying
   * its plain text. Plain text measured every mark as unstyled: a bold run or a
   * monospace inline-code span renders wider than the same characters in the
   * body font, and an inline atom contributes no text at all — so a paragraph
   * could measure comfortably inside the threshold and still wrap on screen,
   * putting its second line under the overlaid buttons. The clone carries the
   * marks and the atoms, so the browser measures what it will actually draw.
   *
   * The probe inherits the editor's font from its parent and adds only
   * `white-space: pre`, so the measurement is the unwrapped width.
   *
   * `fallbackText` covers the frames before ProseMirror has rendered anything
   * (the seed from a loaded draft), where there is no block to clone yet.
   */
  let probeEl: HTMLSpanElement | undefined
  const measureContentWidth = (fallbackText: string): number => {
    const block = refs.firstBlock()
    if (!block && !fallbackText)
      return 0
    if (!probeEl) {
      const root = refs.editorRoot()
      if (!root)
        return 0
      probeEl = document.createElement('span')
      probeEl.style.cssText = 'position:absolute;visibility:hidden;white-space:pre;max-width:none;left:0;top:0;'
      // Inside the editor wrapper, so it inherits the same font stack.
      root.appendChild(probeEl)
    }
    if (block) {
      // `computeDocStats` classifies any document holding a newline as
      // multi-line and the caller returns before measuring, so this block is
      // always one line: one probe write and one layout read.
      probeEl.replaceChildren(...Array.from(block.childNodes, node => node.cloneNode(true)))
    }
    else {
      probeEl.textContent = fallbackText
    }
    return probeEl.offsetWidth
  }

  /**
   * The available text width in the collapsed layout: the row's full width minus
   * the collapsed-mode ProseMirror paddings (the `[+]` button area on the left,
   * the action cluster on the right).
   *
   * Reads only signals, so the decision below re-runs on a resize as well as on
   * a document change.
   */
  const collapsedAvailableWidth = (): number => {
    const width = rowWidth()
    if (width === 0)
      return Infinity
    return width - collapsedLeftPad() - rightPad()
  }

  // createComputed, not createEffect, so the decision runs synchronously in the
  // same microtask as the document change -- BEFORE the browser paints.
  // createEffect defers past paint, which shows a two-line flash before the
  // expanded layout takes over.
  // The measurement is its OWN memo, keyed only on the document. Folding it into
  // the decision below re-ran the clone-and-measure whenever the ACTION SLOT
  // resized -- the Interrupt button appearing while the user is not typing -- to
  // re-measure text that had not changed. Text width does not depend on the row's
  // width, so the two belong in separate reactive scopes.
  const textWidth = createMemo(() => {
    const stats = docStats()
    // -1 means "no measurement needed": multi-line content expands whatever its
    // width, and measuring forces a synchronous layout.
    return stats.multiLine
      ? -1
      : measureContentWidth(stats.text)
  })

  createComputed(() => {
    const width = textWidth()
    if (width < 0) {
      setContentExpanded(true)
      return
    }
    // An EMPTY document never expands, whatever the action row costs.
    //
    // The comparison below subtracts a margin from the available width, so a
    // width of 0 still expands once the available width falls under that
    // margin. The action row reaches that point on its own: `footerSlot` caps
    // its width at the row minus `--editor-left-pad` and one `space-1`, and a
    // slot at the cap leaves `collapsedAvailableWidth()` at exactly zero. The
    // composer then opened in the tall layout with nothing typed in it.
    //
    // There is nothing to wrap in an empty document, so the collapsed layout is
    // always the correct one here. The full-width control-request layout is a
    // separate flag and this does not touch it.
    if (width === 0) {
      setContentExpanded(false)
      return
    }
    const availWidth = collapsedAvailableWidth()
    setContentExpanded(prev => width > availWidth - (prev ? COLLAPSE_MARGIN_PX : EXPAND_MARGIN_PX))
  })

  const observe = () => {
    const slot = refs.actionSlot()
    if (slot) {
      // A ResizeObserver catches the Interrupt button appearing and
      // disappearing (agent working/idle) and a control request swapping the
      // whole row in, so the padding and the reservation follow whatever
      // actually rendered rather than a hardcoded size.
      const measureSlot = (notify: boolean) => {
        const right = Number.parseFloat(getComputedStyle(slot).right) || 0
        const nextRightPad = slot.offsetWidth + right
        const nextActionsHeight = slot.offsetHeight
        if (notify && (nextRightPad !== untrack(rightPad) || nextActionsHeight !== untrack(actionsHeight)))
          refs.onBeforeLayoutUpdate?.()
        // Batched: setRightPad feeds the expand decision, so an unbatched write
        // re-enters that computed BETWEEN the two reads below and dirties layout
        // in the middle of a read sequence.
        batch(() => {
          setRightPad(nextRightPad)
          setActionsHeight(nextActionsHeight)
        })
      }
      measureSlot(false)
      // rAF-coalesced for the same reason the row's observer below is: a
      // ResizeObserver fires on every frame of a transition, and each callback
      // here does a getComputedStyle plus two offset reads.
      let slotFrame = 0
      const observer = new ResizeObserver(() => {
        cancelAnimationFrame(slotFrame)
        slotFrame = requestAnimationFrame(() => measureSlot(true))
      })
      observer.observe(slot)
      onCleanup(() => {
        cancelAnimationFrame(slotFrame)
        observer.disconnect()
      })
    }

    const row = refs.row()
    if (row) {
      // A throwaway probe resolves the CSS custom property to pixels, because an
      // unregistered custom property computes to its token stream, not a length.
      const padProbeEl = document.createElement('div')
      padProbeEl.style.cssText = 'position:absolute;visibility:hidden;width:100%;padding-left:var(--editor-left-pad);'
      row.appendChild(padProbeEl)
      const measureRow = (notify: boolean) => {
        const nextRowWidth = row.clientWidth
        const nextLeftPad = Number.parseFloat(getComputedStyle(padProbeEl).paddingLeft) || 0
        if (notify && (nextRowWidth !== untrack(rowWidth) || nextLeftPad !== untrack(collapsedLeftPad)))
          refs.onBeforeLayoutUpdate?.()
        batch(() => {
          setRowWidth(nextRowWidth)
          setCollapsedLeftPad(nextLeftPad)
        })
      }
      measureRow(false)
      // Coalesce to one measurement per frame. The observed row carries the
      // animated `padding-bottom` that the expand/collapse switch drives, and a
      // ResizeObserver fires on every frame of that transition -- so an
      // uncoalesced callback runs a `getComputedStyle` read dozens of times per
      // flip, inside the busiest window the composer has.
      let rafId = 0
      const observer = new ResizeObserver(() => {
        cancelAnimationFrame(rafId)
        rafId = requestAnimationFrame(() => measureRow(true))
      })
      observer.observe(row)
      onCleanup(() => {
        cancelAnimationFrame(rafId)
        observer.disconnect()
        padProbeEl.remove()
      })
    }

    // Symmetric with padProbeEl. A full unmount takes the probe along with the
    // editor root, but a teardown that keeps the root alive must not leave
    // probes behind.
    onCleanup(() => {
      probeEl?.remove()
      probeEl = undefined
    })
  }

  return {
    contentExpanded,
    rightPad,
    actionsHeight,
    setDocStats,
    observe,
  }
}
