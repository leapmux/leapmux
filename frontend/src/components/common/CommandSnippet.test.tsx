import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import { CommandSnippet } from './CommandSnippet'

const { copyTextToClipboard } = vi.hoisted(() => ({
  copyTextToClipboard: vi.fn(),
}))

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard,
}))

beforeEach(() => {
  copyTextToClipboard.mockReset()
})

afterEach(cleanup)

describe('CommandSnippet', () => {
  it('copies the command and shows Copied feedback on success', async () => {
    copyTextToClipboard.mockResolvedValue(true)
    render(() => <CommandSnippet command="leapmux setup" />)
    expect(screen.getByText('leapmux setup')).toBeVisible()
    const button = screen.getByRole('button', { name: 'Copy' })
    fireEvent.click(button)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copied' })).toBeVisible())
    expect(copyTextToClipboard).toHaveBeenCalledWith('leapmux setup')
  })

  it('keeps the custom copy label when clipboard write fails', async () => {
    copyTextToClipboard.mockResolvedValue(false)
    render(() => <CommandSnippet command="leapmux setup resolve-profile" copyLabel="Copy command" />)
    const button = screen.getByRole('button', { name: 'Copy command' })
    fireEvent.click(button)
    await waitFor(() => expect(copyTextToClipboard).toHaveBeenCalledWith('leapmux setup resolve-profile'))
    expect(screen.getByRole('button', { name: 'Copy command' })).toBeVisible()
  })
})

it('keeps Copy when offline and sends exactly the displayed command when online', () => {
  const open = vi.fn()
  const [connected, setConnected] = createSignal(false)
  const target = { workerId: 'worker', title: 'Browser Setup', tabId: 'source' }
  render(() => (
    <CommandTerminalContext.Provider value={{ canOpen: connected, open }}>
      <CommandSnippet command="leapmux daemon worker browser setup" target={target} />
      <CommandSnippet command="leapmux daemon worker restart" />
    </CommandTerminalContext.Provider>
  ))
  const run = () => screen.queryByRole('button', { name: 'Run in Terminal' })
  expect(run()).toBeNull()
  expect(screen.getAllByRole('button', { name: 'Copy' })).toHaveLength(2)
  setConnected(true)
  fireEvent.click(run()!)
  expect(open).toHaveBeenCalledExactlyOnceWith(target, screen.getByText('leapmux daemon worker browser setup').textContent, expect.objectContaining({ avoid: expect.any(Object) }))
  setConnected(false)
  expect(run()).toBeNull()
})

describe('CommandSnippet onSettled', () => {
  it('keeps the problem above the command in view and checks when the focus comes back to the page', () => {
    const open = vi.fn()
    const onSettled = vi.fn()
    const target = { workerId: 'worker', title: 'Browser Setup', tabId: 'source' }
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <button type="button">Terminal</button>
        <section data-command-page>
          <div data-command-context data-testid="context">
            <p>The browser is missing.</p>
            <CommandSnippet command="leapmux daemon worker browser setup" target={target} onSettled={onSettled} />
          </div>
          <button type="button">Check Again</button>
        </section>
      </CommandTerminalContext.Provider>
    ))
    const context = screen.getByTestId('context')
    context.getBoundingClientRect = () => ({ left: 10, top: 20, width: 300, height: 400, right: 310, bottom: 420, x: 10, y: 20, toJSON: () => ({}) })
    const box = context.querySelector('code')!.parentElement as HTMLElement
    box.getBoundingClientRect = () => ({ left: 10, top: 100, width: 300, height: 40, right: 310, bottom: 140, x: 10, y: 100, toJSON: () => ({}) })
    const terminal = screen.getByRole('button', { name: 'Terminal' })
    const check = screen.getByRole('button', { name: 'Check Again' })
    // A focus inside the page before any run checks nothing.
    check.focus()
    terminal.focus()
    check.focus()
    expect(onSettled).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Run in Terminal' }))
    expect(open).toHaveBeenCalledExactlyOnceWith(target, 'leapmux daemon worker browser setup', {
      avoid: { left: 10, top: 20, width: 300, height: 120 },
      onSettled: expect.any(Function),
    })
    open.mock.calls[0]![2].onSettled()
    expect(onSettled).toHaveBeenCalledOnce()
    // The user works in the terminal and comes back.
    terminal.focus()
    check.focus()
    expect(onSettled).toHaveBeenCalledTimes(2)
    // A move inside the page is no return.
    screen.getByRole('button', { name: 'Copy' }).focus()
    expect(onSettled).toHaveBeenCalledTimes(2)
  })

  it('follows the terminal of its command after a check renders it anew, and forgets it on unmount', () => {
    const follow = vi.fn<(target: unknown, command: string, onSettled: () => void) => boolean>(() => true)
    const forget = vi.fn()
    const onSettled = vi.fn()
    const target = { workerId: 'worker', title: 'Codex Sign In' }
    const [shown, setShown] = createSignal(true)
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open: vi.fn(), follow, forget }}>
        <button type="button">Terminal</button>
        <div data-command-page>
          <Show when={shown()}>
            <CommandSnippet command="codex login" target={target} onSettled={onSettled} />
          </Show>
          <button type="button">Page</button>
        </div>
      </CommandTerminalContext.Provider>
    ))
    expect(follow).toHaveBeenCalledExactlyOnceWith(target, 'codex login', expect.any(Function))
    follow.mock.calls[0]![2]()
    expect(onSettled).toHaveBeenCalledOnce()
    // A followed terminal counts as a run, so keyboard or programmatic focus return checks at once.
    screen.getByRole('button', { name: 'Terminal' }).focus()
    screen.getByRole('button', { name: 'Page' }).focus()
    expect(onSettled).toHaveBeenCalledTimes(2)
    setShown(false)
    expect(forget).toHaveBeenCalledExactlyOnceWith(follow.mock.calls[0]![2])
  })

  it('defers onSettled until a task after mouseup when focus moves by mouse press', async () => {
    const open = vi.fn()
    const onSettled = vi.fn()
    const target = { workerId: 'worker', title: 'Developer Tools' }
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <button type="button">Terminal</button>
        <section data-command-page>
          <CommandSnippet command="leapmux setup" target={target} onSettled={onSettled} />
          <button type="button">Apply Setup</button>
        </section>
      </CommandTerminalContext.Provider>
    ))
    // Copy appears before Run in Terminal so Run in Terminal sits at the rightmost edge.
    const snippetButtons = screen.getByText('leapmux setup').parentElement!.querySelectorAll('button')
    expect([...snippetButtons].map(b => b.textContent?.trim())).toEqual(['Copy', 'Run in Terminal'])

    fireEvent.click(screen.getByRole('button', { name: 'Run in Terminal' }))
    screen.getByRole('button', { name: 'Terminal' }).focus()

    const apply = screen.getByRole('button', { name: 'Apply Setup' })
    fireEvent.mouseDown(apply)
    apply.focus()
    expect(onSettled).not.toHaveBeenCalled()

    // Even after mouseup and any synchronous microtasks, onSettled waits for the next task
    // so a real browser delivers click before the check runs (verified in 427-devtools.spec.ts).
    fireEvent.mouseUp(apply)
    await Promise.resolve()
    expect(onSettled).not.toHaveBeenCalled()
    await waitFor(() => expect(onSettled).toHaveBeenCalledOnce())
  })

  it('checks once in the next task when a mouse press ends in dragend', async () => {
    const open = vi.fn()
    const onSettled = vi.fn()
    const target = { workerId: 'worker', title: 'Developer Tools' }
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <button type="button">Terminal</button>
        <section data-command-page>
          <CommandSnippet command="leapmux setup" target={target} onSettled={onSettled} />
          <button type="button">Other</button>
        </section>
      </CommandTerminalContext.Provider>
    ))
    fireEvent.click(screen.getByRole('button', { name: 'Run in Terminal' }))
    screen.getByRole('button', { name: 'Terminal' }).focus()

    const other = screen.getByRole('button', { name: 'Other' })
    fireEvent.mouseDown(other)
    other.focus()
    expect(onSettled).not.toHaveBeenCalled()
    fireEvent.dragEnd(other)
    await Promise.resolve()
    expect(onSettled).not.toHaveBeenCalled()
    await waitFor(() => expect(onSettled).toHaveBeenCalledOnce())
  })

  it('cancels the pending return check when Run in Terminal is clicked again', async () => {
    const open = vi.fn()
    const onSettled = vi.fn()
    const target = { workerId: 'worker', title: 'Computer Setup', tabId: 'source' }
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <button type="button">Terminal</button>
        <section data-command-page>
          <CommandSnippet command="leapmux daemon worker computer enable --mode control" target={target} onSettled={onSettled} />
        </section>
      </CommandTerminalContext.Provider>
    ))
    const run = screen.getByRole('button', { name: 'Run in Terminal' })
    fireEvent.click(run)
    screen.getByRole('button', { name: 'Terminal' }).focus()

    fireEvent.mouseDown(run)
    run.focus()
    fireEvent.mouseUp(run)
    fireEvent.click(run)
    await new Promise(resolve => setTimeout(resolve, 10))
    expect(open).toHaveBeenCalledTimes(2)
    expect(onSettled).not.toHaveBeenCalled()
  })

  it('stops click propagation on Run in Terminal so the enclosing tile does not reclaim focus', () => {
    const open = vi.fn()
    const tileClick = vi.fn()
    const target = { workerId: 'worker', title: 'Computer Setup', tabId: 'source' }
    render(() => (
      <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
        <div onClick={tileClick}>
          <CommandSnippet command="leapmux daemon worker computer enable --mode control" target={target} />
        </div>
      </CommandTerminalContext.Provider>
    ))
    fireEvent.click(screen.getByRole('button', { name: 'Run in Terminal' }))
    expect(open).toHaveBeenCalledOnce()
    expect(tileClick).not.toHaveBeenCalled()
  })
})
