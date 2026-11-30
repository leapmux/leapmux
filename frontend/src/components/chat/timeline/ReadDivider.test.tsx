import { cleanup, render } from '@solidjs/testing-library'
import { afterEach, describe, expect, it } from 'vitest'
import { ReadDivider } from './ReadDivider'

afterEach(cleanup)

describe('ReadDivider', () => {
  it('shows the label with the formatted time and translates to topPx', () => {
    const atMs = new Date(2026, 10, 26, 13, 2).getTime()
    const nowMs = new Date(2026, 10, 26, 14, 0).getTime()

    const { getByTestId } = render(() => (
      <ReadDivider topPx={240} heightPx={32} atMs={atMs} nowMs={nowMs} />
    ))

    const el = getByTestId('chat-read-divider')
    expect(el.textContent).toBe('New since 13:02')
    expect(el.style.transform).toBe('translateY(240px)')
    expect(el.style.height).toBe('32px')
  })
})
