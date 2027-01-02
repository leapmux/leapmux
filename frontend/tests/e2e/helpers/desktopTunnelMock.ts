import type { Page } from '@playwright/test'
import type { CreateTunnelResult, TunnelConfig, TunnelInfo, TunnelKeyMismatch } from '../../../src/api/platformBridge'
import { TAURI_EVENT_TUNNELS_CHANGED } from '../../../src/generated/contracts/desktop'
import { MLKEM_PUBLIC_KEY_SIZE, P521_PUBLIC_KEY_SIZE, SLHDSA_PUBLIC_KEY_SIZE } from '../../../src/generated/contracts/wire'
import { installDesktopBridgeMock } from './desktopProxyMock'

/** The arguments of one `create_tunnel` call: the tunnel's config and the admission that the native side checks. */
export type NativeTunnelCreate = TunnelConfig & { expectedWorkerKeysHex: string, expectedUserId: string, channelEpoch: string }

type DesktopTunnelCreateFailure = string | Exclude<CreateTunnelResult, { kind: 'created' }>

/** The length of a Worker's public keys in hex, which `create_tunnel` requires of `expectedWorkerKeysHex`. */
export const WORKER_KEYS_HEX_LENGTH = 2 * (P521_PUBLIC_KEY_SIZE + MLKEM_PUBLIC_KEY_SIZE + SLHDSA_PUBLIC_KEY_SIZE)

/**
 * The port that the mock binds for the first tunnel that asks for port 0, which the OS chooses on a real Desktop: the
 * first port of the IANA dynamic range. Each later such tunnel binds the next port.
 */
export const MOCK_EPHEMERAL_PORT_BASE = 49152

/** What the mock's native side knows. */
export interface DesktopTunnelBackendOptions {
  /** The user whose tunnels the native side keeps. `create_tunnel` rejects an admission for another user. */
  expectedUserId: string
  /** The Worker that the shell reports as its running local Worker, or empty when the shell runs none. */
  localWorkerId: string
  workerKeysHexLength: number
  tunnelsChangedEvent: string
  /** The port of the first tunnel that asks for port 0 (`MOCK_EPHEMERAL_PORT_BASE`). */
  ephemeralPortBase: number
  /** Whether the shell reports a window that can show what is behind it. */
  seeThroughWindow: boolean
}

/** The record of the mock's native side, and the controls that a spec uses to change it. */
export interface DesktopTunnelHarness {
  /** Every `create_tunnel` call, in order, including a rejected one. */
  creates: NativeTunnelCreate[]
  /** The tunnels that run, in the order that they were created. */
  tunnels: TunnelInfo[]
  /** Every URL that the app asked the opener to open in the system's browser, in order. */
  openedUrls: string[]
  /** Queue a rejection, key mismatch or bind failure for the next admitted create. */
  failNextCreate: (failure: DesktopTunnelCreateFailure) => void
  /** Stop the running tunnel `tunnelId` with a Worker key mismatch, as the native side does when the Worker's key changes. */
  stopTunnel: (tunnelId: string, mismatch: TunnelKeyMismatch) => void
}

/** The globals that the backend reads and writes: the shared bridge mock's internals and the spec's own invoke hook. */
export interface DesktopTunnelWindow {
  __TAURI_INTERNALS__?: { emitEvent: (event: string, payload: unknown) => void }
  __TAURI_INVOKE__?: (cmd: string, args?: any) => Promise<unknown>
  __desktopTunnels?: DesktopTunnelHarness
}

/**
 * Install the native side of the Desktop's tunnels and local Worker on `target`: the commands that
 * `installDesktopBridgeMock` passes to `__TAURI_INVOKE__`, and the harness in `__desktopTunnels`.
 *
 * It runs in the page as an init script, so it reads nothing outside its own body: each value that it needs comes
 * through `options`.
 */
export function installDesktopTunnelBackend(options: DesktopTunnelBackendOptions, target: DesktopTunnelWindow = window as unknown as DesktopTunnelWindow): void {
  const { expectedUserId, localWorkerId, workerKeysHexLength, tunnelsChangedEvent, ephemeralPortBase, seeThroughWindow } = options
  const owned: Array<{ expectedUserId: string, info: TunnelInfo }> = []
  let epochNumber = 1
  let localWorkerEpoch = 1
  let localWorkerEnabled = localWorkerId !== ''
  let nextId = 1
  let nextEphemeralPort = ephemeralPortBase
  const createFailures: DesktopTunnelCreateFailure[] = []
  const currentEpoch = () => `epoch-${epochNumber}`
  let runNumber = 0
  const startInstance = () => localWorkerId
    ? `run-${++runNumber}`
    : ''
  let instanceId = startInstance()
  const localWorkerStatus = () => ({
    enabled: localWorkerEnabled,
    state: instanceId ? 'connected' : 'disabled',
    workerId: instanceId ? localWorkerId : '',
    instanceId,
    errorMessage: '',
    resetEpoch: localWorkerEpoch,
    refuseWorkerCalls: false,
  })
  const harness: DesktopTunnelHarness = {
    creates: [],
    get tunnels() {
      return owned.map(entry => entry.info)
    },
    openedUrls: [],
    failNextCreate: (failure) => {
      createFailures.push(failure)
    },
    stopTunnel: (tunnelId, mismatch) => {
      const entry = owned.find(tunnel => tunnel.info.id === tunnelId)
      if (!entry)
        throw new Error(`Unknown tunnel ${tunnelId}`)
      entry.info = { ...entry.info, keyMismatch: mismatch }
      target.__TAURI_INTERNALS__?.emitEvent(tunnelsChangedEvent, null)
    },
  }
  target.__desktopTunnels = harness

  target.__TAURI_INVOKE__ = (cmd: string, args?: any) => {
    switch (cmd) {
      case 'create_tunnel': {
        const config = args.config as NativeTunnelCreate
        harness.creates.push(config)
        if (config.expectedUserId !== expectedUserId || config.channelEpoch !== currentEpoch()
          || !new RegExp(`^[a-f0-9]{${workerKeysHexLength}}$`).test(config.expectedWorkerKeysHex)) {
          return Promise.reject(new Error('invalid tunnel admission'))
        }
        const failure = createFailures.shift()
        if (typeof failure === 'string')
          return Promise.reject(failure)
        if (failure)
          return Promise.resolve(failure)
        // Port 0 asks the OS for a free port, as the native side's bind does.
        const bindPort = config.bindPort === 0
          ? nextEphemeralPort++
          : config.bindPort
        const info: TunnelInfo = {
          id: `tunnel-${nextId++}`,
          workerId: config.workerId,
          type: config.type,
          bindAddr: config.bindAddr,
          bindPort,
          targetAddr: config.targetAddr,
          targetPort: config.targetPort,
        }
        if (config.replacesTunnelId) {
          const replaced = owned.findIndex(tunnel =>
            tunnel.info.id === config.replacesTunnelId
            && tunnel.expectedUserId === config.expectedUserId
            && tunnel.info.keyMismatch !== undefined)
          if (replaced < 0)
            return Promise.reject(new Error('invalid stopped tunnel replacement'))
          owned.splice(replaced, 1)
        }
        owned.push({ expectedUserId: config.expectedUserId, info })
        target.__TAURI_INTERNALS__?.emitEvent(tunnelsChangedEvent, null)
        return Promise.resolve({ kind: 'created', info })
      }
      case 'delete_tunnel': {
        if (args?.channelEpoch !== currentEpoch())
          return Promise.reject(new Error('stale tunnel epoch'))
        if (!args?.expectedUserId)
          return Promise.reject(new Error('missing tunnel account'))
        const idx = owned.findIndex(tunnel => tunnel.info.id === args.tunnelId)
        if (idx >= 0) {
          if (owned[idx]!.expectedUserId !== args.expectedUserId)
            return Promise.reject(new Error('tunnel does not belong to the expected user'))
          owned.splice(idx, 1)
        }
        return Promise.resolve()
      }
      case 'list_tunnels':
        if (!args?.expectedUserId)
          return Promise.reject(new Error('missing tunnel account'))
        return Promise.resolve({
          tunnels: owned.filter(tunnel => tunnel.expectedUserId === args.expectedUserId).map(tunnel => tunnel.info),
          channelEpoch: currentEpoch(),
        })
      case 'reset_tunnels':
        if (args?.channelEpoch === currentEpoch()) {
          owned.length = 0
          epochNumber++
        }
        return Promise.resolve()
      case 'plugin:opener|open_url':
        harness.openedUrls.push(args.url)
        return Promise.resolve()
      case 'get_local_worker_status':
        if (!args?.expectedUserId)
          return Promise.reject(new Error('missing local worker account'))
        return Promise.resolve(localWorkerStatus())
      case 'reconcile_local_worker':
      case 'set_local_worker_enabled': {
        if (!args?.expectedUserId)
          return Promise.reject(new Error('missing local worker account'))
        if (args.expectedUserId !== expectedUserId)
          return Promise.reject(new Error('local worker account mismatch'))
        if (args.resetEpoch !== localWorkerEpoch)
          return Promise.reject(new Error('stale local worker reset epoch'))
        if (cmd === 'set_local_worker_enabled')
          localWorkerEnabled = Boolean(args.enabled)
        instanceId = localWorkerEnabled
          ? instanceId || startInstance()
          : ''
        return Promise.resolve(localWorkerStatus())
      }
      case 'reset_local_worker':
        if (args?.resetEpoch === localWorkerEpoch) {
          instanceId = ''
          localWorkerEpoch++
        }
        return Promise.resolve({ resetEpoch: localWorkerEpoch })
      case 'inspect_local_busy_work':
        return Promise.resolve({ agents: [], terminals: [], computers: [], sideChats: [] })
      case 'check_full_disk_access':
        return Promise.resolve(true)
      case 'get_runtime_state':
        return Promise.resolve({
          shellMode: 'distributed',
          connected: true,
          hubUrl: (target as unknown as Window).location?.origin ?? '',
          localWorkerRunning: Boolean(instanceId),
          localWorkerId: instanceId ? localWorkerId : '',
          capabilities: {
            mode: 'tauri-desktop-distributed',
            tunnels: true,
            localWorker: true,
            appControl: true,
            windowControl: true,
            systemPermissions: true,
            localSolo: false,
            sshInteractiveAuth: true,
            seeThroughWindow,
          },
        })
      default:
        return Promise.reject(new Error(`unhandled Tauri invoke: ${cmd}`))
    }
  }
}

/** What `installDesktopTunnelMock` takes. */
export interface DesktopTunnelMockOptions {
  /** The user whose tunnels the native side keeps: the signed-in user. */
  expectedUserId: string
  /** The Worker that the shell reports as its running local Worker. Omit it, or pass an empty ID, for a shell that runs none. */
  localWorkerId?: string
  /** Whether the shell reports a window that can show what is behind it. Off by default. */
  seeThroughWindow?: boolean
}

/**
 * Make the page a Desktop app in Distributed mode before it loads: the shared bridge mock carries the Hub's traffic,
 * and a mock native side answers the tunnel, local Worker, and opener commands (`installDesktopTunnelBackend`).
 *
 * The mock adds init scripts that no reset of a shared page removes, so list the spec in `ISOLATED_CONTEXT_SPECS`
 * (`../fixtures.ts`).
 */
export async function installDesktopTunnelMock(page: Page, options: DesktopTunnelMockOptions): Promise<void> {
  await installDesktopBridgeMock(page)
  await page.addInitScript(installDesktopTunnelBackend, {
    expectedUserId: options.expectedUserId,
    localWorkerId: options.localWorkerId ?? '',
    workerKeysHexLength: WORKER_KEYS_HEX_LENGTH,
    tunnelsChangedEvent: TAURI_EVENT_TUNNELS_CHANGED,
    ephemeralPortBase: MOCK_EPHEMERAL_PORT_BASE,
    seeThroughWindow: options.seeThroughWindow ?? false,
  } satisfies DesktopTunnelBackendOptions)
}

/** Every `create_tunnel` call of the page so far, in order. */
export function desktopTunnelCreates(page: Page): Promise<NativeTunnelCreate[]> {
  return page.evaluate(() => (window as unknown as DesktopTunnelWindow).__desktopTunnels!.creates)
}

/** The tunnels that run on the page's mock native side. */
export function desktopTunnels(page: Page): Promise<TunnelInfo[]> {
  return page.evaluate(() => (window as unknown as DesktopTunnelWindow).__desktopTunnels!.tunnels)
}

/** Every URL that the page asked the opener to open in the system's browser so far, in order. */
export function desktopOpenedUrls(page: Page): Promise<string[]> {
  return page.evaluate(() => (window as unknown as DesktopTunnelWindow).__desktopTunnels!.openedUrls)
}

/** Queue a rejection, key mismatch or bind failure for the page's next admitted create. */
export async function failNextDesktopTunnelCreate(page: Page, failure: DesktopTunnelCreateFailure): Promise<void> {
  await page.evaluate((next) => {
    (window as unknown as DesktopTunnelWindow).__desktopTunnels!.failNextCreate(next)
  }, failure)
}

/** Stop the page's running tunnel `tunnelId` with a Worker key mismatch. */
export async function stopDesktopTunnel(page: Page, tunnelId: string, mismatch: TunnelKeyMismatch): Promise<void> {
  await page.evaluate(({ id, keyMismatch }) => {
    (window as unknown as DesktopTunnelWindow).__desktopTunnels!.stopTunnel(id, keyMismatch)
  }, { id: tunnelId, keyMismatch: mismatch })
}
