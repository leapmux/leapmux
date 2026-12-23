/// <reference types="vitest/globals" />
import type { Timestamp } from '@bufbuild/protobuf/wkt'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import * as platformBridgeModule from '~/api/platformBridge'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred } from '~/test-support/async'

import { RegisterWorkerDialog } from './RegisterWorkerDialog'

// Mocks ----------------------------------------------------------------

const requestedAt = new Date('2026-12-23T05:05:09Z')
const mockEmail = vi.fn<(args: { command: string }) => Promise<unknown>>()
const mockGetApproval = vi.fn<(args: { userCode: string }) => Promise<{ ipAddress: string, requestedAt?: Timestamp, fromHubComputer?: boolean }>>()
const mockApprove = vi.fn<(args: { userCode: string }) => Promise<unknown>>()
const mockDeny = vi.fn<(args: { userCode: string }) => Promise<unknown>>()

vi.mock('~/api/clients', () => ({
  workerClient: {
    emailRegistrationInstructions: (...a: Parameters<typeof mockEmail>) => mockEmail(...a),
    getRegistrationApproval: (...a: Parameters<typeof mockGetApproval>) => mockGetApproval(...a),
    approveRegistration: (...a: Parameters<typeof mockApprove>) => mockApprove(...a),
    denyRegistration: (...a: Parameters<typeof mockDeny>) => mockDeny(...a),
  },
}))

const mockAuthUser = vi.fn<() => { email?: string, emailVerified?: boolean } | null>()
vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    user: () => mockAuthUser(),
    loading: () => false,
    login: vi.fn(),
    logout: vi.fn(),
    setAuth: vi.fn(),
    isAuthenticated: () => mockAuthUser() != null,
  }),
}))

const mockSoloMode = vi.fn<() => boolean>()
const mockWorkerHubUrl = vi.fn<() => string>()
const mockEmailEnabled = vi.fn<() => boolean>()
vi.mock('~/lib/systemInfo', () => ({
  isSoloMode: () => mockSoloMode(),
  getWorkerHubUrl: () => mockWorkerHubUrl(),
  isEmailEnabled: () => mockEmailEnabled(),
  isSystemInfoLoaded: () => true,
  isCaptchaEnabled: () => false,
}))

const mockHubOrigin = vi.fn<() => string>()
vi.mock('~/lib/hubSite', () => ({
  hubOrigin: () => mockHubOrigin(),
}))

// Helpers --------------------------------------------------------------

beforeAll(() => {
  // jsdom doesn't implement <dialog> — Dialog calls showModal()/close() so
  // we must stub them to make/unmake the open attribute (matches the
  // pattern other dialog specs in this repo use, e.g. AddTunnelDialog).
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  })

  // Stub clipboard so useCopyButton can succeed.
  Object.defineProperty(navigator, 'clipboard', {
    value: {
      writeText: vi.fn().mockResolvedValue(undefined),
    },
    configurable: true,
  })
  // jsdom defaults window.location.origin to about:blank in some setups —
  // override so the rendered command embeds a stable hub URL.
  Object.defineProperty(window, 'location', {
    value: { ...window.location, origin: 'http://hub.test' },
    configurable: true,
  })
})

beforeEach(() => {
  vi.clearAllMocks()
  mockAuthUser.mockReturnValue({ email: 'me@example.com', emailVerified: true })
  mockSoloMode.mockReturnValue(false)
  mockWorkerHubUrl.mockReturnValue('')
  mockEmailEnabled.mockReturnValue(true)
  mockHubOrigin.mockReturnValue('http://hub.test')
  mockGetApproval.mockResolvedValue({
    ipAddress: '203.0.113.7',
    requestedAt: timestampFromDate(requestedAt),
  })
  mockApprove.mockResolvedValue({})
  mockDeny.mockResolvedValue({})
  mockEmail.mockResolvedValue({})
})

afterEach(() => {
  vi.useRealTimers()
})

function renderDialog(onClose = vi.fn()) {
  const { unmount } = render(() => <RegisterWorkerDialog onClose={onClose} />)
  return { onClose, unmount }
}

// Tests ----------------------------------------------------------------

describe('RegisterWorkerDialog', () => {
  it('refuses email and omits copy actions when command validation fails', async () => {
    mockWorkerHubUrl.mockReturnValue('https://hub.test/unsafe\nendpoint')
    renderDialog()
    await screen.findByText('The Hub address cannot form a safe command. Check the Hub configuration.')
    const email = screen.getByTestId('email-registration-instructions')
    expect(email).toBeDisabled()
    fireEvent.click(email)
    expect(screen.queryByTestId('copy-registration-command')).not.toBeInTheDocument()
    expect(screen.queryByTestId('copy-start-command')).not.toBeInTheDocument()
    expect(mockEmail).not.toHaveBeenCalled()
    expect(navigator.clipboard.writeText).not.toHaveBeenCalled()
  })

  it('renders a command that holds no secret', async () => {
    renderDialog()
    expect((await screen.findByTestId('registration-command')).textContent).toBe('leapmux daemon worker register --hub \'http://hub.test\'')
  })

  it('shows the hub origin in the registration command in remote mode', async () => {
    mockHubOrigin.mockReturnValue('https://hub.example.com')
    renderDialog()

    const block = await screen.findByTestId('registration-command')
    expect(block.textContent).toContain('https://hub.example.com')
  })

  it('copies the rendered command to the clipboard', async () => {
    renderDialog()
    const writeText = navigator.clipboard.writeText as ReturnType<typeof vi.fn>

    await screen.findByTestId('registration-command')
    fireEvent.click(screen.getByRole('button', { name: 'Copy the Registration Command' }))

    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(
        'leapmux daemon worker register --hub \'http://hub.test\'',
      )
    })
  })

  it('copies the start command separately', async () => {
    renderDialog()
    await screen.findByTestId('start-command')
    expect(screen.getByText('3. Start the Worker.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Copy the Start Command' }))
    await waitFor(() => expect(navigator.clipboard.writeText).toHaveBeenCalledWith('leapmux daemon worker start'))
    expect(navigator.clipboard.writeText).toHaveBeenCalledOnce()
  })

  it('copies and emails the selected PowerShell command with literal apostrophes', async () => {
    mockWorkerHubUrl.mockReturnValue('unix:/tmp/a\'s hub.sock')
    renderDialog()
    await screen.findByTestId('registration-command')
    fireEvent.click(screen.getByRole('radio', { name: 'PowerShell' }))
    const command = screen.getByTestId('registration-command').textContent!
    expect(command).toContain('System.Diagnostics.ProcessStartInfo')
    expect(command).toContain(`$info.Arguments = 'daemon worker register --hub "unix:/tmp/a''s hub.sock"'`)
    fireEvent.click(screen.getByTestId('copy-registration-command'))
    await waitFor(() => expect(navigator.clipboard.writeText).toHaveBeenCalledWith(command))
    fireEvent.click(screen.getByTestId('email-registration-instructions'))
    await waitFor(() => expect(mockEmail).toHaveBeenCalledWith({ command }))
  })

  it('disables the email button when the user has no verified email', async () => {
    mockAuthUser.mockReturnValue({ email: 'me@example.com', emailVerified: false })
    renderDialog()

    const btn = await screen.findByTestId('email-registration-instructions') as HTMLButtonElement
    expect(btn.disabled).toBe(true)
    fireEvent.click(btn)
    expect(mockEmail).not.toHaveBeenCalled()
  })

  it('hides the email button entirely in solo mode', async () => {
    // Solo mode: bootstrapped user has no email and no SMTP is configured.
    // A disabled button with a "verify your email" tooltip would be
    // misleading, so the button is omitted from the action row.
    mockSoloMode.mockReturnValue(true)
    renderDialog()

    await screen.findByTestId('registration-command')
    expect(screen.queryByTestId('email-registration-instructions')).toBeNull()
  })

  it('hides the email button when the hub has no SMTP configured', async () => {
    // Hub mode without smtp_host: the corresponding RPC returns
    // FailedPrecondition. Surfacing a disabled-on-the-frontend button
    // would just confuse users — match the solo-mode behavior and omit
    // the button entirely.
    mockEmailEnabled.mockReturnValue(false)
    renderDialog()

    await screen.findByTestId('registration-command')
    expect(screen.queryByTestId('email-registration-instructions')).toBeNull()
  })

  it('uses the hub-advertised worker URL when present (desktop unix-socket case)', async () => {
    // The desktop app's webview origin is `tauri://localhost`, which is
    // unusable as a `--hub` value. The backend reports the actual local
    // listener URL (unix:/...) and the dialog must prefer it.
    mockWorkerHubUrl.mockReturnValue('unix:/tmp/leapmux-hub.sock')
    renderDialog()

    const block = await screen.findByTestId('registration-command')
    expect(block.textContent).toContain('--hub \'unix:/tmp/leapmux-hub.sock\'')
    expect(block.textContent).not.toContain('hub.test')
  })

  it('sends the email and reports the destination on success', async () => {
    renderDialog()
    const btn = await screen.findByTestId('email-registration-instructions')

    fireEvent.click(btn)

    await waitFor(() => {
      expect(mockEmail).toHaveBeenCalledWith({
        command: 'leapmux daemon worker register --hub \'http://hub.test\'',
      })
    })
    expect(btn).toHaveTextContent('Sent')
    expect(btn).toBeDisabled()
    expect(await screen.findByTestId('email-registration-sent')).toHaveTextContent('Sent to me@example.com')
  })

  it('shows the ssh shortcut footer button when onConnectSsh is provided', async () => {
    const onConnectSsh = vi.fn()
    render(() => <RegisterWorkerDialog onClose={vi.fn()} onConnectSsh={onConnectSsh} />)

    const btn = await screen.findByTestId('register-worker-connect-ssh')
    expect(btn).toHaveTextContent('Connect over SSH Instead…')
    fireEvent.click(btn)
    expect(onConnectSsh).toHaveBeenCalledOnce()
  })

  it('hides the ssh shortcut footer button when onConnectSsh is omitted', async () => {
    renderDialog()
    await screen.findByTestId('registration-command')
    expect(screen.queryByTestId('register-worker-connect-ssh')).not.toBeInTheDocument()
    expect(screen.getByTestId('register-worker-ssh-hint')).toHaveTextContent('Once a Worker is online, you can also connect remote machines over SSH.')
  })

  it('shows the inline local-worker offer on desktop distributed unless opened from returnToSsh', async () => {
    const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue({
      mode: 'tauri-desktop-distributed',
      tunnels: true,
      localWorker: true,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: false,
      sshInteractiveAuth: true,
      seeThroughWindow: false,
    })
    const statusSpy = vi.spyOn(platformBridgeModule.platformBridge, 'localWorkerStatus').mockReturnValue({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
    })
    const getStatusSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getLocalWorkerStatus').mockResolvedValue({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
    })

    try {
      const normal = render(() => <RegisterWorkerDialog onClose={vi.fn()} />)
      expect(await screen.findByTestId('register-worker-local-offer')).toHaveTextContent('Use this computer instead?')
      normal.unmount()

      render(() => <RegisterWorkerDialog returnToSsh={true} onClose={vi.fn()} />)
      await screen.findByTestId('registration-command')
      expect(screen.queryByTestId('register-worker-local-offer')).not.toBeInTheDocument()
    }
    finally {
      capsSpy.mockRestore()
      statusSpy.mockRestore()
      getStatusSpy.mockRestore()
    }
  })

  it('shows a non-dismissing ssh-ready banner and Continue to SSH button when opened from SshHostDialog', async () => {
    const onClose = vi.fn()
    const onContinueToSsh = vi.fn()
    const [gateways, setGateways] = createSignal<SshGatewayWorker[]>([])

    render(() => (
      <RegisterWorkerDialog
        workers={[]}
        sshGatewayWorkers={gateways()}
        returnToSsh={true}
        onContinueToSsh={onContinueToSsh}
        onClose={onClose}
      />
    ))

    await screen.findByTestId('registration-command')
    expect(screen.queryByTestId('register-worker-online-banner')).not.toBeInTheDocument()
    expect(screen.queryByTestId('register-worker-continue-ssh')).not.toBeInTheDocument()

    setGateways([
      { id: 'gw-1', name: 'build-box' },
    ])

    expect(await screen.findByTestId('register-worker-online-banner')).toHaveTextContent('build-box is online and ready for SSH.')
    expect(onClose).not.toHaveBeenCalled()

    const continueBtn = screen.getByTestId('register-worker-continue-ssh')
    expect(continueBtn).toHaveTextContent('Continue to SSH')
    fireEvent.click(continueBtn)
    expect(onContinueToSsh).toHaveBeenCalledOnce()
  })

  it('announces a newly registered online worker without auto-closing and ignores pre-existing reconnects', async () => {
    const onClose = vi.fn()
    const existingOffline = create(WorkerSchema, { id: 'w-old', online: false })
    const [workers, setWorkers] = createSignal<Worker[]>([existingOffline])
    const infoSpy = vi.spyOn(workerInfoStore, 'workerInfo').mockImplementation(id => (id === 'w-new'
      ? {
          name: 'gpu-node',
          os: 'linux',
          arch: 'amd64',
          homeDir: '/home/dev',
          version: '0.5.0',
          commitHash: '',
          buildTime: '',
          updatedAt: 0,
        }
      : null))

    try {
      render(() => (
        <RegisterWorkerDialog
          workers={workers()}
          sshGatewayWorkers={[]}
          onClose={onClose}
        />
      ))
      await screen.findByTestId('registration-command')

      // Pre-existing offline worker reconnecting must not trigger the new-worker banner.
      setWorkers([
        create(WorkerSchema, { id: 'w-old', online: true }),
      ])
      expect(screen.queryByTestId('register-worker-online-banner')).not.toBeInTheDocument()

      // Brand-new worker ID coming online surfaces a non-dismissing banner.
      setWorkers([
        create(WorkerSchema, { id: 'w-old', online: true }),
        create(WorkerSchema, { id: 'w-new', online: true }),
      ])
      expect(await screen.findByTestId('register-worker-online-banner')).toHaveTextContent('gpu-node is online.')
      expect(onClose).not.toHaveBeenCalled()
    }
    finally {
      infoSpy.mockRestore()
    }
  })

  it('updates POSIX, PowerShell, and emailed commands when a worker name is typed', async () => {
    render(() => <RegisterWorkerDialog onClose={vi.fn()} />)
    const cmdEl = await screen.findByTestId('registration-command')
    expect(cmdEl.textContent).not.toContain('--name')

    const input = screen.getByTestId('register-worker-name-input')
    fireEvent.input(input, {
      target: { value: '  GPU   Box  ' },
    })
    expect(cmdEl.textContent).toContain(`--name 'GPU Box'`)

    fireEvent.click(screen.getByRole('radio', { name: 'PowerShell' }))
    expect(cmdEl.textContent).toContain(`--name "GPU Box"`)

    fireEvent.click(screen.getByRole('radio', { name: 'POSIX' }))
    fireEvent.click(screen.getByTestId('email-registration-instructions'))
    await waitFor(() => expect(mockEmail).toHaveBeenCalledOnce())
    expect(mockEmail.mock.calls[0]?.[0]).toMatchObject({
      command: expect.stringContaining(`--name 'GPU Box'`),
    })

    // Editing the name after sending email allows resending with the updated name.
    fireEvent.input(input, {
      target: { value: 'GPU Box 2' },
    })
    expect(screen.queryByTestId('email-registration-sent')).not.toBeInTheDocument()
    expect(screen.getByTestId('email-registration-instructions')).not.toBeDisabled()

    // Editing the name while an email send is in flight prevents marking the edited command as sent.
    let resolveInflight!: () => void
    mockEmail.mockImplementationOnce(() => new Promise<void>((r) => {
      resolveInflight = r
    }))
    fireEvent.click(screen.getByTestId('email-registration-instructions'))
    await waitFor(() => expect(mockEmail).toHaveBeenCalledTimes(2))
    fireEvent.input(input, {
      target: { value: 'GPU Box 3' },
    })
    resolveInflight()
    await waitFor(() => expect(screen.getByTestId('email-registration-instructions')).not.toBeDisabled())
    expect(screen.queryByTestId('email-registration-sent')).not.toBeInTheDocument()
  })

  describe('the approval of a code', () => {
    const type = (value: string) => fireEvent.input(screen.getByTestId('registration-code-input'), {
      target: { value },
    })

    it('shows the machine of a complete code, and approves it', async () => {
      renderDialog()
      type('abc-23')
      expect(mockGetApproval).not.toHaveBeenCalled()
      type('abc-234')
      expect(await screen.findByTestId('registration-approval')).toHaveTextContent(`A machine at 203.0.113.7 asked at ${formatLocalDateTime(requestedAt)}.`)
      expect(screen.getByTestId('registration-approval')).toHaveTextContent('Approve only a command that you ran yourself.')
      expect(mockGetApproval).toHaveBeenCalledExactlyOnceWith({ userCode: 'ABC234' })
      expect(mockApprove).not.toHaveBeenCalled()

      fireEvent.click(screen.getByTestId('approve-registration'))
      expect(await screen.findByTestId('registration-decision')).toHaveTextContent('Approved.')
      expect(mockApprove).toHaveBeenCalledExactlyOnceWith({ userCode: 'ABC234' })
      expect(screen.queryByTestId('approve-registration')).not.toBeInTheDocument()
    })

    it('denies a machine', async () => {
      renderDialog()
      type('ABC234')
      fireEvent.click(await screen.findByTestId('deny-registration'))
      expect(await screen.findByTestId('registration-decision')).toHaveTextContent('Denied.')
      expect(mockDeny).toHaveBeenCalledExactlyOnceWith({ userCode: 'ABC234' })
      expect(mockApprove).not.toHaveBeenCalled()
    })

    it('states that the computer of the Hub asked only when the Hub says so', async () => {
      mockGetApproval.mockResolvedValue({
        ipAddress: '',
        requestedAt: timestampFromDate(requestedAt),
        fromHubComputer: true,
      })
      renderDialog()
      type('ABC234')
      expect(await screen.findByTestId('registration-approval')).toHaveTextContent(`The computer that runs the Hub asked at ${formatLocalDateTime(requestedAt)}.`)
      expect(screen.getByTestId('registration-approval')).not.toHaveTextContent('unknown address')
    })

    // The Hub knows no address when a reverse proxy does not state it. The machine can
    // be anywhere then, so the text must not call it the computer of the Hub.
    it('states that the address is unknown when the Hub does not know it', async () => {
      mockGetApproval.mockResolvedValue({
        ipAddress: '',
        requestedAt: timestampFromDate(requestedAt),
        fromHubComputer: false,
      })
      renderDialog()
      type('ABC234')
      const request = await screen.findByTestId('registration-approval')
      expect(request).toHaveTextContent(`A machine at an unknown address asked at ${formatLocalDateTime(requestedAt)}.`)
      expect(request).toHaveTextContent('A reverse proxy forwarded the request, and the Hub cannot read the address of the machine.')
      expect(request).not.toHaveTextContent('computer')
    })

    // The Hub counts wrong codes, and it stops the user after a few.
    it('sends a wrong code once, however its form changes', async () => {
      mockGetApproval.mockRejectedValue(new ConnectError('no machine waits with this code', Code.NotFound))
      renderDialog()
      type('ABC234')
      expect(await screen.findByTestId('registration-code-error')).toHaveTextContent('no machine waits with this code')
      type('ABC-234')
      type('abc-234 ')
      expect(mockGetApproval).toHaveBeenCalledOnce()
      expect(screen.getByTestId('registration-code-error')).toBeInTheDocument()
      expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
      type('ABC-23')
      expect(screen.queryByTestId('registration-code-error')).not.toBeInTheDocument()
    })

    it('looks the same code up again after a failure that says nothing about the code', async () => {
      mockGetApproval.mockRejectedValueOnce(new ConnectError('the Hub is unreachable', Code.Unavailable))
      renderDialog()
      type('abc-234')
      expect(await screen.findByTestId('registration-code-error')).toHaveTextContent('the Hub is unreachable')
      fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
      expect(await screen.findByTestId('registration-approval')).toHaveTextContent('A machine at 203.0.113.7')
      expect(mockGetApproval.mock.calls).toEqual([
        [
          { userCode: 'ABC234' },
        ],
        [
          { userCode: 'ABC234' },
        ],
      ])
      expect(screen.queryByTestId('registration-code-error')).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
    })

    it('keeps the request after a refused approval, so that the user can try again', async () => {
      mockApprove.mockRejectedValueOnce(new ConnectError('verify your identity', Code.FailedPrecondition))
      renderDialog()
      type('ABC234')
      fireEvent.click(await screen.findByTestId('approve-registration'))
      expect(await screen.findByTestId('registration-code-error')).toHaveTextContent('verify your identity')
      fireEvent.click(screen.getByTestId('approve-registration'))
      expect(await screen.findByTestId('registration-decision')).toHaveTextContent('Approved.')
      expect(screen.queryByTestId('registration-code-error')).not.toBeInTheDocument()
    })

    it('ignores a slow answer for an earlier code', async () => {
      const slow = deferred<Awaited<ReturnType<typeof mockGetApproval>>>()
      mockGetApproval.mockReturnValueOnce(slow.promise).mockResolvedValueOnce({ ipAddress: '192.0.2.4' })
      renderDialog()
      type('AAA222')
      type('BBB333')
      expect(await screen.findByTestId('registration-approval')).toHaveTextContent('A machine at 192.0.2.4 asked.')
      slow.resolve({ ipAddress: '198.51.100.1' })
      await new Promise(resolve => setImmediate(resolve))
      expect(screen.getByTestId('registration-approval')).not.toHaveTextContent('198.51.100.1')
    })

    it('leaves out the command that the user of a link already ran', async () => {
      render(() => <RegisterWorkerDialog approvalCode="ABC-234" onClose={vi.fn()} />)
      expect(await screen.findByTestId('registration-approval')).toBeInTheDocument()
      expect(mockGetApproval).toHaveBeenCalledExactlyOnceWith({ userCode: 'ABC234' })
      expect(mockApprove).not.toHaveBeenCalled()
      expect(screen.getByTestId('registration-code-input')).toHaveValue('ABC-234')
      expect(screen.queryByTestId('registration-command')).not.toBeInTheDocument()
      expect(screen.queryByTestId('email-registration-instructions')).not.toBeInTheDocument()
      expect(screen.getByTestId('start-command')).toHaveTextContent('leapmux daemon worker start')
    })
  })
})
