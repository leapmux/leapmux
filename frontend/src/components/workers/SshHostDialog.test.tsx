/// <reference types="vitest/globals" />
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshBinarySource,
  SshConfigHostSchema,
  SshErrorCode,
  SshHostConfigSchema,
  SshHostSchema,
  SshHostStage,
  SshHostState,
  SshHostStatusSchema,
  SshTestResultSchema,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { SshHostDialog } from './SshHostDialog'

const mockBackend = vi.hoisted(() => vi.fn<() => 'hub' | 'desktop' | 'unavailable'>(() => 'hub'))
const mockDiscover = vi.hoisted(() => vi.fn())
const mockTest = vi.hoisted(() => vi.fn())
const mockCreate = vi.hoisted(() => vi.fn())
const mockUpdate = vi.hoisted(() => vi.fn())
const mockConnect = vi.hoisted(() => vi.fn())
const mockList = vi.hoisted(() => vi.fn())

vi.mock('~/api/sshHosts', () => ({
  sshHostsBackend: () => mockBackend(),
  discoverSshConfigHosts: (...a: unknown[]) => mockDiscover(...a),
  testSshHost: (...a: unknown[]) => mockTest(...a),
  createSshHost: (...a: unknown[]) => mockCreate(...a),
  updateSshHost: (...a: unknown[]) => mockUpdate(...a),
  connectSshHost: (...a: unknown[]) => mockConnect(...a),
  listSshHosts: (...a: unknown[]) => mockList(...a),
}))

beforeAll(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  })
})

function makeHost(overrides: {
  id?: string
  target?: string
  displayName?: string
  workerId?: string
  state?: SshHostState
  stage?: SshHostStage
  stageDetail?: string
  progressPercent?: number
  errorCode?: SshErrorCode
  errorMessage?: string
  hostKeyType?: string
  hostKeyFingerprint?: string
  transportMode?: SshTransportMode
  binarySource?: SshBinarySource
  forwardAgent?: boolean
  autoConnect?: boolean
  port?: number
} = {}): SshHost {
  return create(SshHostSchema, {
    id: overrides.id ?? 'ssh-1',
    workerId: overrides.workerId ?? '',
    config: create(SshHostConfigSchema, {
      target: overrides.target ?? 'gpu-box',
      displayName: overrides.displayName ?? '',
      port: overrides.port ?? 0,
      binarySource: overrides.binarySource ?? SshBinarySource.AUTO,
      transportMode: overrides.transportMode ?? SshTransportMode.AUTO,
      forwardAgent: overrides.forwardAgent ?? false,
      autoConnect: overrides.autoConnect ?? false,
    }),
    status: create(SshHostStatusSchema, {
      state: overrides.state ?? SshHostState.DISCONNECTED,
      stage: overrides.stage ?? SshHostStage.UNSPECIFIED,
      stageDetail: overrides.stageDetail ?? '',
      progressPercent: overrides.progressPercent ?? 0,
      errorCode: overrides.errorCode ?? SshErrorCode.UNSPECIFIED,
      errorMessage: overrides.errorMessage ?? '',
      hostKeyType: overrides.hostKeyType ?? '',
      hostKeyFingerprint: overrides.hostKeyFingerprint ?? '',
    }),
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  sshHostsStore.reset()
  mockBackend.mockReturnValue('hub')
  mockDiscover.mockResolvedValue({
    hosts: [
      create(SshConfigHostSchema, {
        alias: 'gpu-box',
        hostname: '10.0.0.42',
        user: 'alice',
        port: 22,
        proxyJump: 'bastion',
      }),
      create(SshConfigHostSchema, {
        alias: 'staging-ml',
        hostname: 'ml.internal',
        user: 'ubuntu',
        port: 0,
      }),
    ],
    sshAvailable: true,
    sshVersion: 'OpenSSH_9.6',
  })
  mockList.mockResolvedValue([])
})

describe('SshHostDialog', () => {
  it('discovers ssh config hosts, filters them, and fills target on click', async () => {
    const { container } = render(() => <SshHostDialog onClose={vi.fn()} />)

    expect(await screen.findByTestId('ssh-config-host-gpu-box')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-config-host-staging-ml')).toBeInTheDocument()
    expect(container.querySelector('select')).toBeNull()

    fireEvent.input(screen.getByTestId('ssh-config-filter'), {
      target: { value: 'gpu' },
    })
    expect(screen.getByTestId('ssh-config-host-gpu-box')).toBeInTheDocument()
    expect(screen.queryByTestId('ssh-config-host-staging-ml')).not.toBeInTheDocument()

    fireEvent.click(screen.getByTestId('ssh-config-host-gpu-box'))
    expect((screen.getByTestId('ssh-host-target-input') as HTMLInputElement).value).toBe('gpu-box')
  })

  it('displays a warning when ssh binary is unavailable', async () => {
    mockDiscover.mockResolvedValueOnce({
      hosts: [],
      sshAvailable: false,
      sshVersion: '',
    })
    render(() => <SshHostDialog onClose={vi.fn()} />)

    expect(await screen.findByTestId('ssh-binary-missing')).toHaveTextContent(/OpenSSH \(ssh\) was not found/)
  })

  it('shows unavailable callout when ssh backend is unavailable', () => {
    mockBackend.mockReturnValue('unavailable')
    render(() => <SshHostDialog onClose={vi.fn()} />)

    expect(screen.getByTestId('ssh-host-unavailable')).toHaveTextContent(/SSH host management is disabled on this Hub/)
    expect(screen.getByText('leapmux ssh connect <host>')).toBeInTheDocument()
    expect(mockDiscover).not.toHaveBeenCalled()
  })

  it('reveals advanced options with SSH bridge pill and forward-agent warning', async () => {
    render(() => <SshHostDialog onClose={vi.fn()} />)

    fireEvent.click(screen.getByTestId('ssh-host-advanced-toggle'))
    expect(screen.getByTestId('ssh-host-advanced-panel')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'SSH bridge' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Upload' })).toBeInTheDocument()

    expect(screen.queryByTestId('ssh-host-forward-agent-warning')).not.toBeInTheDocument()
    fireEvent.click(screen.getByTestId('ssh-host-forward-agent'))
    expect(screen.getByTestId('ssh-host-forward-agent-warning')).toHaveTextContent(/local SSH agent keys/)
  })

  it('tests connection and shows remote os, bootstrap status, and detected agents', async () => {
    mockTest.mockResolvedValueOnce(create(SshTestResultSchema, {
      reachable: true,
      remoteOs: 'linux',
      remoteArch: 'arm64',
      existingWorkerVersion: '',
      detectedAgents: ['claude', 'codex'],
    }))
    render(() => <SshHostDialog onClose={vi.fn()} />)

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-test-button'))

    expect(await screen.findByTestId('ssh-host-test-result')).toHaveTextContent(/linux arm64.*leapmux not installed/)
    expect(screen.getByTestId('ssh-host-detected-agents')).toHaveTextContent('Detected agents: claude, codex')
  })

  it('opens SshHostKeyDialog on HOST_KEY_UNKNOWN during connect, retries with exact fingerprint, and fires onConnected', async () => {
    const onClose = vi.fn()
    const onConnected = vi.fn()
    const unknownHost = makeHost({
      id: 'ssh-42',
      target: 'gpu-box',
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      errorMessage: 'unknown host key',
      hostKeyType: 'ssh-ed25519',
      hostKeyFingerprint: 'SHA256:pin1234',
    })
    const connectingHost = makeHost({
      id: 'ssh-42',
      target: 'gpu-box',
      state: SshHostState.CONNECTING,
      stage: SshHostStage.UPLOADING_BINARY,
      stageDetail: 'Uploading LeapMux...',
      progressPercent: 48,
    })
    const connectedHost = makeHost({
      id: 'ssh-42',
      target: 'gpu-box',
      workerId: 'wrk-42',
      state: SshHostState.CONNECTED,
    })

    mockCreate.mockResolvedValueOnce(unknownHost)
    mockList.mockResolvedValueOnce([unknownHost])
    mockConnect.mockResolvedValueOnce(connectingHost)
    mockList.mockResolvedValueOnce([connectingHost])

    render(() => <SshHostDialog onClose={onClose} onConnected={onConnected} />)

    fireEvent.input(screen.getByTestId('ssh-host-target-input'), {
      target: { value: 'gpu-box' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save-connect'))

    expect(await screen.findByTestId('ssh-host-key-dialog')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-fingerprint')).toHaveTextContent('SHA256:pin1234')

    fireEvent.click(screen.getByTestId('ssh-host-key-trust'))
    await waitFor(() => {
      expect(mockConnect).toHaveBeenCalledExactlyOnceWith({
        id: 'ssh-42',
        trustHostKey: true,
        expectedHostKeyFingerprint: 'SHA256:pin1234',
      })
    })
    expect(await screen.findByTestId('ssh-host-progress-stage')).toHaveTextContent('Uploading LeapMux... (48%)')

    // Store update arrives via live event -> transitions to CONNECTED.
    sshHostsStore.upsertHost(connectedHost)
    await waitFor(() => {
      expect(onConnected).toHaveBeenCalledExactlyOnceWith(connectedHost, 'wrk-42')
      expect(onClose).toHaveBeenCalledOnce()
    })
  })

  it('saves edits to an existing SSH host without running discovery', async () => {
    const existing = makeHost({
      id: 'ssh-9',
      target: 'build-arm',
      displayName: 'Build ARM',
      port: 2222,
      transportMode: SshTransportMode.BRIDGE,
    })
    const updated = makeHost({
      id: 'ssh-9',
      target: 'build-arm',
      displayName: 'Build ARM v2',
      port: 2222,
      transportMode: SshTransportMode.BRIDGE,
    })
    mockUpdate.mockResolvedValueOnce(updated)
    const onSaved = vi.fn()
    const onClose = vi.fn()

    render(() => <SshHostDialog existingHost={existing} onSaved={onSaved} onClose={onClose} />)

    expect(screen.getByText('Edit SSH host')).toBeInTheDocument()
    expect(mockDiscover).not.toHaveBeenCalled()
    expect(screen.getByTestId('ssh-host-advanced-panel')).toBeInTheDocument()

    fireEvent.input(screen.getByTestId('ssh-host-display-name-input'), {
      target: { value: 'Build ARM v2' },
    })
    fireEvent.click(screen.getByTestId('ssh-host-save'))

    await waitFor(() => {
      expect(mockUpdate).toHaveBeenCalledWith(expect.objectContaining({
        id: 'ssh-9',
        config: expect.objectContaining({
          target: 'build-arm',
          displayName: 'Build ARM v2',
          port: 2222,
          transportMode: SshTransportMode.BRIDGE,
        }),
      }))
      expect(onSaved).toHaveBeenCalledWith(updated)
      expect(onClose).toHaveBeenCalledOnce()
    })
  })
})
