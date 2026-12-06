import { createEffect, onCleanup } from 'solid-js'
import { findScrollableAncestor, scrollElementIntoViewWithClearance } from '~/lib/linkFragments'

export interface ReadResultScrollToLineOptions {
  scrollToLine: () => { line: number, nonce: number } | undefined
  hasLines: () => boolean
  showPlain: () => boolean
  revealed: () => boolean
  paintedKey: () => string | undefined
  targetKey: () => string | undefined
  scrollClearancePx: () => number
  resolveLineElement: (lineNum: number) => HTMLElement | null
  onProgrammaticScroll: () => void
}

/**
 * Scroll a requested line into view across `ReadResultView`'s Plain -> Pierre
 * surface transition while respecting manual user scrolling.
 *
 * When a file jumps before Pierre finishes highlighting, Plain scrolls first
 * and Pierre re-scrolls once its replacement DOM paints — unless the user has
 * manually scrolled the ancestor container in the meantime.
 */
export function useReadResultScrollToLine(options: ReadResultScrollToLineOptions): void {
  let scrolledState: { nonce: number, surface: 'plain' | 'pierre', key: string | undefined } | null = null
  let trackedScrollNonce: number | undefined
  let userScrolled = false
  let suppressingProgrammaticScroll = false
  let pendingProgrammaticTop: number | null = null
  let pendingProgrammaticFrame: number | undefined
  let watchedScrollContainer: HTMLElement | null = null

  const handleContainerScroll = () => {
    if (watchedScrollContainer === null)
      return
    if (suppressingProgrammaticScroll)
      return
    if (pendingProgrammaticTop !== null) {
      if (Math.abs(watchedScrollContainer.scrollTop - pendingProgrammaticTop) <= 1) {
        pendingProgrammaticTop = null
        if (pendingProgrammaticFrame !== undefined) {
          cancelAnimationFrame(pendingProgrammaticFrame)
          pendingProgrammaticFrame = undefined
        }
        return
      }
      pendingProgrammaticTop = null
    }
    userScrolled = true
  }

  const attachUserScrollListener = (container: HTMLElement | null) => {
    if (watchedScrollContainer === container)
      return
    watchedScrollContainer?.removeEventListener('scroll', handleContainerScroll)
    watchedScrollContainer = container
    watchedScrollContainer?.addEventListener('scroll', handleContainerScroll, { passive: true })
  }

  onCleanup(() => {
    watchedScrollContainer?.removeEventListener('scroll', handleContainerScroll)
    watchedScrollContainer = null
    if (pendingProgrammaticFrame !== undefined) {
      cancelAnimationFrame(pendingProgrammaticFrame)
      pendingProgrammaticFrame = undefined
    }
  })

  const scrollTargetLine = (el: HTMLElement) => {
    const scrollContainer = findScrollableAncestor(el)
    attachUserScrollListener(scrollContainer)
    const beforeTop = scrollContainer?.scrollTop
    options.onProgrammaticScroll()
    suppressingProgrammaticScroll = true
    try {
      scrollElementIntoViewWithClearance(el, options.scrollClearancePx())
    }
    finally {
      suppressingProgrammaticScroll = false
    }
    const afterTop = scrollContainer?.scrollTop
    if (scrollContainer !== null && beforeTop !== undefined && afterTop !== undefined && afterTop !== beforeTop) {
      pendingProgrammaticTop = afterTop
      if (pendingProgrammaticFrame !== undefined)
        cancelAnimationFrame(pendingProgrammaticFrame)
      pendingProgrammaticFrame = requestAnimationFrame(() => {
        pendingProgrammaticFrame = undefined
        pendingProgrammaticTop = null
      })
    }
  }

  createEffect(() => {
    const req = options.scrollToLine()
    const showPlain = options.showPlain()
    const revealed = options.revealed()
    const paintedKey = options.paintedKey()
    const targetKey = options.targetKey()
    const hasLines = options.hasLines()
    if (!req || !hasLines)
      return

    if (req.nonce !== trackedScrollNonce) {
      trackedScrollNonce = req.nonce
      userScrolled = false
      scrolledState = null
    }

    if (revealed) {
      // Wait for Pierre's replacement paint to finish before scrolling Shadow DOM.
      if (targetKey !== undefined && paintedKey !== targetKey)
        return
      if (scrolledState?.nonce === req.nonce && scrolledState.surface === 'pierre' && scrolledState.key === paintedKey)
        return
      if (userScrolled && scrolledState?.nonce === req.nonce)
        return
      const el = options.resolveLineElement(req.line)
      if (!el)
        return
      scrollTargetLine(el)
      scrolledState = { nonce: req.nonce, surface: 'pierre', key: paintedKey }
      return
    }

    if (showPlain) {
      if (scrolledState?.nonce === req.nonce)
        return
      const el = options.resolveLineElement(req.line)
      if (!el)
        return
      scrollTargetLine(el)
      scrolledState = { nonce: req.nonce, surface: 'plain', key: undefined }
    }
  })
}
