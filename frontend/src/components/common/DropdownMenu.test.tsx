/// <reference types="vitest/globals" />
import { cleanup, fireEvent, render, renderHook, screen } from '@solidjs/testing-library'
import { createSignal, mergeProps, Show, useContext } from 'solid-js'
import { beforeAll, describe, expect, it, onTestFinished, vi } from 'vitest'
import { useVisualViewportInset } from '~/hooks/useVisualViewportInset'
import { DIALOG_HEIGHT_VAR, popoverCard, popoverFieldMenuClamp, popoverMenuClamp, TRIGGER_WIDTH_VAR } from '~/styles/popover.css'
import { motion } from '~/styles/tokens'
import { hoverForTooltip, stubClipped, stubRect, unhoverTooltip } from '~/test-support/clipStub'
import { classSelector } from '~/test-support/composedClass'
import { createManualFrames } from '~/test-support/manualFrames'
import { pointerEvent } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { createMockVisualViewport } from '~/test-support/visualViewportStub'
import {
  DropdownMenu,
  DropdownMenuCheckableItem,
  DropdownMenuClose,
  DropdownMenuFooter,
  DropdownMenuHeader,
  DropdownMenuItemContent,
  DropdownMenuList,
} from './DropdownMenu'
import { SelectMenuPanel } from './SelectMenu'
import { SHOW_DELAY_MS, Tooltip } from './Tooltip'

// The jsdom popover stubs (showPopover/hidePopover/togglePopover plus the
// `:popover-open` matches interceptor) come from vitest.setup.ts, which runs
// before every test file.

describe('DropdownMenu', () => {
  it('renders trailing shortcut text in menu item content', () => {
    render(() => (
      <button role="menuitem">
        <DropdownMenuItemContent label="New Agent…" detail="Ctrl+Shift+N" />
      </button>
    ))

    expect(screen.getByRole('menuitem', { name: /New Agent…\s*Ctrl\+Shift\+N/ })).toBeInTheDocument()
    expect(screen.getByText('Ctrl+Shift+N')).toBeInTheDocument()
  })

  it('renders trigger and popover elements', () => {
    render(() => (
      <DropdownMenu
        trigger={<button data-testid="trigger">Open</button>}
        data-testid="popover"
      >
        <button role="menuitem">Item 1</button>
      </DropdownMenu>
    ))

    expect(screen.getByTestId('trigger')).toBeInTheDocument()
    expect(screen.getByTestId('popover')).toBeInTheDocument()
    expect(screen.getByText('Item 1')).toBeInTheDocument()
  })

  it('render-prop trigger receives aria-expanded and click handlers', () => {
    render(() => (
      <DropdownMenu
        id="test-menu"
        trigger={triggerProps => (
          <button
            data-testid="trigger"
            aria-expanded={triggerProps['aria-expanded']}
            ref={triggerProps.ref}
            onClick={triggerProps.onClick}
            onPointerDown={triggerProps.onPointerDown}
          >
            Open
          </button>
        )}
      >
        <button role="menuitem">Item 1</button>
      </DropdownMenu>
    ))

    const trigger = screen.getByTestId('trigger')
    // No popovertarget — onClick + togglePopover() drive the toggle
    expect(trigger).not.toHaveAttribute('popovertarget')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
  })

  it('wraps a JSX element trigger in a div with display:contents', () => {
    render(() => (
      <DropdownMenu
        id="wrap-test"
        trigger={<button data-testid="inner-btn">Open</button>}
      >
        <button role="menuitem">Item 1</button>
      </DropdownMenu>
    ))

    const innerBtn = screen.getByTestId('inner-btn')
    const wrapper = innerBtn.parentElement
    expect(wrapper?.tagName).toBe('DIV')
    expect(wrapper).toHaveStyle({ display: 'contents' })
  })

  it('calls the popoverRef callback with the popover DOM element', () => {
    let refEl: HTMLElement | undefined

    render(() => (
      <DropdownMenu
        trigger={<button>Open</button>}
        popoverRef={(el) => { refEl = el }}
        data-testid="popover-ref-test"
      >
        <button role="menuitem">Item 1</button>
      </DropdownMenu>
    ))

    expect(refEl).toBeInTheDocument()
    expect(refEl).toHaveAttribute('data-testid', 'popover-ref-test')
  })

  it('reports the opening before the popover shows, and the closing before it hides', async () => {
    const events: string[] = []
    render(() => (
      <DropdownMenu
        trigger={<button>Open</button>}
        data-testid="before-toggle"
        onBeforeToggle={opening => events.push(`before ${opening ? 'open' : 'close'}`)}
        onToggle={open => events.push(open ? 'opened' : 'closed')}
      >
        <button role="menuitem">Item 1</button>
      </DropdownMenu>
    ))

    await fireEvent.click(screen.getByText('Open'))
    expect(events).toEqual(['before open', 'opened'])

    screen.getByTestId('before-toggle').hidePopover()
    expect(events).toEqual([
      'before open',
      'opened',
      'before close',
      'closed',
    ])
  })

  /**
   * A card popover is a `div` AND the `popoverCard` class, and a call site that
   * applied one without the other is what produced both popover bugs this
   * component's `as` doc records. `card` supplies the class itself, so the pair
   * cannot drift apart at a fifth call site.
   */
  it('renders as="card" as a div that carries popoverCard itself', () => {
    render(() => (
      <DropdownMenu trigger={<button>Open</button>} as="card" data-testid="card-popover">
        <span>rows</span>
      </DropdownMenu>
    ))
    const popover = screen.getByTestId('card-popover')
    expect(popover.tagName).toBe('DIV')
    expect(popover.className).toBe(popoverCard)
  })

  // ...and it takes the panel dismiss rule with it: a click on a row reads it or
  // selects its text, so the card must stay open.
  it('keeps an as="card" popover open on a content click', async () => {
    render(() => (
      <DropdownMenu trigger={<button>Open</button>} as="card" data-testid="card-popover">
        <span data-testid="card-row">a row</span>
      </DropdownMenu>
    ))
    await fireEvent.click(screen.getByText('Open'))
    const popover = screen.getByTestId('card-popover')
    const hide = vi.spyOn(popover, 'hidePopover')

    await fireEvent.click(screen.getByTestId('card-row'))

    expect(hide).not.toHaveBeenCalled()
  })

  it('renders as="div" instead of menu', () => {
    render(() => (
      <DropdownMenu
        trigger={<button>Open</button>}
        as="div"
        data-testid="div-popover"
      >
        <p>Info content</p>
      </DropdownMenu>
    ))

    const popover = screen.getByTestId('div-popover')
    expect(popover.tagName).toBe('DIV')
  })

  it('renders as menu by default', () => {
    render(() => (
      <DropdownMenu
        trigger={<button>Open</button>}
        data-testid="menu-popover"
      >
        <button role="menuitem">Item</button>
      </DropdownMenu>
    ))

    const popover = screen.getByTestId('menu-popover')
    expect(popover.tagName).toBe('MENU')
  })

  it('keeps the Escape dismiss handler on the as="div" popover (Dynamic swap)', () => {
    // A single <Dynamic> now renders the menu/div branches; the dismiss
    // handlers must survive the swap on the non-default `div` tag, not just
    // `menu`. Escape dismisses BOTH tags -- only the click handler reads the tag
    // (see the content-click suite below).
    const hide = vi.spyOn(HTMLElement.prototype, 'hidePopover')
    render(() => (
      <DropdownMenu trigger={<button>Open</button>} as="div" data-testid="dyn-div">
        <p>Info</p>
      </DropdownMenu>
    ))
    const popover = screen.getByTestId('dyn-div')
    expect(popover.tagName).toBe('DIV')
    popover.showPopover()

    popover.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(hide).toHaveBeenCalled()
    hide.mockRestore()
  })

  it('applies a custom id to the popover', () => {
    render(() => (
      <DropdownMenu
        id="custom-id"
        trigger={<button>Open</button>}
      >
        <button role="menuitem">Item</button>
      </DropdownMenu>
    ))

    const popover = document.getElementById('custom-id')
    expect(popover).toBeInTheDocument()
    expect(popover?.tagName).toBe('MENU')
  })

  it('applies a custom class to the popover', () => {
    render(() => (
      <DropdownMenu
        trigger={<button>Open</button>}
        class="my-custom-class"
        data-testid="class-test"
      >
        <button role="menuitem">Item</button>
      </DropdownMenu>
    ))

    const popover = screen.getByTestId('class-test')
    expect(popover).toHaveClass('my-custom-class')
  })

  it('resolves and wraps a solid accessor trigger (zero-arg function) like a JSX element', () => {
    // Solid wraps component JSX (e.g. <IconButton />) in zero-arg accessor
    // functions. DropdownMenu must detect these via Function.length === 0,
    // call them to resolve the DOM node, and wrap in the display:contents div.
    const accessor = () => <button data-testid="accessor-btn">Icon</button>
    expect(accessor).toHaveLength(0) // confirms it looks like an accessor

    render(() => (
      <DropdownMenu
        trigger={accessor}
        data-testid="accessor-popover"
      >
        <button role="menuitem">Item</button>
      </DropdownMenu>
    ))

    const btn = screen.getByTestId('accessor-btn')
    expect(btn).toBeInTheDocument()
    // Should be wrapped in a div with display:contents, same as JSX element path
    const wrapper = btn.parentElement
    expect(wrapper?.tagName).toBe('DIV')
    expect(wrapper).toHaveStyle({ display: 'contents' })
  })

  it('does NOT treat a render-prop (function with parameter) as an accessor', () => {
    // A render-prop has length >= 1 (declares a triggerProps parameter).
    // It must NOT be called as an accessor — it should receive triggerProps.
    render(() => (
      <DropdownMenu
        id="render-prop-test"
        trigger={triggerProps => (
          <button
            data-testid="rp-btn"
            ref={triggerProps.ref}
            onClick={triggerProps.onClick}
            onPointerDown={triggerProps.onPointerDown}
          >
            Open
          </button>
        )}
      >
        <button role="menuitem">Item</button>
      </DropdownMenu>
    ))

    const btn = screen.getByTestId('rp-btn')
    // Render-prop button uses onClick/onPointerDown — no display:contents wrapper
    expect(btn).not.toHaveAttribute('popovertarget')
    expect(btn.parentElement).not.toHaveStyle({ display: 'contents' })
  })

  it('renders without trigger when anchorRef is provided', () => {
    const anchor = document.createElement('div')

    render(() => (
      <DropdownMenu
        anchorRef={() => anchor}
        data-testid="no-trigger-popover"
      >
        <p>Content</p>
      </DropdownMenu>
    ))

    const popover = screen.getByTestId('no-trigger-popover')
    expect(popover).toBeInTheDocument()
    expect(screen.getByText('Content')).toBeInTheDocument()
  })

  it('dismisses a menu at a caller-supplied fixed point when its pane scrolls', () => {
    const anchor = new DOMRect(30, 40, 0, 0)
    render(() => (
      <>
        <div data-testid="scrolling-pane" />
        <DropdownMenu
          anchorRef={() => anchor}
          open={() => true}
          data-testid="fixed-point-menu"
        >
          <button role="menuitem">Copy</button>
        </DropdownMenu>
      </>
    ))
    const popover = screen.getByTestId('fixed-point-menu')
    expect(popover.matches(':popover-open')).toBe(true)
    screen.getByTestId('scrolling-pane').dispatchEvent(new Event('scroll'))
    expect(popover.matches(':popover-open')).toBe(false)
  })
})

describe('DropdownMenu nested-submenu dismiss', () => {
  it('marks every trigger it renders, so an enclosing popover can recognize one', () => {
    render(() => (
      <DropdownMenu
        id="marks-trigger"
        trigger={triggerProps => <button data-testid="t" {...triggerProps}>Open</button>}
      >
        <button role="menuitem">Item</button>
      </DropdownMenu>
    ))

    expect(screen.getByTestId('t')).toHaveAttribute('data-dropdown-trigger')
  })

  it('does not dismiss itself when the click opens a nested submenu', async () => {
    // A nested dropdown's trigger is a DOM child of this popover, so without
    // the guard the parent hides on the very click that opens the submenu --
    // and hiding a popover hides its descendants with it.
    render(() => (
      <DropdownMenu
        id="parent-menu"
        data-testid="parent-popover"
        trigger={triggerProps => <button data-testid="parent-trigger" {...triggerProps}>Open</button>}
      >
        <button role="menuitem">Plain item</button>
        <DropdownMenu
          id="sub-menu"
          trigger={triggerProps => <button data-testid="sub-trigger" {...triggerProps}>More</button>}
        >
          <button role="menuitem">Nested item</button>
        </DropdownMenu>
      </DropdownMenu>
    ))

    const parent = screen.getByTestId('parent-popover')
    const hide = vi.spyOn(parent, 'hidePopover')

    await fireEvent.click(screen.getByTestId('sub-trigger'))
    expect(hide).not.toHaveBeenCalled()
  })

  it('still dismisses when the click activates one of its own items', async () => {
    render(() => (
      <DropdownMenu
        id="plain-menu"
        data-testid="plain-popover"
        trigger={triggerProps => <button data-testid="plain-trigger" {...triggerProps}>Open</button>}
      >
        <button role="menuitem" data-testid="plain-item">Item</button>
      </DropdownMenu>
    ))

    const popover = screen.getByTestId('plain-popover')
    const hide = vi.spyOn(popover, 'hidePopover')

    await fireEvent.click(screen.getByTestId('plain-trigger'))
    await fireEvent.click(screen.getByTestId('plain-item'))
    expect(hide).toHaveBeenCalled()
  })

  it('does not hide a second time when the item already closed the popover', async () => {
    // The item's own handler runs first. hidePopover() on a popover that is not
    // showing throws InvalidStateError in a browser, and the jsdom stub returns
    // early instead -- so the call COUNT is what this can assert. One call is
    // the item's own; a second would be the throw.
    let popoverEl: HTMLElement | undefined
    render(() => (
      <DropdownMenu
        id="self-closing-menu"
        data-testid="self-closing-popover"
        popoverRef={(el) => { popoverEl = el }}
        trigger={triggerProps => <button data-testid="self-closing-trigger" {...triggerProps}>Open</button>}
      >
        <button
          role="menuitem"
          data-testid="self-closing-item"
          onClick={() => popoverEl?.hidePopover()}
        >
          Item
        </button>
      </DropdownMenu>
    ))

    await fireEvent.click(screen.getByTestId('self-closing-trigger'))
    const hide = vi.spyOn(screen.getByTestId('self-closing-popover'), 'hidePopover')

    await fireEvent.click(screen.getByTestId('self-closing-item'))
    expect(hide).toHaveBeenCalledTimes(1)
  })
})

describe('DropdownMenu activation inside a nested menu', () => {
  function renderNested(role: 'menuitem' | 'menuitemradio', outer: { as?: 'card', dismissOnClick?: boolean } = {}) {
    render(() => (
      <DropdownMenu
        id="outer-menu"
        data-testid="outer-popover"
        {...outer}
        trigger={triggerProps => <button data-testid="outer-trigger" {...triggerProps}>Open</button>}
      >
        <DropdownMenu
          id="middle-menu"
          data-testid="middle-popover"
          trigger={triggerProps => <button data-testid="middle-trigger" {...triggerProps}>More</button>}
        >
          <DropdownMenu
            id="inner-menu"
            data-testid="inner-popover"
            trigger={triggerProps => <button data-testid="inner-trigger" {...triggerProps}>Even more</button>}
          >
            <button role={role} data-testid="inner-item">Item</button>
          </DropdownMenu>
        </DropdownMenu>
      </DropdownMenu>
    ))
    for (const level of ['outer', 'middle', 'inner'])
      fireEvent.click(screen.getByTestId(`${level}-trigger`))
    fireEvent.click(screen.getByTestId('inner-item'))
    return ['outer', 'middle', 'inner'].filter(level => screen.getByTestId(`${level}-popover`).matches(':popover-open'))
  }

  it('closes every level after a command', () => {
    expect(renderNested('menuitem')).toEqual([])
  })

  it('keeps the enclosing menus after a choice, so the user can change another setting', () => {
    expect(renderNested('menuitemradio')).toEqual(['outer', 'middle'])
  })

  it.each([
    ['a card', { as: 'card' }],
    ['a menu that stays open after a click', { dismissOnClick: false }],
  ] as const)('leaves %s open that holds the menus', (_label, outer) => {
    expect(renderNested('menuitem', outer)).toEqual(['outer'])
  })
})

describe('DropdownMenu content-click dismiss', () => {
  it('does not dismiss a div popover on a click inside its content', async () => {
    // A `div` popover is a panel of content. Dismissing on a click would make
    // its text unselectable: the press starts the selection and the release
    // closes the popover under it.
    render(() => (
      <DropdownMenu
        as="div"
        id="card-popover-menu"
        data-testid="card-popover"
        trigger={triggerProps => <button data-testid="card-trigger" {...triggerProps}>Open</button>}
      >
        <span data-testid="card-text">Session ID</span>
        <button data-testid="card-copy">Copy</button>
      </DropdownMenu>
    ))

    const popover = screen.getByTestId('card-popover')
    const hide = vi.spyOn(popover, 'hidePopover')

    await fireEvent.click(screen.getByTestId('card-trigger'))
    await fireEvent.click(screen.getByTestId('card-text'))
    expect(hide).not.toHaveBeenCalled()

    // Not even a button inside it: a card's buttons act on the card (copy a
    // value), so they must leave it open too.
    await fireEvent.click(screen.getByTestId('card-copy'))
    expect(hide).not.toHaveBeenCalled()
  })

  it('dismisses a menu popover on a click inside its content', async () => {
    // The other half of the same rule: a `menu` popover is a list of commands,
    // so it still closes behind the click that runs one.
    render(() => (
      <DropdownMenu
        id="content-menu"
        data-testid="content-menu-popover"
        trigger={triggerProps => <button data-testid="content-menu-trigger" {...triggerProps}>Open</button>}
      >
        <button role="menuitem" data-testid="content-menu-item">Item</button>
      </DropdownMenu>
    ))

    const popover = screen.getByTestId('content-menu-popover')
    const hide = vi.spyOn(popover, 'hidePopover')

    await fireEvent.click(screen.getByTestId('content-menu-trigger'))
    await fireEvent.click(screen.getByTestId('content-menu-item'))
    expect(hide).toHaveBeenCalled()
  })
})

// An item can move the row that holds its menu, as Pin Tab does. The browser
// then hides the popover and sends neither `beforetoggle` nor `toggle`. The
// popover stub cannot do that by itself, so the item's handler emulates it.
describe('DropdownMenu whose item moves the menu', () => {
  const setup = (onItem: (popover: HTMLElement) => void) => {
    const onToggle = vi.fn()
    const [mounted, setMounted] = createSignal(true)
    render(() => (
      <Show when={mounted()}>
        <DropdownMenu
          data-testid="popover"
          onToggle={onToggle}
          trigger={triggerProps => <button data-testid="trigger" {...triggerProps}>Open</button>}
        >
          <button role="menuitem" onClick={() => onItem(screen.getByTestId('popover'))}>Item</button>
        </DropdownMenu>
      </Show>
    ))
    const trigger = screen.getByTestId('trigger')
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    screen.getByText('Item').focus()
    return { onToggle, trigger, setMounted }
  }
  const hideSilently = (popover: HTMLElement) => {
    popover.removeAttribute('data-popover-open')
    ;(document.activeElement as HTMLElement).blur()
  }

  it('closes completely and returns the focus to the trigger', () => {
    const { onToggle, trigger } = setup(hideSilently)

    fireEvent.click(screen.getByText('Item'))

    expect(onToggle.mock.calls).toEqual([[true], [false]])
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger).toHaveFocus()
  })

  it('reports one close when the toggle event arrives later', () => {
    let popover!: HTMLElement
    const { onToggle, trigger } = setup((el) => {
      popover = el
      el.dispatchEvent(Object.assign(new Event('beforetoggle'), { newState: 'closed' }))
      hideSilently(el)
    })

    fireEvent.click(screen.getByText('Item'))
    expect(onToggle.mock.calls).toEqual([[true]])
    popover.dispatchEvent(new Event('toggle'))

    expect(onToggle.mock.calls).toEqual([[true], [false]])
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
  })

  it('reports nothing when the item removes its own menu', () => {
    let remove = () => {}
    const { onToggle, setMounted } = setup(() => remove())
    remove = () => setMounted(false)

    fireEvent.click(screen.getByText('Item'))

    expect(onToggle.mock.calls).toEqual([[true]])
  })
})

describe('DropdownMenu contextMenuFor', () => {
  /**
   * Render a row plus a menu whose `contextMenuFor` points at it. The row gets a
   * stubbed rect because jsdom does no layout and the press anchor is built from
   * the row's vertical band.
   */
  function renderRowMenu() {
    let rowEl!: HTMLDivElement

    render(() => (
      <>
        <div ref={rowEl} data-testid="row" onClick={() => {}}>row</div>
        <DropdownMenu
          id="row-menu"
          data-testid="row-menu-popover"
          contextMenuFor={() => rowEl}
          trigger={triggerProps => <button data-testid="row-kebab" {...triggerProps}>Open</button>}
        >
          <button role="menuitem" data-testid="row-menu-item">Rename</button>
        </DropdownMenu>
      </>
    ))

    const row = screen.getByTestId('row')
    row.getBoundingClientRect = () => ({
      top: 100,
      bottom: 122,
      left: 40,
      right: 240,
      width: 200,
      height: 22,
      x: 40,
      y: 100,
      toJSON: () => ({}),
    })

    const popover = screen.getByTestId('row-menu-popover')
    popover.getBoundingClientRect = () => ({
      top: 0,
      bottom: 150,
      left: 0,
      right: 200,
      width: 200,
      height: 150,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    })

    return { row, popover }
  }

  it('opens the menu on right-click', async () => {
    vi.useFakeTimers()
    try {
      const { row, popover } = renderRowMenu()
      const show = vi.spyOn(popover, 'showPopover')

      row.dispatchEvent(new MouseEvent('contextmenu', { clientX: 150, bubbles: true, cancelable: true }))
      vi.runAllTimers()

      expect(show).toHaveBeenCalled()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('anchors the menu at the cursor, not at the row', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('innerHeight', 800)
    vi.stubGlobal('innerWidth', 1200)
    try {
      const { row, popover } = renderRowMenu()

      row.dispatchEvent(new MouseEvent('contextmenu', {
        clientX: 150,
        clientY: 108,
        bubbles: true,
        cancelable: true,
      }))
      vi.runAllTimers()

      expect(popover.style.left).toBe('150px') // the click x, not the row's left edge
      expect(popover.style.top).toBe('108px') // the click y, not the row's bottom
    }
    finally {
      vi.unstubAllGlobals()
      vi.useRealTimers()
    }
  })

  it('suppresses the native menu on the row', () => {
    const { row } = renderRowMenu()

    const e = new MouseEvent('contextmenu', { clientX: 150, bubbles: true, cancelable: true })
    row.dispatchEvent(e)

    expect(e.defaultPrevented).toBe(true)
  })

  it('keeps a press-anchored menu open when a sibling pane scrolls', () => {
    vi.useFakeTimers()
    try {
      const { row, popover } = renderRowMenu()
      const transcript = document.createElement('div')
      row.after(transcript)
      row.dispatchEvent(new MouseEvent('contextmenu', { clientX: 150, bubbles: true, cancelable: true }))
      vi.runAllTimers()
      expect(popover.matches(':popover-open')).toBe(true)

      transcript.dispatchEvent(new Event('scroll'))
      expect(popover.matches(':popover-open')).toBe(true)

      row.parentElement!.dispatchEvent(new Event('scroll'))
      expect(popover.matches(':popover-open')).toBe(false)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('hides a press-anchored menu when the document scrolls', () => {
    vi.useFakeTimers()
    try {
      const { row, popover } = renderRowMenu()
      const hide = vi.spyOn(popover, 'hidePopover')

      row.dispatchEvent(new MouseEvent('contextmenu', { clientX: 150, bubbles: true, cancelable: true }))
      vi.runAllTimers()
      expect(popover.matches(':popover-open')).toBe(true)

      // A press anchor is a frozen point, not an element to follow: the row it
      // pointed at scrolled away, so the menu closes instead of floating
      // over whatever took its place. Element-anchored menus keep repositioning.
      document.dispatchEvent(new Event('scroll'))

      expect(hide).toHaveBeenCalled()
      expect(popover.matches(':popover-open')).toBe(false)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('keeps the press anchor when a hold swaps an already-open kebab menu to manual', () => {
    vi.useFakeTimers()
    vi.stubGlobal('innerHeight', 800)
    vi.stubGlobal('innerWidth', 1200)
    try {
      const { row, popover } = renderRowMenu()
      fireEvent.click(screen.getByTestId('row-kebab'))
      expect(popover.matches(':popover-open')).toBe(true)
      expect(popover.getAttribute('popover')).not.toBe('manual')

      row.dispatchEvent(pointerEvent('pointerdown', { x: 150, y: 108, pointerType: 'touch' }))
      vi.advanceTimersByTime(motion.longPress)
      vi.runAllTimers()

      expect(popover.getAttribute('popover')).toBe('manual')
      expect(popover.matches(':popover-open')).toBe(true)
      expect(popover.style.left).toBe('150px')
    }
    finally {
      vi.unstubAllGlobals()
      vi.useRealTimers()
    }
  })

  // A row passes `contextMenuFor` among optional spread props, so reading it
  // also reads every reactive source spread beside it. A change in one of those
  // sources is not a change of the row, and the hold on that row must survive it.
  it('keeps a touch hold when a prop merged beside contextMenuFor changes', () => {
    vi.useFakeTimers()
    try {
      let rowEl!: HTMLDivElement
      const [label, setLabel] = createSignal('Row menu')
      const menuProps = mergeProps({
        contextMenuFor: () => rowEl,
      }, () => ({
        'data-label': label(),
      }))
      render(() => (
        <>
          <div ref={rowEl} data-testid="row">row</div>
          <DropdownMenu {...menuProps} data-testid="row-menu-popover">
            <button role="menuitem">Rename</button>
          </DropdownMenu>
        </>
      ))
      const row = screen.getByTestId('row')
      const popover = screen.getByTestId('row-menu-popover')

      row.dispatchEvent(pointerEvent('pointerdown', { x: 150, y: 108, pointerType: 'touch' }))
      vi.advanceTimersByTime(motion.longPress / 2)
      setLabel('Row menu, renamed')
      expect(row.hasAttribute('data-press-hold'), 'the change must leave the hold in flight').toBe(true)
      vi.advanceTimersByTime(motion.longPress / 2)
      vi.runOnlyPendingTimers()

      expect(popover.matches(':popover-open'), 'the hold must open the menu under the finger').toBe(true)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('moves the gesture to the new row when the accessor returns another element', () => {
    vi.useFakeTimers()
    try {
      let firstRow!: HTMLDivElement
      let secondRow!: HTMLDivElement
      const [useSecond, setUseSecond] = createSignal(false)
      render(() => (
        <>
          <div ref={firstRow}>first</div>
          <div ref={secondRow}>second</div>
          <DropdownMenu
            contextMenuFor={() => (useSecond()
              ? secondRow
              : firstRow)}
            data-testid="row-menu-popover"
          >
            <button role="menuitem">Rename</button>
          </DropdownMenu>
        </>
      ))
      const popover = screen.getByTestId('row-menu-popover')
      const show = vi.spyOn(popover, 'showPopover')

      setUseSecond(true)
      firstRow.dispatchEvent(new MouseEvent('contextmenu', { clientX: 150, bubbles: true, cancelable: true }))
      vi.runAllTimers()
      expect(show, 'the previous row must lose the gesture').not.toHaveBeenCalled()

      secondRow.dispatchEvent(new MouseEvent('contextmenu', { clientX: 150, bubbles: true, cancelable: true }))
      vi.runAllTimers()
      expect(show, 'the new row must open the menu').toHaveBeenCalledOnce()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('attaches nothing when the accessor has no element yet', () => {
    // A row whose ref did not resolve yet must not throw or bind to anything.
    expect(() =>
      render(() => (
        <DropdownMenu id="empty-menu" contextMenuFor={() => undefined}>
          <button role="menuitem">Item</button>
        </DropdownMenu>
      )),
    ).not.toThrow()
  })

  it('detaches on unmount', () => {
    vi.useFakeTimers()
    try {
      const { row, popover } = renderRowMenu()
      const show = vi.spyOn(popover, 'showPopover')

      cleanup()

      row.dispatchEvent(new MouseEvent('contextmenu', { clientX: 150, bubbles: true, cancelable: true }))
      vi.runAllTimers()

      expect(show).not.toHaveBeenCalled()
    }
    finally {
      vi.useRealTimers()
    }
  })
})

describe('DropdownMenu opening position', () => {
  /**
   * The popover carries its own `top`/`left`, and it must carry them by the
   * time the browser paints the frame that reveals it.
   *
   * This used to run in a `requestAnimationFrame` alone, under a comment about
   * waiting for Oat's own positioning. Oat never positions it -- `ot-dropdown`
   * returns early without a `[popovertarget]`, and this component renders none
   * -- so the popover painted one whole frame at the UA default for
   * `position: fixed; margin: 0`, the viewport's top-left corner, and then
   * jumped to its anchor. A user sees a flash. A test that re-clicks the
   * trigger finds the popover over it, and the click lands on a menu item.
   *
   * The assertion reads the inline style WITHOUT flushing a frame, which is the
   * only thing that tells the synchronous call from the deferred one.
   */
  it('writes the anchored position before any frame runs', () => {
    const frames: FrameRequestCallback[] = []
    const request = vi.spyOn(globalThis, 'requestAnimationFrame')
      .mockImplementation((callback: FrameRequestCallback) => {
        frames.push(callback)
        return frames.length
      })
    onTestFinished(() => request.mockRestore())

    render(() => (
      <DropdownMenu
        id="positioned-menu"
        data-testid="positioned-popover"
        trigger={p => <button {...p} type="button">Open</button>}
      >
        <button role="menuitem">Item</button>
      </DropdownMenu>
    ))

    const trigger = screen.getByRole('button', { name: 'Open', hidden: true })
    const popover = screen.getByTestId('positioned-popover')
    // jsdom measures every box as 0, so the anchor has to state one. Without it
    // the arithmetic answers the viewport corner for the right reason and the
    // assertion could not tell that from the defect.
    stubRect(trigger, {
      top: 300,
      left: 200,
      right: 260,
      bottom: 330,
      width: 60,
      height: 30,
    })
    stubRect(popover, { width: 160, height: 120 })

    fireEvent.click(trigger)

    // No frame has run: every `requestAnimationFrame` callback is still queued.
    expect(frames.length).toBeGreaterThan(0)
    expect(popover.style.top, 'the popover is positioned before the first frame').not.toBe('')
    expect(popover.style.left).not.toBe('')
    // Below the trigger, not at the viewport corner.
    expect(Number.parseFloat(popover.style.top)).toBeGreaterThanOrEqual(330)
    expect(Number.parseFloat(popover.style.left)).toBeGreaterThan(0)
  })

  it('positions again on the next frame, for content that lays out over more than one', () => {
    // A long list or a filter box changes the popover's measured size after the
    // first pass, and the second call is what re-anchors it.
    const frames: FrameRequestCallback[] = []
    const request = vi.spyOn(globalThis, 'requestAnimationFrame')
      .mockImplementation((callback: FrameRequestCallback) => {
        frames.push(callback)
        return frames.length
      })
    onTestFinished(() => request.mockRestore())

    render(() => (
      <DropdownMenu
        id="regrown-menu"
        data-testid="regrown-popover"
        trigger={p => <button {...p} type="button">Open</button>}
      >
        <button role="menuitem">Item</button>
      </DropdownMenu>
    ))

    const trigger = screen.getByRole('button', { name: 'Open', hidden: true })
    const popover = screen.getByTestId('regrown-popover')
    stubRect(trigger, {
      top: 300,
      left: 200,
      right: 260,
      bottom: 330,
      width: 60,
      height: 30,
    })
    stubRect(popover, { width: 160, height: 120 })
    fireEvent.click(trigger)
    const firstPass = popover.style.top

    // The content grew past the room under the trigger, so the same anchor now
    // yields a different answer: the popover flips above it.
    stubRect(popover, { width: 160, height: 600 })
    for (const frame of frames.splice(0))
      frame(0)
    expect(popover.style.top).not.toBe(firstPass)
  })

  // The chevron of a split button opens the menu, and the menu lines up with the whole button.
  it.each([
    ['start', undefined, '100px'],
    ['end', { align: 'end' }, '140px'],
  ] as const)('opens at the %s edge of its anchor, and its trigger stays the button', (_, placement, left) => {
    let split: HTMLElement | undefined
    render(() => (
      <div ref={(el) => { split = el }} data-testid="split" role="group" aria-label="Allow">
        <button type="button">Allow</button>
        <DropdownMenu
          data-testid="split-popover"
          anchorRef={() => split}
          placement={placement}
          trigger={p => <button {...p} type="button">More</button>}
        >
          <button role="menuitem">Item</button>
        </DropdownMenu>
      </div>
    ))
    const group = screen.getByTestId('split')
    const trigger = screen.getByRole('button', { name: 'More' })
    const popover = screen.getByTestId('split-popover')
    stubRect(group, { top: 100, bottom: 124, left: 100, right: 200, width: 100, height: 24 })
    stubRect(trigger, { top: 100, bottom: 124, left: 180, right: 200, width: 20, height: 24 })
    stubRect(popover, { width: 60, height: 80 })

    fireEvent.click(trigger)
    expect(popover.style.left).toBe(left)
    expect(popover.style.top).toBe('124px')
    expect(trigger).toHaveAttribute('data-dropdown-trigger')
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(group).not.toHaveAttribute('aria-expanded')

    const item = screen.getByRole('menuitem', { name: 'Item', hidden: true })
    item.focus()
    fireEvent.keyDown(item, { key: 'Escape' })
    expect(popover.matches(':popover-open')).toBe(false)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(group).not.toHaveAttribute('aria-expanded')
    expect(trigger).toHaveFocus()
  })
})

describe('DropdownMenuCheckableItem', () => {
  it('renders a menuitemcheckbox with aria-checked and a checked indicator', () => {
    render(() => <DropdownMenuCheckableItem kind="checkbox" label="Show Status Bar" checked onSelect={() => {}} />)

    const item = screen.getByRole('menuitemcheckbox')
    expect(item).toHaveAttribute('aria-checked', 'true')
    const checkbox = screen.getByRole('checkbox', { hidden: true }) as HTMLInputElement
    expect(checkbox.checked).toBe(true)
    expect(checkbox).toBeDisabled()
    expect(checkbox).toHaveAttribute('aria-hidden', 'true')
    expect(screen.getByText('Show Status Bar')).toBeInTheDocument()
  })

  it('reports the unchecked state through aria-checked, not only the indicator', () => {
    render(() => <DropdownMenuCheckableItem kind="checkbox" label="Show Status Bar" checked={false} onSelect={() => {}} />)

    expect(screen.getByRole('menuitemcheckbox')).toHaveAttribute('aria-checked', 'false')
    expect((screen.getByRole('checkbox', { hidden: true }) as HTMLInputElement).checked).toBe(false)
  })

  it('renders a menuitemradio with data-selected and trailing check icon, without a native radio input', () => {
    render(() => <DropdownMenuCheckableItem kind="radio" label="Extra High" checked onSelect={() => {}} />)

    const item = screen.getByRole('menuitemradio')
    expect(item).toHaveAttribute('aria-checked', 'true')
    expect(item).toHaveAttribute('data-selected', 'true')
    expect(item.querySelector('input[type="radio"]')).toBeNull()
    expect(item.querySelector('svg')).not.toBeNull()
    expect(screen.getByText('Extra High')).toBeInTheDocument()
  })

  it('renders both detail text and the trailing check icon on a selected radio item', () => {
    render(() => (
      <DropdownMenuCheckableItem
        kind="radio"
        label="gpu-box-01"
        detail={() => 'SSH'}
        detailMono
        checked
        data-testid="worker-row"
        onSelect={() => {}}
      />
    ))

    const item = screen.getByRole('menuitemradio')
    expect(item).toHaveAttribute('data-selected', 'true')
    expect(screen.getByText('SSH')).toBeInTheDocument()
    expect(item.querySelector('svg')).not.toBeNull()
  })

  it('calls onSelect when activated', () => {
    const onSelect = vi.fn()
    render(() => <DropdownMenuCheckableItem kind="checkbox" label="Toggle" checked={false} onSelect={onSelect} />)

    screen.getByRole('menuitemcheckbox').click()
    expect(onSelect).toHaveBeenCalledTimes(1)
  })

  it('does not call onSelect while disabled', () => {
    const onSelect = vi.fn()
    render(() => (
      <DropdownMenuCheckableItem
        kind="radio"
        label="Opus"
        checked={false}
        disabled
        onSelect={onSelect}
      />
    ))

    const item = screen.getByRole('menuitemradio')
    // Assert the MECHANISM, not the absence of a call. The native `disabled`
    // attribute is what stops activation: jsdom returns from `click()` on a
    // disabled element, and Solid's delegated click handler skips disabled
    // nodes too -- so `expect(onSelect).not.toHaveBeenCalled()` after
    // `item.click()` passes whether or not the component keeps a guard, and
    // catches nothing. The paired "calls onSelect when activated" test above is
    // what gives this one its meaning.
    expect(item).toBeDisabled()
    expect(onSelect).not.toHaveBeenCalled()
  })

  // The item states no reason of its own. It used to take a `title` and put it
  // on the button, where a reason long enough to be worth reading BECAME the
  // item's accessible name. The caller wraps the item in a <Tooltip>, which
  // works on a disabled control and leaves the name alone -- see
  // `SelectMenuPanel`, which wraps disabled rows with `disabledReason`.
  it('keeps its own accessible name when a caller explains why it is disabled', () => {
    render(() => (
      <Tooltip text="This setting is controlled by the agent">
        <DropdownMenuCheckableItem
          kind="radio"
          label="Opus"
          checked={false}
          disabled
          onSelect={() => {}}
        />
      </Tooltip>
    ))

    const item = screen.getByRole('menuitemradio', { name: 'Opus' })
    expect(item).not.toHaveAttribute('title')
    const describedBy = item.getAttribute('aria-describedby')
    expect(describedBy).toBeTruthy()
    expect(document.getElementById(describedBy!)?.textContent)
      .toBe('This setting is controlled by the agent')
  })

  it('keeps the indicator click-through so the whole row is one hit target', () => {
    render(() => <DropdownMenuCheckableItem kind="checkbox" label="Toggle" checked onSelect={() => {}} />)

    const checkbox = screen.getByRole('checkbox', { hidden: true }) as HTMLInputElement
    expect(checkbox.style.pointerEvents).toBe('none')
  })

  it('applies data-highlighted on both radio and checkbox items when highlighted is true', () => {
    render(() => (
      <>
        <DropdownMenuCheckableItem kind="radio" label="Radio opt" checked={false} highlighted onSelect={() => {}} />
        <DropdownMenuCheckableItem kind="checkbox" label="Checkbox opt" checked={false} highlighted onSelect={() => {}} />
      </>
    ))

    expect(screen.getByRole('menuitemradio')).toHaveAttribute('data-highlighted', 'true')
    expect(screen.getByRole('menuitemcheckbox')).toHaveAttribute('data-highlighted', 'true')
  })

  // The reason `detail` is a slot rather than text a caller appends to the
  // label: the label clips, so anything inside it goes with the ellipsis.
  it('draws a detail outside the label, and announces it as part of the item', () => {
    render(() => (
      <DropdownMenuCheckableItem
        kind="radio"
        label="Build the thing"
        detail={() => '4h ago'}
        checked={false}
        data-testid="row"
        onSelect={() => {}}
      />
    ))

    // Its OWN element, so the label's ellipsis cannot reach it.
    expect(screen.getByTestId('row-label').textContent).toBe('Build the thing')
    expect(screen.getByText('4h ago')).toBeInTheDocument()
    // Content, not decoration: unlike `leading`, it is not aria-hidden.
    expect(screen.getByRole('menuitemradio', { name: /4h ago/ })).toBeInTheDocument()
  })

  it('draws no detail element for an item that has none', () => {
    render(() => (
      <DropdownMenuCheckableItem kind="radio" label="Alpha" checked={false} data-testid="row" onSelect={() => {}} />
    ))

    expect(screen.getByRole('menuitemradio').textContent?.trim()).toBe('Alpha')
  })

  // `revealClippedLabel` is OPT-IN, and this is the case that keeps it so. The
  // caller here wraps the item in a Tooltip that carries the reason it is
  // disabled; `Tooltip` keeps at most one open, so a second tooltip inside the
  // button would dismiss that reason and replace it with a verbatim repeat of
  // the label.
  it('reveals a clipped argument hint without replacing the command name or source', () => {
    vi.useFakeTimers()
    try {
      const hint = `[${'x'.repeat(118)}]`
      render(() => (
        <DropdownMenuCheckableItem
          kind="radio"
          label="/code-review"
          tag={hint}
          detail={() => 'Built-in'}
          checked={false}
          revealClippedLabel
          onSelect={() => {}}
        />
      ))
      const badge = screen.getByText(hint)
      expect(hoverForTooltip(badge)).toBeNull()
      unhoverTooltip(badge)
      stubClipped(badge)
      expect(hoverForTooltip(badge)?.textContent).toBe(hint)
      expect(screen.getByText('/code-review')).toBeVisible()
      expect(screen.getByText('Built-in')).toBeVisible()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('opens no tooltip of its own on a clipped label by default', () => {
    vi.useFakeTimers()
    try {
      render(() => (
        <DropdownMenuCheckableItem
          kind="radio"
          label="A label far wider than the row that holds it"
          checked={false}
          data-testid="row"
          onSelect={() => {}}
        />
      ))

      const label = screen.getByTestId('row-label')
      stubClipped(label)
      expect(hoverForTooltip(label)).toBeNull()
    }
    finally {
      vi.useRealTimers()
    }
  })

  // A caller that wraps no tooltip of its own sets the flag, and its clipped
  // labels keep a route back. `SelectMenu` is that caller.
  it('reveals the whole label on hover once the caller asks for it', () => {
    vi.useFakeTimers()
    try {
      render(() => (
        <DropdownMenuCheckableItem
          kind="radio"
          label="A label far wider than the row that holds it"
          checked={false}
          revealClippedLabel
          data-testid="row"
          onSelect={() => {}}
        />
      ))

      const label = screen.getByTestId('row-label')
      stubClipped(label)
      expect(hoverForTooltip(label)?.textContent).toBe('A label far wider than the row that holds it')
    }
    finally {
      vi.useRealTimers()
    }
  })

  // The label test id is DERIVED from the item's own, so a test can address the
  // label rather than the whole row -- whose text also holds the detail, and
  // whose detail may be a clock that ticks while the test reads it.
  it('gives the label no test id of its own when the item has none', () => {
    render(() => (
      <DropdownMenuCheckableItem kind="radio" label="Alpha" checked={false} revealClippedLabel onSelect={() => {}} />
    ))

    expect(document.querySelector('[data-testid$="-label"]')).toBeNull()
  })
})

// A popover is in the top layer: it is positioned against the viewport and
// inherits no width from the form its trigger sits in. Left uncapped, one long
// option made a menu wider than the dialog that opened it, and a list of fifty
// ran off the bottom of the screen with the rows past the edge unreachable --
// `calcPopoverPosition` clamps where a popover STARTS, not how large it grows.
describe('DropdownMenu size caps', () => {
  const MENU = 'sized-menu'

  beforeAll(() => {
    installControllableResizeObserver()
  })

  function renderMenu(opts: { container?: HTMLElement, matchTriggerWidth?: boolean } = {}) {
    return render(
      () => (
        <DropdownMenu
          aria-label="Things"
          data-testid={MENU}
          {...(opts.matchTriggerWidth !== undefined
            ? { matchTriggerWidth: opts.matchTriggerWidth }
            : {})}
          trigger={p => <button {...p} type="button">Open</button>}
        >
          <li>Alpha</li>
        </DropdownMenu>
      ),
      opts.container
        ? { container: opts.container }
        : undefined,
    )
  }

  // `hidden: true`, because the dialog case below renders into a `<dialog>`
  // that is not `open`, which puts its whole subtree outside the accessibility
  // tree.
  const triggerButton = () => screen.getByRole('button', { name: 'Open', hidden: true })

  function openMenu() {
    fireEvent.click(triggerButton())
  }

  // The clamp is what makes a row past the bottom edge REACHABLE. Before it,
  // only an `as="card"` popover carried one, so every list-shaped menu in the
  // app -- ThemeChooser's palette among them -- could not be scrolled to.
  it('clamps a menu-shaped popover, and a card keeps its own class', () => {
    renderMenu()
    expect(screen.getByTestId(MENU).matches(classSelector(popoverMenuClamp))).toBe(true)
    // The width cap is NOT part of it. A kebab is a 24px icon button, and a
    // menu capped at that leaves a column too narrow to read a row.
    expect(screen.getByTestId(MENU).matches(classSelector(popoverFieldMenuClamp))).toBe(false)
    cleanup()

    renderMenu({ matchTriggerWidth: true })
    expect(screen.getByTestId(MENU).matches(classSelector(popoverFieldMenuClamp))).toBe(true)
    cleanup()

    render(() => (
      <DropdownMenu as="card" aria-label="Card" data-testid="card-menu" trigger={p => <button {...p} type="button">Open</button>}>
        <div>Body</div>
      </DropdownMenu>
    ))
    const card = screen.getByTestId('card-menu')
    expect(card.matches(classSelector(popoverCard))).toBe(true)
  })

  // The regression this split exists to prevent: a kebab is a ~24px icon button,
  // and a menu capped at its trigger is a 24px column with every row
  // unreadable. Every context menu in the app has such a trigger.
  it('does not cap a kebab-triggered menu at its trigger', () => {
    renderMenu()
    openMenu()
    const popover = screen.getByTestId(MENU)
    // Neither the class that reads the property nor a value for it to read.
    expect(popover.matches(classSelector(popoverFieldMenuClamp))).toBe(false)
    expect(popover.style.getPropertyValue(TRIGGER_WIDTH_VAR)).toBe('')
    // ...while the clamp it DOES take is the one that makes a long list
    // reachable, which is universal.
    expect(popover.matches(classSelector(popoverMenuClamp))).toBe(true)
    expect(popover.style.getPropertyValue(DIALOG_HEIGHT_VAR)).toBe('')
  })

  // A menu that did not ask to follow its trigger must not be measured against
  // it either: a stray custom property is a cap waiting to be applied.
  it('writes no trigger width unless the caller asked to follow it', () => {
    renderMenu()
    openMenu()
    expect(screen.getByTestId(MENU).style.getPropertyValue(TRIGGER_WIDTH_VAR)).toBe('')
  })

  it('writes the trigger width onto the popover, and follows it when it changes', () => {
    renderMenu({ matchTriggerWidth: true })
    const trigger = triggerButton()
    const popover = screen.getByTestId(MENU)

    // Nothing while closed: a cap only matters for a popover on screen, and
    // measuring at mount is what made it go stale.
    expect(popover.style.getPropertyValue(TRIGGER_WIDTH_VAR)).toBe('')

    openMenu()
    // jsdom measures every box as zero, so this pass proves only that the
    // component measured the trigger and wrote the result.
    expect(popover.style.getPropertyValue(TRIGGER_WIDTH_VAR)).toBe('0px')

    // A window is dragged narrower with no event of its own. A cap measured
    // once at open would be wrong from then on, and silently.
    stubRect(trigger, { width: 317 })
    triggerResizeObserverForSync(trigger)
    expect(popover.style.getPropertyValue(TRIGGER_WIDTH_VAR)).toBe('317px')
  })

  // A menu taller than the dialog it opens in reads as a second window over the
  // page rather than as the open form of a field inside it.
  it.each(['dialog', 'section'] as const)('caps the height at the enclosing %s and updates on resize', (tag) => {
    const dialog = document.createElement(tag)
    if (tag === 'section')
      dialog.dataset.menuContainer = ''
    document.body.append(dialog)
    onTestFinished(() => dialog.remove())

    renderMenu({ container: dialog })
    openMenu()
    const popover = screen.getByTestId(MENU)
    expect(popover.style.getPropertyValue(DIALOG_HEIGHT_VAR)).toBe('0px')

    stubRect(dialog, { height: 480 })
    triggerResizeObserverForSync(dialog)
    expect(popover.style.getPropertyValue(DIALOG_HEIGHT_VAR)).toBe('480px')
  })

  // A menu no dialog holds writes nothing, so the stylesheet's fallback leaves
  // it the viewport clamp: a sidebar selector must not be capped at zero.
  it('writes no dialog height for a menu outside one', () => {
    renderMenu()
    openMenu()
    expect(screen.getByTestId(MENU).style.getPropertyValue(DIALOG_HEIGHT_VAR)).toBe('')
  })
})

describe('DropdownMenu visualViewport repositioning', () => {
  function setupViewportMenu(opts: { manualFrames?: boolean } = {}) {
    const vv = createMockVisualViewport(800, 0)
    const frames = opts.manualFrames
      ? createManualFrames()
      : null
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 800)
    vi.stubGlobal('visualViewport', vv)
    if (frames) {
      vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
      vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    }
    onTestFinished(() => {
      vi.unstubAllGlobals()
      document.documentElement.style.removeProperty('--vvh')
      document.documentElement.style.removeProperty('--vv-shift')
    })

    const { unmount } = render(() => (
      <DropdownMenu
        data-testid="vv-menu"
        trigger={p => <button {...p} type="button" data-testid="vv-trigger">Model</button>}
      >
        <button role="menuitem">Alpha</button>
      </DropdownMenu>
    ))

    const trigger = screen.getByTestId('vv-trigger')
    const popover = screen.getByTestId('vv-menu')
    stubRect(trigger, {
      top: 760,
      bottom: 784,
      left: 40,
      width: 120,
      height: 24,
    })
    stubRect(popover, { width: 220, height: 200 })

    return {
      vv,
      frames,
      trigger,
      popover,
      unmount,
    }
  }

  it('repositions an open popover when visualViewport resizes or scrolls for the iOS keyboard', async () => {
    const { vv, frames, trigger, popover } = setupViewportMenu({ manualFrames: true })

    await fireEvent.click(trigger)
    frames!.runFrames()
    expect(popover.style.top).toBe('560px')

    // iOS keyboard rises: visualViewport shrinks to 262px at offsetTop 452,
    // and body's --vvh/--vv-shift moves the trigger to y = 680..704.
    vv.height = 262
    vv.offsetTop = 452
    vi.stubGlobal('innerHeight', 262)
    stubRect(trigger, {
      top: 680,
      bottom: 704,
      left: 40,
      width: 120,
      height: 24,
    })

    // Multiple events within one frame coalesce into a single rAF callback.
    const callsBefore = frames!.requestFrame.mock.calls.length
    vv.dispatch('resize')
    vv.dispatch('scroll')
    expect(frames!.requestFrame.mock.calls.length - callsBefore).toBe(1)
    expect(popover.style.top).toBe('560px')
    frames!.runFrames()
    expect(popover.style.top).toBe('480px')

    // Subsequent visualViewport scroll adjusts position again.
    vv.offsetTop = 420
    stubRect(trigger, {
      top: 650,
      bottom: 674,
      left: 40,
      width: 120,
      height: 24,
    })
    vv.dispatch('scroll')
    frames!.runFrames()
    expect(popover.style.top).toBe('450px')

    // Closing detaches the visualViewport listeners and aborts any queued frame.
    vv.offsetTop = 300
    stubRect(trigger, {
      top: 520,
      bottom: 544,
      left: 40,
      width: 120,
      height: 24,
    })
    vv.dispatch('scroll')
    expect(frames!.pendingFrames()).toBe(1)
    popover.hidePopover()
    expect(frames!.pendingFrames()).toBe(0)
    expect(vv.listenerCount('resize')).toBe(0)
    expect(vv.listenerCount('scroll')).toBe(0)
    frames!.runFrames()
    expect(popover.style.top).toBe('450px')
  })

  it('repositions an open popover on window resize and aborts pending frames on unmount', async () => {
    const { vv, frames, trigger, popover, unmount } = setupViewportMenu({ manualFrames: true })

    await fireEvent.click(trigger)
    frames!.runFrames()
    expect(popover.style.top).toBe('560px')

    vv.height = 500
    vi.stubGlobal('innerHeight', 500)
    stubRect(trigger, {
      top: 460,
      bottom: 484,
      left: 40,
      width: 120,
      height: 24,
    })
    window.dispatchEvent(new Event('resize'))
    frames!.runFrames()
    expect(popover.style.top).toBe('260px')

    // Pending resize frame is cancelled on unmount.
    stubRect(trigger, {
      top: 300,
      bottom: 324,
      left: 40,
      width: 120,
      height: 24,
    })
    window.dispatchEvent(new Event('resize'))
    expect(frames!.pendingFrames()).toBe(1)
    unmount()
    expect(frames!.pendingFrames()).toBe(0)
    expect(vv.listenerCount('resize')).toBe(0)
    expect(vv.listenerCount('scroll')).toBe(0)
    frames!.runFrames()
    expect(popover.style.top).toBe('260px')
  })

  it('dismisses a frozen rect-anchored menu when visualViewport shifts', async () => {
    const vv = createMockVisualViewport(800, 0)
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 800)
    vi.stubGlobal('visualViewport', vv)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })

    const [open, setOpen] = createSignal(true)
    render(() => (
      <DropdownMenu
        data-testid="point-menu"
        open={open}
        anchorRef={() => ({ top: 200, bottom: 224, left: 40, right: 40 })}
        onToggle={isOpen => setOpen(isOpen)}
      >
        <button role="menuitem">Delete</button>
      </DropdownMenu>
    ))

    const popover = screen.getByTestId('point-menu')
    expect(popover.matches(':popover-open')).toBe(true)

    vv.height = 350
    vv.offsetTop = 200
    vv.dispatch('resize')
    expect(popover.matches(':popover-open')).toBe(false)
  })

  it('detaches viewport listeners when popover was silently dismissed without a toggle event', async () => {
    const { vv, frames, trigger, popover } = setupViewportMenu({ manualFrames: true })

    await fireEvent.click(trigger)
    frames!.runFrames()
    expect(vv.listenerCount('resize')).toBe(1)

    // Simulate dialog.showModal() silently removing :popover-open without firing `toggle`.
    const matchesSpy = vi.spyOn(popover, 'matches').mockImplementation(sel =>
      sel === ':popover-open'
        ? false
        : HTMLElement.prototype.matches.call(popover, sel),
    )
    onTestFinished(() => {
      matchesSpy.mockRestore()
    })

    // Viewport tick detects closed popover and detaches listeners.
    vv.dispatch('resize')
    frames!.runFrames()
    expect(vv.listenerCount('resize')).toBe(0)
    expect(vv.listenerCount('scroll')).toBe(0)

    // Re-attach by clearing spy, reopen, silently dismiss again, and verify pointerdown detaches immediately.
    matchesSpy.mockRestore()
    popover.hidePopover()
    await fireEvent.click(trigger)
    frames!.runFrames()
    expect(vv.listenerCount('resize')).toBe(1)

    const matchesSpy2 = vi.spyOn(popover, 'matches').mockImplementation(sel =>
      sel === ':popover-open'
        ? false
        : HTMLElement.prototype.matches.call(popover, sel),
    )
    onTestFinished(() => {
      matchesSpy2.mockRestore()
    })
    fireEvent.pointerDown(trigger)
    expect(vv.listenerCount('resize')).toBe(0)
    expect(vv.listenerCount('scroll')).toBe(0)
  })

  it('repositions in the same frame after useVisualViewportInset updates --vv-shift on pageshow', async () => {
    const { vv, frames, trigger, popover } = setupViewportMenu({ manualFrames: true })
    const hook = renderHook(() => useVisualViewportInset())
    onTestFinished(() => {
      hook.cleanup()
    })

    await fireEvent.click(trigger)
    frames!.runFrames()
    expect(popover.style.top).toBe('560px')

    // Simulate returning from background with residual iOS 26 offsetTop = 120:
    // pageshow runs useVisualViewportInset (phase 1 -> --vv-shift: -120px) and
    // then repositions DropdownMenu (phase 2) in one animation frame.
    vv.offsetTop = 120
    stubRect(trigger, {
      top: 640,
      bottom: 664,
      left: 40,
      width: 120,
      height: 24,
    })
    window.dispatchEvent(new Event('pageshow'))
    frames!.runFrames()
    expect(document.documentElement.style.getPropertyValue('--vv-shift')).toBe('-120px')
    expect(popover.style.top).toBe('440px')
  })

  it('reopens via keyboard click after closing with a pointer click on the trigger', () => {
    render(() => (
      <DropdownMenu
        data-testid="kb-reopen-menu"
        trigger={p => <button {...p} type="button" data-testid="kb-reopen-trigger">Menu</button>}
      >
        <button role="menuitem">Alpha</button>
      </DropdownMenu>
    ))

    const trigger = screen.getByTestId('kb-reopen-trigger')
    const popover = screen.getByTestId('kb-reopen-menu')

    // Open with pointer.
    fireEvent.pointerDown(trigger)
    fireEvent.click(trigger)
    expect(popover.matches(':popover-open')).toBe(true)

    // Close with pointer (browser light-dismiss hides popover before click).
    fireEvent.pointerDown(trigger)
    popover.hidePopover()
    fireEvent.click(trigger)
    expect(popover.matches(':popover-open')).toBe(false)

    // Keyboard Enter/Space fires click without pointerdown — must reopen!
    fireEvent.click(trigger)
    expect(popover.matches(':popover-open')).toBe(true)

    // Pointerdown on open trigger followed by dragging off (pointerup without trigger click).
    fireEvent.pointerDown(trigger)
    popover.hidePopover()
    window.dispatchEvent(new Event('pointerup'))
    return new Promise<void>(resolve => setTimeout(() => {
      fireEvent.click(trigger)
      expect(popover.matches(':popover-open')).toBe(true)
      resolve()
    }, 0))
  })

  describe('after a transition moves the anchor', () => {
    /** An open menu whose trigger moved up by 40px, with no resize and no scroll. */
    async function setupMovedAnchor() {
      const menu = setupViewportMenu({ manualFrames: true })
      await fireEvent.click(menu.trigger)
      menu.frames!.runFrames()
      expect(menu.popover.style.top).toBe('560px')
      stubRect(menu.trigger, {
        top: 720,
        bottom: 744,
        left: 40,
        width: 120,
        height: 24,
      })
      return menu
    }

    it.each(['transitionend', 'transitioncancel'])('repositions once for several %s events in one frame', async (type) => {
      const { frames, popover } = await setupMovedAnchor()
      document.body.dispatchEvent(new Event(type, { bubbles: true }))
      document.body.dispatchEvent(new Event(type, { bubbles: true }))
      expect(frames!.pendingFrames()).toBe(1)
      frames!.runFrames()
      expect(popover.style.top).toBe('520px')
    })

    it('ignores a transition inside the menu', async () => {
      const { frames } = await setupMovedAnchor()
      screen.getByRole('menuitem').dispatchEvent(new Event('transitionend', { bubbles: true }))
      expect(frames!.pendingFrames()).toBe(0)
    })

    it('stops listening when the menu closes', async () => {
      const { frames, popover } = await setupMovedAnchor()
      popover.hidePopover()
      document.body.dispatchEvent(new Event('transitionend', { bubbles: true }))
      expect(frames!.pendingFrames()).toBe(0)
      expect(popover.style.top).toBe('560px')
    })

    it('stops listening when the menu unmounts', async () => {
      const { frames, unmount } = await setupMovedAnchor()
      unmount()
      document.body.dispatchEvent(new Event('transitionend', { bubbles: true }))
      expect(frames!.pendingFrames()).toBe(0)
    })
  })

  it('runs a single relayout pass when ResizeObserver and visualViewport resize fire in the same frame', async () => {
    const { vv, frames, trigger, popover } = setupViewportMenu({ manualFrames: true })

    await fireEvent.click(trigger)
    frames!.runFrames()

    vv.height = 500
    vi.stubGlobal('innerHeight', 500)
    stubRect(trigger, {
      top: 460,
      bottom: 484,
      left: 40,
      width: 120,
      height: 24,
    })
    vv.dispatch('resize')
    triggerResizeObserverForSync(popover)
    // Spy after `triggerResizeObserverForSync`, which calls `getBoundingClientRect`
    // itself to synthesize `ResizeObserverEntry.contentRect`.
    const rectSpy = vi.spyOn(popover, 'getBoundingClientRect')

    frames!.runFrames()
    expect(popover.style.top).toBe('260px')
    expect(rectSpy).toHaveBeenCalledTimes(1)
  })
})

// A nested menu renders INLINE, so its items are descendants of the enclosing
// popover whether or not that nested menu is open -- and a popover that is not
// showing is `display: none`. Arrowing onto such an item calls `.focus()` on a
// hidden element, which is a silent no-op: the roving focus stalls at that
// index and type-ahead matches text nobody can see.
describe('DropdownMenu roving focus across a nested submenu', () => {
  function renderNested() {
    render(() => (
      <DropdownMenu
        id="outer"
        data-testid="outer-popover"
        trigger={triggerProps => <button data-testid="outer-trigger" {...triggerProps}>Open</button>}
      >
        <button role="menuitem" data-testid="first">Alpha</button>
        <DropdownMenu
          id="inner"
          data-testid="inner-popover"
          trigger={triggerProps => <button role="menuitem" data-testid="sub-trigger" {...triggerProps}>More</button>}
        >
          <button role="menuitem" data-testid="hidden-item">Zulu hidden</button>
        </DropdownMenu>
        <button role="menuitem" data-testid="last">Omega</button>
      </DropdownMenu>
    ))
    fireEvent.click(screen.getByTestId('outer-trigger'))
    return screen.getByTestId('outer-popover')
  }

  it('skips a closed submenu item, so ArrowDown reaches the item after it', () => {
    const popover = renderNested()

    // Alpha, the submenu TRIGGER (its own item), then Omega. The submenu's
    // own item is not among them while it is closed.
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(screen.getByTestId('first'))
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(screen.getByTestId('sub-trigger'))
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(screen.getByTestId('last'))
  })

  it('does not type-ahead onto a closed submenu item', () => {
    const popover = renderNested()

    // `Zulu` is the only text starting with Z, and it is inside the closed
    // submenu. Focus must not move to it.
    fireEvent.keyDown(popover, { key: 'z' })
    expect(document.activeElement).not.toBe(screen.getByTestId('hidden-item'))
  })

  it('reaches the submenu item once the submenu is open', () => {
    const popover = renderNested()
    fireEvent.click(screen.getByTestId('sub-trigger'))

    fireEvent.keyDown(popover, { key: 'z' })
    expect(document.activeElement).toBe(screen.getByTestId('hidden-item'))
  })

  it('closes only the inner submenu when Escape is pressed inside it', () => {
    const outer = renderNested()
    fireEvent.click(screen.getByTestId('sub-trigger'))
    const inner = screen.getByTestId('inner-popover')
    expect(outer.matches(':popover-open')).toBe(true)
    expect(inner.matches(':popover-open')).toBe(true)

    fireEvent.keyDown(inner, { key: 'Escape' })
    expect(inner.matches(':popover-open')).toBe(false)
    expect(outer.matches(':popover-open')).toBe(true)
  })

  it('lets Escape bubble to the open parent menu when focus remains inside an already-closed inner submenu', () => {
    const outer = renderNested()
    fireEvent.click(screen.getByTestId('sub-trigger'))
    const inner = screen.getByTestId('inner-popover')
    const innerItem = screen.getByTestId('hidden-item')

    // Simulate clicking an inner item: focus lands on it and the inner popover
    // closes immediately, while Oat's 250ms allow-discrete transition keeps the
    // button rendered and focused until the transition ends.
    innerItem.focus()
    inner.hidePopover()
    expect(inner.matches(':popover-open')).toBe(false)
    expect(outer.matches(':popover-open')).toBe(true)

    fireEvent.keyDown(innerItem, { key: 'Escape' })
    expect(outer.matches(':popover-open')).toBe(false)
  })

  it('advances focus by one item on ArrowDown inside an open submenu without bubbling to the outer menu', () => {
    render(() => (
      <DropdownMenu
        id="outer-arrows"
        data-testid="outer-arrows-popover"
        trigger={p => <button data-testid="outer-arrows-trigger" {...p}>Open</button>}
      >
        <button role="menuitem" data-testid="outer-first">Outer 1</button>
        <DropdownMenu
          id="inner-arrows"
          data-testid="inner-arrows-popover"
          trigger={p => <button role="menuitem" data-testid="inner-arrows-trigger" {...p}>Sub</button>}
        >
          <button role="menuitem" data-testid="sub-1">Sub 1</button>
          <button role="menuitem" data-testid="sub-2">Sub 2</button>
          <button role="menuitem" data-testid="sub-3">Sub 3</button>
        </DropdownMenu>
        <button role="menuitem" data-testid="outer-last">Outer 2</button>
      </DropdownMenu>
    ))
    fireEvent.click(screen.getByTestId('outer-arrows-trigger'))
    fireEvent.click(screen.getByTestId('inner-arrows-trigger'))
    const inner = screen.getByTestId('inner-arrows-popover')
    const sub1 = screen.getByTestId('sub-1')
    sub1.focus()

    fireEvent.keyDown(sub1, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(screen.getByTestId('sub-2'))
    expect(inner.matches(':popover-open')).toBe(true)
  })

  it('keeps focus inside a nested SelectMenuPanel filter input on ArrowDown and Home', () => {
    HTMLElement.prototype.scrollIntoView = vi.fn()
    render(() => (
      <DropdownMenu
        id="outer-listbox"
        data-testid="outer-listbox-popover"
        trigger={p => <button data-testid="outer-listbox-trigger" {...p}>Plus</button>}
      >
        <button role="menuitem" data-testid="outer-action">Action</button>
        <DropdownMenu
          id="inner-listbox"
          data-testid="inner-listbox-popover"
          as="div"
          structured
          trigger={p => <button role="menuitem" data-testid="inner-listbox-trigger" {...p}>Model</button>}
        >
          <SelectMenuPanel
            ariaLabel="Models"
            filter
            filterTestId="nested-lb-filter"
            optionTestIdPrefix="nested-lb"
            value=""
            options={[
              { label: 'Model A', value: 'a' },
              { label: 'Model B', value: 'b' },
            ]}
            onSelect={vi.fn()}
          />
        </DropdownMenu>
      </DropdownMenu>
    ))
    fireEvent.click(screen.getByTestId('outer-listbox-trigger'))
    fireEvent.click(screen.getByTestId('inner-listbox-trigger'))
    const input = screen.getByTestId('nested-lb-filter') as HTMLInputElement
    input.focus()

    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(input)
    fireEvent.keyDown(input, { key: 'Home' })
    expect(document.activeElement).toBe(input)
  })

  it('skips DropdownMenuHeader and DropdownMenuFooter chrome buttons during arrow navigation', () => {
    render(() => (
      <DropdownMenu
        id="chrome-skip"
        as="div"
        structured
        data-testid="chrome-skip-popover"
        trigger={p => <button data-testid="chrome-skip-trigger" {...p}>Open</button>}
      >
        <DropdownMenuHeader
          title="Workers"
          actions={<button type="button" data-testid="header-refresh">Refresh</button>}
        />
        <DropdownMenuList role="menu" aria-label="Workers">
          <button type="button" role="menuitemradio" data-testid="opt-1">One</button>
          <button type="button" role="menuitemradio" data-testid="opt-2">Two</button>
        </DropdownMenuList>
        <DropdownMenuFooter>
          <button type="button" data-testid="footer-more">Load more</button>
        </DropdownMenuFooter>
      </DropdownMenu>
    ))

    fireEvent.click(screen.getByTestId('chrome-skip-trigger'))
    const popover = screen.getByTestId('chrome-skip-popover')
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(screen.getByTestId('opt-1'))
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(screen.getByTestId('opt-2'))
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(screen.getByTestId('opt-1'))
  })

  it('does not steal focus from a plain input inside a structured popover on ArrowDown or ArrowUp', () => {
    render(() => (
      <DropdownMenu
        id="input-arrows"
        as="div"
        structured
        data-testid="input-arrows-popover"
        trigger={p => <button data-testid="input-arrows-trigger" {...p}>Open</button>}
      >
        <input type="text" data-testid="plain-input" />
        <button type="button" role="menuitem" data-testid="plain-item">Item</button>
      </DropdownMenu>
    ))

    fireEvent.click(screen.getByTestId('input-arrows-trigger'))
    const input = screen.getByTestId('plain-input')
    input.focus()
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(input)
    fireEvent.keyDown(input, { key: 'ArrowUp' })
    expect(document.activeElement).toBe(input)
  })

  it('notifies onToggle(false) and clears aria-expanded on pointerDown after silent modal auto-dismiss', () => {
    const onToggle = vi.fn()
    render(() => (
      <DropdownMenu
        id="silent-dismiss"
        data-testid="silent-dismiss-popover"
        onToggle={onToggle}
        trigger={p => <button data-testid="silent-dismiss-trigger" {...p}>Open</button>}
      >
        <button type="button" role="menuitem">Alpha</button>
      </DropdownMenu>
    ))

    const trigger = screen.getByTestId('silent-dismiss-trigger')
    const popover = screen.getByTestId('silent-dismiss-popover')
    fireEvent.click(trigger)
    expect(onToggle).toHaveBeenLastCalledWith(true)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')

    const matchesSpy = vi.spyOn(popover, 'matches').mockImplementation(sel =>
      sel === ':popover-open'
        ? false
        : HTMLElement.prototype.matches.call(popover, sel),
    )
    onTestFinished(() => matchesSpy.mockRestore())

    fireEvent.pointerDown(trigger)
    expect(onToggle).toHaveBeenLastCalledWith(false)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
  })

  it('sets inert on close, restores focus to trigger when focus was inside, and clears inert on reopen', () => {
    render(() => (
      <>
        <button type="button" data-testid="outside-btn">Outside</button>
        <DropdownMenu
          id="inert-menu"
          data-testid="inert-popover"
          trigger={p => <button type="button" data-testid="inert-trigger" {...p}>Open</button>}
        >
          <button type="button" role="menuitem" data-testid="inert-item">Item</button>
        </DropdownMenu>
      </>
    ))

    const trigger = screen.getByTestId('inert-trigger')
    const popover = screen.getByTestId('inert-popover')
    const item = screen.getByTestId('inert-item')
    const outside = screen.getByTestId('outside-btn')

    fireEvent.click(trigger)
    expect(popover.inert).toBe(false)
    item.focus()
    expect(document.activeElement).toBe(item)

    // Closing while focus is inside sets inert and returns focus to the trigger.
    popover.hidePopover()
    expect(popover.inert).toBe(true)
    expect(document.activeElement).toBe(trigger)

    // Reopening clears inert.
    fireEvent.click(trigger)
    expect(popover.inert).toBe(false)

    // Closing after focus already moved to an outside control does NOT steal focus back.
    outside.focus()
    popover.hidePopover()
    expect(popover.inert).toBe(true)
    expect(document.activeElement).toBe(outside)
  })

  it('decouples click-dismissal via dismissOnClick and exposes DropdownMenuClose context', () => {
    function CloseTrigger() {
      const close = useContext(DropdownMenuClose)
      return <button type="button" data-testid="ctx-close" onClick={() => close?.()}>Close via context</button>
    }
    render(() => (
      <>
        <DropdownMenu
          id="div-dismiss"
          as="div"
          dismissOnClick
          data-testid="div-dismiss-popover"
          trigger={p => <button type="button" data-testid="div-dismiss-trigger" {...p}>Open Div</button>}
        >
          <button type="button" data-testid="div-dismiss-btn">Action</button>
        </DropdownMenu>
        <DropdownMenu
          id="menu-stay"
          as="menu"
          dismissOnClick={false}
          data-testid="menu-stay-popover"
          trigger={p => <button type="button" data-testid="menu-stay-trigger" {...p}>Open Menu</button>}
        >
          <button type="button" data-testid="menu-stay-btn">Stay</button>
          <CloseTrigger />
        </DropdownMenu>
      </>
    ))

    // `as="div" dismissOnClick` closes on ordinary interior clicks.
    fireEvent.click(screen.getByTestId('div-dismiss-trigger'))
    const divPopover = screen.getByTestId('div-dismiss-popover')
    expect(divPopover.matches(':popover-open')).toBe(true)
    fireEvent.click(screen.getByTestId('div-dismiss-btn'))
    expect(divPopover.matches(':popover-open')).toBe(false)

    // `as="menu" dismissOnClick={false}` stays open on ordinary clicks, and closes via DropdownMenuClose.
    fireEvent.click(screen.getByTestId('menu-stay-trigger'))
    const menuPopover = screen.getByTestId('menu-stay-popover')
    expect(menuPopover.matches(':popover-open')).toBe(true)
    fireEvent.click(screen.getByTestId('menu-stay-btn'))
    expect(menuPopover.matches(':popover-open')).toBe(true)
    fireEvent.click(screen.getByTestId('ctx-close'))
    expect(menuPopover.matches(':popover-open')).toBe(false)
  })

  it('returns focus to a tooltip-wrapped trigger on close without scheduling its tooltip', () => {
    vi.useFakeTimers()
    try {
      render(() => (
        <DropdownMenu
          id="tooltip-restore-menu"
          data-testid="tooltip-restore-popover"
          trigger={p => (
            <Tooltip text="Schedule Send" ariaLabel>
              <button type="button" data-testid="tooltip-restore-trigger" {...p}>Open</button>
            </Tooltip>
          )}
        >
          <button type="button" role="menuitem" data-testid="tooltip-restore-item">Item</button>
        </DropdownMenu>
      ))

      const trigger = screen.getByTestId('tooltip-restore-trigger')
      const popover = screen.getByTestId('tooltip-restore-popover')
      const item = screen.getByTestId('tooltip-restore-item')

      fireEvent.click(trigger)
      item.focus()
      expect(document.activeElement).toBe(item)

      popover.hidePopover()
      expect(document.activeElement).toBe(trigger)
      expect(vi.getTimerCount()).toBe(0)
      vi.advanceTimersByTime(SHOW_DELAY_MS + 50)
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

      // Subsequent keyboard navigation onto the trigger still opens its tooltip.
      trigger.blur()
      trigger.focus()
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Schedule Send')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('does not focus an as="card" popover container on open', () => {
    render(() => (
      <DropdownMenu
        id="card-no-focus"
        as="card"
        data-testid="card-no-focus-popover"
        trigger={p => <button type="button" data-testid="card-no-focus-trigger" {...p}>Open</button>}
      >
        <input type="text" data-testid="card-no-focus-input" />
      </DropdownMenu>
    ))

    const trigger = screen.getByTestId('card-no-focus-trigger')
    const popover = screen.getByTestId('card-no-focus-popover')
    fireEvent.click(trigger)
    expect(popover.matches(':popover-open')).toBe(true)
    expect(document.activeElement).not.toBe(popover)
  })
})
