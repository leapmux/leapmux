import { render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { EmptyTilePlaceholder } from './EmptyTilePlaceholder'

describe('EmptyTilePlaceholder', () => {
  it.each([
    { archived: false, focused: true, expected: 'New tab' },
    { archived: true, focused: true, expected: 'This workspace is archived. Unarchive it to create tabs.' },
    { archived: false, focused: false, expected: 'No tabs in this tile.' },
  ])('offers creation only in a writable focused tile ($expected)', ({ archived, focused, expected }) => {
    const mount = vi.fn(() => <button type="button">New tab</button>)
    render(() => <EmptyTilePlaceholder archived={archived} showActions={focused}>{mount()}</EmptyTilePlaceholder>)
    expect(screen.getByText(expected)).toBeInTheDocument()
    expect(mount).toHaveBeenCalledTimes(archived || !focused
      ? 0
      : 1)
  })
})
