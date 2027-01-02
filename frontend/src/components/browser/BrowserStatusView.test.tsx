import type { BrowserStatusViewProps } from './BrowserStatusView'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import { BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import { settle } from '~/test-support/async'
import { BrowserStatusView, RESTART_NOTICE_MS } from './BrowserStatusView'

const clipboard = vi.hoisted(() => ({
  copyTextToClipboard: vi.fn<(text: string) => Promise<boolean>>(),
}))

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: (text: string) => clipboard.copyTextToClipboard(text),
}))

const restartId = 'initial'

function renderStatus(overrides: Partial<BrowserStatusViewProps> = {}) {
  const props: BrowserStatusViewProps = {
    status: BrowserSessionStatus.READY,
    statusMessage: '',
    connection: 'open',
    connectionError: undefined,
    installCommand: undefined,
    restartId: undefined,
    onScreen: true,
    networkWorkerName: undefined,
    onCheckAgain: vi.fn(),
    onStartAgain: vi.fn(),
    onDismissRestartNotice: vi.fn(),
    ...overrides,
  }
  render(() => <BrowserStatusView {...props} />)
  return props
}

beforeEach(() => {
  clipboard.copyTextToClipboard.mockReset()
  clipboard.copyTextToClipboard.mockResolvedValue(true)
})

afterEach(() => {
  vi.useRealTimers()
})

describe('BrowserStatusView', () => {
  it('covers nothing while the session is ready', () => {
    renderStatus()
    expect(screen.queryByTestId('browser-status-starting')).toBeNull()
    expect(screen.queryByTestId('browser-status-unavailable')).toBeNull()
    expect(screen.queryByTestId('browser-status-suspended')).toBeNull()
  })

  // A routed tab whose network Worker went offline: the Worker states it by
  // id, and the pane identifies it.
  const ROUTE_MESSAGE = 'the network Worker w-far is offline or unreachable: worker is offline'

  it('identifies the offline network Worker of a suspended tab', () => {
    const props = renderStatus({ status: BrowserSessionStatus.SUSPENDED, statusMessage: ROUTE_MESSAGE, networkWorkerName: 'far-box' })
    expect(screen.getByTestId('browser-status-suspended')).toHaveTextContent('The network Worker far-box is offline or unreachable.')
    fireEvent.click(screen.getByTestId('browser-start-again'))
    expect(props.onStartAgain).toHaveBeenCalledOnce()
  })

  it('states a ready tab\'s status message over the page, identifying the network Worker', () => {
    renderStatus({ statusMessage: ROUTE_MESSAGE, networkWorkerName: 'far-box' })
    expect(screen.getByTestId('browser-status-notice')).toHaveTextContent('The network Worker far-box is offline or unreachable.')
    expect(screen.queryByTestId('browser-status-suspended')).toBeNull()
  })

  it('states a ready tab\'s status message of another cause as the Worker words it', () => {
    renderStatus({ statusMessage: 'the page reloaded after the route came back' })
    expect(screen.getByTestId('browser-status-notice')).toHaveTextContent('the page reloaded after the route came back')
  })

  it('states nothing over a ready tab with no status message', () => {
    renderStatus({ networkWorkerName: 'far-box' })
    expect(screen.queryByTestId('browser-status-notice')).toBeNull()
  })

  it('shows a spinner while the browser starts', () => {
    renderStatus({ status: BrowserSessionStatus.STARTING })
    expect(screen.getByTestId('browser-status-starting')).toHaveTextContent('Starting the browser…')
  })

  it('states why the Worker cannot run a browser, and checks again on request', () => {
    const props = renderStatus({
      status: BrowserSessionStatus.UNAVAILABLE,
      statusMessage: 'Chrome for Testing needs libraries that this system lacks: libnss3.so.',
    })
    expect(screen.getByTestId('browser-status-unavailable')).toHaveTextContent('This Worker cannot run a browser')
    expect(screen.getByTestId('browser-status-message')).toHaveTextContent('libnss3.so')
    fireEvent.click(screen.getByTestId('browser-check-again'))
    expect(props.onCheckAgain).toHaveBeenCalledOnce()
  })

  it('offers no Copy when no single command installs what is missing', () => {
    renderStatus({ status: BrowserSessionStatus.UNAVAILABLE, statusMessage: 'Run apk add chromium.', installCommand: '' })
    expect(screen.queryByTestId('browser-install-command')).toBeNull()
    expect(screen.queryByTestId('browser-install-command-copy')).toBeNull()
  })

  it('shows the install command with Copy when one applies', () => {
    renderStatus({
      status: BrowserSessionStatus.UNAVAILABLE,
      statusMessage: 'Missing libraries.',
      installCommand: 'sudo apt-get install --no-install-recommends libnss3',
    })
    expect(screen.getByTestId('browser-install-command')).toHaveTextContent('sudo apt-get install --no-install-recommends libnss3')
    expect(screen.getByTestId('browser-install-command-copy')).toHaveTextContent('Copy')
  })

  it('offers to start a stopped browser again', () => {
    const props = renderStatus({ status: BrowserSessionStatus.SUSPENDED, statusMessage: '' })
    expect(screen.getByTestId('browser-status-suspended')).toHaveTextContent('Restart the browser to reopen its last page. Sign-ins were lost.')
    fireEvent.click(screen.getByTestId('browser-start-again'))
    expect(props.onStartAgain).toHaveBeenCalledOnce()
  })

  it('states the Worker\'s own words for a stopped browser when it gives them', () => {
    renderStatus({ status: BrowserSessionStatus.SUSPENDED, statusMessage: 'Chromium exited with code 11.' })
    expect(screen.getByTestId('browser-status-suspended')).toHaveTextContent('Chromium exited with code 11.')
  })

  it('shows the connection before the first state', () => {
    renderStatus({ status: undefined, connection: 'connecting' })
    expect(screen.getByTestId('browser-status-connecting')).toHaveTextContent('Connecting to the browser…')
    expect(screen.queryByTestId('browser-status-error')).toBeNull()
  })

  it('states why the stream failed before the first state', () => {
    renderStatus({ status: undefined, connection: 'error', connectionError: 'The Worker is offline' })
    expect(screen.getByTestId('browser-status-error')).toHaveTextContent('Cannot reach the browser: The Worker is offline. Trying again…')
    expect(screen.queryByTestId('browser-status-connecting')).toBeNull()
  })

  it('states a failed stream in its own words when the failure gives none', () => {
    renderStatus({ status: undefined, connection: 'error', connectionError: undefined })
    expect(screen.getByTestId('browser-status-error')).toHaveTextContent('Cannot reach the browser: the connection failed. Trying again…')
  })

  // Once a state arrived, the page under it stays: the stream reconnects
  // behind it, and the state says what the session is.
  it.each([
    ['connecting' as const],
    ['error' as const],
  ])('covers no known state while the stream is %s again', (connection) => {
    renderStatus({ status: BrowserSessionStatus.READY, connection, connectionError: 'The Worker is offline' })
    expect(screen.queryByTestId('browser-status-connecting')).toBeNull()
    expect(screen.queryByTestId('browser-status-error')).toBeNull()
  })

  // The last state stays in the store after the stream ended, so it says
  // nothing about the present, and its own button could not work.
  it.each([
    ['no state', undefined],
    ['a ready session', BrowserSessionStatus.READY],
    ['a suspended session', BrowserSessionStatus.SUSPENDED],
  ])('states what the user can do about a refused connection after %s, and claims no new try', (_name, status) => {
    const reload = vi.fn()
    vi.stubGlobal('location', { ...window.location, reload })
    try {
      renderStatus({ status, connection: 'refused', connectionError: 'LeapMux is open in too many places for your account. Close another tab.' })
      const refused = screen.getByTestId('browser-status-refused')
      expect(refused).toHaveTextContent('Cannot reach the browser. LeapMux is open in too many places for your account. Close another tab.')
      expect(refused).not.toHaveTextContent('Trying again')
      expect(screen.queryByTestId('browser-status-suspended')).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Reload LeapMux' }))
      expect(reload).toHaveBeenCalledOnce()
    }
    finally {
      vi.unstubAllGlobals()
    }
  })

  it('covers nothing while the stream is open and no state arrived yet', () => {
    renderStatus({ status: undefined, connection: 'open' })
    for (const testId of [
      'browser-status-starting',
      'browser-status-unavailable',
      'browser-status-suspended',
      'browser-status-error',
      'browser-status-connecting',
      'browser-status-notice',
    ])
      expect(screen.queryByTestId(testId)).toBeNull()
  })

  it('states no message line for an unavailable Worker that gives none', () => {
    renderStatus({ status: BrowserSessionStatus.UNAVAILABLE, statusMessage: '' })
    expect(screen.getByTestId('browser-status-unavailable')).toHaveTextContent('This Worker cannot run a browser')
    expect(screen.queryByTestId('browser-status-message')).toBeNull()
  })

  it('copies the install command, and says so for a moment', async () => {
    vi.useFakeTimers()
    renderStatus({
      status: BrowserSessionStatus.UNAVAILABLE,
      statusMessage: 'Missing libraries.',
      installCommand: 'sudo apt-get install libnss3',
    })
    fireEvent.click(screen.getByTestId('browser-install-command-copy'))
    await vi.advanceTimersByTimeAsync(0)
    expect(clipboard.copyTextToClipboard).toHaveBeenCalledExactlyOnceWith('sudo apt-get install libnss3')
    expect(screen.getByTestId('browser-install-command-copy')).toHaveTextContent('Copied')
    await vi.advanceTimersByTimeAsync(2000)
    expect(screen.getByTestId('browser-install-command-copy')).toHaveTextContent('Copy')
    expect(screen.getByTestId('browser-install-command-copy')).not.toHaveTextContent('Copied')
  })

  it('claims no copy that the clipboard refused', async () => {
    clipboard.copyTextToClipboard.mockResolvedValue(false)
    renderStatus({
      status: BrowserSessionStatus.UNAVAILABLE,
      statusMessage: 'Missing libraries.',
      installCommand: 'sudo apt-get install libnss3',
    })
    fireEvent.click(screen.getByTestId('browser-install-command-copy'))
    await settle()
    expect(clipboard.copyTextToClipboard).toHaveBeenCalledOnce()
    expect(screen.getByTestId('browser-install-command-copy')).toHaveTextContent('Copy')
    expect(screen.getByTestId('browser-install-command-copy')).not.toHaveTextContent('Copied')
  })

  it('shows the restart notice, and its button dismisses it', () => {
    const props = renderStatus({ restartId })
    expect(screen.getByTestId('browser-restart-notice')).toHaveTextContent('The browser restarted and reloaded this page. Sign-ins were lost.')
    fireEvent.click(screen.getByTestId('browser-restart-notice-dismiss'))
    expect(props.onDismissRestartNotice).toHaveBeenCalledExactlyOnceWith(restartId)
  })

  it('dismisses the restart notice by itself after 8 s', () => {
    vi.useFakeTimers()
    const onDismissRestartNotice = vi.fn()
    const [notice, setNotice] = createSignal<string | undefined>(restartId)
    render(() => (
      <BrowserStatusView
        status={BrowserSessionStatus.READY}
        statusMessage=""
        connection="open"
        connectionError={undefined}
        installCommand={undefined}
        restartId={notice()}
        onScreen
        networkWorkerName={undefined}
        onCheckAgain={() => {}}
        onStartAgain={() => {}}
        onDismissRestartNotice={(id) => {
          onDismissRestartNotice(id)
          setNotice(undefined)
        }}
      />
    ))
    vi.advanceTimersByTime(RESTART_NOTICE_MS - 1)
    expect(onDismissRestartNotice).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(onDismissRestartNotice).toHaveBeenCalledExactlyOnceWith(restartId)
    expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
  })

  // The close button and a new state both end the notice early; the timer of
  // the notice that ended must not dismiss a later one.
  it('drops the timer of a notice that ended before 8 s', () => {
    vi.useFakeTimers()
    const onDismissRestartNotice = vi.fn()
    const [notice, setNotice] = createSignal<string | undefined>(restartId)
    render(() => (
      <BrowserStatusView
        status={BrowserSessionStatus.READY}
        statusMessage=""
        connection="open"
        connectionError={undefined}
        installCommand={undefined}
        restartId={notice()}
        onScreen
        networkWorkerName={undefined}
        onCheckAgain={() => {}}
        onStartAgain={() => {}}
        onDismissRestartNotice={onDismissRestartNotice}
      />
    ))
    vi.advanceTimersByTime(RESTART_NOTICE_MS - 1000)
    setNotice(undefined)
    vi.advanceTimersByTime(RESTART_NOTICE_MS * 2)
    expect(onDismissRestartNotice).not.toHaveBeenCalled()

    // A later restart gets its own full 8 s.
    setNotice('later')
    vi.advanceTimersByTime(RESTART_NOTICE_MS - 1)
    expect(onDismissRestartNotice).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(onDismissRestartNotice).toHaveBeenCalledExactlyOnceWith('later')
  })

  it('shows no restart notice without a restart', () => {
    renderStatus()
    expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
  })

  it('stacks the status notice and restart notice inside one shared container without overlap', () => {
    renderStatus({
      status: BrowserSessionStatus.READY,
      statusMessage: ROUTE_MESSAGE,
      networkWorkerName: 'far-box',
      restartId,
    })
    const stack = screen.getByTestId('browser-notice-stack')
    expect(stack).toContainElement(screen.getByTestId('browser-status-notice'))
    expect(stack).toContainElement(screen.getByTestId('browser-restart-notice'))
  })
})

it.each(['setup', 'install', 'setup && something'])('keeps the command separate from literal status text (%s)', (suffix) => {
  const [visible, setVisible] = createSignal(true)
  const open = vi.fn()
  const check = vi.fn()
  const command = `leapmux daemon worker browser ${suffix}`
  render(() => (
    <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
      <BrowserStatusView
        workerId="host"
        tabId="tab"
        status={BrowserSessionStatus.UNAVAILABLE}
        statusMessage={'AppArmor blocks the browser sandbox.\nSee `/opt/chrome` and `<b>setting</b>`.'}
        installCommand={command}
        onScreen={visible()}
        connection="open"
        connectionError={undefined}
        networkWorkerName={undefined}
        restartId={undefined}
        onCheckAgain={check}
        onStartAgain={vi.fn()}
        onDismissRestartNotice={vi.fn()}
      />
    </CommandTerminalContext.Provider>
  ))
  expect(screen.getByTestId('browser-status-message').textContent).toBe('AppArmor blocks the browser sandbox.')
  expect(screen.getByText('/opt/chrome').tagName).toBe('CODE')
  expect(screen.getByText('<b>setting</b>').tagName).toBe('CODE')
  const run = screen.queryByRole('button', { name: 'Run in Terminal' })
  if (suffix.includes('&')) {
    expect(run).toBeNull()
    expect(screen.getByTestId('browser-install-command-copy')).toBeVisible()
    return
  }
  fireEvent.click(run!)
  expect(open).toHaveBeenCalledExactlyOnceWith({ workerId: 'host', tabId: 'tab', title: 'Browser Setup' }, command, expect.objectContaining({ onSettled: expect.any(Function) }))
  setVisible(false)
  expect(check).not.toHaveBeenCalled()
  setVisible(true)
  expect(check).toHaveBeenCalledOnce()
  // Beside a floating terminal the page stays visible, so the terminal tells it to check.
  open.mock.calls[0]![2].onSettled()
  expect(check).toHaveBeenCalledTimes(2)
})

describe('sandbox instructions', () => {
  const url = 'https://leapmux.dev/docs/self-hosting/worker-browser/#other-ways-to-run-the-browser'

  it.each([true, false])('links to the manual without offering a sandbox switch (setup available: %s)', (setup) => {
    renderStatus({
      status: BrowserSessionStatus.UNAVAILABLE,
      statusMessage: `Sandbox failed.\nCheck \`/opt/chrome\`.\n${url}`,
      installCommand: setup ? 'leapmux daemon worker browser setup' : undefined,
    })
    const link = screen.getByRole('link', { name: 'Other ways to run the browser' })
    expect(link).toHaveAttribute('href', url)
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(link.parentElement?.textContent).toBe(setup
      ? 'If the command does not help, see Other ways to run the browser.'
      : 'See Other ways to run the browser.')
    expect(screen.getByText('/opt/chrome').tagName).toBe('CODE')
    expect(screen.getByTestId('browser-status-unavailable')).not.toHaveTextContent(/https:|--browser-no-sandbox/)
  })

  it('leaves other URLs in browser output as plain text', () => {
    renderStatus({ status: BrowserSessionStatus.UNAVAILABLE, statusMessage: `Failed.\n${url}?other` })
    expect(screen.queryByRole('link')).toBeNull()
    expect(screen.getByTestId('browser-status-unavailable')).toHaveTextContent(`${url}?other`)
  })
})
