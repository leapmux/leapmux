import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserAction, BrowserToolbarProps } from './BrowserToolbar'
import type { BrowserPage, BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { BrowserController, BrowserHistoryStep, BrowserPageOperation, BrowserPageSchema, BrowserSessionStatus, BrowserStateSchema, BrowserViewportSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { BrowserToolbar, browserUrlFromInput } from './BrowserToolbar'

function page(init: MessageInitShape<typeof BrowserPageSchema>): BrowserPage {
  return create(BrowserPageSchema, init)
}

function state(overrides: Partial<BrowserState> = {}): BrowserState {
  return {
    ...create(BrowserStateSchema, {
      tabId: 'b1',
      status: BrowserSessionStatus.READY,
      controller: BrowserController.USER,
      activePageId: 'p1',
      pages: [
        {
          pageId: 'p1',
          url: 'http://localhost:5173/settings',
          title: 'Settings',
          canGoBack: true,
          canGoForward: false,
        },
        { pageId: 'p2', url: 'http://localhost:5173/', title: 'Home' },
      ],
      viewport: { width: 1280, height: 800 },
    }),
    ...overrides,
  }
}

function renderToolbar(overrides: Partial<BrowserToolbarProps> = {}) {
  const props: BrowserToolbarProps = {
    state: state(),
    disabled: false,
    fitToPane: false,
    onAct: vi.fn<(action: BrowserAction) => void>(),
    onFitToPane: vi.fn(),
    onCopyUrl: vi.fn(),
    onReloadSession: vi.fn(),
    pickerActive: false,
    pickerEnabled: true,
    onTogglePicker: vi.fn(),
    activityOpen: false,
    onToggleActivity: vi.fn(),
    recordEnabled: true,
    onToggleRecording: vi.fn(),
    windowEnabled: true,
    onToggleWindow: vi.fn(),
    rawCdpEnabled: true,
    onSetRawCdp: vi.fn<(allowed: boolean) => void>(),
    ...overrides,
  }
  render(() => <BrowserToolbar {...props} />)
  return props
}

/** Open one of the toolbar's menus by its trigger. */
function openMenu(triggerTestId: string) {
  fireEvent.click(screen.getByTestId(triggerTestId))
}

describe('browserUrlFromInput', () => {
  it('opens a port alone on localhost', () => {
    expect(browserUrlFromInput('5173')).toBe('http://localhost:5173')
    expect(browserUrlFromInput(' 8080 ')).toBe('http://localhost:8080')
  })

  it('refuses a port out of range', () => {
    expect(browserUrlFromInput('0')).toBeNull()
    expect(browserUrlFromInput('70000')).toBeNull()
  })

  // A URL parser reads a bare number as an IPv4 address (123456 is 0.1.226.64), so a number of any length must stay a
  // port, and a port out of range refuses.
  it('refuses a number of six or more digits instead of reading it as an address', () => {
    expect(browserUrlFromInput('123456')).toBeNull()
    expect(browserUrlFromInput('00005173')).toBe('http://localhost:5173')
    expect(browserUrlFromInput('99999999999999999999')).toBeNull()
  })

  it('opens the ports at both ends of the range', () => {
    expect(browserUrlFromInput('1')).toBe('http://localhost:1')
    expect(browserUrlFromInput('65535')).toBe('http://localhost:65535')
    expect(browserUrlFromInput('65536')).toBeNull()
  })

  it('keeps a URL with a scheme, and about:blank', () => {
    expect(browserUrlFromInput('https://example.com/a?b=c')).toBe('https://example.com/a?b=c')
    expect(browserUrlFromInput('about:blank')).toBe('about:blank')
  })

  it('reads about:blank in any case', () => {
    expect(browserUrlFromInput('ABOUT:BLANK')).toBe('about:blank')
  })

  it('names no URL for a URL with a scheme that does not parse', () => {
    expect(browserUrlFromInput('http://')).toBeNull()
    expect(browserUrlFromInput('http://[::1')).toBeNull()
  })

  it('opens a local host over http, with its port and path', () => {
    expect(browserUrlFromInput('localhost:5173/x')).toBe('http://localhost:5173/x')
    expect(browserUrlFromInput('app.localhost')).toBe('http://app.localhost')
    expect(browserUrlFromInput('192.168.1.5:3000')).toBe('http://192.168.1.5:3000')
    expect(browserUrlFromInput('devbox')).toBe('http://devbox')
  })

  it('opens an IPv6 literal and an upper-case localhost over http', () => {
    expect(browserUrlFromInput('[::1]:8080')).toBe('http://[::1]:8080')
    expect(browserUrlFromInput('LOCALHOST:3000/x')).toBe('http://LOCALHOST:3000/x')
  })

  it('opens a public host over https', () => {
    expect(browserUrlFromInput('example.com/docs')).toBe('https://example.com/docs')
  })

  // The host ends at the first `/`, `?` or `#`, so a query decides nothing.
  it('reads the host before a query or a fragment', () => {
    expect(browserUrlFromInput('example.com?q=localhost')).toBe('https://example.com?q=localhost')
    expect(browserUrlFromInput('devbox#top')).toBe('http://devbox#top')
  })

  it('names no URL for a host that does not parse', () => {
    expect(browserUrlFromInput('exa%mple.com')).toBeNull()
  })

  it('names no URL for an empty field or a phrase', () => {
    expect(browserUrlFromInput('')).toBeNull()
    expect(browserUrlFromInput('   ')).toBeNull()
    expect(browserUrlFromInput('what is this')).toBeNull()
  })
})

describe('BrowserToolbar', () => {
  // The Worker refuses a user's action while an agent controls the tab.
  it('disables every page control while an agent controls, and keeps the more menu', () => {
    renderToolbar({ disabled: true })
    for (const testId of [
      'browser-back',
      'browser-forward',
      'browser-reload',
      'browser-url',
      'browser-page-menu-trigger',
      'browser-viewport-menu-trigger',
    ])
      expect(screen.getByTestId(testId), testId).toBeDisabled()
    expect(screen.getByTestId('browser-more-menu-trigger')).toBeEnabled()
  })

  it('disables the page controls before the stream states the tab', () => {
    renderToolbar({ state: undefined })
    expect(screen.getByTestId('browser-reload')).toBeDisabled()
    expect(screen.getByTestId('browser-url')).toBeDisabled()
  })

  it('enables back and forward by the page\'s own history', () => {
    renderToolbar()
    expect(screen.getByTestId('browser-back')).toBeEnabled()
    expect(screen.getByTestId('browser-forward')).toBeDisabled()
  })

  it('names each icon button', () => {
    renderToolbar()
    expect(screen.getByTestId('browser-back')).toHaveAccessibleName('Back')
    expect(screen.getByTestId('browser-forward')).toHaveAccessibleName('Forward')
    expect(screen.getByTestId('browser-reload')).toHaveAccessibleName('Reload')
    expect(screen.getByTestId('browser-viewport-menu-trigger')).toHaveAccessibleName('Viewport size')
  })

  it('goes back and reloads', () => {
    const props = renderToolbar()
    fireEvent.click(screen.getByTestId('browser-back'))
    fireEvent.click(screen.getByTestId('browser-reload'))
    expect(props.onAct).toHaveBeenNthCalledWith(1, { case: 'history', value: BrowserHistoryStep.BACK })
    expect(props.onAct).toHaveBeenNthCalledWith(2, { case: 'history', value: BrowserHistoryStep.RELOAD })
  })

  it('stops a page that is loading', () => {
    const props = renderToolbar({
      state: state({
        pages: [
          page({ pageId: 'p1', url: 'http://localhost:5173/', loading: true }),
        ],
      }),
    })
    const stop = screen.getByTestId('browser-reload')
    expect(stop).toHaveAccessibleName('Stop')
    fireEvent.click(stop)
    expect(props.onAct).toHaveBeenCalledWith({ case: 'history', value: BrowserHistoryStep.STOP })
  })

  it('shows the active page\'s URL', () => {
    renderToolbar()
    expect(screen.getByTestId('browser-url')).toHaveValue('http://localhost:5173/settings')
  })

  it('shows an empty field for about:blank', () => {
    renderToolbar({
      state: state({
        pages: [
          page({ pageId: 'p1', url: 'about:blank' }),
        ],
      }),
    })
    expect(screen.getByTestId('browser-url')).toHaveValue('')
  })

  it.each([
    ['5173', 'http://localhost:5173'],
    ['localhost:5173/x', 'http://localhost:5173/x'],
  ])('navigates to what the URL field names: %s', (typed, url) => {
    const props = renderToolbar({
      state: state({
        pages: [
          page({ pageId: 'p1', url: 'about:blank' }),
        ],
      }),
    })
    const field = screen.getByTestId('browser-url')
    fireEvent.input(field, {
      target: { value: typed },
    })
    fireEvent.submit(field.closest('form')!)
    expect(props.onAct).toHaveBeenCalledExactlyOnceWith({ case: 'navigateUrl', value: url })
  })

  /** Render the toolbar with a state that the test changes, as the stream changes it. */
  function renderWithChangingState(initial: BrowserState) {
    const [current, setCurrent] = createSignal(initial)
    const onAct = vi.fn<(action: BrowserAction) => void>()
    render(() => (
      <BrowserToolbar
        state={current()}
        disabled={false}
        fitToPane={false}
        onAct={onAct}
        onFitToPane={vi.fn()}
        onCopyUrl={vi.fn()}
        onReloadSession={vi.fn()}
        pickerActive={false}
        pickerEnabled
        onTogglePicker={vi.fn()}
        activityOpen={false}
        onToggleActivity={vi.fn()}
        recordEnabled
        onToggleRecording={vi.fn()}
        windowEnabled
        onToggleWindow={vi.fn()}
        rawCdpEnabled
        onSetRawCdp={vi.fn()}
      />
    ))
    return {
      setCurrent,
      onAct,
      field: screen.getByTestId('browser-url') as HTMLInputElement,
    }
  }

  it('keeps the text that the user types while the page reports a new URL', () => {
    const { setCurrent, onAct, field } = renderWithChangingState(state({
      pages: [
        page({ pageId: 'p1', url: '' }),
      ],
    }))
    field.focus()
    fireEvent.input(field, {
      target: { value: 'localhost:5173' },
    })
    setCurrent(state({
      pages: [
        page({ pageId: 'p1', url: 'about:blank' }),
      ],
    }))
    expect(field).toHaveValue('localhost:5173')
    fireEvent.submit(field.closest('form')!)
    expect(onAct).toHaveBeenCalledWith({ case: 'navigateUrl', value: 'http://localhost:5173' })
  })

  it('keeps an invalid mark on the text that the user still edits', () => {
    const { setCurrent, field } = renderWithChangingState(state())
    field.focus()
    fireEvent.input(field, {
      target: { value: 'not a url' },
    })
    fireEvent.submit(field.closest('form')!)
    setCurrent(state({
      pages: [
        page({ pageId: 'p1', url: 'http://localhost:5173/next' }),
      ],
    }))
    expect(field).toHaveValue('not a url')
    expect(field).toHaveAttribute('aria-invalid', 'true')
  })

  it('replaces an edit that the user left with the URL of a page that navigates', () => {
    const { setCurrent, field } = renderWithChangingState(state())
    field.focus()
    fireEvent.input(field, {
      target: { value: 'localhost:5173' },
    })
    field.blur()
    setCurrent(state({
      pages: [
        page({ pageId: 'p1', url: 'http://localhost:5173/next' }),
      ],
    }))
    expect(field).toHaveValue('http://localhost:5173/next')
    expect(field).toHaveAttribute('aria-invalid', 'false')
  })

  it('shows the new URL after the user submits, while the field keeps the focus', () => {
    const { setCurrent, field } = renderWithChangingState(state())
    field.focus()
    fireEvent.input(field, {
      target: { value: 'localhost:5173/next' },
    })
    fireEvent.submit(field.closest('form')!)
    setCurrent(state({
      pages: [
        page({ pageId: 'p1', url: 'http://localhost:5173/next' }),
      ],
    }))
    expect(field).toHaveValue('http://localhost:5173/next')
  })

  it('marks a field that names no URL invalid, and acts on nothing', () => {
    const props = renderToolbar()
    const field = screen.getByTestId('browser-url')
    fireEvent.input(field, {
      target: { value: 'not a url' },
    })
    fireEvent.submit(field.closest('form')!)
    expect(field).toHaveAttribute('aria-invalid', 'true')
    expect(props.onAct).not.toHaveBeenCalled()
  })

  it('marks an empty field invalid on a blank page, and acts on nothing', () => {
    const props = renderToolbar({
      state: state({
        pages: [
          page({ pageId: 'p1', url: 'about:blank' }),
        ],
      }),
    })
    const field = screen.getByTestId('browser-url')
    fireEvent.submit(field.closest('form')!)
    expect(field).toHaveAttribute('aria-invalid', 'true')
    expect(props.onAct).not.toHaveBeenCalled()
  })

  it('clears the invalid mark as soon as the user types again', () => {
    renderToolbar()
    const field = screen.getByTestId('browser-url')
    fireEvent.input(field, {
      target: { value: 'not a url' },
    })
    fireEvent.submit(field.closest('form')!)
    expect(field).toHaveAttribute('aria-invalid', 'true')
    fireEvent.input(field, {
      target: { value: 'localhost' },
    })
    expect(field).toHaveAttribute('aria-invalid', 'false')
  })

  // As every browser's address bar does, Enter on the URL that the field shows
  // loads that URL again.
  it('navigates to the page\'s own URL when the user submits the field unchanged', () => {
    const props = renderToolbar()
    fireEvent.submit(screen.getByTestId('browser-url').closest('form')!)
    expect(props.onAct).toHaveBeenCalledExactlyOnceWith({ case: 'navigateUrl', value: 'http://localhost:5173/settings' })
  })

  it('disables reload, back and forward, and Close page, while the tab has no page', () => {
    renderToolbar({
      state: state({ pages: [] }),
    })
    expect(screen.getByTestId('browser-reload')).toBeDisabled()
    expect(screen.getByTestId('browser-back')).toBeDisabled()
    expect(screen.getByTestId('browser-forward')).toBeDisabled()
    expect(screen.getByTestId('browser-url')).toHaveValue('')
    openMenu('browser-page-menu-trigger')
    expect(screen.getByTestId('browser-close-page')).toBeDisabled()
  })

  it('labels the page menu with the active page', () => {
    renderToolbar({
      state: state({ activePageId: 'p2' }),
    })
    expect(screen.getByTestId('browser-page-menu-trigger')).toHaveTextContent(/^p2$/)
  })

  it('labels the page menu p1 before the stream states the tab', () => {
    renderToolbar({ state: undefined })
    expect(screen.getByTestId('browser-page-menu-trigger')).toHaveTextContent(/^p1$/)
  })

  it('labels a page by its title, else by its URL, else by its id', () => {
    renderToolbar({
      state: state({
        pages: [
          page({ pageId: 'p1', url: 'http://localhost:5173/', title: 'Home' }),
          page({ pageId: 'p2', url: 'http://localhost:5173/untitled' }),
          page({ pageId: 'p3' }),
        ],
      }),
    })
    openMenu('browser-page-menu-trigger')
    expect(screen.getByTestId('browser-page-p1-label')).toHaveTextContent(/^Home$/)
    expect(screen.getByTestId('browser-page-p2-label')).toHaveTextContent(/^http:\/\/localhost:5173\/untitled$/)
    expect(screen.getByTestId('browser-page-p3-label')).toHaveTextContent(/^p3$/)
  })

  it('checks no viewport item for a size that no preset has', () => {
    renderToolbar({
      state: state({
        viewport: create(BrowserViewportSchema, { width: 1000, height: 700 }),
      }),
    })
    openMenu('browser-viewport-menu-trigger')
    expect(screen.getByTestId('browser-viewport-fit')).toHaveAttribute('aria-checked', 'false')
    for (const testId of ['browser-viewport-1280x800', 'browser-viewport-1440x900', 'browser-viewport-390x844'])
      expect(screen.getByTestId(testId), testId).toHaveAttribute('aria-checked', 'false')
  })

  it('disables Copy URL for a page that has no URL', () => {
    const props = renderToolbar({
      state: state({
        pages: [
          page({ pageId: 'p1' }),
        ],
      }),
    })
    openMenu('browser-more-menu-trigger')
    const copy = screen.getByTestId('browser-copy-url')
    expect(copy).toBeDisabled()
    fireEvent.click(copy)
    expect(props.onCopyUrl).not.toHaveBeenCalled()
  })

  it('lists the pages, and selects one', () => {
    const props = renderToolbar()
    openMenu('browser-page-menu-trigger')
    expect(screen.getByTestId('browser-page-p1')).toHaveAttribute('aria-checked', 'true')
    fireEvent.click(screen.getByTestId('browser-page-p2'))
    expect(props.onAct).toHaveBeenCalledWith({
      case: 'page',
      value: { operation: BrowserPageOperation.SELECT, pageId: 'p2' },
    })
  })

  it('opens a new page and closes the active one', () => {
    const props = renderToolbar()
    openMenu('browser-page-menu-trigger')
    fireEvent.click(screen.getByTestId('browser-new-page'))
    openMenu('browser-page-menu-trigger')
    fireEvent.click(screen.getByTestId('browser-close-page'))
    expect(props.onAct).toHaveBeenNthCalledWith(1, {
      case: 'page',
      value: { operation: BrowserPageOperation.NEW },
    })
    expect(props.onAct).toHaveBeenNthCalledWith(2, {
      case: 'page',
      value: { operation: BrowserPageOperation.CLOSE, pageId: 'p1' },
    })
  })

  it('keeps the last page open', () => {
    renderToolbar({
      state: state({
        pages: [
          page({ pageId: 'p1', url: 'about:blank' }),
        ],
      }),
    })
    openMenu('browser-page-menu-trigger')
    expect(screen.getByTestId('browser-close-page')).toBeDisabled()
  })

  it('sets a fixed viewport size, and checks the one the session has', () => {
    const props = renderToolbar()
    openMenu('browser-viewport-menu-trigger')
    expect(screen.getByTestId('browser-viewport-1280x800')).toHaveAttribute('aria-checked', 'true')
    fireEvent.click(screen.getByTestId('browser-viewport-390x844'))
    expect(props.onAct).toHaveBeenCalledWith({
      case: 'viewport',
      value: { width: 390, height: 844 },
    })
  })

  it('checks Fit to pane instead of a size while it is on', () => {
    const props = renderToolbar({ fitToPane: true })
    openMenu('browser-viewport-menu-trigger')
    expect(screen.getByTestId('browser-viewport-fit')).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByTestId('browser-viewport-1280x800')).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(screen.getByTestId('browser-viewport-fit'))
    expect(props.onFitToPane).toHaveBeenCalledOnce()
  })

  it('starts the picker with Select element, even while an agent controls', () => {
    const props = renderToolbar({ disabled: true })
    const pick = screen.getByTestId('browser-pick')
    expect(pick).toHaveAccessibleName('Select element')
    expect(pick).toHaveAttribute('aria-pressed', 'false')
    expect(pick).toBeEnabled()
    fireEvent.click(pick)
    expect(props.onTogglePicker).toHaveBeenCalledOnce()
  })

  it('shows Select element pressed while the picker runs, and stops it on a click', () => {
    const props = renderToolbar({ pickerActive: true })
    const pick = screen.getByTestId('browser-pick')
    expect(pick).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(pick)
    expect(props.onTogglePicker).toHaveBeenCalledOnce()
  })

  it('disables Select element while the picker cannot start', () => {
    const props = renderToolbar({ pickerEnabled: false })
    const pick = screen.getByTestId('browser-pick')
    expect(pick).toBeDisabled()
    fireEvent.click(pick)
    expect(props.onTogglePicker).not.toHaveBeenCalled()
  })

  // A picker that runs must stay stoppable, even after the browser stopped
  // being ready to start a new one.
  it('keeps Select element usable to stop a running picker that could not start again', () => {
    const props = renderToolbar({ pickerActive: true, pickerEnabled: false })
    const pick = screen.getByTestId('browser-pick')
    expect(pick).toBeEnabled()
    expect(pick).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(pick)
    expect(props.onTogglePicker).toHaveBeenCalledOnce()
  })

  it('shows the To: menu between Select element and the more menu', () => {
    renderToolbar({ bindMenu: <span data-testid="bind-slot">To: Claude</span> })
    const toolbar = screen.getByTestId('browser-toolbar')
    const slot = screen.getByTestId('bind-slot')
    expect(toolbar).toContainElement(slot)

    expect(screen.getByTestId('browser-pick').compareDocumentPosition(slot) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    expect(slot.compareDocumentPosition(screen.getByTestId('browser-more-menu-trigger')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('copies the URL and reloads the session from the more menu, even while an agent controls', () => {
    const props = renderToolbar({ disabled: true })
    openMenu('browser-more-menu-trigger')
    fireEvent.click(screen.getByTestId('browser-copy-url'))
    openMenu('browser-more-menu-trigger')
    fireEvent.click(screen.getByTestId('browser-reload-session'))
    expect(props.onCopyUrl).toHaveBeenCalledOnce()
    expect(props.onReloadSession).toHaveBeenCalledOnce()
  })

  it('opens the activity drawer with Activity, even while an agent controls', () => {
    const props = renderToolbar({ disabled: true })
    const activity = screen.getByTestId('browser-activity-toggle')
    expect(activity).toHaveAccessibleName('Activity')
    expect(activity).toHaveAttribute('aria-pressed', 'false')
    fireEvent.click(activity)
    expect(props.onToggleActivity).toHaveBeenCalledOnce()
  })

  it('shows Activity pressed while the drawer is open', () => {
    renderToolbar({ activityOpen: true })
    expect(screen.getByTestId('browser-activity-toggle')).toHaveAttribute('aria-pressed', 'true')
  })

  it('disables Activity before the stream states the tab', () => {
    renderToolbar({ state: undefined })
    expect(screen.getByTestId('browser-activity-toggle')).toBeDisabled()
  })

  // A stream that opens again drops the state, and the open drawer must still
  // close.
  it('keeps Activity usable to close an open drawer before the stream states the tab', () => {
    const props = renderToolbar({ state: undefined, activityOpen: true })
    const activity = screen.getByTestId('browser-activity-toggle')
    expect(activity).toBeEnabled()
    fireEvent.click(activity)
    expect(props.onToggleActivity).toHaveBeenCalledOnce()
  })

  // A user may record an agent's work: Record stays usable while an agent
  // controls.
  it('starts a recording with Record, even while an agent controls', () => {
    const props = renderToolbar({ disabled: true })
    const record = screen.getByTestId('browser-record')
    expect(record).toHaveAccessibleName('Record')
    expect(record).toHaveAttribute('aria-pressed', 'false')
    expect(record).toBeEnabled()
    fireEvent.click(record)
    expect(props.onToggleRecording).toHaveBeenCalledOnce()
  })

  it('offers to stop the recording in progress', () => {
    const props = renderToolbar({
      state: state({ recordingId: 'rec1' }),
    })
    const record = screen.getByTestId('browser-record')
    expect(record).toHaveAccessibleName('Stop recording')
    expect(record).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(record)
    expect(props.onToggleRecording).toHaveBeenCalledOnce()
  })

  it('disables Record while it cannot act', () => {
    const props = renderToolbar({ recordEnabled: false })
    const record = screen.getByTestId('browser-record')
    expect(record).toBeDisabled()
    fireEvent.click(record)
    expect(props.onToggleRecording).not.toHaveBeenCalled()
  })

  it('shows the Downloads menu after Record and before the more menu', () => {
    renderToolbar({ downloadsMenu: <span data-testid="downloads-slot">⤓</span> })
    const slot = screen.getByTestId('downloads-slot')
    expect(screen.getByTestId('browser-record').compareDocumentPosition(slot) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(slot.compareDocumentPosition(screen.getByTestId('browser-more-menu-trigger')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  describe('open in window', () => {
    it('hides the button unless the Worker can show a window', () => {
      renderToolbar()
      expect(screen.queryByTestId('browser-window')).toBeNull()
      renderToolbar({ state: undefined })
      expect(screen.queryByTestId('browser-window')).toBeNull()
    })

    // The user watches an agent in the window: the button stays usable while
    // an agent controls.
    it('opens the window, even while an agent controls', () => {
      const props = renderToolbar({
        disabled: true,
        state: state({ windowSupported: true }),
      })
      const open = screen.getByTestId('browser-window')
      expect(open).toHaveAccessibleName('Open in window')
      expect(open).toHaveAttribute('aria-pressed', 'false')
      expect(open).toBeEnabled()
      fireEvent.click(open)
      expect(props.onToggleWindow).toHaveBeenCalledOnce()
    })

    it('shows the button pressed while the window is shown, and hides the window', () => {
      const props = renderToolbar({
        state: state({ windowSupported: true, windowShown: true }),
      })
      const hide = screen.getByTestId('browser-window')
      expect(hide).toHaveAccessibleName('Hide window')
      expect(hide).toHaveAttribute('aria-pressed', 'true')
      fireEvent.click(hide)
      expect(props.onToggleWindow).toHaveBeenCalledOnce()
    })

    it('disables the button while it cannot act', () => {
      const props = renderToolbar({
        windowEnabled: false,
        state: state({ windowSupported: true }),
      })
      const open = screen.getByTestId('browser-window')
      expect(open).toBeDisabled()
      fireEvent.click(open)
      expect(props.onToggleWindow).not.toHaveBeenCalled()
    })

    it('sits after the URL field and before the page menu', () => {
      renderToolbar({
        state: state({ windowSupported: true }),
      })
      const button = screen.getByTestId('browser-window')
      expect(screen.getByTestId('browser-url').compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
      expect(button.compareDocumentPosition(screen.getByTestId('browser-page-menu-trigger')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    })
  })

  describe('allow raw CDP', () => {
    // An agent's CDP client attaches while the agent controls the tab, so the
    // user allows it then too.
    it('allows raw CDP while an agent controls the tab', () => {
      const props = renderToolbar({ disabled: true })
      openMenu('browser-more-menu-trigger')
      const item = screen.getByTestId('browser-allow-raw-cdp')
      expect(item).toHaveAttribute('role', 'menuitemcheckbox')
      expect(item).toHaveAttribute('aria-checked', 'false')
      expect(item).toBeEnabled()
      fireEvent.click(item)
      expect(props.onSetRawCdp).toHaveBeenCalledExactlyOnceWith(true)
    })

    it('shows the state\'s allowance and turns it off', () => {
      const props = renderToolbar({
        state: state({ rawCdpAllowed: true }),
      })
      openMenu('browser-more-menu-trigger')
      const item = screen.getByTestId('browser-allow-raw-cdp')
      expect(item).toHaveAttribute('aria-checked', 'true')
      fireEvent.click(item)
      expect(props.onSetRawCdp).toHaveBeenCalledExactlyOnceWith(false)
    })

    it('cannot change while it is not enabled', () => {
      const props = renderToolbar({ rawCdpEnabled: false })
      openMenu('browser-more-menu-trigger')
      const item = screen.getByTestId('browser-allow-raw-cdp')
      expect(item).toBeDisabled()
      fireEvent.click(item)
      expect(props.onSetRawCdp).not.toHaveBeenCalled()
    })
  })

  describe('open in system browser', () => {
    it('hides the item when the client cannot open one', () => {
      renderToolbar()
      openMenu('browser-more-menu-trigger')
      expect(screen.queryByTestId('browser-open-in-system-browser')).toBeNull()
    })

    it('opens the active page, even while an agent controls the tab', () => {
      const onOpenInSystemBrowser = vi.fn()
      renderToolbar({ disabled: true, onOpenInSystemBrowser })
      openMenu('browser-more-menu-trigger')
      const item = screen.getByTestId('browser-open-in-system-browser')
      expect(item).toHaveTextContent('Open in system browser')
      fireEvent.click(item)
      expect(onOpenInSystemBrowser).toHaveBeenCalledOnce()
    })

    it('opens an https page', () => {
      const onOpenInSystemBrowser = vi.fn()
      renderToolbar({
        state: state({
          pages: [
            page({ pageId: 'p1', url: 'https://example.com/' }),
          ],
        }),
        onOpenInSystemBrowser,
      })
      openMenu('browser-more-menu-trigger')
      const item = screen.getByTestId('browser-open-in-system-browser')
      expect(item).toBeEnabled()
      fireEvent.click(item)
      expect(onOpenInSystemBrowser).toHaveBeenCalledOnce()
    })

    it('cannot open a page while the tab has none', () => {
      const onOpenInSystemBrowser = vi.fn()
      renderToolbar({
        state: state({ pages: [] }),
        onOpenInSystemBrowser,
      })
      openMenu('browser-more-menu-trigger')
      expect(screen.getByTestId('browser-open-in-system-browser')).toBeDisabled()
    })

    it.each([
      ['about:blank'],
      ['chrome-error://chromewebdata/'],
      ['file:///etc/hosts'],
    ])('cannot open %s, which no system browser loads', (url) => {
      const onOpenInSystemBrowser = vi.fn()
      renderToolbar({
        state: state({
          pages: [
            page({ pageId: 'p1', url }),
          ],
        }),
        onOpenInSystemBrowser,
      })
      openMenu('browser-more-menu-trigger')
      const item = screen.getByTestId('browser-open-in-system-browser')
      expect(item).toBeDisabled()
      fireEvent.click(item)
      expect(onOpenInSystemBrowser).not.toHaveBeenCalled()
    })
  })
})
