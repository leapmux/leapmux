import type { Accessor } from 'solid-js'
import type { SshAuthDiagnostics } from '~/api/platformBridge'
import type { SshHostConfigInput } from '~/api/sshHosts'
import type { SshTestResult } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { testSshHost } from '~/api/sshHosts'
import { SSH_AGENT_SOURCE_NONE } from '~/generated/contracts/desktop'
import { SshErrorCode } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { parseSshTarget } from './sshHostFormat'

export interface SshTestHostKeyPrompt {
  mode: 'unknown' | 'changed'
  gatewayWorkerId: string
  hostLabel: string
  hostEndpoint: string
  knownHostsEntry: string
  keyType: string
  fingerprint: string
}

export interface SshTestControllerOptions {
  activeGatewayId: Accessor<string>
  isLocalGatewayActive: Accessor<boolean>
  isLocalGatewayFor: (gatewayWorkerId: string) => boolean
  target: Accessor<string>
  displayName: Accessor<string>
  nonInteractiveOnly: Accessor<boolean>
  buildConfig: () => SshHostConfigInput | null
  hostEndpointLabel: () => string
  onHostKeyPrompt: (prompt: SshTestHostKeyPrompt) => void
  onCancelTestHostKeyPrompt?: () => void
}

export interface SshTestController {
  testing: Accessor<boolean>
  testResult: Accessor<SshTestResult | null>
  testError: Accessor<string | null>
  parkedReady: Accessor<boolean>
  parkedRemainingSec: Accessor<number>
  authDiagnostics: Accessor<SshAuthDiagnostics | null>
  showOpenSshUnsupportedWarning: Accessor<boolean>
  showAgentHint: Accessor<boolean>
  agentHintSnippet: Accessor<string>
  openSshConfig: () => Promise<void>
  cancelPendingTest: (updateSignals?: boolean) => void
  cancelHeldParkedTest: (updateSignals?: boolean) => void
  onConnectionFieldEdited: () => void
  resetTestState: () => void
  runTest: (opts?: { trustHostKey?: boolean, expectedHostKeyFingerprint?: string }) => Promise<void>
  takeParkedGrantForAdopt: (willReconnect: boolean) => string | undefined
}

const DEFAULT_PARKED_SESSION_TTL_MS = 60_000

/**
 * Owns the SSH connection test state machine, 60-second parked-session
 * countdown and adoption handoff, Desktop SSH auth diagnostics loading,
 * OpenSSH <8.5 warning derivation, and missing-agent snippet guidance for
 * `SshHostDialog`.
 */
export function createSshTestController(opts: SshTestControllerOptions): SshTestController {
  let disposed = false
  let testSeq = 0
  let testAbort: AbortController | undefined
  let parkedCountdownTimer: ReturnType<typeof setInterval> | undefined
  let diagnosticsSeq = 0

  const [testing, setTesting] = createSignal(false)
  const [testResult, setTestResult] = createSignal<SshTestResult | null>(null)
  const [testError, setTestError] = createSignal<string | null>(null)
  const [testAuthFailed, setTestAuthFailed] = createSignal(false)
  const [parkedTestGrantId, setParkedTestGrantId] = createSignal<string | undefined>(undefined)
  const [parkedTestExpiresAtMs, setParkedTestExpiresAtMs] = createSignal<number>(0)
  const [parkedRemainingSec, setParkedRemainingSec] = createSignal<number>(0)
  const [authDiagnostics, setAuthDiagnostics] = createSignal<SshAuthDiagnostics | null>(null)

  const parkedReady = createMemo(() =>
    Boolean(parkedTestGrantId()) && parkedTestExpiresAtMs() > 0 && parkedRemainingSec() > 0,
  )

  const showOpenSshUnsupportedWarning = createMemo(() => {
    const diag = authDiagnostics()
    return (
      getCapabilities().sshInteractiveAuth
      && opts.isLocalGatewayActive()
      && diag !== null
      && diag.sshAvailable
      && !diag.interactiveSupported
    )
  })

  const showAgentHint = createMemo(() => {
    if (!testAuthFailed() || !getCapabilities().sshInteractiveAuth || !opts.isLocalGatewayActive() || opts.nonInteractiveOnly())
      return false
    const diag = authDiagnostics()
    return diag === null || diag.agentSource === SSH_AGENT_SOURCE_NONE
  })

  const agentHintSnippet = createMemo(() => {
    const raw = opts.target().trim()
    const parsedHost = raw && !/\s/.test(raw)
      ? parseSshTarget(raw).host
      : ''
    const hostPattern = parsedHost || '*'
    return `Host ${hostPattern}\n  IdentityAgent ~/.1password/agent.sock`
  })

  function clearParkedCountdownTimer(): void {
    if (parkedCountdownTimer !== undefined) {
      clearInterval(parkedCountdownTimer)
      parkedCountdownTimer = undefined
    }
  }

  function clearParkedTestSignals(): void {
    clearParkedCountdownTimer()
    setParkedTestGrantId(undefined)
    setParkedTestExpiresAtMs(0)
    setParkedRemainingSec(0)
  }

  function cancelHeldParkedTest(updateSignals = true): void {
    const grantId = untrack(parkedTestGrantId)
    if (updateSignals && !disposed)
      clearParkedTestSignals()
    else
      clearParkedCountdownTimer()
    if (grantId)
      void platformBridge.cancelSshSignIn(grantId, true).catch(() => {})
  }

  function startParkedTestCountdown(grantId: string, expiresAtMs: number): void {
    clearParkedCountdownTimer()
    const computeRemaining = () => Math.max(0, Math.ceil((expiresAtMs - Date.now()) / 1000))
    const initial = computeRemaining()
    if (initial <= 0) {
      void platformBridge.cancelSshSignIn(grantId, true).catch(() => {})
      return
    }
    setParkedTestGrantId(grantId)
    setParkedTestExpiresAtMs(expiresAtMs)
    setParkedRemainingSec(initial)
    parkedCountdownTimer = setInterval(() => {
      const rem = computeRemaining()
      if (disposed || rem <= 0) {
        if (!disposed)
          clearParkedTestSignals()
        else
          clearParkedCountdownTimer()
        return
      }
      setParkedRemainingSec(rem)
    }, 1000)
  }

  function onConnectionFieldEdited(): void {
    if (untrack(parkedTestGrantId))
      cancelHeldParkedTest()
    if (untrack(testAuthFailed))
      setTestAuthFailed(false)
  }

  function cancelPendingTest(updateSignals = true): void {
    testSeq++
    testAbort?.abort()
    testAbort = undefined
    if (updateSignals && !disposed) {
      setTesting(false)
      opts.onCancelTestHostKeyPrompt?.()
    }
  }

  function resetTestState(): void {
    cancelPendingTest()
    cancelHeldParkedTest()
    setTestResult(null)
    setTestError(null)
    setTestAuthFailed(false)
  }

  function takeParkedGrantForAdopt(willReconnect: boolean): string | undefined {
    const heldParkedGrantId = untrack(parkedTestGrantId)
    const adoptedTestGrantId = willReconnect
      ? heldParkedGrantId
      : undefined
    // Clear parkedTestGrantId BEFORE dispatching so handleClose() never cancels
    // an in-flight async ADOPT_TEST handoff.
    clearParkedTestSignals()
    if (!willReconnect && heldParkedGrantId)
      void platformBridge.cancelSshSignIn(heldParkedGrantId, true).catch(() => {})
    return adoptedTestGrantId
  }

  async function openSshConfig(): Promise<void> {
    try {
      await platformBridge.openSshConfig()
    }
    catch (err) {
      if (!disposed)
        setTestError(formatErrorMessage(err, 'Failed to open ~/.ssh/config.'))
    }
  }

  async function runTest(runOpts?: { trustHostKey?: boolean, expectedHostKeyFingerprint?: string }): Promise<void> {
    const gwId = opts.activeGatewayId()
    if (!gwId)
      return
    const config = opts.buildConfig()
    if (!config)
      return
    cancelHeldParkedTest()
    testAbort?.abort()
    const controller = new AbortController()
    testAbort = controller
    const seq = ++testSeq
    const isLocalGateway = opts.isLocalGatewayFor(gwId)
    setTesting(true)
    setTestError(null)
    setTestResult(null)
    setTestAuthFailed(false)
    try {
      const { result, desktopAuthGrantId } = await testSshHost({
        gatewayWorkerId: gwId,
        config,
        isLocalGateway,
        ...(runOpts?.trustHostKey !== undefined
          ? { trustHostKey: runOpts.trustHostKey }
          : {}),
        ...(runOpts?.expectedHostKeyFingerprint !== undefined
          ? { expectedHostKeyFingerprint: runOpts.expectedHostKeyFingerprint }
          : {}),
      })
      if (disposed || seq !== testSeq || controller.signal.aborted) {
        if (desktopAuthGrantId && result.parkedSessionReady)
          void platformBridge.cancelSshSignIn(desktopAuthGrantId, true).catch(() => {})
        return
      }
      if (result.reachable) {
        setTestResult(result)
        if (desktopAuthGrantId && result.parkedSessionReady) {
          const expiresAtMs = Number(result.parkedSessionExpiresAtMs) || (Date.now() + DEFAULT_PARKED_SESSION_TTL_MS)
          startParkedTestCountdown(desktopAuthGrantId, expiresAtMs)
        }
        return
      }
      if (result.errorCode === SshErrorCode.HOST_KEY_UNKNOWN || result.errorCode === SshErrorCode.HOST_KEY_CHANGED) {
        opts.onHostKeyPrompt({
          mode: result.errorCode === SshErrorCode.HOST_KEY_CHANGED
            ? 'changed'
            : 'unknown',
          gatewayWorkerId: gwId,
          hostLabel: opts.displayName().trim() || config.target,
          hostEndpoint: opts.hostEndpointLabel(),
          knownHostsEntry: result.hostKey?.knownHostsEntry ?? '',
          keyType: result.hostKey?.keyType ?? '',
          fingerprint: result.hostKey?.fingerprint ?? '',
        })
      }
      if (result.errorCode === SshErrorCode.AUTH_FAILED || result.errorCode === SshErrorCode.AUTH_REQUIRED)
        setTestAuthFailed(true)
      setTestError(result.errorMessage || 'SSH connection test failed.')
    }
    catch (err) {
      if (!disposed && seq === testSeq && !controller.signal.aborted)
        setTestError(formatErrorMessage(err, 'SSH connection test failed.'))
    }
    finally {
      if (testAbort === controller)
        testAbort = undefined
      if (!disposed && seq === testSeq && !controller.signal.aborted)
        setTesting(false)
    }
  }

  // Invalidate any in-flight connection test or parked Test session if the
  // active gateway changes (e.g. user switch or selected gateway going offline).
  let lastActiveGatewayId = untrack(opts.activeGatewayId)
  createEffect(() => {
    const gwId = opts.activeGatewayId()
    if (lastActiveGatewayId && gwId !== lastActiveGatewayId)
      resetTestState()
    lastActiveGatewayId = gwId
  })

  // Load local Desktop SSH auth diagnostics (OpenSSH >= 8.5 support, discovered
  // agent source) when targeting the local Desktop gateway.
  createEffect(() => {
    const seq = ++diagnosticsSeq
    if (!getCapabilities().sshInteractiveAuth || !opts.isLocalGatewayActive()) {
      setAuthDiagnostics(null)
      return
    }
    void platformBridge.getSshAuthSettings(false)
      .then((state) => {
        if (!disposed && seq === diagnosticsSeq)
          setAuthDiagnostics(state.diagnostics)
      })
      .catch(() => {
        if (!disposed && seq === diagnosticsSeq)
          setAuthDiagnostics(null)
      })
  })

  onCleanup(() => {
    disposed = true
    cancelPendingTest(false)
    cancelHeldParkedTest(false)
  })

  return {
    testing,
    testResult,
    testError,
    parkedReady,
    parkedRemainingSec,
    authDiagnostics,
    showOpenSshUnsupportedWarning,
    showAgentHint,
    agentHintSnippet,
    openSshConfig,
    cancelPendingTest,
    cancelHeldParkedTest,
    onConnectionFieldEdited,
    resetTestState,
    runTest,
    takeParkedGrantForAdopt,
  }
}
