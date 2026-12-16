import { render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { LOCAL_LINK_ATTRIBUTE } from '~/lib/localLinks'
import { _resetMarkdownCache } from '~/lib/renderMarkdown'
import { hoverForTooltip, stubClipped, stubFitting, unhoverTooltip } from '~/test-support/clipStub'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { ClippedMarkdownPreview } from './ClippedMarkdownPreview'
import { MarkdownLocalLinkProvider } from './markdownLocalLinks'

describe('ClippedMarkdownPreview', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    HTMLElement.prototype.showPopover = vi.fn()
    _resetMarkdownCache()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('renders inline Markdown on line 1, suppresses tooltip when fitting, and opens Markdown tooltip when clipped', async () => {
    const view = render(() => (
      <ClippedMarkdownPreview
        text="Check **auth**, *retry*, ~~old~~, and `tokens`"
        truncate
        fallback="Empty"
        testId="preview-label"
      />
    ))
    const label = view.getByTestId('preview-label')
    expect(label.textContent).toBe('Check auth, retry, old, and tokens')
    expect(label.querySelector('strong')?.textContent).toBe('auth')
    expect(label.querySelector('em')?.textContent).toBe('retry')
    expect(label.querySelector('del')?.textContent).toBe('old')
    expect(label.querySelector('code')?.textContent).toBe('tokens')
    expect(label.querySelector('a, p, div')).toBeNull()

    stubFitting(label)
    expect(hoverForTooltip(label)).toBeNull()
    unhoverTooltip(label)

    stubClipped(label)
    const tooltip = hoverForTooltip(label)
    expect(tooltip).not.toBeNull()
    await settleWorkerReplies()
    expect(tooltip?.querySelector('strong')?.textContent).toBe('auth')
    expect(tooltip?.querySelector('code')?.textContent).toBe('tokens')
    view.unmount()
  })

  it('shows only the first line inline and opens a multi-line Markdown tooltip even when line 1 fits', async () => {
    const view = render(() => (
      <ClippedMarkdownPreview
        text={'First line\n\nSecond **paragraph**\n\n- Third bullet'}
        fallback="Empty"
        testId="preview-label"
      />
    ))
    const label = view.getByTestId('preview-label')
    expect(label.textContent).toBe('First line')

    stubFitting(label)
    const tooltip = hoverForTooltip(label)
    expect(tooltip).not.toBeNull()
    await settleWorkerReplies()
    expect(tooltip?.textContent).toContain('First line')
    expect(tooltip?.querySelector('strong')?.textContent).toBe('paragraph')
    expect(tooltip?.querySelector('li')?.textContent).toBe('Third bullet')
    view.unmount()
  })

  it('truncates long raw Markdown safely via truncatePreview when truncate is enabled', async () => {
    const longBold = `**${'a'.repeat(250)}**`
    const view = render(() => (
      <ClippedMarkdownPreview
        text={longBold}
        truncate
        fallback="Empty"
        testId="preview-label"
      />
    ))
    const label = view.getByTestId('preview-label')
    stubClipped(label)
    const tooltip = hoverForTooltip(label)
    expect(tooltip).not.toBeNull()
    await settleWorkerReplies()
    const strong = tooltip?.querySelector('strong')
    expect(strong?.textContent).toBe(`${'a'.repeat(198)}…`)
    view.unmount()
  })

  it('renders fallback text with a clipped plain-text tooltip when text is absent, blank, or rule-only', () => {
    for (const text of [undefined, '   \n  ', '---']) {
      const view = render(() => (
        <ClippedMarkdownPreview text={text} truncate fallback="(attachments only)" testId="preview-label" />
      ))
      const label = view.getByTestId('preview-label')
      expect(label.textContent).toBe('(attachments only)')

      stubFitting(label)
      expect(hoverForTooltip(label)).toBeNull()
      unhoverTooltip(label)

      stubClipped(label)
      const tooltip = hoverForTooltip(label)
      expect(tooltip?.textContent).toBe('(attachments only)')
      unhoverTooltip(label)
      view.unmount()
    }
  })

  it('renders tooltip Markdown non-interactively and isolated from outer local-link providers', async () => {
    const view = render(() => (
      <MarkdownLocalLinkProvider
        value={{
          workerId: 'w-1',
          baseDir: '/repo',
          workingDir: '/repo',
          homeDir: '/home/dev',
          flavor: 'posix',
          onActivate: vi.fn(),
        }}
      >
        <ClippedMarkdownPreview
          text={'Inspect [app.ts](./app.ts)\n\nSecond line'}
          fallback="Empty"
          testId="preview-label"
        />
      </MarkdownLocalLinkProvider>
    ))
    const label = view.getByTestId('preview-label')
    expect(label.textContent).toBe('Inspect app.ts')
    expect(label.querySelector('a')).toBeNull()
    stubFitting(label)
    const tooltip = hoverForTooltip(label)
    expect(tooltip).not.toBeNull()
    await settleWorkerReplies()
    const localLink = tooltip?.querySelector<HTMLElement>(`[${LOCAL_LINK_ATTRIBUTE}="./app.ts"]`)
    expect(localLink).not.toBeNull()
    expect(localLink?.hasAttribute('role')).toBe(false)
    expect(localLink?.hasAttribute('tabindex')).toBe(false)
    view.unmount()
  })

  it('ignores surrounding blank lines on a single-line message and tracks reactive text transitions', async () => {
    const [text, setText] = createSignal<string | undefined>(undefined)
    const view = render(() => (
      <ClippedMarkdownPreview
        text={text()}
        truncate
        fallback="Waiting"
        testId="preview-label"
      />
    ))
    const label = view.getByTestId('preview-label')
    stubFitting(label)
    expect(label.textContent).toBe('Waiting')
    expect(hoverForTooltip(label)).toBeNull()
    unhoverTooltip(label)

    // Single-line message with surrounding spaces and trailing newline must NOT count as multi-line.
    setText('  Only one line  \n\n')
    expect(label.textContent).toBe('Only one line')
    expect(hoverForTooltip(label)).toBeNull()
    unhoverTooltip(label)

    // Updating reactively to a multi-line message reveals the Markdown tooltip on hover.
    setText('Updated line\n\nSecond **detail**')
    expect(label.textContent).toBe('Updated line')
    const tooltip = hoverForTooltip(label)
    expect(tooltip).not.toBeNull()
    await settleWorkerReplies()
    expect(tooltip?.querySelector('strong')?.textContent).toBe('detail')
    unhoverTooltip(label)
    view.unmount()
  })
})
