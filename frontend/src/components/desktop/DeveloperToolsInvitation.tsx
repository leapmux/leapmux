import Terminal from 'lucide-solid/icons/terminal'
import X from 'lucide-solid/icons/x'
import { createEffect, createSignal, Match, onCleanup, Show, Switch } from 'solid-js'
import { desktopSetup, platformBridge } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { Spinner } from '~/components/common/Spinner'
import { openDeveloperTools } from '~/components/shell/UserMenuState'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { pluralize } from '~/lib/plural'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import * as styles from './DeveloperToolsInvitation.css'

const log = createLogger('developerToolsInvitation')

interface InitialSnapshot {
  offTerminal: boolean
  offAgents: boolean
  applyTerminal: boolean
  applyAgents: boolean
}

type BannerState
  = | { kind: 'hidden' }
    | { kind: 'prompt' }
    | { kind: 'applying', snapshot: InitialSnapshot | null }
    | { kind: 'done', snapshot: InitialSnapshot, noteCount: number }
    | { kind: 'undoing', snapshot: InitialSnapshot }
    | { kind: 'error', snapshot: InitialSnapshot | null, failedAction: 'setup', message: string }
    | { kind: 'error', snapshot: InitialSnapshot, failedAction: 'undo', message: string }

function hasUndoableChanges(snapshot: InitialSnapshot): boolean {
  return snapshot.offTerminal || snapshot.offAgents
}

export function DeveloperToolsInvitation(props: { ready: boolean }) {
  const [state, setState] = createSignal<BannerState>({ kind: 'hidden' })

  let claimStarted = false
  let disposed = false
  let activeController: AbortController | null = null
  let scopeAbortCleanup: (() => void) | null = null

  function clearScopeListener() {
    scopeAbortCleanup?.()
    scopeAbortCleanup = null
  }

  function resetSessionState() {
    claimStarted = false
    setState({ kind: 'hidden' })
  }

  onCleanup(() => {
    disposed = true
    activeController?.abort()
    clearScopeListener()
  })

  function dismiss() {
    activeController?.abort()
    activeController = null
    clearScopeListener()
    setState({ kind: 'hidden' })
  }

  function bindScopeSignal(): AbortSignal | null {
    const scope = currentWorkerTrustScope()
    if (!scope || !scope.userId || scope.signal.aborted)
      return null
    activeController?.abort()
    const controller = new AbortController()
    activeController = controller
    const onScopeAbort = () => {
      controller.abort()
      clearScopeListener()
      resetSessionState()
    }
    clearScopeListener()
    scope.signal.addEventListener('abort', onScopeAbort, { once: true })
    scopeAbortCleanup = () => scope.signal.removeEventListener('abort', onScopeAbort)
    return controller.signal
  }

  createEffect(() => {
    if (!props.ready || claimStarted)
      return
    const signal = bindScopeSignal()
    if (!signal)
      return
    claimStarted = true
    void claim(signal)
  })

  async function claim(signal: AbortSignal) {
    try {
      const result = await platformBridge.claimSetupSuggestion({ signal })
      if (disposed || signal.aborted)
        return
      if (result.claimed)
        setState({ kind: 'prompt' })
    }
    catch (err) {
      if (!disposed && !signal.aborted && !isAbortError(err))
        log.warn('Could not check for a developer tools invitation', err)
    }
  }

  async function runSetUp(existingSnapshot: InitialSnapshot | null = null) {
    const signal = bindScopeSignal()
    if (!signal)
      return
    let snapshot = existingSnapshot
    setState({
      kind: 'applying',
      snapshot,
    })
    try {
      // Capture pre-click state once per banner session so Retry after a
      // partial failure never overwrites what Undo should revert.
      if (!snapshot) {
        const before = await desktopSetup.getDeveloperTools({}, { signal })
        if (disposed || signal.aborted)
          return
        const st = before.status
        const termState = st?.terminal?.state
        const agentsState = st?.agents?.state
        snapshot = {
          offTerminal: termState === SetupCapabilityState.OFF || termState === SetupCapabilityState.UNSPECIFIED,
          offAgents: agentsState === SetupCapabilityState.OFF || agentsState === SetupCapabilityState.UNSPECIFIED,
          applyTerminal: termState !== SetupCapabilityState.UNAVAILABLE,
          applyAgents: agentsState !== SetupCapabilityState.UNAVAILABLE,
        }
      }
      if (!snapshot.applyTerminal && !snapshot.applyAgents) {
        setState({
          kind: 'error',
          snapshot,
          failedAction: 'setup',
          message: 'Developer tools are unavailable in this session.',
        })
        return
      }
      const res = await desktopSetup.setDeveloperTools(
        {
          ...(snapshot.applyTerminal
            ? { terminal: true }
            : {}),
          ...(snapshot.applyAgents
            ? { agents: true }
            : {}),
        },
        { signal },
      )
      if (disposed || signal.aborted)
        return
      const status = res.status
      const totalNotes = (status?.terminal?.notes.length ?? 0) + (status?.agents?.notes.length ?? 0)
      setState({
        kind: 'done',
        snapshot,
        noteCount: totalNotes,
      })
    }
    catch (err) {
      if (disposed || signal.aborted || isAbortError(err))
        return
      setState({
        kind: 'error',
        snapshot,
        failedAction: 'setup',
        message: formatErrorMessage(err),
      })
    }
  }

  async function runUndo(snapshot: InitialSnapshot) {
    const signal = bindScopeSignal()
    if (!signal)
      return
    if (!hasUndoableChanges(snapshot)) {
      dismiss()
      return
    }
    setState({
      kind: 'undoing',
      snapshot,
    })
    try {
      await desktopSetup.setDeveloperTools(
        {
          ...(snapshot.offTerminal
            ? { terminal: false }
            : {}),
          ...(snapshot.offAgents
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
      setState({
        kind: 'error',
        snapshot,
        failedAction: 'undo',
        message: formatErrorMessage(err),
      })
    }
  }

  const doneState = () => {
    const s = state()
    return s.kind === 'done'
      ? s
      : undefined
  }
  const errorState = () => {
    const s = state()
    return s.kind === 'error'
      ? s
      : undefined
  }

  return (
    <Show when={props.ready && state().kind !== 'hidden'}>
      <aside class={styles.banner} aria-label="Developer tools invitation">
        <div class={styles.content}>
          <Icon icon={Terminal} size="xs" class={styles.icon} />
          <Switch>
            <Match when={state().kind === 'prompt'}>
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
            <Match when={state().kind === 'applying'}>
              <Spinner size="xs" />
              <span class={styles.copy}>Setting up developer tools…</span>
            </Match>
            <Match when={state().kind === 'undoing'}>
              <Spinner size="xs" />
              <span class={styles.copy}>Undoing developer tools setup…</span>
            </Match>
            <Match when={doneState()}>
              {s => (
                <>
                  <span class={styles.copy}>
                    {s().noteCount > 0
                      ? `Set up with ${pluralize(s().noteCount, 'note')}.`
                      : '✓ Developer tools set up. Open a new terminal to use lmx.'}
                  </span>
                  <button
                    type="button"
                    class={styles.secondaryButton}
                    onClick={() => openDeveloperTools('desktop')}
                  >
                    Details
                  </button>
                  <Show when={hasUndoableChanges(s().snapshot)}>
                    <button
                      type="button"
                      class={styles.secondaryButton}
                      onClick={() => void runUndo(s().snapshot)}
                    >
                      Undo
                    </button>
                  </Show>
                </>
              )}
            </Match>
            <Match when={errorState()}>
              {s => (
                <>
                  <span class={styles.errorCopy} role="alert">
                    {s().message || 'Developer tools setup failed.'}
                  </span>
                  <button
                    type="button"
                    class={styles.actionButton}
                    onClick={() => {
                      const current = s()
                      if (current.failedAction === 'undo')
                        void runUndo(current.snapshot)
                      else
                        void runSetUp(current.snapshot)
                    }}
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
                </>
              )}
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
