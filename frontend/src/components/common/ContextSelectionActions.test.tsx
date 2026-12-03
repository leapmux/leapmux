import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { copyTextToClipboard } from '~/lib/clipboard'
import { ContextSelectionActions, ContextSelectionComposer } from './ContextSelectionActions'

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: vi.fn().mockResolvedValue(true),
}))

describe('ContextSelectionActions', () => {
  it('copies and inserts the current reference with the selected formatting', () => {
    const [reference, setReference] = createSignal('Branch current')
    const [available, setAvailable] = createSignal(true)
    const insert = vi.fn()
    render(() => (
      <ContextSelectionComposer.Provider value={{ available, insert }}>
        <div role="menu">
          <ContextSelectionActions subject="branch reference" testIdPrefix="branch" text={reference} />
        </div>
      </ContextSelectionComposer.Provider>
    ))
    const quote = screen.getByRole('menuitem', { name: 'Quote branch reference' })
    const copy = screen.getByRole('menuitem', { name: 'Copy branch reference' })
    const paste = screen.getByRole('menuitem', { name: 'Paste branch reference into chat' })

    fireEvent.click(quote)
    setReference('Branch next')
    fireEvent.click(copy)
    fireEvent.click(paste)
    expect(insert.mock.calls).toEqual([
      ['> Branch current\n\n'],
      ['Branch next'],
    ])
    expect(copyTextToClipboard).toHaveBeenCalledWith('Branch next')

    setAvailable(false)
    expect(quote).toBeDisabled()
    expect(paste).toBeDisabled()
    expect(copy).toBeEnabled()
  })
})
