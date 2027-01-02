import type { ComponentProps } from 'solid-js'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import {
  ComputerAvailabilitySchema,
  ComputerBlockedReason,
  ComputerPolicyMode,
  ComputerSessionMode,
  ComputerSessionStatus,
  ComputerStateSchema,
} from '~/generated/proto/leapmux/v1/computer_pb'
import { deriveComputerSessionView } from './computerSessionView'
import { ComputerStatusView } from './ComputerStatusView'

const copyTextToClipboard = vi.hoisted(() => vi.fn(async () => true))
vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard,
}))

afterEach(() => {
  copyTextToClipboard.mockClear()
})

/** The view with the session that the pane derives from the same facts. */
function StatusView(props: Omit<ComponentProps<typeof ComputerStatusView>, 'session'>) {
  const session = () => deriveComputerSessionView({
    state: props.state,
    availability: props.availability,
    connection: props.connection,
    connectionError: props.connectionError,
    archived: false,
    viewerId: 'viewer-1',
  })
  return <ComputerStatusView {...props} session={session()} />
}

describe('ComputerStatusView', () => {
  it('renders macOS preflight checks, TCC warning, local handoff notice, and no Apple Screen Sharing Tunnel row', () => {
    const onCheckAgain = vi.fn()
    const availability = create(ComputerAvailabilitySchema, {
      os: 'darwin',
      companionInstalled: true,
      companionConnected: false,
      screenRecordingGranted: false,
      accessibilityGranted: true,
      workerHasMacosTccWarning: true,
      effectivePolicy: ComputerPolicyMode.CONTROL,
      localOptInCeiling: ComputerPolicyMode.CONTROL,
      diagnostics: ['Companion launch agent not loaded'],
    })
    const state = create(ComputerStateSchema, {
      tabId: 'comp-1',
      status: ComputerSessionStatus.PREFLIGHT,
      effectivePolicy: ComputerPolicyMode.CONTROL,
    })

    render(() => (
      <StatusView
        availability={availability}
        state={state}
        connection="open"
        connectionError={undefined}
        onCheckAgain={onCheckAgain}
      />
    ))

    expect(screen.getByTestId('computer-status-preflight')).toHaveTextContent('macOS Computer Use setup')
    expect(screen.getByTestId('computer-macos-tcc-warning')).toHaveTextContent('Worker binary itself')
    expect(screen.getByTestId('computer-check-companion-installed')).toHaveAttribute('data-ok', 'true')
    expect(screen.getByTestId('computer-check-companion-connected')).toHaveAttribute('data-ok', 'false')
    expect(screen.getByTestId('computer-check-macos-screen-recording')).toHaveAttribute('data-ok', 'false')
    expect(screen.getByTestId('computer-check-macos-accessibility')).toHaveAttribute('data-ok', 'true')
    // Without LeapMux Computer Use, nobody knows how this version of macOS calls the permission.
    expect(screen.getByTestId('computer-check-macos-screen-recording')).toHaveTextContent('LeapMux checks this permission when LeapMux Computer Use runs.')
    expect(screen.getByTestId('computer-preflight-diagnostics')).toHaveTextContent('Companion launch agent not loaded')
    expect(document.body.textContent).not.toMatch(/Apple Screen Sharing/i)

    fireEvent.click(screen.getByTestId('computer-check-again'))
    expect(onCheckAgain).toHaveBeenCalledOnce()
  })

  // The manual lists these cases in its warning about the stop shortcut.
  it.each([
    ['darwin', 'A person at the machine can stop the control with the stop shortcut. The shortcut has no effect while a password field has the focus.'],
    ['windows', 'A person at the machine can stop the control with the stop shortcut. The shortcut may have no effect while a program with administrator rights has the focus.'],
    ['linux', 'A person at the machine can stop the control with the stop shortcut.'],
  ])('promises of the stop shortcut only what it does on %s', (os, text) => {
    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, { os, effectivePolicy: ComputerPolicyMode.CONTROL })}
        state={create(ComputerStateSchema, { tabId: 'comp-1', status: ComputerSessionStatus.PREFLIGHT, effectivePolicy: ComputerPolicyMode.CONTROL })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))
    const notice = screen.getByTestId('computer-local-handoff-notice').textContent
    expect(notice.endsWith(text), notice).toBe(true)
    expect(notice).not.toContain('at any time')
  })

  it('renders Linux preflight checks for Wayland/virtual backend and encoder availability', () => {
    const availability = create(ComputerAvailabilitySchema, {
      os: 'linux',
      companionInstalled: true,
      companionConnected: true,
      screenRecordingGranted: false,
      virtualModeAvailable: true,
      virtualBackend: 'sway',
      hwEncoders: [],
      openh264Available: false,
      openh264DownloadAllowed: true,
      effectivePolicy: ComputerPolicyMode.CONTROL,
    })
    const state = create(ComputerStateSchema, {
      tabId: 'comp-linux',
      status: ComputerSessionStatus.PREFLIGHT,
      effectivePolicy: ComputerPolicyMode.CONTROL,
    })

    render(() => (
      <StatusView
        availability={availability}
        state={state}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))

    expect(screen.getByTestId('computer-status-preflight')).toHaveTextContent('Linux Computer Use setup')
    expect(screen.getByTestId('computer-check-linux-session')).toHaveAttribute('data-ok', 'true')
    expect(screen.getByTestId('computer-check-linux-session')).toHaveTextContent('sway')
    expect(screen.getByTestId('computer-check-linux-encoders')).toHaveAttribute('data-ok', 'false')
    expect(screen.getByTestId('computer-check-linux-encoders')).toHaveTextContent('download on demand')
  })

  it.each([ComputerPolicyMode.OFF, ComputerPolicyMode.CONTROL])('shows the background Worker reason with policy %s', (policy) => {
    const reason = 'This Worker runs in Session 0. Open LeapMux Desktop.'
    const availability = create(ComputerAvailabilitySchema, {
      os: 'windows',
      companionInstalled: true,
      physicalUnavailableReason: reason,
      effectivePolicy: policy,
    })
    render(() => (
      <StatusView
        availability={availability}
        mode={ComputerSessionMode.PHYSICAL}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.PREFLIGHT, mode: ComputerSessionMode.PHYSICAL, effectivePolicy: policy })}
        connection="open"
        connectionError={reason}
        onCheckAgain={vi.fn()}
      />
    ))
    const card = screen.getByTestId('computer-status-preflight')
    expect(card).toHaveTextContent(reason)
    expect(card).not.toHaveTextContent('Virtual')
    expect(card).not.toHaveTextContent('Sign in to the desktop')
    expect(card.textContent?.split(reason)).toHaveLength(2)
  })

  it('shows the Worker keyboard steps only for the physical Linux desktop', () => {
    const availability = create(ComputerAvailabilitySchema, {
      os: 'linux',
      companionInstalled: true,
      companionConnected: true,
      physicalUnavailableReason: 'No keyboard',
      effectivePolicy: ComputerPolicyMode.CONTROL,
      linuxInputSetup: { command: 'sudo usermod -aG input jo', steps: ['Reason', 'Add the account', 'Log out'] },
    })
    const [mode, setMode] = createSignal(ComputerSessionMode.PHYSICAL)
    render(() => (
      <StatusView
        availability={availability}
        mode={mode()}
        state={undefined}
        connection="error"
        connectionError="Cannot start capture"
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.getByTestId('computer-input-setup')).toHaveTextContent('Log out')
    expect(screen.getByTestId('computer-enable-command')).toHaveTextContent('sudo usermod -aG input jo')
    setMode(ComputerSessionMode.VIRTUAL)
    expect(screen.queryByTestId('computer-input-setup')).toBeNull()
  })

  it('explains why physical Wayland is unavailable without blocking isolated desktops', () => {
    const availability = create(ComputerAvailabilitySchema, {
      os: 'linux',
      companionInstalled: true,
      companionConnected: true,
      virtualModeAvailable: true,
      virtualBackend: 'sway',
      physicalUnavailableReason: 'Physical Wayland sessions are unavailable.',
      effectivePolicy: ComputerPolicyMode.CONTROL,
    })
    const { unmount } = render(() => (
      <StatusView
        availability={availability}
        mode={ComputerSessionMode.PHYSICAL}
        state={undefined}
        connection="error"
        connectionError="Cannot start capture"
        onCheckAgain={vi.fn()}
      />
    ))
    const preflight = screen.getByTestId('computer-status-preflight')
    expect(preflight).toHaveTextContent('Physical Wayland sessions are unavailable.')
    expect(preflight).toHaveTextContent('Virtual')
    expect(preflight).not.toHaveTextContent('Authorize xdg-desktop-portal')
    unmount()
    render(() => (
      <StatusView
        availability={availability}
        mode={ComputerSessionMode.VIRTUAL}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.ACTIVE, mode: ComputerSessionMode.VIRTUAL })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.queryByTestId('computer-status-preflight')).not.toBeInTheDocument()
  })

  it.each([
    { os: 'darwin', known: ['macos-screen-recording', 'macos-accessibility'], reported: [], signIn: true },
    { os: 'linux', known: ['linux-session'], reported: ['linux-physical', 'linux-encoders'], signIn: false },
    { os: 'windows', known: [], reported: ['windows-session', 'windows-encoders'], signIn: true },
  ])('shows only the checks available on $os before and after a connection', ({ os, known, reported, signIn }) => {
    const [state, setState] = createSignal<'waiting' | 'failed' | 'connected'>('waiting')
    const failure = 'LeapMux Computer Use ended (exit code 0xC0000005, access violation).'
    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, {
          os,
          companionInstalled: true,
          companionConnected: state() === 'connected',
          virtualModeAvailable: os === 'linux',
          virtualBackend: os === 'linux' ? 'sway' : '',
          diagnostics: state() === 'failed' ? [failure] : [],
          effectivePolicy: ComputerPolicyMode.CONTROL,
        })}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.PREFLIGHT })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))
    const rows = () => screen.getAllByRole('listitem').map(row => row.dataset.testid)
    const expected = ['companion-installed', 'companion-connected', ...known].map(id => `computer-check-${id}`)
    const connection = () => screen.getByTestId('computer-check-companion-connected')
    expect(rows()).toEqual(expected)
    expect(connection().textContent.includes('Sign in')).toBe(signIn)

    setState('failed')
    expect(rows()).toEqual(expected)
    expect(connection()).toHaveTextContent('Not connected to this Worker.')
    expect(screen.getByTestId('computer-preflight-diagnostics')).toHaveTextContent(failure)
    expect(screen.getByTestId('computer-preflight-checklist')).not.toHaveTextContent(/sign in|JPEG|no hardware encoder/i)

    setState('connected')
    expect(rows()).toEqual([...expected, ...reported.map(id => `computer-check-${id}`)])
    expect(connection()).toHaveAttribute('data-ok', 'true')
    expect(screen.queryByTestId('computer-preflight-diagnostics')).toBeNull()
  })

  it('keeps the software encoder that the Linux Worker found before connection', () => {
    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, { os: 'linux', openh264Available: true })}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.PREFLIGHT })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.getByTestId('computer-check-linux-encoders')).toHaveTextContent('Cisco OpenH264')
    expect(screen.queryByTestId('computer-check-linux-physical')).toBeNull()
  })

  it('renders Windows preflight checks without claiming privileged services', () => {
    const availability = create(ComputerAvailabilitySchema, {
      os: 'windows',
      companionInstalled: true,
      companionConnected: true,
      screenRecordingGranted: true,
      accessibilityGranted: true,
      hwEncoders: ['mf_h264'],
      effectivePolicy: ComputerPolicyMode.CONTROL,
    })
    const state = create(ComputerStateSchema, {
      tabId: 'comp-win',
      status: ComputerSessionStatus.OFFLINE,
      effectivePolicy: ComputerPolicyMode.CONTROL,
    })

    render(() => (
      <StatusView
        availability={availability}
        state={state}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))

    expect(screen.getByTestId('computer-status-preflight')).toHaveTextContent('Windows Computer Use setup')
    expect(screen.getByTestId('computer-check-windows-session')).toHaveAttribute('data-ok', 'true')
    expect(screen.getByTestId('computer-check-windows-encoders')).toHaveAttribute('data-ok', 'true')
    expect(screen.getByTestId('computer-check-windows-encoders')).toHaveTextContent('mf_h264')
  })

  it('shows POLICY_DISABLED with copyable local opt-in command', async () => {
    const availability = create(ComputerAvailabilitySchema, {
      os: 'darwin',
      companionInstalled: true,
      companionConnected: false,
      effectivePolicy: ComputerPolicyMode.OFF,
      localOptInCeiling: ComputerPolicyMode.OFF,
    })
    const state = create(ComputerStateSchema, {
      tabId: 'comp-off',
      status: ComputerSessionStatus.OFFLINE,
      effectivePolicy: ComputerPolicyMode.OFF,
      blockedReason: ComputerBlockedReason.POLICY_DISABLED,
    })

    render(() => (
      <StatusView
        availability={availability}
        state={state}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))

    expect(screen.getByTestId('computer-policy-disabled-message')).toHaveTextContent('let agents see and control the screen')
    expect(screen.getByTestId('computer-enable-command')).toHaveTextContent('leapmux daemon worker computer enable --mode control')

    fireEvent.click(screen.getByTestId('computer-enable-command-copy'))
    expect(copyTextToClipboard).toHaveBeenCalledWith('leapmux daemon worker computer enable --mode control')
  })

  it('adds its options to the command that the Worker states, which can carry a data directory', () => {
    const command = 'leapmux daemon worker computer enable --data-dir /srv/solo/worker'
    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, { effectivePolicy: ComputerPolicyMode.OFF, enableCommand: command })}
        state={undefined}
        connection="error"
        connectionError="Computer Use is disabled"
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.getByTestId('computer-enable-command')).toHaveTextContent(`${command} --mode control`)
    fireEvent.click(screen.getByTestId('computer-enable-command-copy'))
    expect(copyTextToClipboard).toHaveBeenCalledExactlyOnceWith(`${command} --mode control`)
    cleanup()

    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, { os: 'linux', companionConnected: true, effectivePolicy: ComputerPolicyMode.CONTROL, enableCommand: command })}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.PREFLIGHT, effectivePolicy: ComputerPolicyMode.CONTROL })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.getByTestId('computer-check-linux-encoders')).toHaveTextContent(`${command} --allow-openh264-download=true`)
  })

  it('shows connecting and error views when no session state exists yet', () => {
    const onCheckAgain = vi.fn()
    const { unmount } = render(() => (
      <StatusView
        availability={undefined}
        state={undefined}
        connection="connecting"
        connectionError={undefined}
        onCheckAgain={onCheckAgain}
      />
    ))
    expect(screen.getByTestId('computer-status-connecting')).toBeInTheDocument()
    unmount()

    render(() => (
      <StatusView
        availability={undefined}
        state={undefined}
        connection="error"
        connectionError="media channel unavailable"
        onCheckAgain={onCheckAgain}
      />
    ))
    expect(screen.getByTestId('computer-status-error')).toHaveTextContent('media channel unavailable')
    fireEvent.click(screen.getByTestId('computer-check-again'))
    expect(onCheckAgain).toHaveBeenCalledOnce()
  })

  it.each([
    ['a reason that ends with a period', 'The computer stream ended.', 'The computer stream ended.'],
    ['a reason without a period', 'media channel unavailable', 'media channel unavailable'],
    ['no reason', undefined, 'The connection failed'],
  ])('shows %s apart from the announcement of the next try', (_name, connectionError, shown) => {
    render(() => (
      <StatusView
        availability={undefined}
        state={undefined}
        connection="error"
        connectionError={connectionError}
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.getByText(shown)).toBeInTheDocument()
    expect(screen.getByText('Trying again…')).toBeInTheDocument()
  })

  it.each([
    [true, 'Installed on this Worker.'],
    [false, 'Install LeapMux Computer Use on this Worker.'],
  ])('identifies the companion by its product name while installed is %s', (companionInstalled, detail) => {
    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, { os: 'linux', companionInstalled, effectivePolicy: ComputerPolicyMode.CONTROL })}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.PREFLIGHT, effectivePolicy: ComputerPolicyMode.CONTROL })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.getByTestId('computer-check-companion-installed')).toHaveTextContent(detail)
    expect(screen.getByTestId('computer-status-preflight')).not.toHaveTextContent(/leapmux-computer-use|companion/i)
  })

  it.each([
    ['', 'Desktop Computer Use setup'],
    ['freebsd', 'freebsd Computer Use setup'],
  ])('gives the setup of the system "%s" a title', (os, title) => {
    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, { os, effectivePolicy: ComputerPolicyMode.CONTROL })}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.PREFLIGHT, effectivePolicy: ComputerPolicyMode.CONTROL })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.getByRole('heading', { name: title })).toBeInTheDocument()
  })

  it.each([
    ['record the screen', { accessibilityGranted: true, screenRecordingHelp: 'Turn on the synthetic switch' }, 'computer-check-macos-screen-recording'],
    ['control applications', { screenRecordingGranted: true, accessibilityHelp: 'Turn on the synthetic switch' }, 'computer-check-macos-accessibility'],
  ])('shows the checklist and the reason once when a missing permission to %s stops the start', (_name, granted, check) => {
    const [error, setError] = createSignal('Turn on the synthetic switch')
    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, {
          os: 'darwin',
          companionInstalled: true,
          companionConnected: true,
          effectivePolicy: ComputerPolicyMode.CONTROL,
          ...granted,
        })}
        state={undefined}
        connection="error"
        connectionError={error()}
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.getByTestId('computer-status-preflight')).toBeInTheDocument()
    expect(screen.getByTestId(check)).toHaveAttribute('data-ok', 'false')
    expect(screen.getByTestId(check)).toHaveTextContent('Turn on the synthetic switch.')
    expect(screen.queryByTestId('computer-status-start-error')).toBeNull()
    setError('macOS stopped the capture')
    expect(screen.getByTestId('computer-status-start-error')).toHaveTextContent('macOS stopped the capture')
    expect(screen.queryByTestId('computer-status-error')).toBeNull()
  })

  it('leaves an active session uncovered, also when the availability is out of date', () => {
    render(() => (
      <StatusView
        availability={create(ComputerAvailabilitySchema, { os: 'darwin', companionConnected: true, effectivePolicy: ComputerPolicyMode.OFF })}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.ACTIVE, effectivePolicy: ComputerPolicyMode.CONTROL })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    ))
    expect(screen.queryByTestId('computer-status-preflight')).toBeNull()
  })
})

it.each([
  ['', true],
  [' --data-dir \'/srv/worker dir\'', true],
  [' --data-dir /srv/owner', true],
  [' --data-dir /srv/a;unrelated', false],
  [' --data-dir \'x\' && other', false],
  ['\nother', false],
] as const)('limits the command to the Worker directory (%s)', (args, allowed) => {
  const open = vi.fn()
  const check = vi.fn()
  const [visible, setVisible] = createSignal(true)
  const enableCommand = `leapmux daemon worker computer enable${args}`
  render(() => (
    <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
      <StatusView
        tabId="source"
        workerId="worker"
        onScreen={visible()}
        availability={create(ComputerAvailabilitySchema, { os: 'linux', enableCommand, effectivePolicy: ComputerPolicyMode.OFF })}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.OFFLINE, effectivePolicy: ComputerPolicyMode.OFF })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={check}
      />
    </CommandTerminalContext.Provider>
  ))
  const run = screen.queryByRole('button', { name: 'Run in Terminal' })
  if (!allowed) {
    expect(run).toBeNull()
    return
  }
  fireEvent.click(run!)
  expect(open).toHaveBeenCalledExactlyOnceWith({ tabId: 'source', workerId: 'worker', title: 'Computer Setup' }, `${enableCommand} --mode control`, expect.objectContaining({ onSettled: expect.any(Function) }))
  setVisible(false)
  expect(check).not.toHaveBeenCalled()
  setVisible(true)
  expect(check).toHaveBeenCalledOnce()
  // Beside a floating terminal the page stays visible, so the terminal tells it to check.
  open.mock.calls[0]![2].onSettled()
  expect(check).toHaveBeenCalledTimes(2)
})

it.each(['jo', 'jo;bad'])('runs the video command and only a simple account argument for keyboard access (%s)', (account) => {
  const open = vi.fn()
  const command = `sudo usermod -aG input ${account}`
  render(() => (
    <CommandTerminalContext.Provider value={{ canOpen: () => true, open }}>
      <StatusView
        tabId="source"
        workerId="worker"
        availability={create(ComputerAvailabilitySchema, {
          os: 'linux',
          enableCommand: 'leapmux daemon worker computer enable',
          effectivePolicy: ComputerPolicyMode.CONTROL,
          companionConnected: true,
          physicalUnavailableReason: 'No keyboard',
          linuxInputSetup: { command, steps: ['Join `input`.', 'Step two', 'Step three'] },
        })}
        state={create(ComputerStateSchema, { status: ComputerSessionStatus.PREFLIGHT, mode: ComputerSessionMode.PHYSICAL, effectivePolicy: ComputerPolicyMode.CONTROL })}
        connection="open"
        connectionError={undefined}
        onCheckAgain={vi.fn()}
      />
    </CommandTerminalContext.Provider>
  ))
  expect(screen.getByText('input').tagName).toBe('CODE')
  const buttons = screen.getAllByRole('button', { name: 'Run in Terminal' })
  expect(buttons).toHaveLength(account === 'jo' ? 2 : 1)
  for (const button of buttons)
    fireEvent.click(button)
  if (account === 'jo')
    expect(open).toHaveBeenCalledWith(expect.objectContaining({ workerId: 'worker' }), command, expect.objectContaining({ onSettled: expect.any(Function) }))
  expect(open).toHaveBeenCalledWith(expect.objectContaining({ workerId: 'worker' }), 'leapmux daemon worker computer enable --allow-openh264-download=true', expect.objectContaining({ onSettled: expect.any(Function) }))
})
