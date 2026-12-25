import type { WorkspaceReviewDebt } from './reviewDebt'
import type { WorkspaceTitle } from '~/stores/accountKeyring.store'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { repoKey } from '~/stores/repoGit'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { ReviewDebtNotice, SPOKEN_DEBT_MS } from './ReviewDebtNotice'

const CHECKOUT = repoKey('w1', '/src/app')

function setup(initial: Record<string, number>, options: { order?: string[], titles?: Record<string, WorkspaceTitle>, total?: number } = {}) {
  const [ended, setEnded] = createSignal<readonly string[]>([])
  const [lines, setLines] = createSignal(initial)
  const [shown, setShown] = createSignal(true)
  const onChoose = vi.fn<(review: WorkspaceReviewDebt) => void>()
  const debt = () => {
    const workspaces = Object.entries(lines()).map(([id, count]) => ({ workspace: titledWorkspace(id, id), lines: count, checkout: CHECKOUT }))
    return { workspaces, lines: options.total ?? workspaces.reduce((sum, review) => sum + review.lines, 0) }
  }
  render(() => (
    <>
      <button type="button" data-testid="after">After</button>
      <Show when={shown()}>
        <ReviewDebtNotice
          debt={debt()}
          titleOf={workspace => options.titles?.[workspace.id] ?? fakeTitleOf(workspace)}
          order={options.order ?? Object.keys(initial)}
          onChoose={onChoose}
          canChoose={({ workspace }) => !ended().includes(workspace.id)}
          onFocusAfterEnd={() => screen.getByTestId('after').focus()}
        />
      </Show>
    </>
  ))
  const notice = screen.getByTestId('workspace-review-debt')
  return { setLines, setShown, setEnded, onChoose, notice, open: () => fireEvent.click(notice) }
}

const entries = () => screen.getAllByTestId('workspace-review-debt-item').map(entry => entry.textContent)

describe('ReviewDebtNotice', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('is a button with a menu of the workspaces, the largest number first', () => {
    const { notice, open, onChoose } = setup({ 'Docs': 6, 'Checkout retry': 64, 'WAL migration': 19 })
    expect(notice).toHaveAttribute('aria-haspopup', 'menu')
    expect(notice).toHaveAttribute('aria-expanded', 'false')
    expect(notice).toHaveTextContent('89 unreviewed lines in 3 workspaces')
    expect(notice.closest('[role="status"]')).toBeNull()
    open()
    expect(notice).toHaveAttribute('aria-expanded', 'true')
    expect(entries()).toEqual(['Checkout retry64', 'WAL migration19', 'Docs6'])
    fireEvent.click(screen.getByRole('menuitem', { name: 'WAL migration: 19 unreviewed lines' }))
    expect(onChoose).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ lines: 19, checkout: CHECKOUT }))
    expect(notice).toHaveAttribute('aria-expanded', 'false')
  })

  it('uses the order of the sidebar for equal numbers, and puts a workspace that the filter hides after them', () => {
    const { open } = setup({ hidden: 5, first: 5, second: 5, large: 7 }, { order: ['second', 'first', 'large'] })
    open()
    expect(entries()).toEqual(['large7', 'second5', 'first5', 'hidden5'])
  })

  it('shows the lines of a shared checkout in both workspaces, and once in the sum', () => {
    const { notice, open } = setup({ one: 10, two: 10, three: 1 }, { total: 11 })
    expect(notice).toHaveTextContent('11 unreviewed lines in 3 workspaces')
    open()
    expect(entries()).toEqual(['one10', 'two10', 'three1'])
  })

  it('shows a locked and a pending title as the sidebar does', () => {
    const { open } = setup({ locked: 3, opening: 2, known: 1 }, { titles: { locked: { kind: 'locked' }, opening: { kind: 'opening' } } })
    open()
    const locked = screen.getByRole('menuitem', { name: 'Locked workspace: 3 unreviewed lines' })
    expect(locked.querySelector('svg.lucide-lock')).not.toBeNull()
    const opening = screen.getByRole('menuitem', { name: 'Loading title…: 2 unreviewed lines' })
    expect(opening).toHaveTextContent(/^2$/)
  })

  it('moves no entry while the menu is open, and sorts again after it', () => {
    const { setLines, open, notice } = setup({ one: 30, two: 20, three: 10 })
    open()
    const second = screen.getAllByTestId('workspace-review-debt-item')[1]
    setLines({ one: 5, two: 20, three: 90, four: 50 })
    expect(entries()).toEqual(['one5', 'two20', 'three90', 'four50'])
    // The user reviewed the first one completely.
    setLines({ two: 21, three: 90, four: 50 })
    expect(entries()).toEqual(['one0', 'two21', 'three90', 'four50'])
    expect(screen.getAllByTestId('workspace-review-debt-item')[1]).toBe(second)
    fireEvent.click(notice)
    fireEvent.click(notice)
    expect(entries()).toEqual(['three90', 'four50', 'two21'])
  })

  it('turns the entry of a workspace off that ends while the menu is open, but not one without lines', () => {
    const { setLines, setEnded, open, onChoose } = setup({ one: 30, two: 20, three: 10, four: 5 })
    open()
    setLines({ three: 10, four: 5, five: 1 })
    setEnded(['two'])
    expect(entries()).toEqual(['one0', 'two0', 'three10', 'four5', 'five1'])
    const [one, two] = screen.getAllByTestId('workspace-review-debt-item')
    expect(two).toBeDisabled()
    fireEvent.click(two!)
    expect(onChoose).not.toHaveBeenCalled()
    expect(one).toBeEnabled()
    fireEvent.click(one!)
    expect(onChoose).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ lines: 0, checkout: CHECKOUT }))
  })

  it('says a changed number once, when it stays', () => {
    const { setLines } = setup({ one: 30, two: 20, three: 10 })
    const status = screen.getByRole('status')
    expect(status).toBeEmptyDOMElement()
    vi.advanceTimersByTime(SPOKEN_DEBT_MS)
    expect(status).toHaveTextContent('60 unreviewed lines in 3 workspaces')
    for (const one of [31, 32, 33]) {
      setLines({ one, two: 20, three: 10 })
      vi.advanceTimersByTime(SPOKEN_DEBT_MS - 1)
      expect(status).toHaveTextContent('60 unreviewed lines in 3 workspaces')
    }
    vi.advanceTimersByTime(1)
    expect(status).toHaveTextContent('63 unreviewed lines in 3 workspaces')
  })

  it('says a number that stays, although other tabs change all the time', () => {
    const { setLines } = setup({ one: 30, two: 20, three: 10 })
    for (let change = 0; change < 6; change++) {
      vi.advanceTimersByTime(SPOKEN_DEBT_MS / 2)
      setLines({ one: 30, two: 20, three: 10 })
    }
    expect(screen.getByRole('status')).toHaveTextContent('60 unreviewed lines in 3 workspaces')
  })

  it.each([
    ['the notice has the focus', () => screen.getByTestId('workspace-review-debt'), true],
    ['an entry of its open menu has the focus', () => screen.getAllByTestId('workspace-review-debt-item')[0]!, true],
    ['the focus is elsewhere', () => document.body, false],
  ])('leaves the focus in the section when it disappears while %s', async (_label, focused, moves) => {
    const { setShown, open } = setup({ one: 30, two: 20, three: 10 })
    open()
    focused().focus()
    setShown(false)
    await Promise.resolve()
    expect(screen.queryByTestId('workspace-review-debt-item')).toBeNull()
    expect(document.activeElement === screen.getByTestId('after')).toBe(moves)
  })
})
