import type { SideChatsFixture } from '~/test-support/sideChats'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { flush } from '~/test-support/async'
import { fakeDraftCommentsStore } from '~/test-support/fileReview'
import { acceptQuestion, codeSource, sideChatsFixture, sideChatSnapshot } from '~/test-support/sideChats'
import { SideChatFloatingLayer } from './SideChatFloatingLayer'

const WIDTH = 430
const HEIGHT = 200

describe('SideChatFloatingLayer', () => {
  let f: SideChatsFixture
  const [phone, setPhone] = createSignal(false)

  beforeEach(() => {
    f = sideChatsFixture()
    setPhone(false)
    resize(1200, 800)
    // The test DOM has no layout. Each card has one size, at the place that the layer gives it.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.testid === 'side-chat-floating'
        ? new DOMRect(Number.parseFloat(this.style.left), Number.parseFloat(this.style.top), WIDTH, HEIGHT)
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
  const open = (anchorRect?: DOMRect, dialog?: HTMLDialogElement) => f.store.open({ source: codeSource, placement: { kind: 'floating', anchorRect, dialog } })
  const mount = () => render(() => (
    <PreferencesProvider>
      <DraftCommentsContext.Provider value={fakeDraftCommentsStore()}>
        <SideChatsContext.Provider value={f.store}>
          <SideChatFloatingLayer phone={phone()} />
        </SideChatsContext.Provider>
      </DraftCommentsContext.Provider>
    </PreferencesProvider>
  ))
  const cardAt = (index = 0) => {
    const el = screen.getAllByTestId('side-chat-floating')[index]!
    return { el, left: Number.parseFloat(el.style.left), top: Number.parseFloat(el.style.top) }
  }
  const header = (el: HTMLElement) => el.querySelector<HTMLElement>('[data-side-chat-header]')!
  const drag = (target: Element, from: [number, number], to: [number, number]) => {
    fireEvent.pointerDown(target, { button: 0, clientX: from[0], clientY: from[1] })
    fireEvent.pointerMove(document, { clientX: to[0], clientY: to[1] })
    fireEvent.pointerUp(document, { clientX: to[0], clientY: to[1] })
  }

  it('opens beside the selection and keeps the whole card in the viewport', () => {
    const corners = [[0, 0], [1190, 0], [0, 790], [1190, 790], [600, 400]] as const
    mount()
    for (const [left, top] of corners) {
      const id = open(new DOMRect(left, top, 10, 10))
      const card = cardAt()
      expect(card.left).toBeGreaterThanOrEqual(8)
      expect(card.top).toBeGreaterThanOrEqual(8)
      expect(card.left + WIDTH).toBeLessThanOrEqual(1192)
      expect(card.top + HEIGHT).toBeLessThanOrEqual(792)
      f.store.close(id)
    }
    // The place is beside the selection, and not at a fixed point.
    open(new DOMRect(100, 300, 50, 20))
    expect(cardAt()).toMatchObject({ left: 158, top: 300 })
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

  it('comes back into view after the window gets smaller', async () => {
    mount()
    open(new DOMRect(700, 500, 50, 20))
    resize(600, 400)
    await waitFor(() => expect(cardAt().left).toBeLessThanOrEqual(600 - WIDTH - 8))
    expect(cardAt().top).toBeLessThanOrEqual(400 - HEIGHT - 8)
  })

  it('opens a second card 24 px away from a card that it would cover', () => {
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

  it('shows the card inside the dialog of its source, and moves it with its text to the page after the dialog', async () => {
    const [dialogOpen, setDialogOpen] = createSignal(true)
    render(() => <Show when={dialogOpen()}><dialog data-testid="dialog" open /></Show>)
    const dialog = screen.getByTestId<HTMLDialogElement>('dialog')
    mount()
    const id = open(undefined, dialog)
    const card = screen.getByTestId('side-chat-floating')
    expect(dialog).toContainElement(card)

    f.store.setQuestion(id, 'Why?')
    f.store.ask(id)
    await acceptQuestion(f)
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, codeSource, { id: 'id-2', answer: 'Because.' }))
    f.store.setQuestion(id, 'And then?')
    f.store.setCommentDraft(id, { turnId: 'id-2', body: 'A comment', attachments: [] })
    await flush()

    // The card acts on Escape, so the dialog must not.
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    within(card).getByText('Side Chat').dispatchEvent(escape)
    expect(escape.defaultPrevented).toBe(true)
    expect(f.store.get(id)?.card?.collapsed).toBe(true)
    f.store.collapse(id, false)

    setDialogOpen(false)
    dialog.dispatchEvent(new Event('close'))
    await flush()
    expect(screen.getByTestId('side-chat-floating')).toBe(card)
    expect(document.body).toContainElement(card)
    expect(f.store.get(id)).toMatchObject({ question: 'And then?', commentDraft: { body: 'A comment' } })
  })
})
