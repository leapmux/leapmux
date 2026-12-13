import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PathTail } from './PathTail'
import * as styles from './PathTail.css'
import { SHOW_DELAY_MS } from './Tooltip'

describe('PathTail', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('splits a deep path into prefix and name spans whose combined text equals the original path', () => {
    render(() => (
      <PathTail
        path="/Users/trustin/Workspaces/leapmux/src/app.ts"
        data-testid="tail"
        data-full-path="/Users/trustin/Workspaces/leapmux/src/app.ts"
        mutedPrefix
        strongName
      />
    ))
    const el = screen.getByTestId('tail')
    expect(el).toHaveTextContent('/Users/trustin/Workspaces/leapmux/src/app.ts')
    expect(el).toHaveAttribute('data-full-path', '/Users/trustin/Workspaces/leapmux/src/app.ts')
    const spans = el.querySelectorAll('span')
    expect(spans).toHaveLength(3)
    expect(spans[0]).toHaveTextContent('/Users/trustin/Workspaces/leapmux/src')
    expect(spans[0]!.className).toContain(styles.pathTailPrefixMuted)
    expect(spans[1]).toHaveTextContent('/')
    expect(spans[1]!.className).toContain(styles.pathTailPrefixMuted)
    expect(spans[2]).toHaveTextContent('app.ts')
    expect(spans[2]!.className).toContain(styles.pathTailNameStrong)
  })

  it('omits the prefix span for a bare filename or root path', () => {
    const { unmount } = render(() => <PathTail path="file.ts" data-testid="bare" />)
    const bare = screen.getByTestId('bare')
    expect(bare).toHaveTextContent('file.ts')
    expect(bare.querySelectorAll('span')).toHaveLength(1)
    unmount()

    render(() => <PathTail path="/" data-testid="root" />)
    const root = screen.getByTestId('root')
    expect(root).toHaveTextContent('/')
    expect(root.querySelectorAll('span')).toHaveLength(1)
  })

  it('handles Windows paths cleanly without dropping characters', () => {
    render(() => <PathTail path={'C:\\Users\\alice\\repo\\main.go'} data-testid="win" />)
    const el = screen.getByTestId('win')
    expect(el).toHaveTextContent('C:\\Users\\alice\\repo\\main.go')
    const spans = el.querySelectorAll('span')
    expect(spans).toHaveLength(3)
    expect(spans[0]).toHaveTextContent('C:\\Users\\alice\\repo')
    expect(spans[1]).toHaveTextContent('\\')
    expect(spans[2]).toHaveTextContent('main.go')
  })

  it('shows the full path tooltip on hover when tooltip differs from the relativized label', () => {
    vi.useFakeTimers()
    render(() => (
      <PathTail
        path="src/app.ts"
        tooltip="/Users/trustin/Workspaces/leapmux/src/app.ts"
        data-testid="rel-tail"
      />
    ))
    fireEvent.mouseEnter(screen.getByTestId('rel-tail'))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 10)
    expect(screen.getByRole('tooltip')).toHaveTextContent('/Users/trustin/Workspaces/leapmux/src/app.ts')
  })

  it('suppresses tooltip when tooltip matches the unclipped label', () => {
    vi.useFakeTimers()
    render(() => (
      <PathTail
        path="/repo/app.ts"
        tooltip
        data-testid="same-tail"
      />
    ))
    fireEvent.mouseEnter(screen.getByTestId('same-tail'))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 10)
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
  })
})
