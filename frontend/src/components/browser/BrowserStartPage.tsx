import type { Component } from 'solid-js'
import type { BrowserDevServer } from '~/generated/proto/leapmux/v1/browser_pb'
import type { Tab } from '~/stores/tab.types'
import Globe from 'lucide-solid/icons/globe'
import { createSignal, For, onCleanup, onMount, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { formatErrorMessage } from '~/lib/errors'
import { browserActorLabel } from './BrowserControlBanner'
import * as styles from './BrowserPane.css'

/** How often the start page asks the Worker for its dev servers again. The Worker caches its answer for as long. */
export const DEV_SERVER_REFRESH_MS = 5000

/**
 * One server per port, in port order. A server listens on IPv4 and IPv6 at
 * once and the Worker lists each listener; the one that states an owner wins.
 */
export function devServersByPort(servers: readonly BrowserDevServer[]): BrowserDevServer[] {
  const byPort = new Map<number, BrowserDevServer>()
  for (const server of servers) {
    const held = byPort.get(server.port)
    const owned = server.agentId !== '' || server.terminalId !== ''
    const heldOwned = held !== undefined && (held.agentId !== '' || held.terminalId !== '')
    if (!held || (owned && !heldOwned))
      byPort.set(server.port, server)
  }
  return [
    ...byPort.values(),
  ].sort((a, b) => a.port - b.port)
}

/** The URL that a server's row opens: the Worker's, or `http://localhost:<port>` when it states none. */
export function devServerUrl(server: BrowserDevServer): string {
  return server.url || `http://localhost:${server.port}`
}

export interface BrowserStartPageProps {
  /** Ask the Worker for its dev servers (`ListBrowserDevServers`). */
  listServers: () => Promise<readonly BrowserDevServer[]>
  /** The agent or terminal tab of an id, to state who serves a port. */
  resolveTab: (tabId: string) => Tab | undefined
  /** Why no row can open its server, such as an agent that controls the tab; undefined while they can. */
  disabledReason: string | undefined
  /** Open a server's URL in the tab's page. */
  onOpen: (url: string) => void
}

/**
 * The page area of a Browser tab whose active page is `about:blank`: the dev
 * servers that listen on the Worker, each with who serves it. A click opens
 * the server.
 *
 * It asks the Worker again every 5 s while it shows, and it shows only while
 * the pane is on screen, so a hidden tab asks nothing. The pane shows it from
 * the tab's state, so a navigation -- by the user or by an agent's `goto` --
 * replaces it at once.
 */
export const BrowserStartPage: Component<BrowserStartPageProps> = (props) => {
  const [servers, setServers] = createSignal<BrowserDevServer[]>()
  const [error, setError] = createSignal<string>()
  let disposed = false
  let timer: ReturnType<typeof setTimeout> | undefined

  // One request at a time: the next one starts 5 s after the last answer, so
  // a slow Worker never has two lookups of the same page waiting.
  const refresh = async () => {
    try {
      const listed = await props.listServers()
      if (disposed)
        return
      setServers(devServersByPort(listed))
      setError(undefined)
    }
    catch (err) {
      if (disposed)
        return
      setError(formatErrorMessage(err, 'Cannot list the dev servers of this Worker.'))
    }
    if (!disposed)
      timer = setTimeout(() => void refresh(), DEV_SERVER_REFRESH_MS)
  }

  onMount(() => void refresh())
  onCleanup(() => {
    disposed = true
    clearTimeout(timer)
  })

  /** Who serves a port: the agent's or the terminal's name, else the process's. */
  const servedBy = (server: BrowserDevServer): string => {
    const ownerId = server.agentId || server.terminalId
    const owner = ownerId
      ? browserActorLabel(props.resolveTab(ownerId))
      : undefined
    return owner
      ? `served by ${owner}`
      : server.processName
  }

  return (
    <div class={styles.startPage} data-testid="browser-start-page">
      <h2 class={styles.startTitle}>Dev servers on this Worker</h2>
      <Show
        when={servers()}
        fallback={(
          <p class={styles.startNote} data-testid="browser-dev-servers-loading">
            {error() ?? 'Looking for dev servers…'}
          </p>
        )}
      >
        {listed => (
          <>
            <Show when={listed().length === 0}>
              <p class={styles.startNote} data-testid="browser-dev-servers-empty">
                No dev server listens on this Worker. Enter a URL or a port above.
              </p>
            </Show>
            <ul class={styles.devServerList}>
              <For each={listed()}>
                {server => (
                  <li>
                    <Tooltip text={props.disabledReason ?? ''}>
                      <button
                        type="button"
                        class={`ghost ${styles.devServer}`}
                        data-testid={`browser-dev-server-${server.port}`}
                        disabled={props.disabledReason !== undefined}
                        onClick={() => props.onOpen(devServerUrl(server))}
                      >
                        <Icon icon={Globe} size="sm" />
                        <span class={styles.devServerAddress}>{`localhost:${server.port}`}</span>
                        <span class={styles.devServerOwner}>{servedBy(server)}</span>
                      </button>
                    </Tooltip>
                  </li>
                )}
              </For>
            </ul>
            <Show when={error()}>
              {message => <p class={styles.startNote} data-testid="browser-dev-servers-error">{message()}</p>}
            </Show>
          </>
        )}
      </Show>
    </div>
  )
}
