import type { MarkdownLocalLinkContextValue } from '~/components/chat/markdownLocalLinks'
import type { MarkdownRenderOutput } from '~/lib/markdownProcessor'
import type { RenderedMarkdown } from '~/lib/markdownSegments'
import { fireEvent } from '@solidjs/testing-library'
import { expect, vi } from 'vitest'

/**
 * Build a `MarkdownLocalLinkContextValue` with sensible workspace defaults while
 * preserving any getters defined on `overrides`.
 */
export function makeLocalLinkContext(
  overrides: Partial<MarkdownLocalLinkContextValue> = {},
): MarkdownLocalLinkContextValue {
  const ctx: MarkdownLocalLinkContextValue = {
    workerId: 'w-1',
    baseDir: '/repo/docs',
    workingDir: '/repo',
    homeDir: '/home/alice',
    flavor: 'posix',
    onActivate: vi.fn(),
  }
  return Object.defineProperties(ctx, Object.getOwnPropertyDescriptors(overrides))
}

/**
 * Assert that a rendered Markdown document (or `MarkdownRenderOutput`) took the
 * flat `{ kind: 'html', html }` path and return its HTML string.
 */
export function expectHtmlDoc(input: RenderedMarkdown | MarkdownRenderOutput | undefined): string {
  const doc = input !== undefined && 'document' in input
    ? input.document
    : input
  expect(doc?.kind).toBe('html')
  return doc?.kind === 'html'
    ? doc.html
    : ''
}

/**
 * Switch the first Mermaid card of `container` to its source, and report for each card
 * whether it still shows its diagram. Two cards with isolated UI state give `[false, true]`.
 */
export function diagramsAfterFirstShowsSource(container: HTMLElement): boolean[] {
  const cards = Array.from(container.querySelectorAll('[data-mermaid-card]'))
  const source = Array.from(cards[0]?.querySelectorAll<HTMLElement>('[role="radio"]') ?? [])
    .find(el => el.textContent === 'Source')
  if (source === undefined)
    throw new Error('The container holds no Mermaid card with a Source button.')
  fireEvent.click(source)
  return cards.map(card => card.querySelector('[data-mermaid-block] svg') !== null)
}
