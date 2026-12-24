import type { Component } from 'solid-js'
import Globe from 'lucide-solid/icons/globe'
import Laptop from 'lucide-solid/icons/laptop'
import Lock from 'lucide-solid/icons/lock'
import { createSignal, onCleanup, onMount, Show } from 'solid-js'
import { getRuntimeState, platformBridge, restoreWindowGeometry } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { DesktopLogFile } from '~/components/desktop/DesktopLogFile'
import { formatErrorMessage } from '~/lib/errors'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { createLogger } from '~/lib/logger'
import { setPageTitle } from '~/lib/pageTitle'
import { formatVersionLine } from '~/lib/systemInfo'
import { motion } from '~/styles/tokens'
import * as styles from './LauncherView.css'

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
  const [mode, setMode] = createSignal<'solo' | 'distributed'>('solo')
  const [hubUrl, setHubUrl] = createSignal('')
  const [loading, setLoading] = createSignal(false)
  const [error, setError] = createSignal('')
  const [versionLine, setVersionLine] = createSignal('')
  const [fdaGranted, setFdaGranted] = createSignal(true)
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

  const needsFullDiskAccess = () => mode() === 'solo' && !fdaGranted()

  const canConnect = () => {
    if (loading())
      return false
    if (mode() === 'distributed')
      return isValidHubUrl(hubUrl())
    return !needsFullDiskAccess()
  }

  const stopFDAPoll = () => {
    if (fdaPollTimer !== null) {
      clearInterval(fdaPollTimer)
      fdaPollTimer = null
    }
  }

  const checkFDA = async () => {
    try {
      const granted = await platformBridge.checkFullDiskAccess()
      const wasBlocked = !fdaGranted()
      setFdaGranted(granted)
      if (granted && wasBlocked) {
        stopFDAPoll()
        await platformBridge.restart()
      }
    }
    catch {
      setFdaGranted(true)
    }
  }

  const startFDAPoll = () => {
    stopFDAPoll()
    fdaPollTimer = setInterval(checkFDA, 1000)
  }

  const selectMode = async (m: 'solo' | 'distributed') => {
    setMode(m)
    setError('')
    if (m === 'solo') {
      await checkFDA()
      if (!fdaGranted())
        startFDAPoll()
    }
    else {
      stopFDAPoll()
    }
  }

  const fadeOut = (): Promise<void> => {
    if (!containerRef)
      return Promise.resolve()
    setVisible(false)
    return new Promise((resolve) => {
      containerRef!.addEventListener('transitionend', () => resolve(), { once: true })
      // Fallback in case transitionend doesn't fire.
      setTimeout(resolve, motion.medium + 100)
    })
  }

  const connect = async () => {
    setLoading(true)
    setError('')
    try {
      if (mode() === 'solo') {
        await platformBridge.connectSolo()
      }
      else {
        await platformBridge.connectDistributed(hubUrl().trim())
      }
      await fadeOut()
      props.onConnected()
    }
    catch (err) {
      setVisible(true)
      setError(formatErrorMessage(err))
      setLoading(false)
    }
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
        setMode(config.mode as 'solo' | 'distributed')
      }

      // Auto-connect if user has previously connected.
      if (config.mode) {
        if (config.mode === 'solo') {
          await checkFDA()
          if (!fdaGranted()) {
            startFDAPoll()
            setVisible(true)
            return
          }
        }

        // Auto-connect silently — don't fade in unless it takes > 1s.
        const showTimer = setTimeout(setVisible, 1000, true)
        await connect()
        clearTimeout(showTimer)
      }
      else {
        // First launch or returning from Switch Mode — show launcher.
        await checkFDA()
        if (!fdaGranted())
          startFDAPoll()
        setVisible(true)
      }
    }
    catch (err) {
      // Config load failed — show launcher anyway.
      log.error('failed to initialize launcher:', err)
      setVisible(true)
    }
    if (cleanupWarning) {
      setError(cleanupWarning)
      // Scrub the one-shot warning from the URL so a manual reload does not
      // re-surface it. Done here in onMount rather than the component body so
      // the global history mutation is a lifecycle side effect, not a
      // render-time one.
      launchURL.searchParams.delete('cleanup_error')
      window.history.replaceState(window.history.state, '', launchURL)
    }
  })

  onCleanup(() => stopFDAPoll())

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
        <h1 class={styles.title}>LeapMux</h1>
        <p class={styles.subtitle}>Choose how to use LeapMux</p>
      </div>

      <div class={styles.modeCards}>
        <button
          type="button"
          class={`${styles.modeCard} ${mode() === 'solo'
            ? styles.modeCardSelected
            : ''}`}
          onClick={() => selectMode('solo')}
        >
          <div class={styles.modeHeader}>
            <span class={styles.modeIcon}><Icon icon={Laptop} size="lg" /></span>
            <h3 class={styles.modeTitle}>Solo</h3>
          </div>
          <p class={styles.modeDescription}>
            Run LeapMux on this computer. It needs no server, no network setup, and
            no account, and it stores your work on this computer. Choose this when
            you use one computer, or when you want to try LeapMux.
          </p>
        </button>

        <button
          type="button"
          class={`${styles.modeCard} ${mode() === 'distributed'
            ? styles.modeCardSelected
            : ''}`}
          onClick={() => selectMode('distributed')}
        >
          <div class={styles.modeHeader}>
            <span class={styles.modeIcon}><Icon icon={Globe} size="lg" /></span>
            <h3 class={styles.modeTitle}>Distributed</h3>
          </div>
          <p class={styles.modeDescription}>
            Connect to a LeapMux Hub on another computer. The Hub connects your
            machines, so you can use the agents on all of them from here. Several
            people can share one Hub, and each person sees only their own
            workspaces. The Hub must already run, and you need its address.
          </p>
        </button>
      </div>

      {/*
        Collapsible hub URL input — animated height via grid 0fr → 1fr. A
        collapsed section is inert, so the Tab key does not reach its controls.
      */}
      <div
        class={`${styles.collapsible} ${mode() === 'distributed'
          ? styles.collapsibleVisible
          : ''}`}
        inert={mode() !== 'distributed'}
      >
        <div class={styles.collapsibleInner}>
          <label class={styles.label} for="hubUrl">Hub URL</label>
          <input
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
        </div>
      </div>

      {/* Collapsible Full Disk Access notice */}
      <div
        class={`${styles.collapsible} ${needsFullDiskAccess()
          ? styles.collapsibleVisible
          : ''}`}
        inert={!needsFullDiskAccess()}
      >
        <div class={styles.collapsibleInner}>
          <div class={styles.fdaCard}>
            <div class={styles.fdaHeader}>
              <span class={styles.fdaIcon}><Icon icon={Lock} size="md" /></span>
              <h4 class={styles.fdaTitle}>Full Disk Access required</h4>
            </div>
            <div class={styles.fdaBody}>
              <p class={styles.fdaText}>
                Solo mode needs Full Disk Access to read the files in your home
                folder. Grant the access in System Settings. LeapMux then restarts by
                itself.
              </p>
              <button
                type="button"
                class={`outline ${styles.fdaButton}`}
                onClick={() => platformBridge.openFullDiskAccessSettings()}
              >
                Open System Settings
              </button>
            </div>
          </div>
        </div>
      </div>

      <div class={styles.connectSection}>
        <button
          type="button"
          class={styles.connectBtn}
          disabled={!canConnect()}
          onClick={connect}
        >
          {loading() && <Spinner />}
          Connect
        </button>
        {/* Collapsible error message */}
        <div
          class={`${styles.collapsible} ${error()
            ? styles.collapsibleVisible
            : ''}`}
          style={{ 'margin-top': 0 }}
        >
          <div class={styles.collapsibleInner}>
            <div class={styles.errorText}>{error()}</div>
            {/* The log states more than the message, and the user needs both for a report. */}
            <Show when={error()}>
              <div class={styles.logFile}>
                <DesktopLogFile />
              </div>
            </Show>
          </div>
        </div>
      </div>

      <div class={styles.versionText}>
        {versionLine() || '\u00A0'}
      </div>
    </div>
  )
}
