import { fireEvent, render } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderPlainOrSource } from '~/lib/markdownProcessor'
import { MENTION_CHIP_ATTRIBUTE, MENTION_UNAVAILABLE_ATTRIBUTE } from '~/lib/mentions/mentionUri'
import { MarkdownHtmlBody } from './markdownHtmlSegment'
import {
  formatMentionTooltip,
  MENTION_CHIP_ICON_ATTRIBUTE,
  MentionActivationProvider,
} from './markdownMentionChips'

function renderHtml(md: string): string {
  const { document: doc } = renderPlainOrSource(md)
  if (doc.kind !== 'html')
    throw new Error('Expected html document')
  return doc.html
}

describe('markdownMentionChips', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('hydrates icons, marks unavailable chips without mutating visible text, and formats rename tooltips', () => {
    const html = renderHtml('Talk to [Old Name](leapmux:agent/ag_1,worker=wk_1) and [Closed Tab](leapmux:tab/tb_9).')
    const activate = vi.fn()

    const { container } = render(() => (
      <MentionActivationProvider
        value={{
          activate,
          resolveMetadata: (mention) => {
            if (mention.id === 'ag_1')
              return { title: 'New Name', workerName: 'dev-box', available: true }
            return { available: false, unavailableReason: 'Tab is closed' }
          },
        }}
      >
        <MarkdownHtmlBody html={() => html} />
      </MentionActivationProvider>
    ))

    const chips = container.querySelectorAll<HTMLElement>(`[${MENTION_CHIP_ATTRIBUTE}]`)
    expect(chips).toHaveLength(2)

    const agentChip = chips[0]!
    const closedChip = chips[1]!
    expect(agentChip.querySelector(`[${MENTION_CHIP_ICON_ATTRIBUTE}="agent"]`)).not.toBeNull()
    expect(closedChip.querySelector(`[${MENTION_CHIP_ICON_ATTRIBUTE}="tab"]`)).not.toBeNull()

    // Frozen inline label stays unchanged for premeasure height stability.
    expect(agentChip.textContent).toBe('Old Name')
    expect(agentChip.hasAttribute(MENTION_UNAVAILABLE_ATTRIBUTE)).toBe(false)
    expect(closedChip.hasAttribute(MENTION_UNAVAILABLE_ATTRIBUTE)).toBe(true)

    fireEvent.click(closedChip)
    expect(activate).not.toHaveBeenCalled()
    expect(closedChip).not.toHaveAttribute('role', 'button')

    // Tooltip reflects live renamed title + "Was ... when sent".
    const tooltip = formatMentionTooltip(
      { kind: 'agent', id: 'ag_1', params: { worker: 'wk_1' } },
      'Old Name',
      { title: 'New Name', workerName: 'dev-box', available: true },
    )
    expect(tooltip).toContain('New Name')
    expect(tooltip).toContain('Was "Old Name" when sent')
    expect(tooltip).toContain('dev-box')

    // Clicking non-skill chip invokes read-only activation.
    fireEvent.click(agentChip)
    expect(activate).toHaveBeenCalledTimes(1)
    expect(activate.mock.calls[0]![0].mention).toEqual({
      kind: 'agent',
      id: 'ag_1',
      params: { worker: 'wk_1' },
    })
  })

  it('opens a read-only info popover for leapmux:skill/ chips with Insert into Composer and never executes directly', () => {
    const html = renderHtml('Use [/review](leapmux:skill/review).')
    const activate = vi.fn()
    const insertSkill = vi.fn()

    const { container, getByTestId, getByRole } = render(() => (
      <MentionActivationProvider
        value={{
          activate,
          insertSkillIntoComposer: insertSkill,
          resolveMetadata: () => ({
            available: true,
            sourceLabel: 'Project',
            description: 'Review the active branch diff.',
            leadingText: '/review ',
          }),
        }}
      >
        <MarkdownHtmlBody html={() => html} />
      </MentionActivationProvider>
    ))

    const skillChip = container.querySelector<HTMLElement>(`[${MENTION_CHIP_ATTRIBUTE}="skill"]`)!
    expect(skillChip).not.toBeNull()

    fireEvent.click(skillChip)
    expect(activate).not.toHaveBeenCalled()
    expect(insertSkill).not.toHaveBeenCalled()

    const popover = getByTestId('skill-mention-info-popover')
    expect(popover.textContent).toContain('/review')
    expect(popover.textContent).toContain('Review the active branch diff.')

    fireEvent.click(getByRole('button', { name: 'Insert into Composer' }))
    expect(insertSkill).toHaveBeenCalledWith('review', '/review ')
  })
})
