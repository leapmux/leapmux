import type { SshTestHostKeyPrompt } from './createSshTestController'
import type { SshAuthDiagnostics } from '~/api/platformBridge'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as platformBridgeModule from '~/api/platformBridge'
import {
  SshErrorCode,
  SshHostKeyInfoSchema,
  SshTestResultSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { deferred, flush } from '~/test-support/async'
import { createSshTestController } from './createSshTestController'

const mockTestSshHost = vi.hoisted(() => vi.fn())

vi.mock('~/api/sshHosts', () => ({
  testSshHost: (...args: unknown[]) => mockTestSshHost(...args),
}))

const LOCAL_CAPS: platformBridgeModule.PlatformCapabilities = {
  mode: 'tauri-desktop-solo',
  tunnels: true,
  localWorker: false,
  appControl: true,
  windowControl: true,
  systemPermissions: true,
  localSolo: true,
  sshInteractiveAuth: true,
  seeThroughWindow: false,
}

function makeDiagnostics(overrides: Partial<SshAuthDiagnostics> = {}): platformBridgeModule.SshAuthSettingsState {
  return {
    settings: {
      interactiveAuthEnabled: true,
      idleTimeout: '4h',
      maxLifetime: '12h',
      lockOnSleepOrScreenLock: false,
    },
    diagnostics: {
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.9p1',
      interactiveSupported: true,
      agentSource: 'none',
      agentDetail: '',
      keyringAvailable: true,
      keyringLabel: 'macOS Keychain',
      keyringUnavailableReason: '',
      unlockedKeyCount: 0,
      sessionPasswordCount: 0,
      ...overrides,
    },
  }
}

describe('createSshTestController', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('tracks the parked-session countdown, clears before adoption handoff, and cancels unused grants', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-03T00:00:00Z'))

    const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_CAPS)
    const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(makeDiagnostics())
    const cancelSpy = vi.spyOn(platformBridgeModule.platformBridge, 'cancelSshSignIn').mockResolvedValue(undefined)

    let ctrl!: ReturnType<typeof createSshTestController>
    const dispose = createRoot((d) => {
      const [gatewayId] = createSignal('gw-local')
      const [target] = createSignal('gpu-box')
      const [displayName] = createSignal('GPU Box')
      const [nonInteractiveOnly] = createSignal(false)

      ctrl = createSshTestController({
        activeGatewayId: gatewayId,
        isLocalGatewayActive: () => gatewayId() === 'gw-local',
        isLocalGatewayFor: gw => gw === 'gw-local',
        target,
        displayName,
        nonInteractiveOnly,
        buildConfig: () => ({
          target: target(),
        }),
        hostEndpointLabel: () => target(),
        onHostKeyPrompt: vi.fn(),
      })

      return d
    })

    try {
      // 1. Parked session counts down and expires cleanly at 0s.
      mockTestSshHost.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: true,
          parkedSessionReady: true,
          parkedSessionExpiresAtMs: BigInt(Date.now() + 3_000),
        }),
        desktopAuthGrantId: 'grant-expiring',
      })
      await ctrl.runTest()
      expect(ctrl.parkedReady()).toBe(true)
      expect(ctrl.parkedRemainingSec()).toBe(3)

      vi.advanceTimersByTime(1_000)
      expect(ctrl.parkedRemainingSec()).toBe(2)

      vi.advanceTimersByTime(2_000)
      expect(ctrl.parkedReady()).toBe(false)
      expect(ctrl.parkedRemainingSec()).toBe(0)

      // 2. Already-expired parked session cancels immediately instead of starting a countdown.
      mockTestSshHost.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: true,
          parkedSessionReady: true,
          parkedSessionExpiresAtMs: BigInt(Date.now() - 1_000),
        }),
        desktopAuthGrantId: 'grant-already-expired',
      })
      await ctrl.runTest()
      expect(ctrl.parkedReady()).toBe(false)
      expect(cancelSpy).toHaveBeenCalledWith('grant-already-expired', true)

      // 3. takeParkedGrantForAdopt(true) clears state BEFORE returning so later cancelHeldParkedTest does not cancel it.
      cancelSpy.mockClear()
      mockTestSshHost.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: true,
          parkedSessionReady: true,
          parkedSessionExpiresAtMs: BigInt(Date.now() + 45_000),
        }),
        desktopAuthGrantId: 'grant-adopt-1',
      })
      await ctrl.runTest()
      expect(ctrl.parkedReady()).toBe(true)
      expect(ctrl.takeParkedGrantForAdopt(true)).toBe('grant-adopt-1')
      expect(ctrl.parkedReady()).toBe(false)
      ctrl.cancelHeldParkedTest()
      expect(cancelSpy).not.toHaveBeenCalled()

      // 4. takeParkedGrantForAdopt(false) cancels the held grant and returns undefined.
      mockTestSshHost.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: true,
          parkedSessionReady: true,
          parkedSessionExpiresAtMs: BigInt(Date.now() + 45_000),
        }),
        desktopAuthGrantId: 'grant-discard-1',
      })
      await ctrl.runTest()
      expect(ctrl.takeParkedGrantForAdopt(false)).toBeUndefined()
      expect(ctrl.parkedReady()).toBe(false)
      expect(cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-discard-1', true)
    }
    finally {
      dispose()
      capsSpy.mockRestore()
      diagSpy.mockRestore()
      cancelSpy.mockRestore()
    }
  })

  it('forwards host-key prompts, derives OpenSSH and agent warnings, and discards stale responses on gateway change', async () => {
    const capsSpy = vi.spyOn(platformBridgeModule, 'getCapabilities').mockReturnValue(LOCAL_CAPS)
    const diagSpy = vi.spyOn(platformBridgeModule.platformBridge, 'getSshAuthSettings').mockResolvedValue(
      makeDiagnostics({
        sshVersion: 'OpenSSH_8.4p1',
        interactiveSupported: false,
        agentSource: 'none',
      }),
    )
    const openConfigSpy = vi.spyOn(platformBridgeModule.platformBridge, 'openSshConfig')
      .mockRejectedValueOnce(new Error('editor unavailable'))
    const cancelSpy = vi.spyOn(platformBridgeModule.platformBridge, 'cancelSshSignIn').mockResolvedValue(undefined)
    const onHostKeyPrompt = vi.fn<(prompt: SshTestHostKeyPrompt) => void>()
    const onCancelTestHostKeyPrompt = vi.fn()

    let setGatewayId!: (gw: string) => void
    let setNonInteractiveOnly!: (v: boolean) => void
    let ctrl!: ReturnType<typeof createSshTestController>

    const dispose = createRoot((d) => {
      const [gatewayId, setGw] = createSignal('gw-local')
      const [target] = createSignal('ssh://alice@prod.example:2222')
      const [displayName] = createSignal('')
      const [nonInteractiveOnly, setNonInteractive] = createSignal(false)
      setGatewayId = setGw
      setNonInteractiveOnly = setNonInteractive

      ctrl = createSshTestController({
        activeGatewayId: gatewayId,
        isLocalGatewayActive: () => gatewayId() === 'gw-local',
        isLocalGatewayFor: gw => gw === 'gw-local',
        target,
        displayName,
        nonInteractiveOnly,
        buildConfig: () => ({
          target: target(),
        }),
        hostEndpointLabel: () => 'alice@prod.example:2222',
        onHostKeyPrompt,
        onCancelTestHostKeyPrompt,
      })
      return d
    })

    try {
      await flush()
      expect(ctrl.showOpenSshUnsupportedWarning()).toBe(true)
      expect(ctrl.agentHintSnippet()).toBe('Host prod.example\n  IdentityAgent ~/.1password/agent.sock')

      // HOST_KEY_CHANGED invokes onHostKeyPrompt with changed mode and sets testError.
      mockTestSshHost.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: false,
          errorCode: SshErrorCode.HOST_KEY_CHANGED,
          errorMessage: 'Host key changed',
          hostKey: create(SshHostKeyInfoSchema, {
            knownHostsEntry: '[prod.example]:2222',
            keyType: 'ssh-ed25519',
            fingerprint: 'SHA256:changed',
          }),
        }),
      })
      await ctrl.runTest()
      expect(onHostKeyPrompt).toHaveBeenCalledExactlyOnceWith({
        mode: 'changed',
        gatewayWorkerId: 'gw-local',
        hostLabel: 'ssh://alice@prod.example:2222',
        hostEndpoint: 'alice@prod.example:2222',
        knownHostsEntry: '[prod.example]:2222',
        keyType: 'ssh-ed25519',
        fingerprint: 'SHA256:changed',
      })
      expect(ctrl.testError()).toBe('Host key changed')

      // AUTH_FAILED enables showAgentHint unless nonInteractiveOnly is enabled.
      mockTestSshHost.mockResolvedValueOnce({
        result: create(SshTestResultSchema, {
          reachable: false,
          errorCode: SshErrorCode.AUTH_FAILED,
          errorMessage: 'Permission denied',
        }),
      })
      await ctrl.runTest()
      expect(ctrl.showAgentHint()).toBe(true)
      setNonInteractiveOnly(true)
      expect(ctrl.showAgentHint()).toBe(false)
      setNonInteractiveOnly(false)
      expect(ctrl.showAgentHint()).toBe(true)

      // openSshConfig error populates testError.
      await ctrl.openSshConfig()
      expect(ctrl.testError()).toBe('editor unavailable')

      // Switching gateway mid-flight aborts pending test, clears warnings, and cancels late parked grant.
      const pendingTest = deferred<{ result: ReturnType<typeof create<typeof SshTestResultSchema>>, desktopAuthGrantId?: string }>()
      mockTestSshHost.mockReturnValueOnce(pendingTest.promise)
      const testPromise = ctrl.runTest()
      expect(ctrl.testing()).toBe(true)

      setGatewayId('gw-remote')
      await flush()
      expect(ctrl.testing()).toBe(false)
      expect(ctrl.showOpenSshUnsupportedWarning()).toBe(false)
      expect(onCancelTestHostKeyPrompt).toHaveBeenCalled()

      pendingTest.resolve({
        result: create(SshTestResultSchema, {
          reachable: true,
          parkedSessionReady: true,
          parkedSessionExpiresAtMs: BigInt(Date.now() + 60_000),
        }),
        desktopAuthGrantId: 'grant-stale-gw',
      })
      await testPromise
      expect(cancelSpy).toHaveBeenCalledExactlyOnceWith('grant-stale-gw', true)
      expect(ctrl.testResult()).toBeNull()
      expect(ctrl.parkedReady()).toBe(false)
    }
    finally {
      dispose()
      capsSpy.mockRestore()
      diagSpy.mockRestore()
      openConfigSpy.mockRestore()
      cancelSpy.mockRestore()
    }
  })
})
