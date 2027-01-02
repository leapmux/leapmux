import type { Component } from 'solid-js'
import type { BrowserConnection } from '~/stores/browser.store'
import Globe from 'lucide-solid/icons/globe'
import Info from 'lucide-solid/icons/info'
import X from 'lucide-solid/icons/x'
import { createEffect, Match, on, onCleanup, Show, Switch } from 'solid-js'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { HintText } from '~/components/common/HintText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { Spinner } from '~/components/common/Spinner'
import { BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import * as styles from './BrowserPane.css'

// Only this exact manual URL on its own final line becomes a link. Browser
// output can contain arbitrary text and must never supply a destination.
const sandboxHelp = 'https://leapmux.dev/docs/self-hosting/worker-browser/#other-ways-to-run-the-browser'

/** How long the restart notice stays before it dismisses itself. */
export const RESTART_NOTICE_MS = 8_000

export interface BrowserStatusViewProps {
  workerId?: string
  tabId?: string
  /** The session's status; undefined before the stream answers. */
  status: BrowserSessionStatus | undefined
  /** The Worker's own words for the status, such as how to install a browser. */
  statusMessage: string
  profileName?: string | undefined
  connection: BrowserConnection
  /** Why the stream failed, while `connection` is `error`, and what the user can do while it is `refused`. */
  connectionError: string | undefined
  /**
   * The command that installs what the Worker's browser lacks, from its system
   * info; empty or undefined when no single command applies.
   */
  installCommand: string | undefined
  /** The id of the ready restart that still needs to be shown, or empty/undefined when none. */
  restartId: string | undefined
  onScreen: boolean

  /**
   * The name of the network Worker that `statusMessage` reports as offline or
   * unreachable; undefined when it reports none. The Worker states it by id.
   */
  networkWorkerName: string | undefined
  /** Read the Worker's system info again and open the stream again. */
  onCheckAgain: () => void
  /** Open the stream again, which starts a stopped browser. */
  onStartAgain: () => void
  onDismissRestartNotice: (restartId: string) => void
}

/**
 * Everything the page area says instead of the page, or over it:
 *
 * - STARTING: a spinner, while Chromium starts or the tab's context opens.
 * - UNAVAILABLE: why this Worker cannot run a browser, in the Worker's words,
 *   the setup command when one applies,
 *   and **Check Again**.
 * - SUSPENDED: the browser stopped, or the network Worker of the tab's route
 *   is offline; **Start Again** opens the stream, which is a use that starts
 *   it.
 * - READY with a status message, such as a route that cannot open again: one
 *   line over the page, which stays usable.
 * - The stream is connecting or failed, before any state arrived.
 * - The Hub refused the stream: what the user can do, with **Reload LeapMux**.
 *   It covers each state, because the last one is out of date.
 * - The notice, once per restart, that the page was reloaded. It mentions
 *   lost sign-ins for a fresh context and dismisses itself after 8 s.
 */
export const BrowserStatusView: Component<BrowserStatusViewProps> = (props) => {
  // The status message, with the network Worker identified when the message
  // reports it offline. The name only rewords a message that exists.
  const message = () => {
    if (!props.statusMessage)
      return ''
    return props.networkWorkerName
      ? `The network Worker ${props.networkWorkerName} is offline or unreachable.`
      : props.statusMessage
  }

  const summary = () => props.statusMessage.split('\n', 1)[0] ?? ''
  const showSandboxHelp = () => props.statusMessage.endsWith(`\n${sandboxHelp}`)
  const details = () => props.statusMessage.slice(summary().length, showSandboxHelp() ? -sandboxHelp.length : undefined).trim()
  const setup = () => props.installCommand === 'leapmux daemon worker browser setup'
    || props.installCommand === 'leapmux daemon worker browser install'

  // A check opens the stream again, so it runs only while the browser is unavailable.
  const checkWhileUnavailable = () => {
    if (props.status === BrowserSessionStatus.UNAVAILABLE)
      props.onCheckAgain()
  }
  createEffect(on(() => props.onScreen, (visible) => {
    if (visible)
      checkWhileUnavailable()
  }, { defer: true }))

  const canShowRestart = () => props.onScreen && props.status === BrowserSessionStatus.READY
  const signInStatus = () => props.profileName === undefined
    ? 'Sign-ins were lost.'
    : `Cookies and sign-ins are saved in ${props.profileName || 'this profile'}.`
  const statusNotice = () => (props.status === BrowserSessionStatus.READY
    ? message()
    : '')
  const restartId = () => (canShowRestart() && props.restartId
    ? props.restartId
    : undefined)

  createEffect(on(() => props.restartId, (id) => {
    if (!id)
      return
    let remaining = RESTART_NOTICE_MS
    createEffect(() => {
      if (!canShowRestart())
        return
      const shownAt = performance.now()
      const timer = setTimeout(() => props.onDismissRestartNotice(id), remaining)
      onCleanup(() => {
        clearTimeout(timer)
        remaining = Math.max(0, remaining - (performance.now() - shownAt))
      })
    })
  }))

  return (
    <>
      <Switch>
        <Match when={props.connection === 'refused'}>
          <div class={styles.statusOverlay} role="status" data-testid="browser-status-refused">
            <p class={styles.statusMessage}>{`Cannot reach the browser. ${props.connectionError ?? ''}`}</p>
            {/* The Reload button of the toolbar reloads the page in the browser, not LeapMux. */}
            <button type="button" class="outline" onClick={() => window.location.reload()}>
              Reload LeapMux
            </button>
          </div>
        </Match>
        <Match when={props.status === BrowserSessionStatus.UNAVAILABLE}>
          <div class={styles.statusOverlay} data-testid="browser-status-unavailable">
            <div class={styles.unavailable} data-command-context>
              <h3 class={styles.unavailableTitle}>
                <Icon icon={Globe} size="md" />
                This Worker cannot run a browser
              </h3>
              <Show when={props.statusMessage}>
                <p class={styles.statusMessage} data-testid="browser-status-message"><HintText text={summary()} /></p>
              </Show>
              <Show when={props.installCommand}>
                {command => (
                  <CommandSnippet
                    command={command()}
                    testId="browser-install-command"
                    target={setup() && props.workerId ? { workerId: props.workerId, tabId: props.tabId, title: 'Browser Setup' } : undefined}
                    onSettled={checkWhileUnavailable}
                  />
                )}
              </Show>
              <Show when={details()}>
                <p class={styles.details}><HintText text={details()} /></p>
              </Show>
              <Show when={showSandboxHelp()}>
                <p class={styles.details}>
                  {setup() ? 'If the command does not help, see ' : 'See '}
                  <a href={sandboxHelp} target="_blank" rel="noopener noreferrer">Other ways to run the browser</a>
                  .
                </p>
              </Show>
              <div class={styles.statusActions}>
                <button type="button" class="outline" data-testid="browser-check-again" onClick={() => props.onCheckAgain()}>
                  Check Again
                </button>
              </div>
            </div>
          </div>
        </Match>
        <Match when={props.status === BrowserSessionStatus.STARTING}>
          <div class={styles.statusOverlay} role="status" data-testid="browser-status-starting">
            <Spinner size="lg" />
            <span>Starting the browser…</span>
          </div>
        </Match>
        <Match when={props.status === BrowserSessionStatus.SUSPENDED}>
          <div class={styles.statusOverlay} data-testid="browser-status-suspended">
            <p class={styles.statusMessage}>
              {message() || `Restart the browser to reopen its last page. ${signInStatus()}`}
            </p>
            <button type="button" class="outline" data-testid="browser-start-again" onClick={() => props.onStartAgain()}>
              Start Again
            </button>
          </div>
        </Match>
        <Match when={props.status === undefined && props.connection === 'error'}>
          <div class={styles.statusOverlay} role="status" data-testid="browser-status-error">
            <p class={styles.statusMessage}>{`Cannot reach the browser: ${props.connectionError ?? 'the connection failed'}. Trying again…`}</p>
          </div>
        </Match>
        <Match when={props.status === undefined && props.connection === 'connecting'}>
          <div class={styles.statusOverlay} role="status" data-testid="browser-status-connecting">
            <Spinner size="lg" />
            <span>Connecting to the browser…</span>
          </div>
        </Match>
      </Switch>
      <Show when={statusNotice() || restartId()}>
        <div class={styles.noticeStack} data-testid="browser-notice-stack">
          <Show when={statusNotice()}>
            {text => (
              <div class={styles.notice} role="status" data-testid="browser-status-notice">
                <Icon icon={Info} size="sm" />
                <span>{text()}</span>
              </div>
            )}
          </Show>
          <Show when={restartId()} keyed>
            {id => (
              <div class={styles.notice} role="status" data-testid="browser-restart-notice">
                <Icon icon={Info} size="sm" />
                <span>
                  {`The browser restarted and reloaded this page. ${signInStatus()}`}
                </span>
                <IconButton icon={X} size="sm" title="Dismiss" data-testid="browser-restart-notice-dismiss" onClick={() => props.onDismissRestartNotice(id)} />
              </div>
            )}
          </Show>
        </div>
      </Show>
    </>
  )
}
