import type { SideChatSelection } from './selectionSideChat'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { copyTextToClipboard } from '~/lib/clipboard'
import { hoverForTooltip, unhoverTooltip } from '~/test-support/clipStub'
import { reasonOf } from '~/test-support/tooltipReason'
import { ContextSelectionActions, ContextSelectionComposer } from './ContextSelectionActions'
import { DropdownMenu } from './DropdownMenu'

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: vi.fn().mockResolvedValue(true),
}))

describe('ContextSelectionActions', () => {
  it('resolves an action destination only while its dropdown is open', () => {
    const [title, setTitle] = createSignal('First agent')
    const resolve = vi.fn((agentTitle: string) => ({
      title: agentTitle,
      insert: vi.fn(() => true),
      formatSourcePath: (path: string) => path,
    }))
    const resolveCurrentDestination = () => resolve(title())
    render(() => (
      <ContextSelectionComposer.Provider value={resolveCurrentDestination}>
        <DropdownMenu trigger={props => <button type="button" {...props}>Open references</button>} data-testid="references">
          <ContextSelectionActions subject="reference" testIdPrefix="reference" text={() => 'Selection'} />
        </DropdownMenu>
      </ContextSelectionComposer.Provider>
    ))
    expect(resolve).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Open references' }))
    expect(resolve).toHaveBeenCalledOnce()
    fireEvent.keyDown(screen.getByTestId('references'), { key: 'Escape' })
    setTitle('Second agent')
    expect(resolve).toHaveBeenCalledOnce()
  })
  it('copies and inserts the current reference with the selected formatting', () => {
    const [reference, setReference] = createSignal('Branch current')
    const insert = vi.fn(() => true)
    const resolveDestination = vi.fn(() => ({
      title: 'Checkout agent',
      insert,
      formatSourcePath: (path: string) => path,
    }))
    render(() => (
      <ContextSelectionComposer.Provider value={resolveDestination}>
        <div role="menu">
          <ContextSelectionActions
            subject="branch reference"
            source={{ workerId: 'worker', gitToplevel: '/checkout' }}
            testIdPrefix="branch"
            text={reference}
          />
        </div>
      </ContextSelectionComposer.Provider>
    ))
    const quote = screen.getByRole('menuitem', { name: 'Quote branch reference' })
    const copy = screen.getByRole('menuitem', { name: 'Copy branch reference' })
    const paste = screen.getByRole('menuitem', { name: /^Paste branch reference$/ })

    expect(resolveDestination).toHaveBeenCalledWith({ workerId: 'worker', gitToplevel: '/checkout' })
    vi.useFakeTimers()
    try {
      expect(hoverForTooltip(quote)).toHaveTextContent('Quote branch reference → Checkout agent')
      unhoverTooltip(quote)
      expect(hoverForTooltip(paste)).toHaveTextContent('Paste branch reference → Checkout agent')
      unhoverTooltip(paste)
    }
    finally {
      vi.useRealTimers()
    }
    fireEvent.click(quote)
    setReference('Branch next')
    fireEvent.click(copy)
    fireEvent.click(paste)
    expect(insert.mock.calls).toEqual([
      ['> Branch current\n\n'],
      ['Branch next'],
    ])
    expect(copyTextToClipboard).toHaveBeenCalledWith('Branch next')
  })

  it('offers Copy when the source has no writable destination', () => {
    render(() => (
      <ContextSelectionComposer.Provider value={() => undefined}>
        <div role="menu">
          <ContextSelectionActions subject="branch reference" testIdPrefix="branch" text={() => 'Branch main'} />
        </div>
      </ContextSelectionComposer.Provider>
    ))

    expect(screen.getByRole('menuitem', { name: 'Quote branch reference' })).toBeDisabled()
    expect(screen.getByRole('menuitem', { name: /^Paste branch reference$/ })).toBeDisabled()
    expect(screen.getByRole('menuitem', { name: 'Copy branch reference' })).toBeEnabled()
  })

  it('asks about the text in a side chat, or says why nobody can', () => {
    const start = vi.fn(() => true)
    const [reason, setReason] = createSignal<string>()
    render(() => (
      <ContextSelectionComposer.Provider value={() => undefined}>
        <div role="menu">
          <ContextSelectionActions
            subject="goal"
            testIdPrefix="goal"
            text={() => 'Every test passes'}
            sideChat={{ agentTitle: () => 'Planner', disabledReason: reason, start }}
          />
        </div>
      </ContextSelectionComposer.Provider>
    ))
    const item = screen.getByRole('menuitem', { name: 'Ask in Side Chat…' })
    // The reference actions need a composer, and a side chat does not.
    expect(screen.getByTestId('goal-paste')).toBeDisabled()
    expect(screen.getAllByRole('menuitem').at(-1)).toBe(item)
    fireEvent.click(item)
    expect(start).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ excerpt: 'Every test passes', element: expect.any(Element) }))
    setReason('No agent on this Worker can answer side chats.')
    expect(item).toBeDisabled()
    expect(reasonOf(item)).toBe('No agent on this Worker can answer side chats.')
  })

  it('leaves the subject of the menu visible, and not the menu that closes', () => {
    const start = vi.fn((_selection: SideChatSelection) => true)
    render(() => (
      <ContextSelectionComposer.Provider value={() => undefined}>
        <div data-side-chat-subject="" data-testid="card">
          <ContextSelectionActions
            subject="goal"
            testIdPrefix="goal"
            text={() => 'Every test passes'}
            sideChat={{ agentTitle: () => 'Planner', disabledReason: () => undefined, start }}
          />
        </div>
      </ContextSelectionComposer.Provider>
    ))
    vi.spyOn(screen.getByTestId('card'), 'getBoundingClientRect').mockReturnValue(new DOMRect(900, 300, 300, 120))
    fireEvent.click(screen.getByTestId('goal-side-chat'))
    expect(start.mock.calls[0]![0].rect).toMatchObject({ left: 900, top: 300, width: 300, height: 120 })
  })
})
