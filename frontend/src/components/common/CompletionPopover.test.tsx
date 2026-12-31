import type { CompletionSourceResult } from '~/lib/completion/types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentCommandSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { createCompletionController } from '~/lib/completion/controller'
import { deferred } from '~/test-support/async'
import { hoverForTooltip } from '~/test-support/clipStub'
import { CompletionPopover } from './CompletionPopover'

describe('CompletionPopover', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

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

  it('clears inline left style on <= 640px viewports so CSS docked-sheet rules control horizontal placement', async () => {
    const origWidth = window.innerWidth
    const origVv = window.visualViewport
    try {
      Object.defineProperty(window, 'innerWidth', { value: 390, configurable: true, writable: true })
      Object.defineProperty(window, 'visualViewport', { value: undefined, configurable: true })

      const ctrl = createRoot(() => createCompletionController({
        getTarget: () => ({}),
        resolve: () => ({
          items: [{ id: 'emoji:wave', trigger: 'emoji', label: ':wave:', glyph: '👋', insertText: '👋' }],
        }),
      }))

      render(() => (
        <CompletionPopover
          controller={ctrl}
          listboxId="narrow-listbox"
          anchorRect={() => ({ top: 400, bottom: 420, left: 120, right: 160 })}
          onAccept={vi.fn()}
        />
      ))

      ctrl.updateMatch({ trigger: 'emoji', prefix: ':', query: 'wa', from: 0, to: 3 })
      const popover = screen.getByTestId('completion-popover')
      expect(popover.style.left).toBe('')
      expect(popover.style.top).not.toBe('')

      // On desktop viewports (> 640px), inline left aligns with the anchor rect.
      Object.defineProperty(window, 'innerWidth', { value: 1024, configurable: true, writable: true })
      window.dispatchEvent(new Event('resize'))
      await vi.waitFor(() => expect(popover.style.left).toBe('120px'))
    }
    finally {
      Object.defineProperty(window, 'innerWidth', { value: origWidth, configurable: true, writable: true })
      Object.defineProperty(window, 'visualViewport', { value: origVv, configurable: true })
    }
  })

  it('shows the resolved skill path on hover', () => {
    vi.useFakeTimers()
    try {
      const ctrl = createRoot(() => createCompletionController({
        getTarget: () => ({}),
        resolve: () => ({ items: [{ id: 'skill', label: '/run', trigger: 'skill', insertText: '/run ', command: create(AgentCommandSchema, { sourcePath: '/other/SKILL.md' }) }] }),
      }))
      render(() => <CompletionPopover controller={ctrl} listboxId="skills" anchorRect={() => null} onAccept={vi.fn()} />)
      ctrl.updateMatch({ trigger: 'skill', prefix: '/', query: '', from: 0, to: 1 })
      expect(hoverForTooltip(screen.getByRole('option'))?.textContent).toContain('/other/SKILL.md')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('renders loading ("Indexing files…") and offline footer status variants', async () => {
    const pendingMention = deferred<CompletionSourceResult>()
    let call = 0
    const ctrl = createRoot(() => createCompletionController({
      getTarget: () => ({}),
      resolve: () => {
        call++
        if (call === 1)
          return pendingMention.promise
        return {
          items: [{ id: 'mem:1', trigger: 'mention', label: 'Release Rules', badge: 'memory', iconKind: 'memory', insertText: '[Release Rules](leapmux:memory/1) ' }],
          statusNote: 'dev-box is offline',
        }
      },
    }))

    render(() => (
      <CompletionPopover
        controller={ctrl}
        listboxId="status-listbox"
        anchorRect={() => ({ top: 100, bottom: 120, left: 40, right: 80 })}
        onAccept={vi.fn()}
      />
    ))

    // Loading state for mention trigger shows "Indexing files…".
    ctrl.updateMatch({ trigger: 'mention', prefix: '@', query: 'src', from: 0, to: 4 })
    expect(screen.getByTestId('completion-footer').textContent).toContain('Indexing files…')

    // Resolve pending request, then trigger offline status note.
    pendingMention.resolve({ items: [] })
    await Promise.resolve()

    ctrl.updateMatch({ trigger: 'mention', prefix: '@', query: 'rel', from: 0, to: 4 })
    expect(screen.getByTestId('completion-footer').textContent).toContain('dev-box is offline')
  })
})
