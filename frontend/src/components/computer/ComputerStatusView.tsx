import type { Component } from 'solid-js'
import type { ComputerSessionView } from './computerSessionView'
import type { ComputerAvailability, ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import type { ComputerConnection } from '~/stores/computer.store'
import CheckCircle2 from 'lucide-solid/icons/circle-check'
import XCircle from 'lucide-solid/icons/circle-x'
import Info from 'lucide-solid/icons/info'
import Monitor from 'lucide-solid/icons/monitor'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import AlertTriangle from 'lucide-solid/icons/triangle-exclamation-point'
import { createEffect, createMemo, For, Match, on, Show, Switch } from 'solid-js'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { HintText } from '~/components/common/HintText'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { ComputerSessionMode, ComputerSessionStatus } from '~/generated/proto/leapmux/v1/computer_pb'
import { formatMachineOS } from '~/lib/machineOs'
import { computerSetup } from './computerCommands'
import * as styles from './ComputerPane.css'

export interface ComputerStatusViewProps {
  onScreen?: boolean
  workerId?: string
  tabId?: string
  availability: ComputerAvailability | undefined
  mode?: ComputerSessionMode | undefined
  state: ComputerState | undefined
  session: ComputerSessionView
  connection: ComputerConnection
  connectionError: string | undefined
  onCheckAgain: () => void
}

interface PreflightItem {
  id: string
  label: string
  ok: boolean
  detail: string
  videoSetup?: boolean
}

/** When the stop shortcut does nothing on the OS of the Worker; empty when LeapMux knows no such case. */
function stopShortcutLimit(os: string): string {
  switch (os.toLowerCase()) {
    case 'darwin':
      return ' The shortcut has no effect while a password field has the focus.'
    case 'windows':
      return ' The shortcut may have no effect while a program with administrator rights has the focus.'
    default:
      return ''
  }
}

/** Only LeapMux Computer Use knows its permissions, and how this version of macOS calls them. */
function permissionDetail(granted: boolean, help: string): string {
  if (granted)
    return 'Granted to LeapMux Computer Use.'
  return help ? `${help}.` : 'LeapMux checks this permission when LeapMux Computer Use runs.'
}

function linuxEncoderCheck(avail: ComputerAvailability): PreflightItem {
  return {
    id: 'linux-encoders',
    label: 'Video encoder availability',
    videoSetup: !avail.hwEncoders.length && !avail.openh264Available && !avail.openh264DownloadAllowed,
    ok: avail.hwEncoders.length > 0 || avail.openh264Available,
    detail: avail.hwEncoders.length > 0
      ? `Hardware encoders detected: ${avail.hwEncoders.join(', ')}.`
      : avail.openh264Available
        ? 'Cisco OpenH264 software fallback ready.'
        : avail.openh264DownloadAllowed
          ? 'No hardware encoder detected; pinned Cisco OpenH264 will download on demand.'
          : 'LeapMux uses JPEG because no hardware encoder is available. To allow the download of Cisco OpenH264, run this command.',
  }
}

function buildChecklist(avail: ComputerAvailability): PreflightItem[] {
  const os = (avail.os || '').toLowerCase()
  const suggestSignIn = (os === 'darwin' || os === 'windows') && avail.diagnostics.length === 0
  const disconnected = suggestSignIn
    ? 'Sign in to the desktop of this machine, so that LeapMux Computer Use can connect.'
    : 'Not connected to this Worker.'
  const items: PreflightItem[] = [
    {
      id: 'companion-installed',
      label: 'LeapMux Computer Use installed',
      ok: avail.companionInstalled,
      detail: avail.companionInstalled
        ? 'Installed on this Worker.'
        : 'Install LeapMux Computer Use on this Worker.',
    },
    {
      id: 'companion-connected',
      label: 'LeapMux Computer Use running',
      ok: avail.companionConnected,
      detail: avail.companionConnected
        ? 'Connected in the desktop session of the signed-in user.'
        : avail.physicalUnavailableReason || disconnected,
    },
  ]

  if (os === 'darwin') {
    items.push(
      {
        id: 'macos-screen-recording',
        label: 'Permission to record the screen',
        ok: avail.screenRecordingGranted,
        detail: permissionDetail(avail.screenRecordingGranted, avail.screenRecordingHelp),
      },
      {
        id: 'macos-accessibility',
        label: 'Permission to control all applications',
        ok: avail.accessibilityGranted,
        detail: permissionDetail(avail.accessibilityGranted, avail.accessibilityHelp),
      },
    )
    return items
  }

  // The Linux Worker checks its own PATH and the OpenH264 installation.
  if (os === 'linux') {
    items.push({
      id: 'linux-session',
      label: 'Virtual desktop',
      ok: avail.virtualModeAvailable,
      detail: avail.virtualModeAvailable
        ? `Virtual desktop backend available (\`${avail.virtualBackend || 'headless'}\`).`
        : 'Install `sway` or `Xvfb` to use an isolated desktop.',
    })
  }

  if (!avail.companionConnected) {
    if (os === 'linux' && avail.openh264Available)
      items.push(linuxEncoderCheck(avail))
    return items
  }

  if (os === 'linux') {
    items.push({
      id: 'linux-physical',
      label: 'Physical desktop',
      ok: !avail.physicalUnavailableReason && avail.screenRecordingGranted,
      detail: avail.physicalUnavailableReason || (avail.screenRecordingGranted
        ? 'LeapMux Computer Use found a desktop session.'
        : 'No supported physical session is available.'),
    }, linuxEncoderCheck(avail))
  }
  else if (os === 'windows') {
    items.push(
      {
        id: 'windows-session',
        label: 'Windows interactive desktop session',
        ok: avail.screenRecordingGranted && avail.accessibilityGranted,
        detail: avail.screenRecordingGranted && avail.accessibilityGranted
          ? 'Interactive DXGI/WGC capture and SendInput are ready in your signed-in session.'
          : 'Sign in to the desktop of the Windows machine. LeapMux never installs privileged desktop services.',
      },
      {
        id: 'windows-encoders',
        label: 'Media Foundation encoders',
        ok: avail.hwEncoders.length > 0,
        detail: avail.hwEncoders.length > 0
          ? `Detected encoders: ${avail.hwEncoders.join(', ')}.`
          : 'Windows offers no video encoder. LeapMux sends JPEG pictures.',
      },
    )
  }

  return items
}

/**
 * OS-aware preflight, policy-disabled, offline, connecting, and refused overlay for a
 * Computer tab.
 */
export const ComputerStatusView: Component<ComputerStatusViewProps> = (props) => {
  const status = () => props.state?.status
  const policyDisabled = () => props.session.policyDisabled

  const target = (title: string) => props.workerId ? { workerId: props.workerId, tabId: props.tabId, title } : undefined
  const checklist = createMemo(() => props.availability ? buildChecklist(props.availability) : [])
  /** Why the start failed, unless a row of the checklist says it already. */
  const startError = () => {
    const error = props.session.hostCheckFailed && !policyDisabled() ? props.connectionError : undefined
    const inChecklist = checklist().some(item => error && item.detail.includes(error))
    return inChecklist ? undefined : error
  }

  const physicalUnavailable = () => (props.state?.mode ?? props.mode) === ComputerSessionMode.PHYSICAL
    && Boolean(props.availability?.physicalUnavailableReason)
  const showPreflight = () => policyDisabled()
    || physicalUnavailable()
    || props.session.hostCheckFailed
    || status() === ComputerSessionStatus.OFFLINE
    || status() === ComputerSessionStatus.PREFLIGHT

  // A check opens the stream again, so it runs only while the setup card shows.
  const checkDuringSetup = () => {
    if (showPreflight())
      props.onCheckAgain()
  }
  createEffect(on(() => props.onScreen, (visible) => {
    if (visible)
      checkDuringSetup()
  }, { defer: true }))

  return (
    <Switch>
      <Match when={props.session.connectionRefused}>
        <div class={styles.statusOverlay} role="status" data-testid="computer-status-refused">
          <div class={styles.statusCard}>
            <h3 class={styles.statusTitle}>
              <Icon icon={Monitor} size="md" />
              Cannot reach the Computer session
            </h3>
            <p class={styles.statusMessage}>{props.connectionError}</p>
            <div class={styles.statusActions}>
              <button
                type="button"
                class={`outline small ${styles.labeledButton}`}
                onClick={() => window.location.reload()}
              >
                <Icon icon={RefreshCw} size="sm" />
                Reload LeapMux
              </button>
            </div>
          </div>
        </div>
      </Match>

      <Match when={showPreflight()}>
        <div class={styles.statusOverlay} data-testid="computer-status-preflight">
          <div class={styles.statusCard} data-command-context>
            <h3 class={styles.statusTitle}>
              <Icon icon={Monitor} size="md" />
              {policyDisabled()
                ? 'Computer Use is disabled on this Worker'
                : `${formatMachineOS(props.availability?.os ?? '') || 'Desktop'} Computer Use setup`}
            </h3>

            <Show
              when={policyDisabled()}
              fallback={(
                <Show when={!physicalUnavailable() || props.availability?.virtualModeAvailable}>
                  <p class={styles.statusMessage} data-testid="computer-status-message">
                    {physicalUnavailable()
                      ? 'To use an isolated desktop, open a new Computer tab and choose Virtual.'
                      : 'Complete the host checks below in your signed-in desktop session to start live streaming.'}
                  </p>
                </Show>
              )}
            >
              <p class={styles.statusMessage} data-testid="computer-policy-disabled-message">
                Run this command to let agents see and control the screen.
              </p>
              <CommandSnippet {...computerSetup(props.availability, target('Computer Setup'), '--mode control')} testId="computer-enable-command" onSettled={checkDuringSetup} />
            </Show>

            <Show when={physicalUnavailable() && !policyDisabled() && props.availability?.os === 'linux' && props.availability.linuxInputSetup}>
              {guide => (
                <div class={styles.noticeBox} data-testid="computer-input-setup" data-command-context>
                  <div>
                    <p class={styles.statusMessage}><HintText text={guide().steps[0] ?? ''} /></p>
                    <p class={styles.statusMessage}><HintText text={guide().steps[1] ?? ''} /></p>
                    <Show when={guide().command}>
                      {command => (
                        <CommandSnippet
                          command={command()}
                          testId="computer-enable-command"
                          target={/^sudo usermod -aG input [a-z_][\w.-]*$/i.test(command()) ? target('Keyboard Setup') : undefined}
                          onSettled={checkDuringSetup}
                        />
                      )}
                    </Show>
                    <p class={styles.statusMessage}><HintText text={guide().steps[2] ?? ''} /></p>
                  </div>
                </div>
              )}
            </Show>

            <Show when={startError()}>
              {error => <p class={styles.statusMessage} data-testid="computer-status-start-error"><HintText text={error()} /></p>}
            </Show>

            <Show when={props.availability?.workerHasMacosTccWarning}>
              <div class={styles.warningBox} role="alert" data-variant="warning" data-testid="computer-macos-tcc-warning">
                <Icon icon={AlertTriangle} size="sm" />
                <span>
                  The Worker binary itself appears to hold the macOS permission to record the screen or to control applications.
                  Remove those permissions from the Worker and grant them only to LeapMux Computer Use.app so agent shells never inherit desktop capture privileges.
                </span>
              </div>
            </Show>

            <Show when={props.availability}>
              <ul class={styles.checklist} data-testid="computer-preflight-checklist">
                <For each={checklist()}>
                  {item => (
                    <li class={styles.checklistRow} data-testid={`computer-check-${item.id}`} data-ok={item.ok ? 'true' : 'false'} data-command-context>
                      <div class={styles.checklistLabel}>
                        <span class={styles.checklistHeading}>{item.label}</span>
                        <span class={styles.checklistDetail}><HintText text={item.detail} /></span>
                        <Show when={item.videoSetup && !policyDisabled()}>
                          <CommandSnippet
                            {...computerSetup(props.availability, target('Video Setup'), '--allow-openh264-download=true')}
                            testId="computer-video-command"
                            onSettled={checkDuringSetup}
                          />
                        </Show>
                      </div>
                      <Icon
                        icon={item.ok ? CheckCircle2 : XCircle}
                        size="sm"
                        class={item.ok ? styles.checkReady : styles.checkRequired}
                        aria-label={item.ok ? 'Ready' : 'Action required'}
                      />
                    </li>
                  )}
                </For>
              </ul>
            </Show>

            <Show when={(props.availability?.diagnostics.length ?? 0) > 0}>
              <div class={styles.noticeBox} data-testid="computer-preflight-diagnostics">
                <Icon icon={Info} size="sm" />
                <span><HintText text={props.availability?.diagnostics.join(' · ') ?? ''} /></span>
              </div>
            </Show>

            <div class={styles.noticeBox} data-testid="computer-local-handoff-notice">
              <Icon icon={Info} size="sm" />
              <span>
                LeapMux controls only the visible session of the signed-in user, and never a login screen. A person at the machine can stop the control with the stop shortcut.
                {stopShortcutLimit(props.availability?.os ?? '')}
              </span>
            </div>

            <div class={styles.statusActions}>
              <button
                type="button"
                class={`outline small ${styles.labeledButton}`}
                data-testid="computer-check-again"
                onClick={() => props.onCheckAgain()}
              >
                <Icon icon={RefreshCw} size="sm" />
                Check Again
              </button>
            </div>
          </div>
        </div>
      </Match>

      <Match when={status() === undefined && props.connection === 'error'}>
        <div class={styles.statusOverlay} role="status" data-testid="computer-status-error">
          <div class={styles.statusCard}>
            <h3 class={styles.statusTitle}>
              <Icon icon={Monitor} size="md" />
              Cannot reach the Computer session
            </h3>
            <p class={styles.statusMessage}>{props.connectionError ?? 'The connection failed'}</p>
            <p class={styles.statusMessage}>Trying again…</p>
            <div class={styles.statusActions}>
              <button
                type="button"
                class={`outline small ${styles.labeledButton}`}
                data-testid="computer-check-again"
                onClick={() => props.onCheckAgain()}
              >
                <Icon icon={RefreshCw} size="sm" />
                Check Again
              </button>
            </div>
          </div>
        </div>
      </Match>

      <Match when={status() === undefined && props.connection === 'connecting'}>
        <div class={styles.statusOverlay} role="status" data-testid="computer-status-connecting">
          <Spinner size="lg" />
          <span>Connecting to the computer session…</span>
        </div>
      </Match>
    </Switch>
  )
}
