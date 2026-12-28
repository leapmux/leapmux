import type { TabStatusView } from '~/lib/tabStatus'
import type { TerminalTab } from '~/stores/tab.types'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalProgress_State } from '~/generated/proto/leapmux/v1/terminal_pb'
import { tabDetails } from '~/stores/tab.helpers'
import { TabStatusBadge } from './TabStatusBadge'
import { SHOW_DELAY_MS } from './Tooltip'

function renderBadge(tabStatus?: TabStatusView, terminal?: Partial<TerminalTab>) {
  const [tab, setTab] = createSignal<TerminalTab>({
    type: TabType.TERMINAL,
    id: 'test',
    title: 'Build',
    workspaceId: 'workspace',
    tabStatus,
    ...terminal,
  })
  render(() => <TabStatusBadge details={tabDetails(tab(), 0)} layout="sidebar" />)
  return (changes: Partial<TerminalTab>) => setTab(current => ({ ...current, ...changes }))
}

function hoverBadge() {
  fireEvent.mouseEnter(screen.getByTestId('tab-status'))
  vi.advanceTimersByTime(SHOW_DELAY_MS)
  return tooltipLines()
}

function tooltipLines() {
  return Array.from(screen.getByRole('tooltip', { hidden: true }).children, line => line.textContent)
}

describe('TabStatusBadge', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    HTMLElement.prototype.showPopover = vi.fn()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('renders nothing when neither source reports a status or progress', () => {
    renderBadge()
    expect(screen.queryByTestId('tab-status')).toBeNull()
    expect(screen.queryByRole('progressbar')).toBeNull()
  })

  it.each([0, 42, 100])('shows a fill and the exact percentage for %i percent', (percent) => {
    renderBadge({ text: 'Migrating rows', progressPercent: percent, tone: 'warning' })
    const badge = screen.getByTestId('tab-status')
    expect(badge).toHaveAttribute('data-tone', 'warning')
    expect(within(badge).getByTestId('tab-status-text')).toHaveTextContent('Migrating rows')
    expect(within(badge).getByTestId('tab-status-value')).toHaveTextContent(`${percent}%`)
    const bar = within(badge).getByRole('progressbar', { name: 'Migrating rows' })
    expect(bar).toHaveAttribute('data-tone', 'warning')
    expect(bar).not.toHaveAttribute('data-indeterminate')
    expect(bar).toHaveAttribute('aria-valuenow', String(percent))
    expect(bar).toHaveAttribute('aria-valuemin', '0')
    expect(bar).toHaveAttribute('aria-valuemax', '100')
    expect(bar).toHaveAttribute('aria-valuetext', `${percent}%`)
    expect(bar.style.getPropertyValue('--tab-progress-percent')).toBe(`${percent}%`)
    expect(hoverBadge()).toEqual(['Build', `Migrating rows (${percent}%)`])
  })

  it('shows a status icon without a percentage and keeps the full text in the tooltip', () => {
    renderBadge({ text: 'Waiting for review', progressPercent: undefined, tone: 'neutral' })
    expect(screen.queryByRole('progressbar')).toBeNull()
    expect(screen.getByTestId('tab-status').querySelector('svg')).not.toBeNull()
    expect(hoverBadge()).toEqual(['Build', 'Waiting for review'])
  })

  it('updates the tooltip and fill in place when the status changes', () => {
    const update = renderBadge({ text: 'Building', progressPercent: 10, tone: 'neutral' })
    const bar = screen.getByRole('progressbar')
    update({ tabStatus: { text: 'Linking', progressPercent: 95, tone: 'success' } })
    expect(bar).toHaveAttribute('aria-label', 'Linking')
    expect(bar).toHaveAttribute('data-tone', 'success')
    expect(bar.style.getPropertyValue('--tab-progress-percent')).toBe('95%')
    expect(hoverBadge()).toEqual(['Build', 'Linking (95%)'])
  })

  it('switches between a text-only status and a percentage without leaving a stale fill', () => {
    const waiting: TabStatusView = { text: 'Queued', progressPercent: undefined, tone: 'neutral' }
    const update = renderBadge(waiting)
    const badge = screen.getByTestId('tab-status')
    expect(badge.querySelector('svg')).not.toBeNull()
    update({ tabStatus: { ...waiting, progressPercent: 10 } })
    expect(badge.querySelector('svg')).toBeNull()
    expect(badge).toHaveTextContent('10%')
    update({ tabStatus: { text: 'Build failed', progressPercent: undefined, tone: 'error' } })
    expect(badge).toHaveTextContent('Build failed')
    expect(badge).toHaveAttribute('data-tone', 'error')
    expect(badge.querySelector('svg')).not.toBeNull()
    expect(screen.queryByRole('progressbar')).toBeNull()
    expect(screen.queryByTestId('tab-status-value')).toBeNull()
  })

  it('keeps terminal progress and an independent text status in one badge', () => {
    const update = renderBadge({ text: 'Uploading', progressPercent: undefined, tone: 'neutral' }, {
      progressState: TerminalProgress_State.PAUSED,
      progressPercent: 60,
    })
    const badge = screen.getByTestId('tab-status')
    const bar = within(badge).getByRole('progressbar', { name: 'Terminal progress' })
    expect(bar).toHaveAttribute('aria-valuenow', '60')
    expect(badge).toHaveAttribute('data-tone', 'warning')
    expect(hoverBadge()).toEqual(['Build', 'Uploading, Paused (60%)'])
    update({ tabStatus: { text: 'Restarting', progressPercent: 0, tone: 'neutral' } })
    expect(bar).toHaveAttribute('aria-valuenow', '0')
    expect(bar).toHaveAttribute('aria-label', 'Restarting')
    expect(badge).toHaveAttribute('data-tone', 'neutral')
    update({ tabStatus: undefined })
    expect(bar).toHaveAttribute('aria-valuenow', '60')
    expect(screen.queryByTestId('tab-status-text')).toBeNull()
  })

  it('keeps an error status distinct from a paused terminal and clears only the terminal fill', () => {
    const update = renderBadge({ text: 'Upload failed', progressPercent: undefined, tone: 'error' }, {
      progressState: TerminalProgress_State.PAUSED,
      progressPercent: 35,
    })
    const badge = screen.getByTestId('tab-status')
    expect(badge).toHaveAttribute('data-tone', 'error')
    expect(within(badge).getByRole('progressbar')).toHaveAttribute('data-tone', 'warning')
    expect(hoverBadge()).toEqual(['Build', 'Upload failed, Paused (35%)'])

    update({ progressState: TerminalProgress_State.UNSPECIFIED })
    expect(badge).toHaveAttribute('data-tone', 'error')
    expect(badge).toHaveTextContent(/^Upload failed$/)
    expect(within(badge).queryByRole('progressbar')).toBeNull()
    expect(tooltipLines()).toEqual(['Build', 'Upload failed'])
  })

  it('clears the previous percentage while progress is indeterminate and resumes with the new tone', () => {
    const update = renderBadge(undefined, { progressState: TerminalProgress_State.NORMAL, progressPercent: 10 })
    const bar = screen.getByRole('progressbar')
    expect(bar).toHaveAttribute('aria-valuenow', '10')
    update({ progressState: TerminalProgress_State.INDETERMINATE })
    expect(bar).not.toHaveAttribute('aria-valuenow')
    expect(bar).toHaveAttribute('data-indeterminate', 'true')
    expect(bar).toHaveAttribute('aria-valuetext', 'In progress')
    expect(bar.style.getPropertyValue('--tab-progress-percent')).toBe('')
    expect(screen.getByTestId('tab-status-value')).toHaveTextContent('In progress')
    update({ progressState: TerminalProgress_State.ERROR, progressPercent: 75 })
    expect(bar).not.toHaveAttribute('data-indeterminate')
    expect(bar).toHaveAttribute('data-tone', 'error')
    expect(bar.style.getPropertyValue('--tab-progress-percent')).toBe('75%')
    expect(hoverBadge()).toEqual(['Build', 'Error (75%)'])
    update({ progressState: TerminalProgress_State.UNSPECIFIED })
    expect(screen.queryByTestId('tab-status')).toBeNull()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })
})
