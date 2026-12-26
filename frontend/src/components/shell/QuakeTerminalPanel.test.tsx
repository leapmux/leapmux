import type { QuakeEntry } from '~/stores/quakeTerminal.store'
import type { DetachedTerminal } from '~/stores/tabView'
import { cleanup, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { isInteractiveTerminalWrapper, TERMINAL_HOST_SELECTOR } from '~/lib/terminalKeyBar'
import { quakeKeyId } from '~/stores/quakeTerminal.store'
import { withPreferences } from '~/test-support/preferencesProvider'
import { QuakeTerminalPanel } from './QuakeTerminalPanel'

// The terminal itself is out of scope here: its own suite covers the xterm
// lifecycle, and mounting one would pull the WebGL pool into a DOM test.
vi.mock('~/components/terminal/TerminalView', () => ({
  focusedTerminalId: () => {
    const el = document.activeElement?.closest<HTMLElement>(TERMINAL_HOST_SELECTOR)
    if (!isInteractiveTerminalWrapper(el))
      return undefined
    return el.dataset.terminalId || undefined
  },
  TerminalView: (props: { activeTerminalId: string | null, visible: boolean, tileFocused: boolean }) => (
    <div
      data-testid="terminal-view"
      data-active-terminal={props.activeTerminalId ?? ''}
      data-visible={String(props.visible)}
      data-focus-requested={String(props.tileFocused)}
    />
  ),
}))

afterEach(() => {
  cleanup()
})

function mount(over: { entry?: QuakeEntry, detached?: DetachedTerminal[] } = {}) {
  const entry = over.entry
  const detached = over.detached ?? (entry?.terminalId
    ? [
        { id: entry.terminalId, workerId: 'w1', workspaceId: 'ws1' },
      ]
    : [])
  const quakeStore = {
    entryFor: (id: string) => (entry && entry.keyId === id
      ? entry
      : undefined),
    detachedTerminals: () => detached,
    keyOf: () => entry?.keyId,
    isQuakeTerminal: () => true,
    open: vi.fn(),
    close: vi.fn(),
    toggle: vi.fn(),
    handleShellExit: vi.fn(),
    retireStaleKeys: vi.fn(),
    liveEntries: () => (entry
      ? [entry]
      : []),
  }
  const view = {
    getTerminalTab: (id: string) => ({ id, type: 2 }),
    detachedTerminalTabs: () => (entry?.terminalId
      ? [
          { id: entry.terminalId, type: 2 },
        ]
      : []),
  }
  const onClose = vi.fn()
  const metadata = {
    get: () => undefined,
  }
  const rendered = render(withPreferences(() => (
    <QuakeTerminalPanel
      isWorkerStreamOnline={() => true}
      quakeStore={quakeStore as never}
      view={view as never}
      metadata={metadata as never}
      activeQuakeKeyId={() => entry?.keyId ?? null}
      onClose={onClose}
      onInput={vi.fn()}
      onResize={vi.fn()}
      onContentReady={vi.fn()}
    />
  )))
  return {
    ...rendered,
    quakeStore,
    onClose,
  }
}

const KEY = quakeKeyId({ workerId: 'w1', workingDir: '/repo' })
const OPEN: QuakeEntry = {
  keyId: KEY,
  workerId: 'w1',
  workingDir: '/repo',
  workspaceId: 'ws1',
  terminalId: 'q1',
  open: true,
}
const CLOSED: QuakeEntry = { ...OPEN, open: false }

/**
 * Record every `data-quake-open` value the panel LEAVES while `act` runs.
 *
 * Attributes set on a detached element are invisible to an observer rooted at
 * the body, so an element inserted already open records nothing -- which is
 * exactly the difference the first slide turns on.
 */
function openFlipsDuring(act: () => void): (string | null)[] {
  const observer = new MutationObserver(() => {})
  observer.observe(document.body, {
    subtree: true,
    attributes: true,
    attributeOldValue: true,
    attributeFilter: ['data-quake-open'],
  })
  act()
  // Collected synchronously; the observer's own callback is a microtask and
  // would run after the assertions.
  const flips = observer.takeRecords().map(record => record.oldValue)
  observer.disconnect()
  return flips
}

describe('QuakeTerminalPanel', () => {
  // Lazy: a user who never presses the shortcut pays no xterm, no RPC and no
  // watch entry.
  it('renders nothing before the first open', () => {
    const { queryByTestId } = mount()
    expect(queryByTestId('quake-panel')).toBeNull()
  })

  it('shows the panel for an open entry', () => {
    const { getByTestId } = mount({ entry: OPEN })
    const panel = getByTestId('quake-panel')
    expect(panel.getAttribute('data-quake-open')).toBe('true')
    expect(panel.getAttribute('aria-hidden')).toBeNull()
  })

  // The panel stays in the DOM so the shell survives a toggle -- unmounting it
  // would dispose the xterm and throw away the buffer every time.
  it('keeps a closed panel mounted, but out of the reader and the tab order', () => {
    const { getByTestId } = mount({ entry: CLOSED })
    const panel = getByTestId('quake-panel')
    expect(panel.getAttribute('data-quake-open')).toBe('false')
    expect(panel.getAttribute('aria-hidden')).toBe('true')
    expect(panel.hasAttribute('inert')).toBe(true)
  })

  // A CSS transition needs two computed values, and the panel is CREATED by the
  // first open. Inserted already open it would jump into place, and only the
  // first open of a page load would behave differently from every later one --
  // which is the kind of defect nobody reproduces on purpose.
  it('inserts the panel closed and opens it in the same task, so the first open slides', () => {
    let rendered!: ReturnType<typeof mount>
    const flips = openFlipsDuring(() => {
      rendered = mount({ entry: OPEN })
    })

    // Exactly one flip, and it LEAVES the closed state -- so the element was in
    // the document carrying `false` before it carried `true`.
    expect(flips).toEqual(['false'])
    expect(rendered.getByTestId('quake-panel').getAttribute('data-quake-open')).toBe('true')
  })

  /**
   * The panel unmounts once the LAST quake terminal is released -- the last tab
   * in its directory closed, or its shell exited -- and the next open builds a
   * new element.
   *
   * That element needs the same two painted values the first one did, so the
   * armed flag has to be released with the old element rather than staying true
   * for the life of the shell.
   */
  it('re-arms the slide after the last panel is released', () => {
    const [entry, setEntry] = createSignal<QuakeEntry | undefined>(OPEN)
    const quakeStore = {
      entryFor: (id: string) => (id === KEY
        ? entry()
        : undefined),
      detachedTerminals: () => (entry()
        ? [
            { id: 'q1', workerId: 'w1', workspaceId: 'ws1' },
          ]
        : []),
      keyOf: () => KEY,
      isQuakeTerminal: () => true,
      open: vi.fn(),
      close: vi.fn(),
      toggle: vi.fn(),
      handleShellExit: vi.fn(),
      retireStaleKeys: vi.fn(),
      liveEntries: () => [],
    }
    const { queryByTestId } = render(withPreferences(() => (
      <QuakeTerminalPanel
        isWorkerStreamOnline={() => true}
        quakeStore={quakeStore as never}
        view={{
          getTerminalTab: (id: string) => ({ id, type: 2 }),
          detachedTerminalTabs: () => [],
        } as never}
        metadata={{
          get: () => undefined,
        } as never}
        activeQuakeKeyId={() => KEY}
        onClose={vi.fn()}
        onInput={vi.fn()}
        onResize={vi.fn()}
        onContentReady={vi.fn()}
      />
    )))
    expect(queryByTestId('quake-panel')).not.toBeNull()

    setEntry(undefined)
    expect(queryByTestId('quake-panel'), 'the last quake terminal released unmounts it').toBeNull()

    const flips = openFlipsDuring(() => setEntry(OPEN))
    expect(flips).toEqual(['false'])
    expect(queryByTestId('quake-panel')!.getAttribute('data-quake-open')).toBe('true')
  })

  // DOM marker identifying the Quake panel container.
  it('marks the panel container with data-quake-panel', () => {
    const { getByTestId } = mount({ entry: OPEN })
    expect(getByTestId('quake-panel').hasAttribute('data-quake-panel')).toBe(true)
  })

  it('withdraws the terminal focus request when the user focuses the composer during startup', () => {
    const { getByTestId } = mount({
      entry: {
        keyId: KEY,
        workerId: 'w1',
        workingDir: '/repo',
        workspaceId: 'ws1',
        open: true,
      },
    })
    const composer = document.createElement('textarea')
    document.body.append(composer)
    try {
      const terminal = getByTestId('terminal-view')
      expect(terminal).toHaveAttribute('data-focus-requested', 'true')
      composer.focus()
      expect(terminal).toHaveAttribute('data-focus-requested', 'false')
      expect(composer).toHaveFocus()
    }
    finally {
      composer.remove()
    }
  })

  it('passes the active owner terminal to the view, and marks it visible', () => {
    const { getByTestId } = mount({ entry: OPEN })
    const view = getByTestId('terminal-view')
    expect(view.getAttribute('data-active-terminal')).toBe('q1')
    expect(view.getAttribute('data-visible')).toBe('true')
  })

  it('withdraws pending terminal focus when the user focuses the Hide button', () => {
    const { getByRole, getByTestId } = mount({
      entry: {
        keyId: KEY,
        workerId: 'w1',
        workingDir: '/repo',
        workspaceId: 'ws1',
        open: true,
      },
    })
    const terminal = getByTestId('terminal-view')
    expect(terminal).toHaveAttribute('data-focus-requested', 'true')
    const hide = getByRole('button', { name: 'Hide the Quake Terminal' })
    hide.focus()
    expect(hide).toHaveFocus()
    expect(terminal).toHaveAttribute('data-focus-requested', 'false')
  })

  it('holds the panel open for a background owner, so its shell keeps painting', () => {
    // No entry for the ACTIVE tab, but a companion still exists elsewhere.
    const { getByTestId } = mount({
      detached: [
        { id: 'q9', workerId: 'w1', workspaceId: 'ws1' },
      ],
    })
    expect(getByTestId('quake-panel').getAttribute('data-quake-open')).toBe('false')
  })

  describe('geometry', () => {
    // The size rides on the CLIP, which is the centre area and therefore the
    // box the panel's percentage resolves against.
    it('states the size on the clip, which is the box the panel resolves against', () => {
      const { getByTestId } = mount({ entry: OPEN })
      const clip = getByTestId('quake-panel').parentElement!
      expect(clip.style.getPropertyValue('--quake-size')).toBe('65%')
    })

    it('states the duration the slide runs for', () => {
      const { getByTestId } = mount({ entry: OPEN })
      const clip = getByTestId('quake-panel').parentElement!
      expect(clip.style.getPropertyValue('--quake-duration')).toBe('200ms')
    })

    // The open state must settle on the stylesheet's `transform: none`, not on
    // an inline identity transform -- that would make the panel a containing
    // block for every fixed-position popover inside it.
    it('sets no inline transform, so the open state stays transform-free', () => {
      const { getByTestId } = mount({ entry: OPEN })
      expect(getByTestId('quake-panel').style.transform).toBe('')
    })

    // One attribute drives the anchored edge, the size axis, the border side,
    // the shadow's direction and the slide axis -- all five on the panel.
    it('states the orientation on the panel, which is what picks the slide axis', () => {
      const { getByTestId } = mount({ entry: CLOSED })
      expect(getByTestId('quake-panel').getAttribute('data-quake-orientation')).toBe('top')
    })
  })

  it('preserves focusRequested during pointerdown and focusin inside the terminal key bar', () => {
    const { getByTestId } = mount({ entry: OPEN })
    const terminal = getByTestId('terminal-view')
    expect(terminal).toHaveAttribute('data-focus-requested', 'true')

    const keyBar = document.createElement('div')
    keyBar.setAttribute('data-terminal-key-bar', '')
    const button = document.createElement('button')
    const label = document.createTextNode('Esc')
    button.appendChild(label)
    keyBar.appendChild(button)
    document.body.appendChild(keyBar)

    try {
      button.dispatchEvent(new Event('pointerdown', { bubbles: true }))
      expect(terminal).toHaveAttribute('data-focus-requested', 'true')

      label.dispatchEvent(new Event('pointerdown', { bubbles: true }))
      expect(terminal).toHaveAttribute('data-focus-requested', 'true')

      button.focus()
      expect(terminal).toHaveAttribute('data-focus-requested', 'true')

      // An outside pointerdown flips focusRequested to false; subsequent key-bar
      // taps must NOT steal focus back to the unfocused Quake terminal.
      const outside = document.createElement('div')
      const outsideText = document.createTextNode('outside')
      outside.appendChild(outsideText)
      document.body.appendChild(outside)
      try {
        outside.dispatchEvent(new Event('pointerdown', { bubbles: true }))
        expect(terminal).toHaveAttribute('data-focus-requested', 'false')

        button.dispatchEvent(new Event('pointerdown', { bubbles: true }))
        expect(terminal).toHaveAttribute('data-focus-requested', 'false')

        // Re-focus inside Quake, then confirm outside Text node and document pointerdowns clear it.
        terminal.dispatchEvent(new Event('pointerdown', { bubbles: true }))
        expect(terminal).toHaveAttribute('data-focus-requested', 'true')
        outsideText.dispatchEvent(new Event('pointerdown', { bubbles: true }))
        expect(terminal).toHaveAttribute('data-focus-requested', 'false')

        terminal.dispatchEvent(new Event('pointerdown', { bubbles: true }))
        expect(terminal).toHaveAttribute('data-focus-requested', 'true')
        document.dispatchEvent(new Event('pointerdown', { bubbles: true }))
        expect(terminal).toHaveAttribute('data-focus-requested', 'false')
      }
      finally {
        outside.remove()
      }
    }
    finally {
      keyBar.remove()
    }
  })

  it('clears focusRequested when tapping Hide Keyboard or a key-bar button for another focused terminal', () => {
    const { getByTestId } = mount({ entry: OPEN })
    const terminal = getByTestId('terminal-view')
    expect(terminal).toHaveAttribute('data-focus-requested', 'true')

    const keyBar = document.createElement('div')
    keyBar.setAttribute('data-terminal-key-bar', '')
    const actionBtn = document.createElement('button')
    const hideBtn = document.createElement('button')
    hideBtn.setAttribute('data-terminal-key-bar-hide', '')
    keyBar.append(actionBtn, hideBtn)
    document.body.appendChild(keyBar)

    const otherWrapper = document.createElement('div')
    otherWrapper.dataset.terminalId = 'other-term'
    otherWrapper.dataset.active = 'true'
    const otherTextarea = document.createElement('textarea')
    otherWrapper.appendChild(otherTextarea)
    document.body.appendChild(otherWrapper)

    try {
      // Tapping Hide Keyboard clears focusRequested so a deferred focus cannot reopen the keyboard.
      hideBtn.dispatchEvent(new Event('pointerdown', { bubbles: true }))
      expect(terminal).toHaveAttribute('data-focus-requested', 'false')

      // Re-request focus inside Quake, then focus another terminal and tap a key-bar button.
      terminal.dispatchEvent(new Event('pointerdown', { bubbles: true }))
      expect(terminal).toHaveAttribute('data-focus-requested', 'true')

      otherTextarea.focus()
      // Restore focusRequested to simulate Quake startup while another terminal holds focus.
      terminal.dispatchEvent(new Event('pointerdown', { bubbles: true }))
      expect(terminal).toHaveAttribute('data-focus-requested', 'true')
      actionBtn.dispatchEvent(new Event('pointerdown', { bubbles: true }))
      expect(terminal).toHaveAttribute('data-focus-requested', 'false')
    }
    finally {
      keyBar.remove()
      otherWrapper.remove()
    }
  })
})
