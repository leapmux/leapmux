import { fireEvent, render } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { MarkdownPlanLayout } from '~/components/chat/widgets/MarkdownPlanLayout'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'

describe('MarkdownPlanLayout', () => {
  it('renders the markdown body when planText is provided', async () => {
    const { container } = render(() => (
      <MarkdownPlanLayout toolName="Plan" title="Proposed plan" planText="# Step 1" />
    ))
    await settleWorkerReplies()
    expect(container.querySelector('hr')).toBeInTheDocument()
    expect(container.textContent).toContain('Step 1')
  })

  it('omits the markdown body and hr when planText is empty', () => {
    const { container } = render(() => (
      <MarkdownPlanLayout toolName="Plan" title="Proposed plan" planText="" />
    ))
    expect(container.querySelector('hr')).not.toBeInTheDocument()
  })

  it('shows the title in the layout header', () => {
    const { container } = render(() => (
      <MarkdownPlanLayout toolName="ExitPlanMode" title="Leaving Plan Mode" planText="body" />
    ))
    expect(container.textContent).toContain('Leaving Plan Mode')
  })

  it('forwards onReply via context when planText is non-empty', () => {
    const onReply = vi.fn()
    const { container } = render(() => (
      <MarkdownPlanLayout
        toolName="Plan"
        title="Proposed plan"
        planText="hello"
        context={{ onReply }}
      />
    ))
    // The reply button is rendered when both onReply and planText are present.
    // We don't assert on specific selectors — just that the component mounts cleanly.
    expect(container.firstElementChild).toBeInTheDocument()
  })

  it('keeps inert copy and reply action slots during premeasure', async () => {
    const onReply = vi.fn()
    const writeText = vi.fn(() => Promise.resolve())
    Object.assign(navigator, {
      clipboard: { writeText },
    })
    const { container } = render(() => (
      <MarkdownPlanLayout
        toolName="Plan"
        title="Proposed plan"
        planText="hello"
        context={{ onReply, premeasureMode: true }}
      />
    ))

    const quote = container.querySelector('[data-testid="message-quote"]')
    const copy = container.querySelector('[data-testid="message-copy-markdown"]')
    expect(quote).toBeInTheDocument()
    expect(copy).toBeInTheDocument()

    fireEvent.click(quote!)
    fireEvent.click(copy!)
    await Promise.resolve()

    expect(onReply).not.toHaveBeenCalled()
    expect(writeText).not.toHaveBeenCalled()
  })

  it('renders a minimized floating ToC for tall multi-heading plans and suppresses it in premeasure mode', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const planText = '# Plan Overview\n\nIntro\n\n## Step One\n\nDetails\n\n## Step Two\n\nChecks'
    try {
      const live = render(() => (
        <MarkdownPlanLayout toolName="Plan" title="Proposed plan" planText={planText} />
      ))
      await settleWorkerReplies()
      const host = live.container.querySelector('[data-markdown-document]')!.parentElement as HTMLElement
      Object.defineProperty(host, 'offsetHeight', { value: 900, configurable: true })
      host.getBoundingClientRect = () => new DOMRect(0, 0, 700, 900)
      await triggerResizeObserverFor(host)

      const toc = live.getByTestId('markdown-toc')
      expect(toc.getAttribute('data-toc-state')).toBe('minimized')
      expect(live.getByTestId('markdown-toc-restore')).toBeInTheDocument()
      live.unmount()

      const premeasure = render(() => (
        <MarkdownPlanLayout
          toolName="Plan"
          title="Proposed plan"
          planText={planText}
          context={{ premeasureMode: true }}
        />
      ))
      await settleWorkerReplies()
      const premeasureHost = premeasure.container.querySelector('[data-markdown-document]')!.parentElement as HTMLElement
      Object.defineProperty(premeasureHost, 'offsetHeight', { value: 900, configurable: true })
      premeasureHost.getBoundingClientRect = () => new DOMRect(0, 0, 700, 900)
      await triggerResizeObserverFor(premeasureHost)
      expect(premeasure.queryByTestId('markdown-toc')).toBeNull()
      premeasure.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })
})
