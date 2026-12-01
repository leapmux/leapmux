/// <reference types="vitest/globals" />
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshErrorCode,
  SshHostConfigSchema,
  SshHostSchema,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { createSshConnectController } from './createSshConnectController'

const mockConnectSshHost = vi.fn()

vi.mock('~/api/sshHosts', () => ({
  connectSshHost: (...args: unknown[]) => mockConnectSshHost(...args),
  listSshHosts: vi.fn(async () => []),
  sshHostsBackend: vi.fn(() => 'hub'),
}))

function makeHost(overrides: {
  id?: string
  workerId?: string
  state?: SshHostState
  errorCode?: SshErrorCode
  errorMessage?: string
  fingerprint?: string
  knownHostsEntry?: string
} = {}): SshHost {
  return create(SshHostSchema, {
    id: overrides.id ?? 'host-1',
    workerId: overrides.workerId ?? '',
    config: create(SshHostConfigSchema, {
      target: 'devbox',
      displayName: 'Dev Box',
    }),
    status: create(SshHostStatusSchema, {
      state: overrides.state ?? SshHostState.DISCONNECTED,
      errorCode: overrides.errorCode ?? SshErrorCode.UNSPECIFIED,
      errorMessage: overrides.errorMessage ?? '',
      hostKeyType: 'ssh-ed25519',
      hostKeyFingerprint: overrides.fingerprint ?? '',
      hostKeyKnownHostsEntry: overrides.knownHostsEntry ?? '',
    }),
  })
}

async function flushMicrotasks(): Promise<void> {
  await Promise.resolve()
  await Promise.resolve()
}

describe('createSshConnectController', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sshHostsStore.reset()
  })

  afterEach(() => {
    sshHostsStore.reset()
  })

  it('ignores stale ERROR snapshot while connectSshHost is in flight', async () => {
    const staleError = makeHost({
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      fingerprint: 'SHA256:stale',
    })
    sshHostsStore.upsertHost(staleError)

    let resolveConnect!: (host: SshHost) => void
    mockConnectSshHost.mockReturnValue(new Promise<SshHost>((resolve) => {
      resolveConnect = resolve
    }))

    const onConnected = vi.fn()
    const onConnectError = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnected, onConnectError })
    })

    const connectPromise = controller.connect('host-1')
    await flushMicrotasks()

    expect(controller.startingHostId()).toBe('host-1')
    expect(controller.connectingHostId()).toBeNull()
    expect(controller.keyDialogHost()).toBeNull()
    expect(onConnectError).not.toHaveBeenCalled()

    resolveConnect(makeHost({ state: SshHostState.CONNECTING }))
    await connectPromise
    expect(controller.startingHostId()).toBeNull()
    expect(controller.connectingHostId()).toBe('host-1')

    sshHostsStore.upsertHost(makeHost({ state: SshHostState.CONNECTED, workerId: 'wrk-1' }))
    await flushMicrotasks()
    expect(controller.connectingHostId()).toBeNull()
    expect(onConnected).toHaveBeenCalledOnce()

    dispose()
  })

  it('opens key dialog on HOST_KEY_UNKNOWN and retries with pinned fingerprint on trustHostKey', async () => {
    const unknownHost = makeHost({
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      fingerprint: 'SHA256:fresh-fp',
      knownHostsEntry: '[10.0.0.42]:2222',
    })
    const connectedHost = makeHost({
      state: SshHostState.CONNECTED,
      workerId: 'wrk-42',
    })
    mockConnectSshHost
      .mockResolvedValueOnce(unknownHost)
      .mockResolvedValueOnce(connectedHost)

    const onConnected = vi.fn()
    const onRefetchHosts = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({
        requireWorkerId: true,
        onConnected,
        onRefetchHosts,
      })
    })

    await controller.connect('host-1')
    expect(controller.keyDialogHost()?.status?.hostKeyFingerprint).toBe('SHA256:fresh-fp')
    expect(controller.keyDialogHost()?.status?.hostKeyKnownHostsEntry).toBe('[10.0.0.42]:2222')

    await controller.trustHostKey(unknownHost, 'SHA256:fresh-fp')
    expect(mockConnectSshHost).toHaveBeenLastCalledWith({
      id: 'host-1',
      trustHostKey: true,
      expectedHostKeyFingerprint: 'SHA256:fresh-fp',
    })
    expect(controller.keyDialogHost()).toBeNull()
    expect(controller.keyDialogBusy()).toBe(false)
    expect(onConnected).toHaveBeenCalledExactlyOnceWith(connectedHost)
    expect(onRefetchHosts).toHaveBeenCalledTimes(2)

    dispose()
  })

  it('ignores in-flight trustHostKey settlement after root disposal', async () => {
    let resolveTrust!: (host: SshHost) => void
    mockConnectSshHost.mockReturnValue(new Promise<SshHost>((resolve) => {
      resolveTrust = resolve
    }))

    const onConnected = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnected })
    })

    const host = makeHost({
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
      fingerprint: 'SHA256:fp',
    })
    const trustPromise = controller.trustHostKey(host, 'SHA256:fp')
    dispose()

    resolveTrust(makeHost({ state: SshHostState.CONNECTED, workerId: 'wrk-9' }))
    await trustPromise
    expect(onConnected).not.toHaveBeenCalled()
  })

  it('cancels pending watch on cancelPending and clears all state on reset', async () => {
    mockConnectSshHost.mockResolvedValueOnce(makeHost({ state: SshHostState.CONNECTING }))

    const onConnected = vi.fn()
    let dispose!: () => void
    const controller = createRoot((d) => {
      dispose = d
      return createSshConnectController({ onConnected })
    })

    await controller.connect('host-1')
    expect(controller.connectingHostId()).toBe('host-1')

    controller.cancelPending('host-1')
    expect(controller.connectingHostId()).toBeNull()

    sshHostsStore.upsertHost(makeHost({ state: SshHostState.CONNECTED, workerId: 'wrk-1' }))
    await flushMicrotasks()
    expect(onConnected).not.toHaveBeenCalled()

    controller.openKeyDialog(makeHost({ state: SshHostState.ERROR, errorCode: SshErrorCode.HOST_KEY_CHANGED }))
    expect(controller.keyDialogHost()).not.toBeNull()

    controller.reset()
    expect(controller.keyDialogHost()).toBeNull()
    expect(controller.keyDialogBusy()).toBe(false)
    expect(controller.keyDialogError()).toBeNull()
    expect(controller.connectingHostId()).toBeNull()
    expect(controller.startingHostId()).toBeNull()

    dispose()
  })
})
