import type { BrowserStatusViewProps } from './BrowserStatusView'
import type { BrowserRestart } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BrowserRestartSchema, BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import { settle } from '~/test-support/async'
import { BrowserStatusView, RESTART_NOTICE_MS } from './BrowserStatusView'

const clipboard = vi.hoisted(() => ({
  copyTextToClipboard: vi.fn<(text: string) => Promise<boolean>>(),
}))

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: (text: string) => clipboard.copyTextToClipboard(text),
}))

const restart = create(BrowserRestartSchema, { id: 'initial' })

function renderStatus(overrides: Partial<BrowserStatusViewProps> = {}) {
  const props: BrowserStatusViewProps = {
    status: BrowserSessionStatus.READY,
    statusMessage: '',
    connection: 'open',
    connectionError: undefined,
    installCommand: undefined,
    restartNotice: undefined,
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
  // id, and the pane names it.
  const ROUTE_MESSAGE = 'the network Worker w-far is offline or unreachable: worker is offline'

  it('names the offline network Worker of a suspended tab', () => {
    const props = renderStatus({ status: BrowserSessionStatus.SUSPENDED, statusMessage: ROUTE_MESSAGE, networkWorkerName: 'far-box' })
    expect(screen.getByTestId('browser-status-suspended')).toHaveTextContent('The network Worker far-box is offline or unreachable.')
    fireEvent.click(screen.getByTestId('browser-start-again'))
    expect(props.onStartAgain).toHaveBeenCalledOnce()
  })

  it('states a ready tab\'s status message over the page, naming the network Worker', () => {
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
    expect(screen.getByTestId('browser-status-suspended')).toHaveTextContent('The browser stopped.')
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
    const props = renderStatus({ restartNotice: restart })
    expect(screen.getByTestId('browser-restart-notice')).toHaveTextContent('The browser restarted, so this page was reloaded. Sign-ins were lost.')
    fireEvent.click(screen.getByTestId('browser-restart-notice-dismiss'))
    expect(props.onDismissRestartNotice).toHaveBeenCalledOnce()
  })

  it('describes a profile restart without claiming its sign-ins were lost', () => {
    renderStatus({
      restartNotice: create(BrowserRestartSchema, { id: 'persistent' }),
      persistentProfile: true,
    })
    const notice = screen.getByTestId('browser-restart-notice')
    expect(notice).toHaveTextContent('The browser restarted, so this page was reloaded.')
    expect(notice).not.toHaveTextContent('Sign-ins were lost.')
  })

  it('dismisses the restart notice by itself after 8 s', () => {
    vi.useFakeTimers()
    const onDismissRestartNotice = vi.fn()
    const [notice, setNotice] = createSignal<BrowserRestart | undefined>(restart)
    render(() => (
      <BrowserStatusView
        status={BrowserSessionStatus.READY}
        statusMessage=""
        connection="open"
        connectionError={undefined}
        installCommand={undefined}
        restartNotice={notice()}
        onScreen
        networkWorkerName={undefined}
        onCheckAgain={() => {}}
        onStartAgain={() => {}}
        onDismissRestartNotice={() => {
          onDismissRestartNotice()
          setNotice(undefined)
        }}
      />
    ))
    vi.advanceTimersByTime(RESTART_NOTICE_MS - 1)
    expect(onDismissRestartNotice).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(onDismissRestartNotice).toHaveBeenCalledOnce()
    expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
  })

  // The close button and a new state both end the notice early; the timer of
  // the notice that ended must not dismiss a later one.
  it('drops the timer of a notice that ended before 8 s', () => {
    vi.useFakeTimers()
    const onDismissRestartNotice = vi.fn()
    const [notice, setNotice] = createSignal<BrowserRestart | undefined>(restart)
    render(() => (
      <BrowserStatusView
        status={BrowserSessionStatus.READY}
        statusMessage=""
        connection="open"
        connectionError={undefined}
        installCommand={undefined}
        restartNotice={notice()}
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
    setNotice(create(BrowserRestartSchema, { id: 'later' }))
    vi.advanceTimersByTime(RESTART_NOTICE_MS - 1)
    expect(onDismissRestartNotice).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(onDismissRestartNotice).toHaveBeenCalledOnce()
  })

  it('shows no restart notice without a restart', () => {
    renderStatus()
    expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
  })
})
