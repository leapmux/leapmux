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
 * Assert that `container` holds two sibling Mermaid cards whose Diagram/Source
 * UI state keys are isolated: switching card 0 to Source leaves card 1 on Diagram.
 */
export function assertIsolatedMermaidCards(container: HTMLElement): void {
  const cards = container.querySelectorAll('[data-mermaid-card]')
  expect(cards).toHaveLength(2)
  const firstSource = Array.from(cards[0]!.querySelectorAll('[role="radio"]'))
    .find(el => el.textContent === 'Source') as HTMLElement | undefined
  expect(firstSource).toBeDefined()
  fireEvent.click(firstSource!)

  expect(cards[0]!.querySelector('[data-mermaid-block] svg')).toBeNull()
  expect(cards[1]!.querySelector('[data-mermaid-block] svg')).not.toBeNull()
}
