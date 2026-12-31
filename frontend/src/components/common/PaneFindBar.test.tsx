// @vitest-environment jsdom
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { PaneFindBar } from './PaneFindBar'

describe('PaneFindBar', () => {
  it('handles input, toggles, navigation keys, Escape, and extra actions', async () => {
    const [query, setQuery] = createSignal('needle')
    const [caseSensitive, setCaseSensitive] = createSignal(false)
    const [wholeWord, setWholeWord] = createSignal(false)
    const [regexMode, setRegexMode] = createSignal(false)
    const [focusNonce, setFocusNonce] = createSignal(1)
    const onPrevious = vi.fn()
    const onNext = vi.fn()
    const onClose = vi.fn()
    const onExtra = vi.fn()
    const parentKeyDown = vi.fn()

    const { getByTestId } = render(() => (
      <div onKeyDown={parentKeyDown}>
        <PaneFindBar
          testIdPrefix="pane-find"
          ariaLabel="Find in pane"
          placeholder="Find in pane…"
          query={query()}
          onQueryChange={setQuery}
          countLabel="1 / 3"
          caseSensitive={caseSensitive()}
          onToggleCaseSensitive={() => setCaseSensitive(v => !v)}
          wholeWord={wholeWord()}
          onToggleWholeWord={() => setWholeWord(v => !v)}
          regexMode={regexMode()}
          onToggleRegexMode={() => setRegexMode(v => !v)}
          hasMatches
          onPrevious={onPrevious}
          onNext={onNext}
          onClose={onClose}
          focusNonce={focusNonce()}
          extraAction={<button type="button" data-testid="pane-find-extra" onClick={onExtra}>Extra</button>}
        />
      </div>
    ))

    const input = getByTestId('pane-find-input') as HTMLInputElement
    await waitFor(() => {
      expect(document.activeElement).toBe(input)
    })

    // Enter -> next, Shift+Enter -> previous
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onNext).toHaveBeenCalledTimes(1)
    fireEvent.keyDown(input, { key: 'Enter', shiftKey: true })
    expect(onPrevious).toHaveBeenCalledTimes(1)

    // Toggle buttons reflect aria-pressed
    fireEvent.click(getByTestId('pane-find-case'))
    fireEvent.click(getByTestId('pane-find-word'))
    fireEvent.click(getByTestId('pane-find-regex'))
    expect(getByTestId('pane-find-case').getAttribute('aria-pressed')).toBe('true')
    expect(getByTestId('pane-find-word').getAttribute('aria-pressed')).toBe('true')
    expect(getByTestId('pane-find-regex').getAttribute('aria-pressed')).toBe('true')

    // Extra action renders and fires
    fireEvent.click(getByTestId('pane-find-extra'))
    expect(onExtra).toHaveBeenCalledTimes(1)

    // Escape closes and stops propagation
    parentKeyDown.mockClear()
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(parentKeyDown).not.toHaveBeenCalled()

    // Incrementing focusNonce re-focuses input
    input.blur()
    setFocusNonce(2)
    await waitFor(() => {
      expect(document.activeElement).toBe(input)
    })
  })

  it('suppresses Enter and Escape during IME composition and disables nav buttons without matches', () => {
    const onQueryChange = vi.fn()
    const onComposingChange = vi.fn()
    const onPrevious = vi.fn()
    const onNext = vi.fn()
    const onClose = vi.fn()

    const { getByTestId } = render(() => (
      <PaneFindBar
        testIdPrefix="ime-find"
        ariaLabel="Find"
        placeholder="Find…"
        query=""
        onQueryChange={onQueryChange}
        onComposingChange={onComposingChange}
        countLabel="No matches"
        caseSensitive={false}
        onToggleCaseSensitive={() => {}}
        wholeWord={false}
        onToggleWholeWord={() => {}}
        regexMode={false}
        onToggleRegexMode={() => {}}
        hasMatches={false}
        onPrevious={onPrevious}
        onNext={onNext}
        onClose={onClose}
      />
    ))

    expect((getByTestId('ime-find-prev') as HTMLButtonElement).disabled).toBe(true)
    expect((getByTestId('ime-find-next') as HTMLButtonElement).disabled).toBe(true)

    const input = getByTestId('ime-find-input')
    fireEvent.compositionStart(input)
    expect(onComposingChange).toHaveBeenLastCalledWith(true)

    fireEvent.keyDown(input, { key: 'Enter' })
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(onNext).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()

    fireEvent.compositionEnd(input, { target: { value: '검색' } })
    expect(onComposingChange).toHaveBeenLastCalledWith(false)
    expect(onQueryChange).toHaveBeenLastCalledWith('검색')

    // After composition ends, Escape works normally and Enter with hasMatches=false does not fire onNext.
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onNext).not.toHaveBeenCalled()
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('enforces dark-surface foreground, muted leading icon, and single focus ring CSS contracts', () => {
    const dir = dirname(fileURLToPath(import.meta.url))
    const paneCss = readFileSync(join(dir, 'PaneFindBar.css.ts'), 'utf8')
    const searchCss = readFileSync(join(dir, '..', 'search', 'SearchExperience.css.ts'), 'utf8')
    const globalCss = readFileSync(join(dir, '..', '..', 'styles', 'global.css.ts'), 'utf8')

    // PaneFindBar: explicit foreground color, muted leading icon, focus-within container, borderless inner input.
    expect(paneCss).toMatch(/export const findBar = style\(\{[\s\S]*?color:\s*'var\(--foreground\)'[\s\S]*?'&:focus-within':/)
    expect(paneCss).toMatch(/export const leadingIcon = style\(\{[\s\S]*?color:\s*'var\(--muted-foreground\)'/)
    expect(paneCss).toMatch(/export const input = style\(\{[\s\S]*?border:\s*'none'[\s\S]*?boxShadow:\s*'none'[\s\S]*?'&:focus, &:focus-visible':[\s\S]*?boxShadow:\s*'none'/)

    // SearchExperience: left-aligned unclipped non-shrinking resultRow overriding Oat button defaults + borderless inner input.
    expect(searchCss).toMatch(/export const resultRow = style\(\{[\s\S]*?alignItems:\s*'stretch'[\s\S]*?justifyContent:\s*'flex-start'[\s\S]*?flexShrink:\s*0[\s\S]*?whiteSpace:\s*'normal'[\s\S]*?textAlign:\s*'left'/)
    expect(searchCss).toMatch(/export const searchInput = style\(\{[\s\S]*?border:\s*'none'[\s\S]*?boxShadow:\s*'none'[\s\S]*?'&:focus, &:focus-visible':[\s\S]*?boxShadow:\s*'none'/)

    // Active CSS Custom Highlight uses primary / primary-foreground contrast.
    expect(globalCss).toMatch(/globalStyle\('::highlight\(leapmux-search-active\)'[\s\S]*?backgroundColor:\s*'var\(--primary\)'[\s\S]*?color:\s*'var\(--primary-foreground\)'/)
  })
})
