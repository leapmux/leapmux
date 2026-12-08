import type { Component } from 'solid-js'
import type { ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { BrowserDevServer } from '~/generated/proto/leapmux/v1/browser_pb'
import type { Tab } from '~/stores/tab.types'
import FileCode from 'lucide-solid/icons/file-code'
import Globe from 'lucide-solid/icons/globe'
import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { formatErrorMessage } from '~/lib/errors'
import { browserActorLabel } from './BrowserControlBanner'
import * as styles from './BrowserPane.css'

function sameServer(a: BrowserDevServer, b: BrowserDevServer): boolean {
  return a.port === b.port
    && a.address === b.address
    && a.url === b.url
    && a.agentId === b.agentId
    && a.terminalId === b.terminalId
    && a.processName === b.processName
}

function sameNumberArray(a: readonly number[], b: readonly number[]): boolean {
  return a.length === b.length && a.every((value, i) => value === b[i])
}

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
  /** List HTML/SVG artifacts available on this Worker for offline preview. */
  listHtmlArtifacts?: (() => Promise<readonly ArtifactSummary[]>) | undefined
  /** Open a listed HTML/SVG artifact in a new hermetic offline Browser tab. */
  onOpenOfflineArtifact?: ((summary: ArtifactSummary) => void) | undefined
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
  const [htmlArtifacts, setHtmlArtifacts] = createSignal<readonly ArtifactSummary[]>()
  const [artifactsError, setArtifactsError] = createSignal<string>()
  let loadingArtifacts = false
  let disposed = false
  let inFlight = false
  let timer: ReturnType<typeof setTimeout> | undefined

  const documentVisible = useDocumentVisibility()
  const serverPorts = createMemo<readonly number[]>(
    () => (servers() ?? []).map(server => server.port),
    [],
    { equals: sameNumberArray },
  )
  const serversByPort = createMemo(() => new Map((servers() ?? []).map(server => [server.port, server])))

  const loadHtmlArtifacts = async () => {
    const list = props.listHtmlArtifacts
    if (!list || loadingArtifacts)
      return
    loadingArtifacts = true
    try {
      const items = await list()
      if (!disposed) {
        setHtmlArtifacts(items)
        setArtifactsError(undefined)
      }
    }
    catch (err) {
      if (!disposed)
        setArtifactsError(formatErrorMessage(err, 'Cannot list HTML artifacts on this Worker.'))
    }
    finally {
      loadingArtifacts = false
    }
  }

  // One request at a time: the next one starts 5 s after the last answer, so
  // a slow Worker never has two lookups of the same page waiting. Polling
  // pauses while the document is hidden and refreshes immediately on return.
  const refresh = async () => {
    if (disposed || inFlight || !documentVisible())
      return
    clearTimeout(timer)
    timer = undefined
    inFlight = true
    try {
      const listed = await props.listServers()
      if (disposed)
        return
      const next = devServersByPort(listed)
      const prev = servers()
      if (!prev || prev.length !== next.length || !prev.every((server, i) => sameServer(server, next[i]!)))
        setServers(next)
      setError(undefined)
    }
    catch (err) {
      if (disposed)
        return
      setError(formatErrorMessage(err, 'Cannot list the dev servers of this Worker.'))
    }
    finally {
      inFlight = false
    }
    if (!disposed && documentVisible()) {
      timer = setTimeout(() => {
        timer = undefined
        void refresh()
      }, DEV_SERVER_REFRESH_MS)
    }
  }

  createEffect(on(documentVisible, (visible) => {
    if (disposed)
      return
    if (!visible) {
      clearTimeout(timer)
      timer = undefined
    }
    else {
      void refresh()
    }
  }, { defer: true }))

  onMount(() => {
    void refresh()
  })
  onCleanup(() => {
    disposed = true
    clearTimeout(timer)
    timer = undefined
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
              <For each={serverPorts()}>
                {(port) => {
                  const server = () => serversByPort().get(port)
                  return (
                    <li>
                      <Tooltip text={props.disabledReason ?? ''}>
                        <button
                          type="button"
                          class={`ghost ${styles.devServer}`}
                          data-testid={`browser-dev-server-${port}`}
                          disabled={props.disabledReason !== undefined}
                          onClick={() => {
                            const current = server()
                            if (current)
                              props.onOpen(devServerUrl(current))
                          }}
                        >
                          <Icon icon={Globe} size="sm" />
                          <span class={styles.devServerAddress}>{`localhost:${port}`}</span>
                          <span class={styles.devServerOwner}>
                            {server()
                              ? servedBy(server()!)
                              : ''}
                          </span>
                        </button>
                      </Tooltip>
                    </li>
                  )
                }}
              </For>
            </ul>
            <Show when={error()}>
              {message => <p class={styles.startNote} data-testid="browser-dev-servers-error">{message()}</p>}
            </Show>
          </>
        )}
      </Show>
      <Show when={props.listHtmlArtifacts && props.onOpenOfflineArtifact}>
        <details
          class={styles.startArtifactsSection}
          data-testid="browser-start-html-artifacts"
          onToggle={(e) => {
            if (e.currentTarget.open && htmlArtifacts() === undefined)
              void loadHtmlArtifacts()
          }}
        >
          <summary class={styles.startArtifactsSummary}>HTML artifacts on this Worker</summary>
          <Show
            when={htmlArtifacts()}
            fallback={(
              <p class={styles.startNote} data-testid="browser-start-html-artifacts-loading">
                {artifactsError() ?? 'Loading HTML artifacts…'}
              </p>
            )}
          >
            {items => (
              <>
                <Show when={items().length === 0}>
                  <p class={styles.startNote} data-testid="browser-start-html-artifacts-empty">
                    No HTML or SVG artifacts saved on this Worker yet.
                  </p>
                </Show>
                <ul class={styles.devServerList}>
                  <For each={items()}>
                    {(item) => {
                      const rev = () => item.latest?.revision
                      const id = () => rev()?.ref?.artifactId ?? ''
                      const title = () => rev()?.title || rev()?.fileName || id() || 'HTML artifact'
                      return (
                        <li>
                          <button
                            type="button"
                            class={`ghost ${styles.devServer}`}
                            data-testid={`browser-start-artifact-${id()}`}
                            onClick={() => props.onOpenOfflineArtifact?.(item)}
                          >
                            <Icon icon={FileCode} size="sm" />
                            <span class={styles.artifactTitle}>{title()}</span>
                            <Show when={rev()?.fileName && rev()?.fileName !== title()}>
                              <span class={styles.devServerOwner}>{rev()?.fileName}</span>
                            </Show>
                          </button>
                        </li>
                      )
                    }}
                  </For>
                </ul>
              </>
            )}
          </Show>
        </details>
      </Show>
    </div>
  )
}
