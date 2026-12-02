import type { ToolResultRenderContext } from '../renderContext'
import { render } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { UNTRUSTED_LINK_ATTRIBUTE } from '~/lib/untrustedLinkAttribute'
import { clippedText } from '~/styles/shared.css'
import { hoverForTooltip, stubClipped, stubFitting } from '~/test-support/clipStub'
import { classSelector } from '~/test-support/composedClass'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { markdownContent } from '../markdownEditor/markdownContent.css'
import { toolMetaRow } from '../toolStyles.css'
import { WebSearchQueries, WebSearchResultsBody } from './webSearchResults'

const LONG_TITLE = 'How to configure a reverse proxy for a self-hosted service without breaking websockets'

function renderResults(title = LONG_TITLE) {
  return render(() => (
    <WebSearchResultsBody
      source={{
        links: [
          { title, url: 'https://example.com/a/deep/path' },
        ],
        summary: '',
      }}
    />
  ))
}

describe('WebSearchResultsBody', () => {
  // The link row and the Agent card's meta row are one primitive, and this file
  // held a byte-identical copy of it. Pinning the shared class here is what stops
  // the next renderer from forking a third.
  it('puts each link on the shared tool meta row', () => {
    const { container } = renderResults()
    expect(container.querySelector(classSelector(toolMetaRow))).toBeTruthy()
  })

  // A search-result title and its address are two different strangers' words,
  // so the click has to reach the same prompt a terminal hyperlink takes.
  // `src/test-support/untrustedAnchorsAreMarked.test.ts` guards the whole set
  // from the source; this pins what actually reaches the DOM.
  it('marks the link untrusted', () => {
    const { container } = renderResults()
    expect(container.querySelector(`a[${UNTRUSTED_LINK_ATTRIBUTE}]`)).toBeTruthy()
  })

  it('renders the link title and its domain', () => {
    const { container } = renderResults()
    expect(container.textContent).toContain(LONG_TITLE)
    expect(container.textContent).toContain('example.com')
  })

  it('renders non-http, mixed-case, malformed, and relative urls as plain text while keeping http and https anchors', () => {
    const { container } = render(() => (
      <WebSearchResultsBody
        source={{
          links: [
            { title: 'Script Link', url: 'javascript:alert(1)' },
            { title: 'Data Link', url: 'data:text/html,hi' },
            { title: 'File Link', url: 'file:///etc/passwd' },
            { title: 'Relative Route', url: '/settings' },
            { title: 'Mixed Case', url: 'HttPs://example.com/mixed' },
            { title: 'Malformed Scheme', url: 'https://' },
            { title: 'Plain HTTP', url: 'http://example.com/plain' },
          ],
          summary: '',
        }}
        context={{
          getMessageUiState: () => true,
        }}
      />
    ))
    const anchors = Array.from(container.querySelectorAll('a'))
    expect(anchors.map(anchor => ({
      text: anchor.textContent,
      href: anchor.getAttribute('href'),
    }))).toEqual([
      { text: 'Plain HTTP', href: 'http://example.com/plain' },
    ])
    expect(container.textContent).toContain('Script Link')
    expect(container.textContent).toContain('Data Link')
    expect(container.textContent).toContain('File Link')
    expect(container.textContent).toContain('Relative Route')
    expect(container.textContent).toContain('Mixed Case')
    expect(container.textContent).toContain('Malformed Scheme')
  })

  it('keeps the markdownContent class on the expanded summary container', async () => {
    const { container } = render(() => (
      <WebSearchResultsBody
        source={{
          links: [],
          summary: '```rust\nlet x = 1;\n```',
        }}
        context={{
          getMessageUiState: () => true,
        }}
      />
    ))
    await settleWorkerReplies()
    expect(container.querySelector(classSelector(markdownContent))).toBeTruthy()
  })

  /**
   * A search-result title runs far past this panel, so the ellipsis is
   * guaranteed and the tooltip is the only route to the rest.
   *
   * The clip stays on the SPAN, not on the <a> it holds: an inline
   * non-replaced box ignores `overflow`, so moving it would lose the ellipsis.
   * That is also why this site keeps a hand-built `Tooltip` instead of
   * `ClippedText`, which renders a plain string and cannot hold the link.
   */
  describe('title clipping', () => {
    beforeEach(() => {
      vi.useFakeTimers()
    })

    afterEach(() => {
      vi.useRealTimers()
      vi.restoreAllMocks()
    })

    function labelOf(container: HTMLElement): HTMLElement {
      return container.querySelector<HTMLElement>(classSelector(clippedText))!
    }

    it('keeps the clip on the span that holds the link', () => {
      const { container } = renderResults()
      const label = labelOf(container)
      expect(label.tagName).toBe('SPAN')
      expect(label.querySelector('a')).toBeTruthy()
      expect(label.querySelector('a')!.className).not.toMatch(/clippedText/)
    })

    it('gives the full title on hover once it is clipped', () => {
      const { container } = renderResults()
      const label = labelOf(container)
      stubClipped(label)
      expect(hoverForTooltip(label)?.textContent).toBe(LONG_TITLE)
    })

    it('shows no tooltip while the title fits', () => {
      const { container } = renderResults('Short')
      const label = labelOf(container)
      stubFitting(label)
      expect(hoverForTooltip(label)).toBeNull()
    })
  })
})

// One search runs several queries and the row's TITLE states the first, so the row that
// draws the request lists the rest. It reads them from the REQUEST, which is the one
// place a query lives: the result carries none.
describe('WebSearchQueries', () => {
  const EXPANDED: ToolResultRenderContext = {
    getMessageUiState: () => true,
  }

  function renderQueries(request: { query: string, queries?: string[] }, context?: ToolResultRenderContext) {
    return render(() => (
      <WebSearchQueries
        request={request}
        {...(context !== undefined
          ? { context }
          : {})}
      />
    ))
  }

  it('lists every query after the first', () => {
    const { container } = renderQueries({
      query: 'first query',
      queries: ['first query', 'second query'],
    }, EXPANDED)
    expect(container.textContent).toContain('second query')
    expect(container.textContent).not.toContain('first query')
  })

  it('lists none for a search that ran one query', () => {
    const { container } = renderQueries({
      query: 'only query',
      queries: ['only query'],
    }, EXPANDED)
    expect(container.textContent).toBe('')
  })

  it('lists none for a search that states no query list', () => {
    const { container } = renderQueries({ query: 'only query' }, EXPANDED)
    expect(container.innerHTML).toBe('')
  })

  it('lists none while the row stays collapsed', () => {
    const { container } = renderQueries({
      query: 'first query',
      queries: ['first query', 'second query'],
    })
    expect(container.textContent).not.toContain('second query')
  })
})
