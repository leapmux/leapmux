import type { EmojiDataset } from '~/lib/completion/unicodeLoader'
import type { PickerMode } from '~/lib/shortcuts/commands'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { createCompletionController } from '~/lib/completion/controller'
import { setSkinTone } from '~/lib/completion/skinTone'
import { recordEmojiUsage, resolveEmojiCompletions } from '~/lib/completion/sources/emojiSource'
import { setUnicodeChunkLoadersForTests } from '~/lib/completion/unicodeLoader'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { deferred } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT } from '~/test-support/testAccount'
import { EmojiPickerPopover } from './EmojiPickerPopover'

useTestStorage()

const fixture: EmojiDataset = {
  records: [
    { e: '🇦', s: ['regional_indicator_a'], g: 0, l: 'indicator A' },
    { e: '🙂', s: ['slight_smile'], g: 0, l: 'slightly smiling face', k: ['happy'] },
    { e: '👋', s: ['wave', 'hello'], g: 1, l: 'waving hand', t: ['👋🏻', '👋🏼', '👋🏽', '👋🏾', '👋🏿'] },
    { e: '🐈', s: ['cat'], g: 3, l: 'cat' },
    { e: '🚀', s: ['rocket'], g: 5, l: 'rocket' },
  ],
  byShortcode: { regional_indicator_a: 0, slight_smile: 1, wave: 2, hello: 2, cat: 3, rocket: 4 },
}

function mount(insert = vi.fn(() => true)) {
  const [mode, setMode] = createSignal<PickerMode>('emoji')
  const [visible, setVisible] = createSignal(false)
  let editor!: HTMLTextAreaElement
  render(() => (
    <div>
      <textarea ref={editor} />
      <Show when={visible()}>
        <EmojiPickerPopover
          mode={mode()}
          onModeChange={setMode}
          placement="above"
          anchorRect={() => editor.getBoundingClientRect()}
          onInsert={insert}
          onClose={(restore) => {
            setVisible(false)
            if (restore)
              editor.focus()
          }}
        />
      </Show>
    </div>
  ))
  const open = () => {
    setMode('emoji')
    setVisible(true)
    return screen.getByRole('combobox', { name: 'Search emoji' })
  }
  return { editor, insert, open }
}

describe('EmojiPickerPopover', () => {
  beforeEach(() => {
    setStorageAccountForTests(TEST_ACCOUNT)
    setUnicodeChunkLoadersForTests({ emoji: async () => fixture })
  })
  afterEach(() => {
    cleanup()
    setUnicodeChunkLoadersForTests()
  })

  it('loads on demand inside the host, blocks history while open and cancels a pending open with Escape', async () => {
    const pending = deferred<EmojiDataset>()
    const load = vi.fn(() => pending.promise)
    setUnicodeChunkLoadersForTests({ emoji: load })
    const { open, editor } = mount()
    expect(load).not.toHaveBeenCalled()
    const search = open()
    expect(search).toHaveFocus()
    const panel = screen.getByRole('dialog', { name: 'Insert Emoji' })
    expect(editor.parentElement).toContainElement(panel)
    expect(panel).toHaveAttribute('popover', 'manual')
    expect(hasOpenMenuPopover()).toBe(true)
    expect(screen.getByRole('status')).toHaveTextContent('Loading')
    fireEvent.keyDown(search, { key: 'Escape' })
    expect(editor).toHaveFocus()
    pending.resolve(fixture)
    await pending.promise
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(hasOpenMenuPopover()).toBe(false)
    open()
    await screen.findByRole('gridcell', { name: 'slightly smiling face' })
    expect(load).toHaveBeenCalledOnce()
  })

  it('browses one group at a time, excludes regional letters, searches across groups and clears the search', async () => {
    const { open, insert } = mount()
    const search = open()
    await screen.findByRole('gridcell', { name: 'slightly smiling face' })
    expect(within(screen.getByRole('tablist', { name: 'Emoji categories' })).getAllByRole('tab')).toHaveLength(10)
    expect(screen.getAllByRole('gridcell')).toHaveLength(1)
    fireEvent.click(screen.getByRole('tab', { name: 'Animals & Nature' }))
    expect(screen.getByRole('gridcell')).toHaveTextContent('🐈')
    for (const [query, glyph] of [[':helo:', '👋'], ['waving', '👋'], ['happy', '🙂']] as const) {
      fireEvent.input(search, { target: { value: query } })
      expect(screen.getByRole('gridcell')).toHaveTextContent(glyph)
    }
    fireEvent.input(search, { target: { value: 'nonehere' } })
    expect(screen.getByRole('status')).toHaveTextContent('No matching')
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(insert).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Clear Search' }))
    expect(search).toHaveFocus()
    expect(screen.getByRole('gridcell')).toHaveTextContent('🐈')
  })

  it('orders Recent by usage, coalesces aliases and records only successful inserts', async () => {
    recordEmojiUsage('wave')
    recordEmojiUsage('hello')
    recordEmojiUsage('rocket')
    const { open, editor, insert } = mount(vi.fn().mockReturnValueOnce(false).mockReturnValue(true))
    const search = open()
    await screen.findByRole('tab', { name: 'Recent', selected: true })
    expect(screen.getAllByRole('gridcell').map(cell => cell.textContent)).toEqual(['👋', '🚀'])
    fireEvent.input(search, { target: { value: 'cat' } })
    fireEvent.click(screen.getByRole('gridcell', { name: 'cat' }))
    expect(screen.getByText('Cannot insert emoji')).toBeVisible()
    fireEvent.keyDown(search, { key: 'Escape' })
    open()
    await waitFor(() => expect(screen.getAllByRole('gridcell')).toHaveLength(2))
    fireEvent.click(screen.getByRole('tab', { name: 'Animals & Nature' }))
    fireEvent.click(screen.getByRole('gridcell', { name: 'cat' }))
    expect(insert).toHaveBeenLastCalledWith('🐈')
    expect(editor).toHaveFocus()
    open()
    expect(await screen.findByRole('gridcell', { name: 'cat' })).toBeVisible()
  })

  it('keeps an open inline emoji match and the grid in sync in both directions', async () => {
    const ctrl = createCompletionController({
      getTarget: () => ({}),
      resolve: ({ match, skinTone }) => resolveEmojiCompletions(match, skinTone),
    })
    try {
      const { open, insert } = mount()
      const search = open()
      ctrl.updateMatch({ trigger: 'emoji', prefix: ':', query: 'wave', from: 0, to: 5 })
      fireEvent.input(search, { target: { value: 'wave' } })
      expect(await screen.findByRole('gridcell')).toHaveTextContent('👋')
      fireEvent.click(screen.getByRole('button', { name: 'Medium skin tone' }))
      await waitFor(() => expect(ctrl.activeItem()?.insertText).toBe('👋🏽'))
      ctrl.setSkinTone(5)
      expect(screen.getByRole('gridcell')).toHaveTextContent('👋🏿')
      expect(screen.getByRole('button', { name: 'Dark skin tone' })).toHaveAttribute('aria-pressed', 'true')
      fireEvent.keyDown(search, { key: 'Enter' })
      expect(insert).toHaveBeenCalledExactlyOnceWith('👋🏿')
    }
    finally {
      ctrl.dispose()
      setSkinTone(0)
    }
  })

  it('moves by single cells and eight-column rows, previews the active item and limits search results', async () => {
    const records = Array.from({ length: 140 }, (_, index) => ({ e: String(index), s: [`icon_${index}`], l: `Icon ${index}`, g: 0 }))
    setUnicodeChunkLoadersForTests({ emoji: async () => ({ records, byShortcode: {} }) })
    const { open, insert } = mount()
    const search = open()
    const grid = screen.getByRole('grid')
    await waitFor(() => expect(within(grid).getAllByRole('gridcell')).toHaveLength(140))
    fireEvent.input(search, { target: { value: 'icon' } })
    expect(within(grid).getAllByRole('gridcell')).toHaveLength(120)
    fireEvent.click(screen.getByRole('button', { name: 'Clear Search' }))
    for (const [key, index] of [['ArrowLeft', 0], ['ArrowDown', 8], ['ArrowRight', 9], ['ArrowUp', 1], ['ArrowLeft', 0]] as const) {
      fireEvent.keyDown(search, { key })
      const cell = within(grid).getByRole('gridcell', { selected: true })
      expect(search).toHaveAttribute('aria-activedescendant', cell.id)
      expect(cell.textContent).toBe(String(index))
    }
    fireEvent.pointerMove(within(grid).getByRole('gridcell', { name: 'Icon 10' }))
    expect(screen.getByText(':icon_10:')).toBeVisible()
    fireEvent.keyDown(search, { key: 'Enter', isComposing: true })
    expect(insert).not.toHaveBeenCalled()
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(insert).toHaveBeenCalledExactlyOnceWith('10')
  })

  it('switches modes, browses arrows, shows invisible characters and remembers Unicode separately', async () => {
    const { open, insert } = mount()
    const search = open()
    await screen.findByRole('gridcell')
    fireEvent.click(screen.getByRole('tab', { name: 'Unicode' }))
    await screen.findByRole('gridcell', { name: 'MIDDLE DOT' })
    expect(screen.getByRole('tab', { name: 'Common' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.queryByRole('group', { name: 'Emoji skin tone' })).toBeNull()
    fireEvent.click(screen.getByRole('tab', { name: 'Arrows' }))
    const arrow = screen.getByRole('gridcell', { name: 'LONG RIGHTWARDS ARROW' })
    fireEvent.pointerMove(arrow)
    expect(screen.getByText(/U\+27F6.*&LongRightArrow;/)).toBeVisible()
    fireEvent.input(search, { target: { value: '&nbsp;' } })
    expect(screen.getByText('Invisible')).toBeVisible()
    fireEvent.input(search, { target: { value: '2192' } })
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(insert).toHaveBeenCalledExactlyOnceWith('→')
    open()
    await screen.findByRole('gridcell', { name: 'slightly smiling face' })
    fireEvent.click(screen.getByRole('tab', { name: 'Unicode' }))
    await screen.findByRole('tab', { name: 'Recent', selected: true })
    expect(screen.getByRole('gridcell')).toHaveTextContent('→')
    fireEvent.click(screen.getByRole('tab', { name: 'Emoji' }))
    expect(await screen.findByRole('gridcell')).toHaveTextContent('🙂')
  })

  it('closes on an outside press without restoring focus', async () => {
    const { open, editor } = mount()
    open()
    await screen.findByRole('gridcell')
    fireEvent.pointerDown(editor)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(editor).not.toHaveFocus()
  })

  it('ignores the previous mode when its dataset resolves after a switch', async () => {
    const pending = deferred<EmojiDataset>()
    setUnicodeChunkLoadersForTests({ emoji: () => pending.promise })
    const search = mount().open()
    fireEvent.click(screen.getByRole('tab', { name: 'Unicode' }))
    await screen.findByRole('gridcell', { name: 'MIDDLE DOT' })
    pending.resolve(fixture)
    await pending.promise
    expect(search).toHaveFocus()
    expect(screen.queryByRole('gridcell', { name: 'slightly smiling face' })).toBeNull()
    expect(screen.getByRole('gridcell', { name: 'MIDDLE DOT' })).toBeVisible()
  })

  it('allows another load after a failed import', async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValue(fixture)
    setUnicodeChunkLoadersForTests({ emoji: load })
    mount().open()
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('gridcell')).toHaveTextContent('🙂')
    expect(load).toHaveBeenCalledTimes(2)
  })
})
