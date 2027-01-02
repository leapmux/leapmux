import type { SideChatsFixture } from '~/test-support/sideChats'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { workerAgent } from '~/api/workerRpc'
import { PreviousAttemptDialog } from '~/components/chat/PreviousAttemptDialog'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { ListAgentMessagesResponseSchema, SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { dispatchHostHistoryStep } from '~/hooks/historyHostGuard'
import { AvailableProvidersContext } from '~/hooks/useAvailableProviders'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { flush } from '~/test-support/async'
import { reportChatViewportSize } from '~/test-support/chatViewRows'
import { fakeDraftCommentsStore } from '~/test-support/fileReview'
import { makeMessage, rawContent } from '~/test-support/messageFactory'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { acceptQuestion, codeSource, sideChatDelta, sideChatHost, sideChatProviders, sideChatsFixture, sideChatSnapshot } from '~/test-support/sideChats'
import { SideChatFloatingLayer } from './SideChatFloatingLayer'
import { SideChatHostContext } from './sideChatHost'

const WIDTH = 430
const HEIGHT = 200

describe('SideChatFloatingLayer', () => {
  let f: SideChatsFixture
  let host: ReturnType<typeof sideChatHost>
  const [phone, setPhone] = createSignal(false)

  beforeEach(() => {
    f = sideChatsFixture()
    host = sideChatHost()
    setPhone(false)
    resize(1200, 800)
    // The test DOM has no layout. Each card has the place and the size that the layer gives it, or one fixed size.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.testid === 'side-chat-floating'
        ? new DOMRect(Number.parseFloat(this.style.left), Number.parseFloat(this.style.top), Number.parseFloat(this.style.width) || WIDTH, Number.parseFloat(this.style.height) || HEIGHT)
        : new DOMRect()
    })
  })
  afterEach(() => {
    cleanup()
    f.dispose()
    vi.restoreAllMocks()
  })

  function resize(width: number, height: number) {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: width })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: height })
    window.dispatchEvent(new Event('resize'))
  }
  const open = (anchorRect?: DOMRect) => f.store.open({ source: codeSource, placement: { kind: 'floating', anchor: anchorRect && { selection: anchorRect }, dialog: undefined } })
  const mount = () => render(() => (
    <PreferencesProvider>
      <DraftCommentsContext.Provider value={fakeDraftCommentsStore()}>
        <AvailableProvidersContext.Provider value={sideChatProviders(undefined)}>
          <SideChatHostContext.Provider value={host}>
            <SideChatsContext.Provider value={f.store}>
              <SideChatFloatingLayer phone={phone()} />
            </SideChatsContext.Provider>
          </SideChatHostContext.Provider>
        </AvailableProvidersContext.Provider>
      </DraftCommentsContext.Provider>
    </PreferencesProvider>
  ))
  const cardAt = (index = 0) => {
    const el = screen.getAllByTestId('side-chat-floating')[index]!
    return { el, left: Number.parseFloat(el.style.left), top: Number.parseFloat(el.style.top) }
  }
  const header = (el: HTMLElement) => el.querySelector<HTMLElement>('[data-side-chat-header]')!
  /** Records each card that leaves or enters the top layer from now on. */
  const recordTopLayer = () => {
    const calls: string[] = []
    for (const method of ['hidePopover', 'showPopover'] as const) {
      const original = HTMLElement.prototype[method]
      vi.spyOn(HTMLElement.prototype, method).mockImplementation(function (this: HTMLElement) {
        // A tooltip is a popover also.
        if (this.dataset.testid === 'side-chat-floating')
          calls.push(`${method} ${this.querySelector<HTMLElement>('[data-side-chat-id]')?.dataset.sideChatId}`)
        original.call(this)
      })
    }
    return calls
  }
  /** The cards that entered the top layer, the lowest one first. A card that enters again is above the others. */
  const entered = (calls: readonly string[]) =>
    [...new Set(calls.filter(call => call.startsWith('showPopover ')).map(call => call.slice('showPopover '.length)).reverse())].reverse()
  /** A browser closes a popover that leaves the document, also when it only moves. The test DOM leaves it open. */
  const closeRemovedPopovers = () => {
    const original = Node.prototype.removeChild
    vi.spyOn(Node.prototype, 'removeChild').mockImplementation(function (this: Node, child) {
      if (child instanceof Element) {
        for (const popover of child.querySelectorAll('[data-popover-open]'))
          popover.removeAttribute('data-popover-open')
      }
      return original.call(this, child)
    })
  }
  const drag = (target: Element, from: [number, number], to: [number, number]) => {
    fireEvent.pointerDown(target, { button: 0, clientX: from[0], clientY: from[1] })
    fireEvent.pointerMove(document, { clientX: to[0], clientY: to[1] })
    fireEvent.pointerUp(document, { clientX: to[0], clientY: to[1] })
  }

  it('opens above the selection and keeps the whole card in the viewport', () => {
    mount()
    for (const [left, top] of [[0, 0], [1190, 0], [0, 790], [1190, 790], [600, 400]] as const) {
      const id = open(new DOMRect(left, top, 10, 10))
      const card = cardAt()
      expect(card.left).toBeGreaterThanOrEqual(8)
      expect(card.top).toBeGreaterThanOrEqual(8)
      expect(card.left + WIDTH).toBeLessThanOrEqual(1192)
      expect(card.top + HEIGHT).toBeLessThanOrEqual(792)
      // It never covers the selection.
      expect(card.top + HEIGHT <= top || card.top >= top + 10).toBe(true)
      f.store.close(id)
    }
    open(new DOMRect(100, 500, 50, 20))
    expect(cardAt()).toMatchObject({ left: 100, top: 500 - 8 - HEIGHT })
  })

  it('grows away from the selection, up to the free space, until the user moves it', () => {
    installControllableResizeObserver()
    let height = HEIGHT
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.testid === 'side-chat-floating'
        ? new DOMRect(0, 0, WIDTH, Math.min(height, Number.parseFloat(this.style.maxHeight) || height))
        : new DOMRect()
    })
    mount()
    open(new DOMRect(100, 400, 50, 20))
    const { el } = cardAt()
    const grow = (next: number) => {
      height = next
      triggerResizeObserverForSync(el)
    }
    expect(cardAt().top + HEIGHT).toBe(392)
    grow(300)
    expect(cardAt().top).toBe(92)
    grow(2000)
    expect(cardAt().top).toBe(8)
    expect(el.style.maxHeight).toBe('384px')
    drag(header(el), [100, 100], [140, 120])
    const moved = cardAt()
    grow(450)
    expect(cardAt()).toMatchObject({ left: moved.left, top: moved.top })
  })

  it('opens below a selection at the top of the view, and grows down', () => {
    mount()
    open(new DOMRect(100, 60, 50, 20))
    expect(cardAt()).toMatchObject({ left: 100, top: 88 })
    expect(cardAt().el.style.maxHeight).toBe('560px')
  })

  it('moves with the header, but not with its buttons, and stops at the edges', () => {
    mount()
    open(new DOMRect(100, 100, 50, 20))
    const start = cardAt()
    drag(within(start.el).getByTestId('side-chat-collapse'), [200, 110], [300, 210])
    expect(cardAt()).toMatchObject({ left: start.left, top: start.top })
    drag(header(start.el), [200, 110], [240, 150])
    expect(cardAt()).toMatchObject({ left: start.left + 40, top: start.top + 40 })
    drag(header(start.el), [200, 110], [5000, 5000])
    expect(cardAt()).toMatchObject({ left: 1200 - WIDTH - 8, top: 800 - HEIGHT - 8 })
    drag(header(start.el), [900, 700], [-5000, -5000])
    expect(cardAt()).toMatchObject({ left: 8, top: 8 })
  })

  it('moves by 16 px with the arrow keys while the header has the focus', () => {
    mount()
    open(new DOMRect(100, 100, 50, 20))
    const { el, left, top } = cardAt()
    const title = within(header(el)).getByText('Side Chat')
    expect(title).toHaveAttribute('tabindex', '0')
    fireEvent.keyDown(title, { key: 'ArrowRight' })
    fireEvent.keyDown(title, { key: 'ArrowDown' })
    expect(cardAt()).toMatchObject({ left: left + 16, top: top + 16 })
    fireEvent.keyDown(within(el).getByTestId('side-chat-collapse'), { key: 'ArrowRight' })
    expect(cardAt()).toMatchObject({ left: left + 16, top: top + 16 })
  })

  it('changes its opacity with the mouse wheel on the header only', () => {
    mount()
    const id = open(new DOMRect(100, 100, 50, 20))
    const { el } = cardAt()
    const opacity = () => Number(el.style.opacity || 1)
    const wheel = (target: Element, deltaY: number) => fireEvent.wheel(target, { deltaY })
    wheel(within(el).getByTestId('side-chat-scroll'), 100)
    expect(opacity()).toBe(1)
    // The page must not scroll, so the handler prevents the default.
    expect(wheel(header(el), 100)).toBe(false)
    expect(opacity()).toBeCloseTo(0.95)
    wheel(header(el), 0)
    expect(opacity()).toBeCloseTo(0.95)
    for (let i = 0; i < 30; i++)
      wheel(header(el), 100)
    expect(opacity()).toBeCloseTo(0.2)
    fireEvent.click(within(el).getByTestId('side-chat-collapse'))
    expect(opacity()).toBeCloseTo(0.2)
    setPhone(true)
    expect(opacity()).toBe(1)
    setPhone(false)
    for (let i = 0; i < 30; i++)
      wheel(header(el), -100)
    expect(opacity()).toBe(1)
    f.store.close(id)
  })

  describe('resize', () => {
    // The resize reads the pointer once per frame, and the end of the drag reads the last one.
    const handle = (el: HTMLElement, dir: string) => el.querySelector<HTMLElement>(`[data-resize-handle="${dir}"]`)!
    const sizeOf = (el: HTMLElement) => ({ width: el.style.width, height: el.style.height })

    it('resizes from a corner and keeps the opposite corner', () => {
      mount()
      open(new DOMRect(400, 300, 50, 20))
      const { el, left, top } = cardAt()
      drag(handle(el, 'se'), [0, 0], [100, 150])
      expect(sizeOf(el)).toEqual({ width: '530px', height: '350px' })
      expect(cardAt()).toMatchObject({ left, top })
      drag(handle(el, 'nw'), [0, 0], [-50, -40])
      expect(sizeOf(el)).toEqual({ width: '580px', height: '390px' })
      expect(cardAt()).toMatchObject({ left: left - 50, top: top - 40 })
    })

    it('lets the card grow with its text after a change of the width only', () => {
      mount()
      open(new DOMRect(400, 300, 50, 20))
      const { el } = cardAt()
      drag(handle(el, 'e'), [0, 0], [60, 90])
      expect(sizeOf(el)).toEqual({ width: '490px', height: '' })
      expect(el.style.maxHeight).toBe('560px')
      expect(el).not.toHaveAttribute('data-fixed-height')
      drag(handle(el, 's'), [0, 0], [60, 90])
      expect(sizeOf(el)).toEqual({ width: '490px', height: '290px' })
      expect(el.style.maxHeight).toBe('784px')
      expect(el).toHaveAttribute('data-fixed-height')
    })

    it('stops at the smallest size and at the edges of the viewport', () => {
      mount()
      open(new DOMRect(400, 300, 50, 20))
      const { el, left, top } = cardAt()
      drag(handle(el, 'se'), [0, 0], [-5000, -5000])
      expect(sizeOf(el)).toEqual({ width: '320px', height: '240px' })
      drag(handle(el, 'se'), [0, 0], [5000, 5000])
      expect(sizeOf(el)).toEqual({ width: `${1192 - left}px`, height: `${792 - top}px` })
      expect(cardAt()).toMatchObject({ left, top })
      drag(handle(el, 'nw'), [0, 0], [-5000, -5000])
      expect(sizeOf(el)).toEqual({ width: '1184px', height: '784px' })
      expect(cardAt()).toMatchObject({ left: 8, top: 8 })
    })

    it('fits a smaller window, and gets its size back with the window', async () => {
      mount()
      open(new DOMRect(100, 100, 50, 20))
      const { el } = cardAt()
      drag(handle(el, 'se'), [0, 0], [300, 300])
      resize(500, 400)
      await waitFor(() => expect(sizeOf(el)).toEqual({ width: '484px', height: '384px' }))
      expect(cardAt()).toMatchObject({ left: 8, top: 8 })
      resize(1200, 800)
      await waitFor(() => expect(sizeOf(el)).toEqual({ width: '730px', height: '500px' }))
    })

    it('resizes by 16 px with Shift and an arrow key', () => {
      mount()
      open(new DOMRect(100, 100, 50, 20))
      const { el, left, top } = cardAt()
      drag(handle(el, 's'), [0, 0], [0, 100])
      const title = within(header(el)).getByText('Side Chat')
      fireEvent.keyDown(title, { key: 'ArrowRight', shiftKey: true })
      fireEvent.keyDown(title, { key: 'ArrowUp', shiftKey: true })
      expect(sizeOf(el)).toEqual({ width: '446px', height: '284px' })
      expect(cardAt()).toMatchObject({ left, top })
    })

    it('drops the height while the card is collapsed, and offers no handle then or on a phone', () => {
      mount()
      open(new DOMRect(100, 100, 50, 20))
      const { el } = cardAt()
      drag(handle(el, 'se'), [0, 0], [50, 100])
      fireEvent.click(within(el).getByTestId('side-chat-collapse'))
      expect(sizeOf(el)).toEqual({ width: '480px', height: '' })
      expect(handle(el, 'se')).toBeNull()
      fireEvent.click(within(el).getByTestId('side-chat-collapse'))
      expect(sizeOf(el)).toEqual({ width: '480px', height: '300px' })
      setPhone(true)
      expect(sizeOf(el)).toEqual({ width: '', height: '' })
      expect(handle(el, 'se')).toBeNull()
    })
  })

  it('comes back into view after the window gets smaller', async () => {
    mount()
    open(new DOMRect(700, 500, 50, 20))
    resize(600, 400)
    await waitFor(() => expect(cardAt().left).toBeLessThanOrEqual(600 - WIDTH - 8))
    expect(cardAt().top).toBeLessThanOrEqual(400 - HEIGHT - 8)
  })

  it('opens a second card 24 px further away from the text than a card that it would cover', () => {
    mount()
    const rect = new DOMRect(100, 100, 50, 20)
    open(rect)
    open(rect)
    const [first, second] = [cardAt(0), cardAt(1)]
    expect(second).toMatchObject({ left: first.left + 24, top: first.top + 24 })
  })

  it('raises a pressed card without moving its element in the document', () => {
    mount()
    const first = open(new DOMRect(100, 100, 50, 20))
    open(new DOMRect(300, 300, 50, 20))
    const before = screen.getAllByTestId('side-chat-floating')
    expect(f.store.floating().at(-1)?.id).not.toBe(first)
    fireEvent.pointerDown(before[0]!)
    expect(f.store.floating().at(-1)?.id).toBe(first)
    expect(screen.getAllByTestId('side-chat-floating')).toEqual(before)
  })

  describe('with a running answer in one of two cards', () => {
    let running: string
    let other: string
    beforeEach(() => {
      mount()
      running = 'running'
      f.store.openSaved('worker', running, { kind: 'floating', anchor: { selection: new DOMRect(100, 100, 50, 20) }, dialog: undefined })
      f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(running, codeSource, { id: 't', state: SideChatTurnState.RUNNING }))
      other = open(new DOMRect(300, 300, 50, 20))
    })
    const grow = (text: string) => f.openWatches()[0]!.handlers.onEvent(sideChatDelta('t', text))

    it('puts a card on top only when the user raises it', async () => {
      f.store.raise(running)
      f.store.raise(other)
      await flush()
      const calls = recordTopLayer()
      grow('more')
      grow(' text')
      f.store.setQuestion(other, 'typed')
      f.store.move(other, { left: 40, top: 50 })
      f.store.setOpacity(other, 0.5)
      await flush()
      expect(calls).toEqual([])
      f.store.raise(running)
      await flush()
      expect(calls).toEqual([`hidePopover ${running}`, `showPopover ${running}`])
    })

    it('measures a card only for a change of its place or its size', () => {
      const measured = vi.mocked(HTMLElement.prototype.getBoundingClientRect)
      const measures = (change: () => void) => {
        measured.mockClear()
        change()
        return measured.mock.contexts.filter(element => (element as HTMLElement).dataset.testid === 'side-chat-floating').length
      }
      expect(measures(() => grow('more'))).toBe(0)
      expect(measures(() => f.store.setQuestion(running, 'typed'))).toBe(0)
      expect(measures(() => f.store.setOpacity(running, 0.5))).toBe(0)
      expect(measures(() => f.store.move(running, { left: 40, top: 50 }))).toBeGreaterThan(0)
      expect(measures(() => f.store.collapse(running, true))).toBeGreaterThan(0)
      expect(measures(() => setPhone(true))).toBeGreaterThan(0)
    })
  })

  it('moves the card once for each frame of a drag, to the last place of the pointer', () => {
    const frames: FrameRequestCallback[] = []
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(callback => frames.push(callback))
    mount()
    open(new DOMRect(100, 100, 50, 20))
    const { el, left, top } = cardAt()
    frames.length = 0
    const move = vi.spyOn(f.store, 'move')
    fireEvent.pointerDown(header(el), { button: 0, clientX: 0, clientY: 0 })
    for (let step = 1; step <= 10; step++)
      fireEvent.pointerMove(document, { clientX: step, clientY: step })
    expect(move).not.toHaveBeenCalled()
    for (const frame of frames.splice(0))
      frame(0)
    expect(move).toHaveBeenCalledOnce()
    expect(cardAt()).toMatchObject({ left: left + 10, top: top + 10 })
    fireEvent.pointerMove(document, { clientX: 20, clientY: 20 })
    fireEvent.pointerUp(document, { clientX: 20, clientY: 20 })
    expect(cardAt()).toMatchObject({ left: left + 20, top: top + 20 })
  })

  describe('after the chat opened in the tab', () => {
    const openInTab = async (opened: boolean) => {
      host.openInTab.mockResolvedValue(opened)
      fireEvent.click(screen.getByTestId('side-chat-open-tab'))
      await flush()
    }
    const openSaved = () => {
      f.store.openSaved('worker', 'saved', { kind: 'floating', anchor: undefined, dialog: undefined })
      f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', codeSource, { id: 't', answer: 'One.' }))
      f.store.setQuestion('saved', 'typed')
    }

    it.each([
      ['the sheet of a phone', true],
      ['the card of a desktop', false],
    ])('takes away %s, which covers the tab, and keeps the unsent text', async (_name, isPhone) => {
      setPhone(isPhone)
      mount()
      openSaved()
      await openInTab(false)
      expect(screen.getByTestId('side-chat-floating')).toBeInTheDocument()
      await openInTab(true)
      expect(screen.queryByTestId('side-chat-floating')).not.toBeInTheDocument()
      expect(f.store.get('saved')).toMatchObject({ card: undefined, question: 'typed' })
    })

    it('leaves the focus to the tab', async () => {
      // The test DOM has no layout, and only a card on the screen takes the focus.
      vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue([new DOMRect(0, 0, 10, 10)] as unknown as DOMRectList)
      const opener = document.body.appendChild(document.createElement('button'))
      onTestFinished(() => opener.remove())
      opener.focus()
      setPhone(true)
      mount()
      openSaved()
      await waitFor(() => expect(screen.getByTestId('side-chat-editor')).toContainElement(document.activeElement as HTMLElement))
      screen.getByTestId('side-chat-open-tab').focus()
      await openInTab(true)
      expect(screen.queryByTestId('side-chat-floating')).not.toBeInTheDocument()
      expect(opener).not.toHaveFocus()
    })

    it('leaves the card of another chat where it is', async () => {
      mount()
      openSaved()
      const other = open()
      host.openInTab.mockResolvedValue(true)
      fireEvent.click(screen.getAllByTestId('side-chat-open-tab')[0]!)
      await flush()
      expect(screen.getAllByTestId('side-chat-card').map(card => card.dataset.sideChatId)).toEqual([other])
    })
  })

  it('does not close on a press outside', () => {
    mount()
    open()
    fireEvent.pointerDown(document.body)
    fireEvent.mouseDown(document.body)
    fireEvent.click(document.body)
    expect(screen.getByTestId('side-chat-floating')).toBeInTheDocument()
  })

  it('shows only the newest card at the bottom edge of a phone', () => {
    setPhone(true)
    resize(390, 844)
    mount()
    open()
    const newest = open()
    const { el, top } = cardAt()
    expect(screen.getAllByTestId('side-chat-floating')).toHaveLength(1)
    expect(within(el).getByTestId('side-chat-card')).toHaveAttribute('data-side-chat-id', newest)
    expect(top + HEIGHT).toBe(844)
    expect(el.style.maxHeight).toBe(`${Math.round(844 * 0.7)}px`)
    drag(header(el), [100, 700], [100, 300])
    expect(cardAt().top).toBe(top)
  })

  it('keeps the newest card above the others after the phone layout hid them', async () => {
    mount()
    const [low, middle, newest] = [open(), open(), open()]
    setPhone(true)
    await flush()
    const calls = recordTopLayer()
    setPhone(false)
    await flush()
    expect(f.store.floating().map(chat => chat.id)).toEqual([low, middle, newest])
    expect(calls).toEqual([`showPopover ${low}`, `showPopover ${middle}`, `hidePopover ${newest}`, `showPopover ${newest}`])
  })

  it('puts a card that opens together with a raise above the raised one', async () => {
    mount()
    const [first, second] = [open(), open()]
    const calls = recordTopLayer()
    f.store.raise(first)
    const third = open()
    await flush()
    expect(f.store.floating().map(chat => chat.id)).toEqual([second, first, third])
    expect(entered(calls)).toEqual([first, third])
  })

  it('hides the card in another workspace and keeps its place', () => {
    mount()
    open(new DOMRect(100, 100, 50, 20))
    const { left, top, el } = cardAt()
    drag(header(el), [200, 110], [240, 150])
    f.setWorkspaceId('ws-2')
    expect(screen.queryByTestId('side-chat-floating')).not.toBeInTheDocument()
    f.setWorkspaceId('ws-1')
    expect(cardAt()).toMatchObject({ left: left + 40, top: top + 40 })
  })

  it('lets Back and Forward navigate while a card is open, and leaves them to an open menu', () => {
    mount()
    open()
    const card = screen.getByTestId('side-chat-floating')
    // Only an open popover can count as a menu, so a closed card would prove nothing here.
    expect(card.matches(':popover-open')).toBe(true)
    const history = { onBack: vi.fn(), onForward: vi.fn(), onClosePreferences: vi.fn(), isPreferencesTopmost: () => false }
    dispatchHostHistoryStep('back', undefined, history)
    expect(history.onBack).toHaveBeenCalledOnce()
    dispatchHostHistoryStep('forward', undefined, history)
    expect(history.onForward).toHaveBeenCalledOnce()

    const menu = document.createElement('div')
    menu.setAttribute('popover', 'manual')
    card.append(menu)
    menu.showPopover()
    dispatchHostHistoryStep('back', undefined, history)
    expect(history.onBack).toHaveBeenCalledOnce()
  })

  describe('with a source in the dialog of a previous attempt', () => {
    const ANSWER = 'Retry with jitter.'

    beforeEach(() => {
      installControllableResizeObserver()
      vi.spyOn(workerAgent, 'listAgentMessages').mockResolvedValue(create(ListAgentMessagesResponseSchema, {
        messages: [makeMessage({
          id: 'message-1',
          seq: 1n,
          content: rawContent({ type: 'assistant', message: { role: 'assistant', content: [{ type: 'text', text: ANSWER }] } }),
        })],
      }))
    })

    /** Shows the dialog beside the layer, as the app shell does. */
    async function mountDialog() {
      const [dialogOpen, setDialogOpen] = createSignal(true)
      const view = render(() => (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={fakeDraftCommentsStore()}>
            <AvailableProvidersContext.Provider value={sideChatProviders(undefined)}>
              <SideChatHostContext.Provider value={host}>
                <SideChatsContext.Provider value={f.store}>
                  <Show when={dialogOpen()}>
                    <PreviousAttemptDialog agentId="source" agentTitle="Planner" workerId="worker" onClose={() => setDialogOpen(false)} />
                  </Show>
                  <SideChatFloatingLayer phone={false} />
                </SideChatsContext.Provider>
              </SideChatHostContext.Provider>
            </AvailableProvidersContext.Provider>
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      ))
      await screen.findByTestId('previous-attempt-transcript')
      await reportChatViewportSize(view)
      return screen.getByTestId<HTMLDialogElement>('previous-attempt-dialog')
    }

    /** Selects the whole answer of the agent and ends the press, which opens the toolbar of the transcript. */
    function selectAnswer() {
      const text = screen.getByText(ANSWER)
      const range = document.createRange()
      range.selectNodeContents(text)
      range.getClientRects = () => [new DOMRect(300, 200, 100, 20)] as unknown as DOMRectList
      const getSelection = vi.spyOn(window, 'getSelection').mockReturnValue({
        isCollapsed: false,
        rangeCount: 1,
        anchorNode: text.firstChild,
        focusNode: text.firstChild,
        toString: () => ANSWER,
        getRangeAt: () => range,
        removeAllRanges: () => {},
      } as unknown as Selection)
      fireEvent.mouseUp(text)
      return () => getSelection.mockRestore()
    }

    async function typeInto(testId: string, text: string) {
      await waitFor(() => expect(screen.getByTestId(testId).querySelector('[contenteditable="true"]')).toBeTruthy())
      const field = screen.getByTestId(testId).querySelector<HTMLElement>('.ProseMirror')!
      field.focus()
      const paste = new Event('paste', { bubbles: true, cancelable: true })
      Object.defineProperty(paste, 'clipboardData', {
        value: { getData: (mime: string) => mime === 'text/plain' ? text : '', items: [], files: [], types: ['text/plain'] },
      })
      field.dispatchEvent(paste)
      await waitFor(() => expect(field).toHaveTextContent(text))
      return field
    }

    /** Types a question. A new editor takes text a moment before the card can read it, and **Ask** shows when it can. */
    async function typeQuestion(card: HTMLElement, text: string) {
      const field = await typeInto('side-chat-editor', text)
      await waitFor(() => expect(within(card).getByTestId('side-chat-ask')).toBeEnabled())
      return field
    }

    /**
     * Presses Escape as a browser does: a key that no handler prevented becomes a close request of the modal
     * dialog. The test DOM never sends that request by itself.
     */
    function pressEscape(target: HTMLElement, dialog: HTMLDialogElement) {
      if (target.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })))
        dialog.dispatchEvent(new Event('cancel', { cancelable: true }))
    }

    it('takes the input in the dialog, keeps the dialog at Escape, and keeps both texts when the dialog closes', async () => {
      const dialog = await mountDialog()
      const restoreSelection = selectAnswer()
      fireEvent.click(await within(dialog).findByTestId('side-chat-selection-button'))
      restoreSelection()
      const card = screen.getByTestId('side-chat-floating')
      // Everything outside a modal dialog is inert, so the card must be inside it to take the input.
      expect(dialog).toContainElement(card)
      const chat = f.store.floating()[0]!
      expect(chat.source).toMatchObject({
        workerId: 'worker',
        excerpt: ANSWER,
        subject: { case: 'anchor', value: { target: { case: 'chatMessage', value: { agentId: 'source', agentTitle: 'Planner', messageId: 'message-1' } } } },
      })

      await typeQuestion(card, 'Why?')
      fireEvent.click(within(card).getByTestId('side-chat-ask'))
      expect(f.ask.mock.calls[0]![1].question).toBe('Why?')
      await acceptQuestion(f)
      const { turnId } = f.ask.mock.calls[0]![1]
      f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(chat.id, chat.source!, { id: turnId, question: 'Why?', answer: 'Because.' }))

      pressEscape(await typeQuestion(card, 'And then?'), dialog)
      expect(f.store.get(chat.id)?.card?.collapsed).toBe(true)
      expect(within(card).queryByTestId('side-chat-editor')).not.toBeInTheDocument()
      expect(dialog).not.toHaveAttribute('data-closing')
      fireEvent.click(within(card).getByTestId('side-chat-collapse'))
      await waitFor(() => expect(within(card).getByTestId('side-chat-editor')).toHaveTextContent('And then?'))

      fireEvent.click(within(card).getByTestId('side-chat-comment'))
      const comment = await typeInto('draft-comment-editor', 'Add a limit.')
      pressEscape(comment, dialog)
      expect(within(card).getByTestId('draft-comment-discard-confirm')).toBeInTheDocument()
      pressEscape(comment, dialog)
      expect(within(card).queryByTestId('draft-comment-discard-confirm')).not.toBeInTheDocument()
      expect(dialog).not.toHaveAttribute('data-closing')
      expect(dialog).toHaveAttribute('open')

      fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
      await waitFor(() => expect(dialog).not.toBeInTheDocument())
      await waitFor(() => expect(card).toBeInTheDocument())
      expect(screen.getByTestId('side-chat-floating')).toBe(card)
      expect(card.matches(':popover-open')).toBe(true)
      const commentEditor = within(card).getByTestId('draft-comment-editor')
      expect(commentEditor).toHaveTextContent('Because.')
      expect(commentEditor).toHaveTextContent('Add a limit.')
      // The comment replaces the question field. The follow-up shows again after the comment goes away.
      fireEvent.click(within(card).getByTestId('draft-comment-cancel'))
      fireEvent.click(within(card).getByTestId('draft-comment-discard'))
      await waitFor(() => expect(within(card).getByTestId('side-chat-editor')).toHaveTextContent('And then?'))
    })

    it('keeps the order of the cards when the dialog closes, also after a press raised the older one', async () => {
      const dialog = await mountDialog()
      const openInDialog = () => f.store.open({ source: codeSource, placement: { kind: 'floating', anchor: undefined, dialog } })
      const [older, newer] = [openInDialog(), openInDialog()]
      f.store.raise(older)
      await flush()
      closeRemovedPopovers()
      const calls = recordTopLayer()
      fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
      await waitFor(() => expect(dialog).not.toBeInTheDocument())
      await flush()
      expect(f.store.floating().map(chat => chat.id)).toEqual([newer, older])
      expect(entered(calls)).toEqual([newer, older])
    })

    it('closes the dialog and takes the card away when the chat opens in the tab, which the dialog makes inert', async () => {
      const dialog = await mountDialog()
      f.store.openSaved('worker', 'saved', { kind: 'floating', anchor: undefined, dialog })
      f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', codeSource, { id: 't', answer: 'One.' }))
      f.store.setQuestion('saved', 'typed')
      expect(dialog).toContainElement(screen.getByTestId('side-chat-floating'))
      host.openInTab.mockResolvedValue(true)
      fireEvent.click(screen.getByTestId('side-chat-open-tab'))
      await waitFor(() => expect(dialog).not.toBeInTheDocument())
      expect(screen.queryByTestId('side-chat-floating')).not.toBeInTheDocument()
      expect(f.store.get('saved')).toMatchObject({ card: undefined, question: 'typed' })
    })
  })
})
