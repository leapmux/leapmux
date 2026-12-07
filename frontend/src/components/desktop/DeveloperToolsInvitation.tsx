import Terminal from 'lucide-solid/icons/terminal'
import X from 'lucide-solid/icons/x'
import { createEffect, createSignal, Match, onCleanup, Show, Switch } from 'solid-js'
import { desktopSetup, platformBridge } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { Spinner } from '~/components/common/Spinner'
import { openDeveloperTools } from '~/components/shell/UserMenuState'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import * as styles from './DeveloperToolsInvitation.css'

const log = createLogger('developerToolsInvitation')

type BannerPhase = 'prompt' | 'applying' | 'done' | 'undoing' | 'error'

interface InitialOffSnapshot {
  terminal: boolean
  agents: boolean
}

function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError'
}

export function DeveloperToolsInvitation(props: { ready: boolean }) {
  const [show, setShow] = createSignal(false)
  const [phase, setPhase] = createSignal<BannerPhase>('prompt')
  const [noteCount, setNoteCount] = createSignal(0)
  const [errorMessage, setErrorMessage] = createSignal('')
  const [failedAction, setFailedAction] = createSignal<'setup' | 'undo'>('setup')
  const [canUndo, setCanUndo] = createSignal(false)

  let claimStarted = false
  let disposed = false
  let initialOff: InitialOffSnapshot | null = null
  let activeController: AbortController | null = null
  let scopeAbortCleanup: (() => void) | null = null

  function clearScopeListener() {
    scopeAbortCleanup?.()
    scopeAbortCleanup = null
  }

  onCleanup(() => {
    disposed = true
    activeController?.abort()
    clearScopeListener()
  })

  function dismiss() {
    activeController?.abort()
    activeController = null
    setShow(false)
  }

  function bindScopeSignal(): AbortSignal | null {
    const scope = currentWorkerTrustScope()
    if (!scope || scope.signal.aborted)
      return null
    activeController?.abort()
    const controller = new AbortController()
    activeController = controller
    const onScopeAbort = () => {
      controller.abort()
      setShow(false)
    }
    clearScopeListener()
    scope.signal.addEventListener('abort', onScopeAbort, { once: true })
    scopeAbortCleanup = () => scope.signal.removeEventListener('abort', onScopeAbort)
    return controller.signal
  }

  createEffect(() => {
    if (!props.ready || claimStarted)
      return
    claimStarted = true
    void claim()
  })

  async function claim() {
    try {
      const signal = bindScopeSignal()
      if (!signal)
        return
      const result = await platformBridge.claimSetupSuggestion()
      if (disposed || signal.aborted)
        return
      if (result.claimed)
        setShow(true)
    }
    catch (err) {
      if (!disposed && !isAbortError(err))
        log.warn('Could not check for a developer tools invitation', err)
    }
  }

  async function runSetUp() {
    const signal = bindScopeSignal()
    if (!signal)
      return
    setPhase('applying')
    setErrorMessage('')
    try {
      // Capture pre-click OFF snapshot once per banner session so Retry after a
      // partial failure never overwrites what Undo should revert.
      if (!initialOff) {
        const before = await desktopSetup.getDeveloperTools({}, { signal })
        if (disposed || signal.aborted)
          return
        const st = before.status
        initialOff = {
          terminal: st?.terminal?.state === SetupCapabilityState.OFF || st?.terminal?.state === SetupCapabilityState.UNSPECIFIED,
          agents: st?.agents?.state === SetupCapabilityState.OFF || st?.agents?.state === SetupCapabilityState.UNSPECIFIED,
        }
        setCanUndo(initialOff.terminal || initialOff.agents)
      }
      const res = await desktopSetup.setDeveloperTools({ terminal: true, agents: true }, { signal })
      if (disposed || signal.aborted)
        return
      const status = res.status
      const totalNotes = (status?.terminal?.notes.length ?? 0) + (status?.agents?.notes.length ?? 0)
      setNoteCount(totalNotes)
      setPhase('done')
    }
    catch (err) {
      if (disposed || signal.aborted || isAbortError(err))
        return
      setFailedAction('setup')
      setErrorMessage(formatErrorMessage(err))
      setPhase('error')
    }
  }

  async function runUndo() {
    const signal = bindScopeSignal()
    if (!signal)
      return
    const snap = initialOff
    if (!snap || (!snap.terminal && !snap.agents)) {
      dismiss()
      return
    }
    setPhase('undoing')
    setErrorMessage('')
    try {
      await desktopSetup.setDeveloperTools(
        {
          ...(snap.terminal
            ? { terminal: false }
            : {}),
          ...(snap.agents
            ? { agents: false }
            : {}),
        },
        { signal },
      )
      if (disposed || signal.aborted)
        return
      dismiss()
    }
    catch (err) {
      if (disposed || signal.aborted || isAbortError(err))
        return
      setFailedAction('undo')
      setErrorMessage(formatErrorMessage(err))
      setPhase('error')
    }
  }

  return (
    <Show when={props.ready && show()}>
      <aside class={styles.banner} aria-label="Developer tools invitation">
        <div class={styles.content}>
          <Icon icon={Terminal} size="xs" class={styles.icon} />
          <Switch>
            <Match when={phase() === 'prompt'}>
              <span class={styles.copy}>Let your coding agents drive LeapMux, and use lmx in any terminal.</span>
              <button
                type="button"
                class={styles.actionButton}
                onClick={() => void runSetUp()}
              >
                Set up
              </button>
              <button
                type="button"
                class={styles.secondaryButton}
                onClick={dismiss}
              >
                Not now
              </button>
            </Match>
            <Match when={phase() === 'applying'}>
              <Spinner size="xs" />
              <span class={styles.copy}>Setting up developer tools…</span>
            </Match>
            <Match when={phase() === 'undoing'}>
              <Spinner size="xs" />
              <span class={styles.copy}>Undoing developer tools setup…</span>
            </Match>
            <Match when={phase() === 'done'}>
              <span class={styles.copy}>
                {noteCount() > 0
                  ? `Set up with ${noteCount()} ${noteCount() === 1
                    ? 'note'
                    : 'notes'}.`
                  : '✓ Developer tools set up. Open a new terminal to use lmx.'}
              </span>
              <button
                type="button"
                class={styles.secondaryButton}
                onClick={() => openDeveloperTools('desktop')}
              >
                Details
              </button>
              <Show when={canUndo()}>
                <button
                  type="button"
                  class={styles.secondaryButton}
                  onClick={() => void runUndo()}
                >
                  Undo
                </button>
              </Show>
            </Match>
            <Match when={phase() === 'error'}>
              <span class={styles.errorCopy} role="alert">
                {errorMessage() || 'Developer tools setup failed.'}
              </span>
              <button
                type="button"
                class={styles.actionButton}
                onClick={() => void (failedAction() === 'undo'
                  ? runUndo()
                  : runSetUp())}
              >
                Retry
              </button>
              <button
                type="button"
                class={styles.secondaryButton}
                onClick={() => openDeveloperTools('desktop')}
              >
                Details
              </button>
            </Match>
          </Switch>
        </div>
        <IconButton
          icon={X}
          size="sm"
          class={styles.dismissButton}
          title="Dismiss"
          aria-label="Dismiss"
          onClick={dismiss}
        />
      </aside>
    </Show>
  )
}
