import type { Component } from 'solid-js'
import ChevronLeft from 'lucide-solid/icons/chevron-left'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import CircleCheck from 'lucide-solid/icons/circle-check'
import Globe from 'lucide-solid/icons/globe'
import Laptop from 'lucide-solid/icons/laptop'
import Lock from 'lucide-solid/icons/lock'
import Monitor from 'lucide-solid/icons/monitor'
import { createSignal, For, Index, onCleanup, onMount, Show } from 'solid-js'
import { getRuntimeState, platformBridge, restoreWindowGeometry } from '~/api/platformBridge'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { DesktopLogFile } from '~/components/desktop/DesktopLogFile'
import { ToggleControl } from '~/components/settings/controls/ToggleControl'
import { formatErrorMessage } from '~/lib/errors'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { createLogger } from '~/lib/logger'
import { setPageTitle } from '~/lib/pageTitle'
import { formatVersionLine } from '~/lib/systemInfo'
import { motion } from '~/styles/tokens'
import * as styles from './LauncherView.css'

type Permissions = Awaited<ReturnType<typeof platformBridge.launcherPermissions>>

const Steps: Component<{ lines: string[] }> = props => (
  <ol class={styles.fdaSteps}>
    <For each={props.lines}>
      {line => (
        <li class={styles.fdaStep}>
          <Index each={line.split('*')}>{(part, i) => i % 2 === 1 ? <strong>{part()}</strong> : <>{part()}</>}</Index>
        </li>
      )}
    </For>
  </ol>
)

const Granted: Component = () => (
  <span class={styles.granted}>
    <Icon icon={CircleCheck} size="sm" />
    Granted
  </span>
)

const log = createLogger('launcher')

const httpSchemeRegex = /^https?:\/\//i

/**
 * LauncherView is the mode selection UI shown when the desktop app starts.
 * It replaces the old vanilla HTML launcher and is rendered within the
 * SolidJS SPA when running in desktop mode and not yet connected.
 */
export const LauncherView: Component<{ onConnected: () => void }> = (props) => {
  const launchURL = new URL(window.location.href)
  const cleanupWarning = launchURL.searchParams.get('cleanup_error') ?? ''
  const [page, setPage] = createSignal<'choose' | 'solo' | 'distributed'>('choose')
  let soloCard: HTMLButtonElement | undefined
  let distributedCard: HTMLButtonElement | undefined
  let heading: HTMLHeadingElement | undefined
  let address: HTMLInputElement | undefined
  let disposed = false
  const [hubUrl, setHubUrl] = createSignal('')
  const [loading, setLoading] = createSignal(false)
  const [error, setError] = createSignal('')
  const [alreadyRunningCommand, setAlreadyRunningCommand] = createSignal('')
  const [versionLine, setVersionLine] = createSignal('')
  const [fdaGranted, setFdaGranted] = createSignal(true)
  const [setup, setSetup] = createSignal<Permissions>()
  const [pending, setPending] = createSignal<boolean>()
  const [permissionError, setPermissionError] = createSignal('')
  let pageGeneration = 0
  let restartNeeded = false
  const [requested, setRequested] = createSignal(false)
  const [capture, setCapture] = createSignal<'idle' | 'checking' | 'denied' | 'granted'>('idle')
  const [optedInHere, setOptedInHere] = createSignal(false)
  let refreshing = false
  let generation = 0
  const [visible, setVisible] = createSignal(false)
  let fdaPollTimer: ReturnType<typeof setInterval> | null = null
  let containerRef: HTMLDivElement | undefined

  const isValidHubUrl = (value: string): boolean => {
    let s = value.trim()
    if (!s)
      return false
    if (!httpSchemeRegex.test(s))
      s = `https://${s}`
    try {
      const u = new URL(s)
      return u.protocol === 'http:' || u.protocol === 'https:'
    }
    catch {
      return false
    }
  }

  const canConnect = () => {
    if (loading())
      return false
    if (page() === 'distributed')
      return isValidHubUrl(hubUrl())
    return page() === 'solo' && fdaGranted()
  }

  const stopFDAPoll = () => {
    if (fdaPollTimer !== null) {
      clearInterval(fdaPollTimer)
      fdaPollTimer = null
    }
  }

  const verifyScreen = async () => {
    const request = generation
    setCapture('checking')
    try {
      const result = await platformBridge.launcherPermissions({ verifyScreen: true })
      if (generation === request) {
        setPermissionError('')
        setCapture(result.enabled && !result.problem ? 'granted' : 'denied')
      }
    }
    catch {
      if (generation === request)
        setCapture('denied')
    }
  }

  const refreshSetup = async (enabled?: boolean) => {
    if (enabled === undefined && (pending() !== undefined || refreshing || capture() === 'checking'))
      return
    const request = ++generation
    refreshing = true
    if (enabled !== undefined)
      setPending(enabled)
    try {
      const result = await platformBridge.launcherPermissions(enabled === undefined ? {} : { enabled })
      if (generation !== request)
        return
      const prev = setup()
      const next = result.problem && prev?.enabled && result.enabled
        ? { ...result, recording: prev.recording, control: prev.control }
        : result
      setSetup(next)
      setPermissionError('')
      if (!result.problem && !next.recording)
        setCapture('idle')
      if (enabled !== undefined) {
        setOptedInHere(next.enabled)
        setCapture('idle')
        setRequested(enabled && !next.recording && !next.problem)
      }
      if (optedInHere() && next.enabled && next.recording && !next.problem && capture() === 'idle' && page() === 'solo' && !loading())
        void verifyScreen()
    }
    catch (err) {
      if (generation === request) {
        // A rejected disable invalidated the pending check. Its late reply
        // cannot finish verification, so the user needs a fresh attempt.
        if (capture() === 'checking')
          setCapture('denied')
        setPermissionError(formatErrorMessage(err))
      }
    }
    finally {
      if (generation === request) {
        refreshing = false
        setPending(undefined)
      }
    }
  }

  const granted = (pane: 'recording' | 'control') => {
    const state = setup()
    if (!state?.[pane])
      return false
    return pane === 'control' || (!optedInHere() && capture() === 'idle') || capture() === 'granted'
  }

  const openSettings = async (pane: 'files' | 'recording' | 'control') => {
    const current = pageGeneration
    try {
      if (pane === 'files')
        await platformBridge.openFullDiskAccessSettings()
      else
        await platformBridge.launcherPermissions({ openPane: pane })
      if (current === pageGeneration)
        setPermissionError('')
    }
    catch (err) {
      if (current === pageGeneration)
        setPermissionError(formatErrorMessage(err))
    }
  }

  const pollAccess = async () => {
    const current = pageGeneration
    try {
      const granted = await platformBridge.checkFullDiskAccess()
      if (disposed || current !== pageGeneration || page() !== 'solo' || loading())
        return
      setFdaGranted(granted)
      const state = setup()
      if (!state || (state.enabled && (!state.recording || !state.control || Boolean(state.problem) || Boolean(permissionError()))))
        void refreshSetup()
    }
    catch (err) {
      if (current === pageGeneration && page() === 'solo')
        setPermissionError(formatErrorMessage(err))
    }
  }

  const onFocus = () => {
    if (page() === 'solo' && !loading())
      void refreshSetup()
  }

  const back = () => {
    if (loading() || page() === 'choose')
      return
    const solo = page() === 'solo'
    stopFDAPoll()
    pageGeneration++
    generation++
    refreshing = false
    setPending(undefined)
    setSetup(undefined)
    setPermissionError('')
    if (capture() === 'checking')
      setCapture('idle')
    setError('')
    setAlreadyRunningCommand('')
    setPage('choose')
    queueMicrotask(() => (solo ? soloCard : distributedCard)?.focus())
  }

  const escape = (event: KeyboardEvent) => {
    if (event.key === 'Escape' && !event.defaultPrevented && !isImeKeyEvent(event))
      back()
  }

  const fadeOut = (): Promise<void> => {
    if (!containerRef || window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches)
      return Promise.resolve()
    setVisible(false)
    return new Promise((resolve) => {
      containerRef!.addEventListener('transitionend', () => resolve(), { once: true })
      // Fallback in case transitionend doesn't fire.
      setTimeout(resolve, motion.medium + 100)
    })
  }

  const connect = async () => {
    if (loading())
      return
    setLoading(true)
    setError('')
    setAlreadyRunningCommand('')
    try {
      if (page() !== 'distributed') {
        if (restartNeeded) {
          await platformBridge.launcherPermissions({ connectAfterRestart: true })
          await platformBridge.restart()
          return
        }
        const result = await platformBridge.connectSolo()
        if (result?.status === 'already_running') {
          setVisible(true)
          setAlreadyRunningCommand(result.stopCommand)
          setLoading(false)
          return
        }
      }
      else {
        await platformBridge.connectDistributed(hubUrl().trim())
      }
      await fadeOut()
      props.onConnected()
    }
    catch (err) {
      setVisible(true)
      const reason = formatErrorMessage(err)
      setError(page() === 'distributed' ? reason : `Could not launch LeapMux Desktop. ${reason}`)
      setLoading(false)
    }
  }

  const solo = async () => {
    setError('')
    setAlreadyRunningCommand('')
    setLoading(true)
    try {
      const granted = await platformBridge.checkFullDiskAccess()
      if (disposed)
        return
      setFdaGranted(granted)
      setLoading(false)
      if (granted && !restartNeeded) {
        await connect()
        return
      }
      restartNeeded = true
      setPage('solo')
      setVisible(true)
      queueMicrotask(() => heading?.focus())
      void refreshSetup()
      stopFDAPoll()
      fdaPollTimer = setInterval(pollAccess, 1000)
    }
    catch (err) {
      setLoading(false)
      setVisible(true)
      setError(`Could not check Full Disk Access. ${formatErrorMessage(err)}`)
    }
  }

  const distributed = () => {
    setError('')
    setAlreadyRunningCommand('')
    setPage('distributed')
    queueMicrotask(() => address?.focus())
  }

  const handleHubUrlKeyDown = (e: KeyboardEvent) => {
    // An Enter that commits the text of an IME must not connect.
    if (e.key !== 'Enter' || e.repeat || isImeKeyEvent(e))
      return
    e.preventDefault()
    if (canConnect())
      void connect()
  }

  onMount(async () => {
    setPageTitle('')
    window.addEventListener('keydown', escape)
    window.addEventListener('focus', onFocus)
    try {
      const [, { config, buildInfo, launchVisibility }] = await Promise.all([
        getRuntimeState(),
        platformBridge.getStartupInfo(),
      ])
      if (buildInfo.version)
        setVersionLine(formatVersionLine(buildInfo))

      // Restore saved window geometry on startup. `launchVisibility` decides
      // whether the window is shown at all: the shell reports `hidden` or
      // `minimized` for a login launch the user asked to start out of the way.
      await restoreWindowGeometry(
        config.window_width,
        config.window_height,
        config.window_mode,
        launchVisibility,
      )

      if (config.mode === 'distributed' && config.hub_url) {
        setHubUrl(config.hub_url)
      }
      if (config.mode) {
        const showTimer = setTimeout(setVisible, 1000, true)
        if (config.mode === 'solo') {
          await solo()
        }
        else {
          distributed()
          await connect()
          if (error())
            address?.focus()
        }
        clearTimeout(showTimer)
      }
      else {
        setVisible(true)
      }
    }
    catch (err) {
      // Config load failed — show launcher anyway.
      log.error('failed to initialize launcher:', err)
      setVisible(true)
    }
    if (cleanupWarning) {
      if (!error() && !alreadyRunningCommand())
        setError(cleanupWarning)
      // Scrub the one-shot warning from the URL so a manual reload does not
      // re-surface it. Done here in onMount rather than the component body so
      // the global history mutation is a lifecycle side effect, not a
      // render-time one.
      launchURL.searchParams.delete('cleanup_error')
      window.history.replaceState(window.history.state, '', launchURL)
    }
  })

  onCleanup(() => {
    disposed = true
    pageGeneration++
    window.removeEventListener('keydown', escape)
    window.removeEventListener('focus', onFocus)
    generation++
    stopFDAPoll()
  })

  return (
    <div
      ref={containerRef}
      class={styles.container}
      style={{
        opacity: visible()
          ? 1
          : 0,
      }}
    >
      <div class={styles.header}>
        <Show when={page() !== 'choose'}>
          <button type="button" class={`outline small ${styles.back}`} disabled={loading()} onClick={back}>
            <Icon icon={ChevronLeft} size="sm" />
            Back
          </button>
        </Show>
        <h1 ref={heading} class={styles.title} tabIndex={-1} aria-live="polite">
          {page() === 'choose' ? 'LeapMux' : page() === 'solo' ? 'Solo' : 'Distributed'}
        </h1>
        <p class={styles.subtitle}>
          {page() === 'choose' ? 'Choose how to use LeapMux' : page() === 'solo' ? 'Let your agents work on this Mac' : 'Connect to a LeapMux Hub'}
        </p>
      </div>

      <Show when={page() === 'choose'}>
        <div class={styles.modeCards}>
          <button ref={soloCard} type="button" class={styles.modeCard} disabled={loading()} onClick={solo}>
            <span class={styles.modeHeader}>
              <Icon icon={Laptop} size="lg" />
              <span class={styles.modeTitle}>Solo</span>
              <Show when={loading()} fallback={<Icon icon={ChevronRight} size="sm" />}>
                <Spinner />
                Launching…
              </Show>
            </span>
            <span class={styles.modeDescription}>Run LeapMux on this computer without a server, network setup, or account.</span>
          </button>
          <button ref={distributedCard} type="button" class={styles.modeCard} disabled={loading()} onClick={distributed}>
            <span class={styles.modeHeader}>
              <Icon icon={Globe} size="lg" />
              <span class={styles.modeTitle}>Distributed</span>
              <Icon icon={ChevronRight} size="sm" />
            </span>
            <span class={styles.modeDescription}>Connect to a LeapMux Hub on another computer and use the agents on all its machines.</span>
          </button>
        </div>
      </Show>

      <Show when={page() === 'distributed'}>
        <div class={styles.panel}>
          <label class={styles.label} for="hubUrl">Hub URL</label>
          <input
            ref={address}
            id="hubUrl"
            class={styles.input}
            type="text"
            placeholder="https://hub.example.com"
            value={hubUrl()}
            onInput={(e) => {
              setHubUrl(e.currentTarget.value)
              setError('')
            }}
            onKeyDown={handleHubUrlKeyDown}
            autocomplete="off"
            autocorrect="off"
            autocapitalize="off"
            spellcheck={false}
          />
          <p class={styles.hint}>The Hub must already run. Ask the person who set it up for its address.</p>
        </div>
      </Show>
      <Show when={page() === 'solo'}>
        <div class={styles.panel}>
          <Show when={setup()}>
            {state => (
              <div class={styles.fdaCard}>
                <div class={styles.fdaHeader}>
                  <span class={styles.fdaIcon}><Icon icon={Lock} size="md" /></span>
                  <h4 class={styles.fdaTitle}>Full Disk Access</h4>
                  <Show when={!fdaGranted()} fallback={<Granted />}>
                    <span class="badge compact" data-variant="secondary">Required</span>
                    <button type="button" class={`outline ${styles.fdaButton}`} onClick={() => openSettings('files')}>
                      Open System Settings
                    </button>
                  </Show>
                </div>
                <Show when={!fdaGranted()}>
                  <p class={styles.fdaText}>Your agents need access to protected files in your home folder.</p>
                  <Steps lines={state().file_steps} />
                  <p class={styles.fdaText}>{state().file_password}</p>
                </Show>
                <div class={styles.permission}>
                  <div class={styles.fdaHeader}>
                    <span class={styles.fdaIcon}><Icon icon={Monitor} size="md" /></span>
                    <h4 class={styles.fdaTitle}>Computer Use</h4>
                    <span class="badge compact" data-variant="secondary">Optional</span>
                    <div class={styles.toggle}>
                      <ToggleControl
                        ariaLabel="Computer Use"
                        value={pending() ?? state().enabled}
                        disabled={pending() !== undefined || loading()}
                        onChange={enabled => void refreshSetup(enabled)}
                      />
                    </div>
                  </div>
                  <p class={styles.fdaText}>Let your agents see your screen and use the mouse and keyboard, including in password prompts.</p>
                </div>
                <Show when={state().enabled}>
                  <For each={['recording', 'control'] as const}>
                    {pane => (
                      <div class={styles.permission}>
                        <div class={styles.fdaHeader}>
                          <strong>{pane === 'recording' ? 'Record the screen' : 'Control all apps'}</strong>
                          <Show when={granted(pane)}><Granted /></Show>
                          <Show when={!state()[pane]}>
                            <button type="button" class={`outline ${styles.fdaButton}`} onClick={() => openSettings(pane)}>
                              {pane === 'recording' && requested() ? 'No Dialog? Open Settings' : 'Open System Settings'}
                            </button>
                          </Show>
                        </div>
                        <Show when={pane === 'recording' && state().recording && !granted('recording')}>
                          <p class={styles.fdaText} role="status">{state().direct_access}</p>
                          <Show when={capture() === 'denied'}>
                            <button type="button" class="outline small" onClick={() => void verifyScreen()}>Check Again</button>
                          </Show>
                        </Show>
                        <Show when={fdaGranted() && !state()[pane] && (pane === 'recording' || granted('recording'))}>
                          <Steps lines={pane === 'recording' ? state().recording_steps : state().control_steps} />
                          <Show when={pane === 'control'}>
                            <p class={styles.fdaText}>{state().password}</p>
                          </Show>
                        </Show>
                      </div>
                    )}
                  </For>
                </Show>
                <Show when={state().problem}><p class={styles.errorText}>{state().problem}</p></Show>
              </div>
            )}
          </Show>
        </div>
      </Show>

      <Show when={page() !== 'choose'}>
        <div class={styles.connectSection}>
          <button type="button" class={styles.connectBtn} disabled={!canConnect()} onClick={connect}>
            {loading() && <Spinner />}
            {page() === 'solo' ? (loading() ? 'Launching…' : 'Launch') : (loading() ? 'Connecting…' : 'Connect')}
          </button>
          <Show when={page() === 'solo' && fdaGranted()}>
            <p class={styles.fdaText}>LeapMux restarts once when you launch it.</p>
          </Show>
        </div>
      </Show>
      <Show when={alreadyRunningCommand() || error() || permissionError()}>
        <Show
          when={alreadyRunningCommand()}
          fallback={<div class={styles.errorText} role="alert">{error() || permissionError()}</div>}
        >
          {command => (
            <div class={`${styles.errorText} ${styles.alreadyRunningAlert}`} role="alert" data-testid="solo-already-running">
              <p class={styles.alreadyRunningMessage}>
                {page() === 'solo'
                  ? 'LeapMux already runs in the background on this computer. Stop it with this command, then click Launch again.'
                  : 'LeapMux already runs in the background on this computer. Stop it with this command, then click Solo again.'}
              </p>
              <CommandSnippet command={command()} testId="solo-stop-command" />
            </div>
          )}
        </Show>
        <div class={styles.logFile}><DesktopLogFile /></div>
      </Show>
      <Show when={page() === 'choose'}>
        <div class={styles.versionText}>{versionLine() || '\u00A0'}</div>
      </Show>
    </div>
  )
}
