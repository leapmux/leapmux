import type { CreateTunnelResult, TunnelConfig, TunnelInfo } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { TunnelStore } from '~/stores/tunnel.store'
import { openExternalUrl } from '~/api/platformBridge'
import { showInfoToast, showStickyWarnToast, showWarnToast } from '~/components/common/Toast'
import { tunnelKeyMismatchMessage } from '~/components/workers/tunnelKeyMismatch'
import { TunnelBindFailureReason } from '~/generated/proto/leapmux/desktop/v1/frame_pb'
import { isLoopbackAddress, parseIPv6 } from '~/lib/ipAddress'
import { createLogger } from '~/lib/logger'

const log = createLogger('openInSystemBrowser')

/** The page to open and the Worker whose network reaches it. */
export interface SystemBrowserTarget {
  workerId: string
  url: string
  /** The loopback peer recorded by the tab's network Worker, when known. */
  loopbackAddress?: string
}

/** What Open in system browser needs from the shell. */
export interface SystemBrowserDeps {
  /** Whether a Worker runs on this computer (`isLocalWorker`). */
  isLocalWorker: (workerId: string) => boolean
  /** The Desktop's tunnels, through which a remote Worker's page opens. */
  tunnels: Pick<TunnelStore, 'tunnelsForWorker' | 'refresh' | 'add'>
  /** The account whose Worker keys a new tunnel trusts. */
  scope: () => WorkerTrustScope
}

/** Explains when the system browser opens the page on a different port. */
export function movedPortMessage(port: number, boundPort: number): string {
  return `The tunnel opens this page at port ${boundPort} on this computer. Sign-ins and CORS rules that require port ${port} may fail.`
}

/** A host without the brackets of an IPv6 literal, lowercased. */
function bareHost(hostname: string): string {
  return hostname.replace(/^\[|\]$/g, '').toLowerCase()
}

/** Whether a host is `localhost` or a name under `.localhost`, which RFC 6761 reserves for loopback. */
function isLocalhostName(host: string): boolean {
  const name = host.replace(/\.$/, '')
  return name === 'localhost' || name.endsWith('.localhost')
}

/** Formats loopback literals as the native listener does, including IPv4-mapped IPv6. */
function tunnelAddress(hostname: string): string {
  const host = bareHost(hostname)
  const ip = parseIPv6(host)
  if (ip === null)
    return host
  if (ip[10] === 0xFF && ip[11] === 0xFF && ip.slice(0, 10).every(byte => byte === 0))
    return ip.slice(12).join('.')
  if (ip[15] === 1 && ip.slice(0, 15).every(byte => byte === 0))
    return '::1'
  return host
}

/**
 * Opens a Browser tab's page in the system's default browser (Design → Open
 * in system browser).
 *
 * - A page on a host other than the Worker's own loopback opens directly, as
 *   does a page of a Worker on this computer.
 * - A remote Worker's loopback page opens through a Desktop `port_forward`
 *   tunnel to that Worker:
 *   1. It reuses a running tunnel to the address and port the page reached.
 *   2. Otherwise it adds one that binds the page's own port.
 *   3. If the port is in use, it asks the OS for a free port and reports
 *      the move. If the address or family is unavailable, it tries a
 *      distinct fallback address when one exists.
 *   4. If the create fails, it shows the failure and leaves the page closed.
 *      A Worker key mismatch shows the Add tunnel dialog's explanation.
 *   5. After a successful create, it opens the page at the bound port.
 *
 * The opened URL keeps the page's scheme, path, query and hash. It uses the
 * original loopback literal when the computer can bind it. A localhost name
 * stays in the URL and the tunnel listens on the available loopback families.
 */
export async function openInSystemBrowser(target: SystemBrowserTarget, deps: SystemBrowserDeps): Promise<void> {
  let page: URL
  try {
    page = new URL(target.url)
  }
  catch {
    showWarnToast('This page has no address that a browser can open.')
    return
  }
  if (page.protocol !== 'http:' && page.protocol !== 'https:') {
    showWarnToast('This page has no address that a browser can open.')
    return
  }
  const host = tunnelAddress(page.hostname)
  const localhostName = isLocalhostName(host)
  if ((!localhostName && !isLoopbackAddress(host)) || deps.isLocalWorker(target.workerId)) {
    await openExternalUrl(page.href)
    return
  }

  const defaultPort = page.protocol === 'https:'
    ? 443
    : 80
  const port = page.port
    ? Number(page.port)
    : defaultPort
  // A named loopback page and a plain tunnel can resolve the same name to
  // different listeners. Forward to the address the Worker browser used.
  const targetAddr = localhostName
    ? tunnelAddress(target.loopbackAddress ?? '')
    : host
  if (!isLoopbackAddress(targetAddr)) {
    showWarnToast('Reload the page to verify the Worker’s loopback address, then try again.')
    return
  }
  const bindAddr = localhostName
    ? 'localhost'
    : host
  const fallbackBindAddr = localhostName
    ? bindAddr
    : parseIPv6(host)
      ? '::1'
      : '127.0.0.1'
  let tunnel: TunnelInfo | undefined
  try {
    tunnel = await findOrCreateTunnel({
      workerId: target.workerId,
      type: 'port_forward',
      targetAddr,
      targetPort: port,
      bindAddr,
      bindPort: port,
    }, fallbackBindAddr, deps.scope(), deps.tunnels)
  }
  catch (err) {
    showWarnToast('Could not open the page in your browser.', err)
    return
  }
  if (!tunnel)
    return
  const opened = new URL(page.href)
  const boundHost = tunnelAddress(tunnel.bindAddr)
  if (!localhostName && boundHost !== host) {
    opened.hostname = parseIPv6(boundHost)
      ? `[${boundHost}]`
      : boundHost
    showInfoToast(`This computer could not listen on ${page.hostname}. The page opens at ${opened.hostname}.`)
  }
  if (tunnel.bindPort !== port)
    showInfoToast(movedPortMessage(port, tunnel.bindPort))
  opened.port = String(tunnel.bindPort)
  await openExternalUrl(opened.href)
}

/** Find or create a tunnel that the system browser can reach. */
async function findOrCreateTunnel(
  config: TunnelConfig,
  fallbackBindAddr: string,
  scope: WorkerTrustScope,
  tunnels: SystemBrowserDeps['tunnels'],
): Promise<TunnelInfo | undefined> {
  let runningTunnels: TunnelInfo[] = []
  try {
    await tunnels.refresh(scope)
    runningTunnels = tunnels.tunnelsForWorker(config.workerId)
  }
  catch (err) {
    log.debug('The tunnel list did not refresh. Creating a verified listener.', err)
  }
  const openAt = async (bindAddr: string): Promise<CreateTunnelResult> => {
    const running = runningTunnels
      .find(tunnel => carriesPage(tunnel, config.targetAddr, config.targetPort) && tunnelAddress(tunnel.bindAddr) === bindAddr)
    if (running)
      return { kind: 'created', info: running }

    const result = await tunnels.add({ ...config, bindAddr }, scope)
    if (config.bindPort !== 0
      && result.kind === 'bindFailure'
      && result.bindFailure.reason === TunnelBindFailureReason.ADDRESS_IN_USE) {
      return tunnels.add({ ...config, bindAddr, bindPort: 0 }, scope)
    }
    return result
  }

  let result = await openAt(config.bindAddr)
  // A loopback literal such as 127.0.0.2 may be available on the Worker
  // and unavailable on this computer.
  if (config.bindAddr !== fallbackBindAddr
    && result.kind === 'bindFailure'
    && result.bindFailure.reason === TunnelBindFailureReason.ADDRESS_UNAVAILABLE) {
    result = await openAt(fallbackBindAddr)
  }
  switch (result.kind) {
    case 'created':
      return result.info
    case 'bindFailure':
      throw new Error(result.bindFailure.message)
    case 'workerKeyMismatch':
      showStickyWarnToast(tunnelKeyMismatchMessage(result.keyMismatch))
      return undefined
  }
}

/** Whether a running tunnel forwards to the page's host and port. A stopped row carries a key mismatch and forwards nothing. */
function carriesPage(tunnel: TunnelInfo, targetAddr: string, port: number): boolean {
  return tunnel.type === 'port_forward'
    && !tunnel.keyMismatch
    && tunnelAddress(tunnel.targetAddr) === targetAddr
    && tunnel.targetPort === port
}
