import type { TunnelConfig, TunnelInfo } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { TunnelStore } from '~/stores/tunnel.store'
import { openExternalUrl } from '~/api/platformBridge'
import { showInfoToast, showStickyWarnToast, showWarnToast } from '~/components/common/Toast'
import { tunnelKeyMismatchMessage } from '~/components/workers/tunnelKeyMismatch'
import { isLoopbackAddress, parseIPv6 } from '~/lib/ipAddress'
import { createLogger } from '~/lib/logger'

const log = createLogger('openInSystemBrowser')

/** The page to open and the Worker whose network reaches it. */
export interface SystemBrowserTarget {
  workerId: string
  url: string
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
 *   1. It reuses a running tunnel to the page's host and port.
 *   2. Otherwise it adds one that binds the page's own port.
 *   3. When that add fails, it adds one that binds a port that the OS chooses,
 *      and says which port the page moved to. It retries on any failure, not
 *      only a port in use, so no code parses an error's text; a failure for
 *      another reason fails the second add the same way, and the user sees
 *      that error.
 *   4. A Worker key mismatch shows the Add tunnel dialog's explanation and
 *      opens nothing.
 *   5. It opens the page at the bound port.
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
  // The Worker's own tunnel dial resolves the target with the system
  // resolver, which may not know a *.localhost name; the Worker's browser
  // reached it as loopback by name, as localhost does.
  const targetAddr = localhostName
    ? 'localhost'
    : host
  const bindAddr = localhostName
    ? 'localhost'
    : host
  const fallback = localhostName
    ? bindAddr
    : parseIPv6(host)
      ? '::1'
      : '127.0.0.1'
  let tunnel: TunnelInfo | undefined
  try {
    tunnel = await findOrCreateTunnel(target.workerId, targetAddr, port, bindAddr, fallback, deps.scope(), deps)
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
async function findOrCreateTunnel(workerId: string, targetAddr: string, port: number, bindAddr: string, fallback: string, scope: WorkerTrustScope, deps: SystemBrowserDeps): Promise<TunnelInfo | undefined> {
  let runningTunnels: TunnelInfo[] = []
  try {
    await deps.tunnels.refresh(scope)
    runningTunnels = deps.tunnels.tunnelsForWorker(workerId)
  }
  catch (err) {
    log.debug('The tunnel list did not refresh. Creating a verified listener.', err)
  }
  const openAt = async (address: string): Promise<TunnelInfo | undefined> => {
    const running = runningTunnels
      .find(tunnel => carriesPage(tunnel, targetAddr, port) && tunnelAddress(tunnel.bindAddr) === address)
    if (running)
      return running

    const config: TunnelConfig = {
      workerId,
      type: 'port_forward',
      targetAddr,
      targetPort: port,
      bindAddr: address,
      bindPort: port,
    }
    const result = await deps.tunnels.add(config, scope).catch((err: unknown) => {
      log.debug('The first tunnel create failed. Trying a free port.', err)
      return deps.tunnels.add({ ...config, bindPort: 0 }, scope)
    })
    if (result.kind === 'workerKeyMismatch') {
      showStickyWarnToast(tunnelKeyMismatchMessage(result.keyMismatch))
      return undefined
    }
    return result.info
  }

  if (bindAddr === fallback)
    return openAt(bindAddr)
  // macOS can reject a loopback literal such as 127.0.0.2 if it is not
  // configured locally. The Worker can still dial that address on its side.
  return openAt(bindAddr).catch(() => openAt(fallback))
}

/** Whether a running tunnel forwards to the page's host and port. A stopped row carries a key mismatch and forwards nothing. */
function carriesPage(tunnel: TunnelInfo, targetAddr: string, port: number): boolean {
  return tunnel.type === 'port_forward'
    && !tunnel.keyMismatch
    && tunnelAddress(tunnel.targetAddr) === targetAddr
    && tunnel.targetPort === port
}
