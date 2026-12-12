import type { SetDevtoolsResponse } from '~/generated/proto/leapmux/v1/setup_pb'
import Terminal from 'lucide-solid/icons/terminal'
import X from 'lucide-solid/icons/x'
import { createEffect, createSignal, For, Match, onCleanup, Show, Switch } from 'solid-js'
import { desktopSetup, platformBridge } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { Spinner } from '~/components/common/Spinner'
import { CommandSnippet } from '~/components/settings/devtools/CommandSnippet'
import { issueCount, VERIFY_MACHINE } from '~/components/settings/devtools/repair'
import { openDevtools } from '~/components/shell/UserMenuState'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { pluralize } from '~/lib/plural'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import { devtoolsAttention } from '~/stores/devtoolsAttention'
import * as styles from './DevtoolsInvitation.css'

const log = createLogger('devtoolsInvitation')

type BannerState
  = | { kind: 'hidden' | 'prompt' | 'applying' }
    | { kind: 'result', message: string, failed: boolean, response?: SetDevtoolsResponse }

export function DevtoolsInvitation(props: { ready: boolean }) {
  const [state, setState] = createSignal<BannerState>({ kind: 'hidden' })

  let claimStarted = false
  let destination: string | undefined
  let disposed = false
  let activeController: AbortController | null = null
  let scopeAbortCleanup: (() => void) | null = null

  function clearScopeListener() {
    scopeAbortCleanup?.()
    scopeAbortCleanup = null
  }

  function resetSessionState() {
    claimStarted = false
    destination = undefined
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
        log.warn('Could not check for a developer tools invitation')
    }
  }

  async function runSetUp() {
    const scope = currentWorkerTrustScope()
    const signal = bindScopeSignal()
    if (!signal || !scope)
      return
    setState({ kind: 'applying' })
    try {
      const { status } = await desktopSetup.getDevtools({}, { signal })
      if (disposed || signal.aborted)
        return
      if (!status?.destinationId || (destination && status.destinationId !== destination))
        throw new Error(VERIFY_MACHINE)
      destination = status.destinationId
      const record = (value: typeof status) => devtoolsAttention(scope.signal).record({
        route: 'desktop',
        label: 'This computer',
        os: value.os,
        online: true,
        loading: false,
        status: value,
      })
      record(status)
      const terminal = status.terminal?.state === SetupCapabilityState.OFF
      const agents = status.agents?.state === SetupCapabilityState.OFF
      if (!terminal && !agents) {
        if (status.terminal?.state === SetupCapabilityState.ON || status.agents?.state === SetupCapabilityState.ON)
          dismiss()
        else
          throw new Error('Developer tools are unavailable in this session.')
        return
      }
      const response = await desktopSetup.setDevtools({
        expectedDestinationId: destination,
        ...(terminal
          ? { terminal: true }
          : {}),
        ...(agents
          ? { agents: true }
          : {}),
      }, { signal })
      if (disposed || signal.aborted)
        return
      const after = response.status
      if (!after || after.destinationId !== destination || after.workerId !== status.workerId)
        throw new Error(VERIFY_MACHINE)
      record(after)
      const count = issueCount(after.terminal) + issueCount(after.agents)
      const summary = count
        ? `Set up with ${pluralize(count, 'issue')}.`
        : 'Developer tools set up.'
      const hint = terminal && response.terminalConfigured
        ? ' Open a new terminal to use lmx.'
        : ''
      setState({
        kind: 'result',
        message: response.applyError || summary + hint,
        failed: Boolean(response.applyError),
        response,
      })
    }
    catch (err) {
      if (!disposed && !signal.aborted && !isAbortError(err)) {
        setState({
          kind: 'result',
          failed: true,
          message: formatErrorMessage(err),
        })
      }
    }
  }

  const result = () => {
    const value = state()
    return value.kind === 'result'
      ? value
      : undefined
  }

  return (
    <Show when={props.ready && state().kind !== 'hidden'}>
      <aside class={styles.banner} aria-label="Developer tools invitation">
        <div class={styles.content}>
          <Icon icon={Terminal} size="xs" class={styles.icon} />
          <Switch>
            <Match when={state().kind === 'prompt'}>
              <span class={styles.copy}>Use lmx and bundled skills outside LeapMux.</span>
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
            <Match when={result()}>
              {s => (
                <>
                  <span
                    class={s().failed
                      ? styles.errorCopy
                      : styles.copy}
                    role={s().failed
                      ? 'alert'
                      : 'status'}
                  >
                    {s().message}
                  </span>
                  <For each={s().response?.warnings}>{warning => <span class={styles.copy}>{warning}</span>}</For>
                  <For each={s().response?.restoreFailures}>
                    {failure => (
                      <div class={styles.errorCopy}>
                        {failure.instruction}
                        <Show when={failure.sourcePath}><CommandSnippet command={failure.sourcePath} copyLabel="Copy backup path" /></Show>
                        <CommandSnippet command={failure.destinationPath} copyLabel="Copy path" />
                      </div>
                    )}
                  </For>
                  <Show when={s().failed}>
                    <button type="button" class={styles.actionButton} onClick={() => void runSetUp()}>Retry</button>
                  </Show>
                  <button type="button" class={styles.secondaryButton} onClick={() => openDevtools('desktop')}>Details</button>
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
