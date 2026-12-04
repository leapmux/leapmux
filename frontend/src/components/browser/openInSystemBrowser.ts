import type { CreateTunnelResult, TunnelConfig, TunnelInfo } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { TunnelStore } from '~/stores/tunnel.store'
import { openExternalUrl } from '~/api/platformBridge'
import { showInfoToast, showStickyWarnToast, showWarnToast } from '~/components/common/Toast'
import { tunnelKeyMismatchMessage } from '~/components/workers/tunnelKeyMismatch'
import { isLoopbackAddress, parseIPv6 } from '~/lib/ipAddress'
import { createLogger } from '~/lib/logger'

const log = createLogger('openInSystemBrowser')

/** The page that Open in system browser opens, and the Worker whose browser shows it. */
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

/** The message of a page whose port was taken on this computer. */
export function movedPortMessage(port: number, boundPort: number): string {
  return `Port ${port} is in use on this computer, so the page opens at port ${boundPort}. Sign-ins and CORS rules that name the port may fail.`
}

/** A host without the brackets of an IPv6 literal, lowercased. */
function bareHost(hostname: string): string {
  return hostname.replace(/^\[|\]$/g, '').toLowerCase()
}

/** Whether a host is `localhost` or a name under `.localhost`, which RFC 6761 reserves for loopback. */
function isLocalhostName(host: string): boolean {
  return host === 'localhost' || host.endsWith('.localhost')
}

/** Whether a page's host means the Worker's own machine: localhost, `*.localhost`, or a loopback literal. */
function isLoopbackHost(host: string): boolean {
  return isLocalhostName(host) || isLoopbackAddress(host)
}

/** The port of a URL, with the scheme's default when it states none. */
function portOf(url: URL): number {
  if (url.port)
    return Number(url.port)
  return url.protocol === 'https:'
    ? 443
    : 80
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
 * The opened URL keeps the page's scheme, host, path, query, and hash, and
 * changes only the port, so the page keeps its origin when the port is free:
 * a `*.localhost` name reaches loopback on this computer too, and the tunnel
 * binds the loopback family of the page's host.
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
  const host = bareHost(page.hostname)
  if (!isLoopbackHost(host) || deps.isLocalWorker(target.workerId)) {
    await openExternalUrl(page.href)
    return
  }

  const port = portOf(page)
  // The Worker's own tunnel dial resolves the target with the system
  // resolver, which may not know a *.localhost name; the Worker's browser
  // reached it as loopback by name, as localhost does.
  const targetAddr = isLocalhostName(host)
    ? 'localhost'
    : host
  const scope = deps.scope()
  const bound = await tunnelPort(target.workerId, targetAddr, port, parseIPv6(host)
    ? '::1'
    : '127.0.0.1', scope, deps)
  if (bound === undefined)
    return
  const opened = new URL(page.href)
  opened.port = String(bound)
  await openExternalUrl(opened.href)
}

/**
 * The local port of a tunnel to the Worker's targetAddr and port: a running
 * one, or a new one. undefined when no tunnel can carry the page; the user
 * then saw why.
 */
async function tunnelPort(workerId: string, targetAddr: string, port: number, bindAddr: string, scope: WorkerTrustScope, deps: SystemBrowserDeps): Promise<number | undefined> {
  try {
    await deps.tunnels.refresh(scope)
  }
  catch (err) {
    // The add below reads the native side again and reports its own failure.
    log.debug('the tunnel list did not refresh; a running tunnel may be missed', err)
  }
  const running = deps.tunnels.tunnelsForWorker(workerId).find(tunnel => carriesPage(tunnel, targetAddr, port))
  if (running)
    return running.bindPort

  const config: TunnelConfig = {
    workerId,
    type: 'port_forward',
    targetAddr,
    targetPort: port,
    bindAddr,
    bindPort: port,
  }
  let result: CreateTunnelResult
  let moved = false
  try {
    result = await deps.tunnels.add(config, scope)
  }
  catch (first) {
    log.debug('the page\'s own port did not bind; asking for a free port', first)
    try {
      result = await deps.tunnels.add({ ...config, bindPort: 0 }, scope)
      moved = true
    }
    catch (err) {
      showWarnToast('Could not open the page in your browser.', err)
      return undefined
    }
  }
  if (result.kind === 'workerKeyMismatch') {
    showStickyWarnToast(tunnelKeyMismatchMessage(result.keyMismatch))
    return undefined
  }
  if (moved)
    showInfoToast(movedPortMessage(port, result.info.bindPort))
  return result.info.bindPort
}

/** Whether a running tunnel forwards to the page's host and port. A stopped row carries a key mismatch and forwards nothing. */
function carriesPage(tunnel: TunnelInfo, targetAddr: string, port: number): boolean {
  return tunnel.type === 'port_forward'
    && !tunnel.keyMismatch
    && bareHost(tunnel.targetAddr) === targetAddr
    && tunnel.targetPort === port
}
