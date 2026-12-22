/// <reference types="vitest/globals" />
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { ThinkingOutputCount } from './ThinkingOutputCount'

describe('thinking output count', () => {
  it('formats byte-unit transitions', () => {
    for (const [bytes, label] of [
      [1023, '1023 B'],
      [1024, '1.0 KiB'],
      [1024 * 1024, '1.0 MiB'],
      [1024 ** 3, '1.0 GiB'],
      [1024 ** 4, '1.0 TiB'],
    ] as const) {
      const { getByText, unmount } = render(() => <ThinkingOutputCount bytes={bytes} />)
      expect(getByText(label)).toBeInTheDocument()
      unmount()
    }
  })

  it('marks a minimum count', () => {
    const { getByText } = render(() => <ThinkingOutputCount bytes={1536} minimum />)
    expect(getByText('≥1.5 KiB')).toBeInTheDocument()
  })

  it('explains a minimum count in the app tooltip', () => {
    vi.useFakeTimers()
    try {
      const { container, unmount } = render(() => <ThinkingOutputCount bytes={1536} minimum />)
      fireEvent.mouseEnter(container.querySelector('[data-animated-count]')!)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true }))
        .toHaveTextContent('The agent limits its live output. This count is a minimum.')
      unmount()
    }
    finally {
      vi.useRealTimers()
    }
  })
})
