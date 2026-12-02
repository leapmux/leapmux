import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { dismissActiveTooltip, HIDE_DELAY_MS, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { createMarkdownLinkTooltip } from './markdownLinkTooltip'

describe('createMarkdownLinkTooltip', () => {
  afterEach(() => {
    dismissActiveTooltip()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('mounts lazily on first hover or focus, ignores touch, and tracks hover-over-focus precedence', () => {
    vi.useFakeTimers()
    const [enabled, setEnabled] = createSignal(true)
    const [localActive, setLocalActive] = createSignal(true)
    const [html, setHtml] = createSignal('<p><a href="https://example.com">Web</a> <span data-local-link="./a.md">Local</span></p>')
    const [bodyEl, setBodyEl] = createSignal<HTMLDivElement | undefined>(undefined)

    const resolveTarget = (node: EventTarget | null, root: HTMLElement): HTMLElement | undefined => {
      if (!(node instanceof Node))
        return undefined
      const el = node instanceof Element
        ? node
        : node.parentElement
      if (!el || !root.contains(el))
        return undefined
      const remote = el.closest<HTMLAnchorElement>('a[href]')
      if (remote && root.contains(remote))
        return remote
      if (!localActive())
        return undefined
      const local = el.closest<HTMLElement>('[data-local-link]')
      return local && root.contains(local)
        ? local
        : undefined
    }

    let controller!: ReturnType<typeof createMarkdownLinkTooltip>
    const { container } = render(() => {
      controller = createMarkdownLinkTooltip({
        bodyEl,
        html,
        enabled,
        hasTargets: () => Boolean(html()),
        localActive,
        resolveTarget,
        isLocalTarget: target => !(target instanceof HTMLAnchorElement),
        getTooltipText: target => (target instanceof HTMLAnchorElement
          ? target.href
          : `/repo/${target.getAttribute('data-local-link')}`),
      })
      return (
        <>
          <div
            ref={(el) => {
              el.innerHTML = html()
              setBodyEl(el)
            }}
            onPointerOver={controller.onPointerOver}
            onPointerOut={controller.onPointerOut}
            onFocusIn={controller.onFocusIn}
            onFocusOut={controller.onFocusOut}
          />
          <controller.Popover />
        </>
      )
    })

    const body = container.firstElementChild as HTMLDivElement
    const web = body.querySelector('a') as HTMLAnchorElement
    const local = body.querySelector('[data-local-link]') as HTMLElement

    // Touch does not mount or open a tooltip.
    web.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'touch' }))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Focus opens tooltip on the remote link; hovering the local link takes precedence.
    fireEvent.focusIn(web)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/')

    local.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/./a.md')

    // Deactivating local links dismisses the local tooltip synchronously and hands over to focused remote link.
    setLocalActive(false)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/')

    // Disabling suppresses and unmounts the active tooltip immediately.
    setEnabled(false)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    setEnabled(true)

    // Re-hovering after external dismissal reopens cleanly, and HTML replacement dismisses immediately.
    web.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/')

    dismissActiveTooltip()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    web.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/')

    const nextHtml = '<p><a href="https://two.example">Two</a></p>'
    setHtml(nextHtml)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Direct dismiss resets state cleanly during HIDE_DELAY_MS.
    body.innerHTML = nextHtml
    const two = body.querySelector('a') as HTMLAnchorElement
    two.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://two.example/')
    two.dispatchEvent(new PointerEvent('pointerout', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(HIDE_DELAY_MS / 2)
    controller.dismiss()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('supports delegated hover and focus tooltips on SVGElement <g> diagram links', () => {
    vi.useFakeTimers()
    const [localActive, setLocalActive] = createSignal(true)
    const svgMarkup = '<svg><g data-diagram-link="https://example.com/docs" tabindex="0"><text>Docs</text></g><g data-diagram-local-link="./guide.md" tabindex="0"><text>Guide</text></g></svg>'
    const [bodyEl, setBodyEl] = createSignal<HTMLDivElement | undefined>(undefined)

    const resolveTarget = (node: EventTarget | null, root: HTMLElement): Element | undefined => {
      if (!(node instanceof Node))
        return undefined
      const el = node instanceof Element
        ? node
        : node.parentElement
      if (!el || !root.contains(el))
        return undefined
      const ext = el.closest('[data-diagram-link]')
      if (ext && root.contains(ext))
        return ext
      if (!localActive())
        return undefined
      const loc = el.closest('[data-diagram-local-link]')
      return loc && root.contains(loc)
        ? loc
        : undefined
    }

    const { container } = render(() => {
      const controller = createMarkdownLinkTooltip({
        bodyEl,
        html: () => svgMarkup,
        enabled: () => true,
        hasTargets: () => true,
        localActive,
        resolveTarget,
        isLocalTarget: target => target.hasAttribute('data-diagram-local-link'),
        getTooltipText: target =>
          target.getAttribute('data-diagram-link')
          ?? `/repo/${target.getAttribute('data-diagram-local-link')}`,
      })
      return (
        <>
          <div
            ref={(el) => {
              el.innerHTML = svgMarkup
              setBodyEl(el)
            }}
            onPointerOver={controller.onPointerOver}
            onPointerOut={controller.onPointerOut}
            onFocusIn={controller.onFocusIn}
            onFocusOut={controller.onFocusOut}
          />
          <controller.Popover />
        </>
      )
    })

    const body = container.firstElementChild as HTMLDivElement
    const extGroup = body.querySelector('[data-diagram-link]')!
    const localGroup = body.querySelector('[data-diagram-local-link]')!

    // Delegated focusin/focusout tooltips on external and local SVG <g> links.
    fireEvent.focusIn(extGroup)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const extFocusTip = screen.getByRole('tooltip', { hidden: true })
    expect(extFocusTip).toHaveTextContent('https://example.com/docs')
    expect(extGroup).toHaveAttribute('aria-describedby', extFocusTip.id)

    fireEvent.focusOut(extGroup, { relatedTarget: body })
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(extGroup).not.toHaveAttribute('aria-describedby')

    fireEvent.focusIn(localGroup)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/./guide.md')

    fireEvent.focusOut(localGroup, { relatedTarget: body })
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Delegated pointerover tooltips on external and local SVG <g> links.
    extGroup.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: body }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/docs')

    localGroup.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: extGroup }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/./guide.md')

    // Deactivating local links dismisses the SVG local tooltip synchronously.
    setLocalActive(false)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })
})
