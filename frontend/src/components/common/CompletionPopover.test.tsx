import type { CompletionItem, CompletionSourceResult } from '~/lib/completion/types'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentCommandSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { createCompletionController } from '~/lib/completion/controller'
import { deferred } from '~/test-support/async'
import { hoverForTooltip, stubRect } from '~/test-support/clipStub'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { CompletionPopover } from './CompletionPopover'

describe('CompletionPopover', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('separates fixed controls from results and enlarges glyph previews', () => {
    const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'CompletionPopover.css.ts'), 'utf8')
    expect(extractStyleCallBlock(source, 'categoryBar')).toContain('borderBottom: \'1px solid var(--border)\'')
    expect(extractStyleCallBlock(source, 'footer')).toContain('borderTop: \'1px solid var(--border)\'')
    const glyph = extractStyleCallBlock(source, 'leadingGlyph')
    expect(glyph).toContain('fontSize: \'19px\'')
    expect(glyph).toContain('width: \'24px\'')
    expect(glyph).toContain('height: \'24px\'')
  })

  it('groups adjacent mentions without changing their option IDs, order or selection', () => {
    const kinds = ['file', 'dir', 'agent', 'workspace', 'skill', 'memory', 'branch', 'file'] as const
    const items: CompletionItem[] = kinds.map((kind, i) => ({
      id: String(i),
      label: `${kind}${i}`,
      trigger: 'mention',
      iconKind: kind,
      insertText: kind,
    }))
    const ctrl = createCompletionController({ getTarget: () => ({}), resolve: () => ({ items }) })
    render(() => <CompletionPopover controller={ctrl} listboxId="grouped" anchorRect={() => null} onAccept={vi.fn()} />)
    const match = { trigger: 'mention', prefix: '@', query: '', from: 0, to: 1 } as const
    ctrl.updateMatch(match)
    const headers = () => screen.queryAllByTestId('completion-section').map(node => node.textContent)
    expect(headers()).toEqual(['Files', 'Tabs & Agents', 'Workspaces', 'Skills', 'Memory', 'Branches', 'Files'])
    expect(screen.getAllByRole('option').map(row => row.id)).toEqual(items.map(item => `grouped-opt-${item.id}`))
    ctrl.moveSelection(2)
    expect(screen.getByRole('option', { selected: true })).toHaveTextContent('agent2')
    expect(screen.getByTestId('completion-footer')).toHaveTextContent('Categories')
    ctrl.setMentionCategory('files')
    expect(headers()).toEqual([])
    ctrl.setMentionCategory('all')
    ctrl.updateMatch({ ...match, scope: 'file' })
    expect(headers()).toEqual([])
    expect(screen.getByTestId('completion-footer')).not.toHaveTextContent('Categories')
  })

  it('highlights fuzzy runs inside labels and shows the insertion keys for each trigger', () => {
    const ctrl = createCompletionController({
      getTarget: () => ({}),
      resolve: ({ match }) => ({
        items: [{
          id: 'one',
          trigger: match.trigger,
          label: match.trigger === 'emoji' ? ':wave:' : match.trigger === 'skill' ? '/release' : '&RightArrow;',
          matchIndices: match.trigger === 'emoji' ? [0, 2, 3] : undefined,
          argumentHint: match.trigger === 'skill' ? '[version]' : undefined,
          insertText: '',
        }],
      }),
    })
    render(() => <CompletionPopover controller={ctrl} listboxId="highlight" anchorRect={() => null} onAccept={vi.fn()} />)
    const matches = () => Array.from(screen.getByRole('option').querySelectorAll('strong'), part => part.textContent)
    const keys = () => Array.from(screen.getByTestId('completion-footer').querySelectorAll('kbd'), key => key.textContent)
    ctrl.updateMatch({ trigger: 'emoji', query: 'wve', prefix: ':', from: 0, to: 4 })
    expect(matches()).toEqual(['w', 've'])
    expect(screen.getByRole('option')).toHaveAccessibleName(':wave:')
    expect(keys()).toEqual(['↑↓', 'Tab', 'Esc'])
    ctrl.updateMatch({ trigger: 'character', query: 'arrow', prefix: '&', from: 0, to: 6 })
    expect(matches()).toEqual(['Arrow'])
    expect(keys()).toEqual(['↑↓', 'Tab', 'Esc'])
    ctrl.updateMatch({ trigger: 'skill', query: 'rel', prefix: '/', from: 0, to: 4 })
    expect(matches()).toEqual(['rel'])
    expect(screen.getByRole('option')).toHaveAccessibleName('/release [version]')
    expect(screen.getByRole('option')).toHaveTextContent('[version]')
    expect(keys()).toEqual(['↑↓', 'Tab', '↵', 'Esc'])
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

    const footer = screen.getByTestId('completion-footer')
    expect(Array.from(footer.querySelectorAll('kbd'), key => key.textContent)).toEqual(['↑↓', 'Tab', '↵', 'Esc', expect.stringMatching(/^(Alt\+|⌥)←→$/)])
    expect(footer).toHaveTextContent(/Navigate.*Insert.*Dismiss/)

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
    expect(screen.getByTestId('completion-footer')).toHaveTextContent('Navigate')
    expect(screen.getByTestId('completion-footer')).not.toHaveTextContent('Enter')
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

  it('flips above a draft when the results no longer fit below it', () => {
    const ctrl = createCompletionController({
      getTarget: () => ({}),
      resolve: () => ({ items: [{ id: 'review', label: '/review', trigger: 'skill', insertText: '/review ' }] }),
    })
    const bottom = window.innerHeight - 120
    render(() => (
      <CompletionPopover
        controller={ctrl}
        listboxId="draft-skills"
        placement="below"
        anchorRect={() => ({ top: bottom - 90, bottom, left: 20, right: 80 })}
        onAccept={vi.fn()}
      />
    ))
    const popover = screen.getByTestId('completion-popover')
    stubRect(popover, { height: 64 })
    ctrl.updateMatch({ trigger: 'skill', prefix: '/', query: 're', from: 0, to: 3 })
    expect(popover.style.top).toBe(`${bottom + 6}px`)
    expect(screen.getByTestId('completion-footer')).toHaveTextContent('Dismiss')
    stubRect(popover, { height: 180 })
    ctrl.updateMatch({ trigger: 'skill', prefix: '/', query: 'r', from: 0, to: 2 })
    expect(popover.style.top).toBe(`${bottom - 90 - 180 - 6}px`)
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
    expect(screen.queryByText('Insert')).not.toBeInTheDocument()

    // Resolve pending request, then trigger offline status note.
    pendingMention.resolve({ items: [] })
    await Promise.resolve()

    ctrl.updateMatch({ trigger: 'mention', prefix: '@', query: 'rel', from: 0, to: 4 })
    expect(screen.getByTestId('completion-footer').textContent).toContain('dev-box is offline')
  })
})
