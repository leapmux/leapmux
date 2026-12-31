import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { createCompletionController } from '~/lib/completion/controller'
import { CompletionPopover } from './CompletionPopover'

describe('CompletionPopover', () => {
  it('mounts as a DOM descendant (no Portal), preserves focus on mousedown, enforces 2px pointermove threshold, and renders category pills + skin-tone picker', () => {
    const onAccept = vi.fn()
    const ctrl = createRoot(() => createCompletionController({
      getTarget: () => ({}),
      resolve: ({ match }) => {
        if (match.trigger === 'emoji') {
          return {
            items: [
              { id: 'emoji:wave', trigger: 'emoji', label: ':wave:', glyph: '👋', insertText: '👋' },
              { id: 'emoji:laugh', trigger: 'emoji', label: ':laugh:', glyph: '😆', insertText: '😆' },
            ],
          }
        }
        return {
          items: [
            { id: 'file:a', trigger: 'mention', label: 'src/a.ts', badge: 'file', iconKind: 'file', insertText: '[src/a.ts](leapmux:file/src/a.ts) ' },
            { id: 'tab:b', trigger: 'mention', label: 'Auth Agent', badge: 'agent', iconKind: 'agent', insertText: '[Auth Agent](leapmux:agent/b) ' },
          ],
          statusNote: 'More skills may appear after launch',
        }
      },
    }))

    render(() => (
      <div data-testid="host-container">
        <CompletionPopover
          controller={ctrl}
          listboxId="test-listbox"
          anchorRect={() => ({ top: 100, bottom: 120, left: 40, right: 80 })}
          onAccept={onAccept}
        />
      </div>
    ))

    ctrl.updateMatch({ trigger: 'mention', prefix: '@', query: '', from: 0, to: 1 })
    const host = screen.getByTestId('host-container')
    const popover = screen.getByTestId('completion-popover')
    expect(host.contains(popover)).toBe(true)
    expect(screen.getByTestId('completion-category-files')).toBeInTheDocument()
    expect(screen.getByTestId('completion-footer').textContent).toContain('More skills may appear after launch')

    // mousedown prevents default so editor focus is preserved.
    const options = screen.getAllByTestId('completion-option')
    const mdEvent = new MouseEvent('mousedown', { bubbles: true, cancelable: true })
    options[1]!.dispatchEvent(mdEvent)
    expect(mdEvent.defaultPrevented).toBe(true)

    // First pointermove establishes baseline; sub-2px jitter must NOT steal active highlight.
    fireEvent.pointerMove(options[1]!, { clientX: 50, clientY: 50 })
    fireEvent.pointerMove(options[1]!, { clientX: 51, clientY: 51 })
    expect(ctrl.activeIndex()).toBe(0)
    // >2px pointermove moves active highlight.
    fireEvent.pointerMove(options[1]!, { clientX: 60, clientY: 55 })
    expect(ctrl.activeIndex()).toBe(1)

    fireEvent.click(options[1]!)
    expect(onAccept).toHaveBeenCalledWith(expect.objectContaining({ id: 'tab:b' }))

    // Emoji trigger shows skin-tone footer pill.
    ctrl.updateMatch({ trigger: 'emoji', prefix: ':', query: 'la', from: 0, to: 3 })
    expect(screen.getByTestId('completion-skin-tone-3')).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('completion-skin-tone-3'))
    expect(ctrl.skinTone()).toBe(3)
  })
})
