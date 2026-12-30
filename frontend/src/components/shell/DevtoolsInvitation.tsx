import type { SetDevtoolsResponse } from '~/generated/proto/leapmux/v1/setup_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SetupMachine } from '~/lib/devtoolsRepair'
import Terminal from 'lucide-solid/icons/terminal'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, mapArray, Match, onCleanup, Show, Switch, untrack } from 'solid-js'
import { userClient } from '~/api/clients'
import { desktopSetupMachine, inspectMachine, workerSetupMachines } from '~/api/devtools'
import { desktopSetup } from '~/api/platformBridge'
import { Alert } from '~/components/common/Alert'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { Spinner } from '~/components/common/Spinner'
import { CommandSnippet } from '~/components/settings/devtools/CommandSnippet'
import { openDevtools } from '~/components/shell/UserMenuState'
import { usePreferences } from '~/context/PreferencesContext'
import { SETTING_KEY_SHOW_DEVTOOLS_REMINDERS } from '~/generated/contracts/user-settings'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { createConcurrencyLimit } from '~/lib/concurrencyLimit'
import { assembleMachines, issueCount, verifiedMachine, VERIFY_MACHINE } from '~/lib/devtoolsRepair'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { pluralize } from '~/lib/plural'
import { useAccountStateChanged } from '~/lib/sync/accountStateBus'
import { getTabInstanceId } from '~/lib/sync/clientId'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import { devtoolsAttention } from '~/stores/devtoolsAttention'
import * as styles from './DevtoolsInvitation.css'

const log = createLogger('devtoolsInvitation')

interface InvitationProps {
  ready: boolean
  workers: readonly Worker[]
  isConnected: (id: string) => boolean
}

type BannerState
  = | { kind: 'prompt' | 'applying' }
    | { kind: 'result', message: string, failed: boolean, response?: SetDevtoolsResponse }

function reminderFor(machine: SetupMachine) {
  const { status, route } = machine
  if (!status || !verifiedMachine(machine))
    return
  const capabilities = [status.terminal, status.agents]
  const repair = capabilities.some(cap => cap?.state === SetupCapabilityState.ON && issueCount(cap) > 0)
  if (repair || capabilities.some(cap => cap?.state === SetupCapabilityState.OFF))
    return { route, destinationId: status.destinationId, repair }
  return undefined
}

export function DevtoolsInvitation(props: InvitationProps) {
  const prefs = usePreferences()
  const activeSession = () => {
    const scope = currentWorkerTrustScope()
    // Wait for the account value so a disabled reminder never flashes on startup.
    if (!scope?.userId || scope.signal.aborted || prefs.accountCustomized()[SETTING_KEY_SHOW_DEVTOOLS_REMINDERS] === undefined)
      return undefined
    return prefs.showDevtoolsReminders()
      ? scope.signal
      : undefined
  }
  return (
    <Show when={activeSession()} keyed>
      {signal => <InvitationSession {...props} scopeSignal={signal} />}
    </Show>
  )
}

// Local dismissal can unmount the invitation immediately. The notification
// belongs to the signed-in account and must survive that unmount.
function notifyOtherClients(scopeSignal: AbortSignal) {
  const scope = currentWorkerTrustScope()
  if (!scope?.userId || scope.signal !== scopeSignal || scopeSignal.aborted)
    return
  void userClient.dismissDevtoolsInvitation({
    expectedUserId: scope.userId,
    clientId: getTabInstanceId(),
  }, { signal: scopeSignal }).catch(() => {
    if (!scopeSignal.aborted)
      log.warn('Could not dismiss the developer tools invitation on other clients')
  })
}

function DismissReminder(props: { scopeSignal: AbortSignal }) {
  const [confirming, setConfirming] = createSignal(false)
  return (
    <>
      <IconButton
        icon={X}
        size="sm"
        class={styles.dismissButton}
        title="Dismiss…"
        aria-label="Dismiss"
        onClick={() => setConfirming(true)}
      />
      <Show when={confirming()}>
        <DismissReminderDialog scopeSignal={props.scopeSignal} onCancel={() => setConfirming(false)} />
      </Show>
    </>
  )
}

function DismissReminderDialog(props: { scopeSignal: AbortSignal, onCancel: () => void }) {
  const prefs = usePreferences()
  const reminders = prefs.dual.showDevtoolsReminders
  const [saving, setSaving] = createSignal(false)
  const [error, setError] = createSignal('')

  function turnOffOnDevice() {
    notifyOtherClients(props.scopeSignal)
    reminders.setBrowser(false)
  }

  async function turnOffForAccount() {
    if (saving())
      return
    setSaving(true)
    setError('')
    const overridden = reminders.browser() === true
    try {
      // Keep the dialog open until the Hub confirms the change. An optimistic
      // write would hide both the banner and the dialog before a failure.
      await prefs.updateUserSetting(reminders.protoKey, false)
      notifyOtherClients(props.scopeSignal)
      if (overridden && !props.scopeSignal.aborted && reminders.browser() === true)
        reminders.setBrowser(null)
    }
    catch (err) {
      setError(formatErrorMessage(err, 'Could not turn off setup reminders.'))
    }
    finally {
      setSaving(false)
    }
  }

  return (
    <Dialog title="Pause or turn off setup reminders?" class={styles.dismissDialog} busy={saving()} onClose={props.onCancel}>
      <form
        onSubmit={(event) => {
          event.preventDefault()
          if (!saving()) {
            notifyOtherClients(props.scopeSignal)
            prefs.snoozeDevtoolsReminders()
          }
        }}
      >
        <section>
          <p>Remind Me Later hides the banner on this device for 24 hours.</p>
          <p>
            Turning off reminders for your account affects this device and other devices that use the account default.
            <Show when={reminders.browser() === true}>
              {' It also removes the reminder override on this device.'}
            </Show>
          </p>
          <div>To turn them back on, go to Preferences → Developer Tools → Show setup reminders.</div>
          <Show when={error()}>{message => <Alert variant="error">{message()}</Alert>}</Show>
        </section>
        <footer class={styles.dismissActions}>
          <button type="button" class="outline" disabled={saving()} onClick={() => props.onCancel()}>Cancel</button>
          <button type="button" class="outline" disabled={saving()} onClick={() => void turnOffForAccount()}>
            <Show when={saving()}><Spinner size="xs" /></Show>
            Turn Off for Account
          </button>
          <button type="button" class="outline" disabled={saving()} onClick={turnOffOnDevice}>Turn Off on This Device</button>
          <button type="submit" disabled={saving()}>Remind Me Later</button>
        </footer>
      </form>
    </Dialog>
  )
}

function InvitationSession(props: InvitationProps & { scopeSignal: AbortSignal }) {
  const scopeSignal = untrack(() => props.scopeSignal)
  const attention = devtoolsAttention(scopeSignal)
  const [state, setState] = createSignal<BannerState>({ kind: 'prompt' })
  const controller = new AbortController()
  const signal = AbortSignal.any([scopeSignal, controller.signal])
  const [active, setActive] = createSignal(true)
  signal.addEventListener('abort', () => setActive(false), { once: true })
  onCleanup(() => controller.abort())

  const desktop = desktopSetupMachine()
  const limit = createConcurrencyLimit(4)
  const connected = createMemo(() => {
    const rows = new Map<string, SetupMachine>()
    if (desktop)
      rows.set(desktop.route, desktop)
    for (const row of workerSetupMachines(props.workers).machines) {
      if (row.online && props.isConnected(row.route))
        rows.set(row.route, row)
    }
    return rows
  })

  // Each connection owns one read. Removing its route drops its result and
  // cancels the read, even if the same Worker reconnects immediately.
  const updates = new Map<string, (row?: SetupMachine) => void>()
  const checks = mapArray(() => [...connected().keys()], (route) => {
    const row = untrack(connected).get(route)!
    const [result, setResult] = createSignal<SetupMachine | undefined>(row)
    const read = new AbortController()
    const request = AbortSignal.any([signal, read.signal])
    updates.set(route, (machine) => {
      read.abort()
      setResult(machine)
    })
    onCleanup(() => {
      updates.delete(route)
      read.abort()
    })
    void limit(() => inspectMachine(row, request, true), request).then((machine) => {
      if (request.aborted)
        return
      if (machine.error && route === 'desktop')
        log.warn('Could not check for a developer tools invitation')
      setResult(machine)
    }).catch((err: unknown) => {
      if (!request.aborted) {
        setResult(undefined)
        if (!isAbortError(err))
          log.warn('Could not check for a developer tools invitation')
      }
    })
    return result
  })

  // A check or change in Preferences takes precedence over an earlier read.
  onCleanup(attention.observe((machines, complete) => {
    const rows = new Map(machines.map(row => [row.route, row]))
    for (const [route, update] of updates) {
      const row = rows.get(route)
      if (row?.loading === false || (!row && complete))
        update(row)
    }
    setState(previous => previous.kind === 'result'
      ? { kind: 'prompt' }
      : previous)
  }))

  // A Worker can report the same account as Desktop. Wait for Desktop to
  // identify it before showing a reminder or a repair dot for that Worker.
  const machines = createMemo(() => {
    const rows = checks().map(read => read()).filter((row): row is SetupMachine => !!row)
    if (rows.some(row => row.route === 'desktop' && row.loading))
      return []
    return assembleMachines(rows)
  })
  createEffect((previous: Set<SetupMachine['status']>) => {
    const rows = machines()
    for (const row of rows) {
      if (row.status && !previous.has(row.status))
        attention.record(row, true)
    }
    return new Set(rows.map(row => row.status))
  }, new Set<SetupMachine['status']>())
  // Dismiss the current inspection results together. A new Worker or a
  // fresh inspection can still raise a reminder. Keep the repair dots.
  const [dismissed, setDismissed] = createSignal(new Set<SetupMachine['status']>())
  const target = createMemo(() => {
    const reminders = machines().filter(row => !dismissed().has(row.status)).map(reminderFor)
    return reminders.find(item => item?.repair) ?? reminders.find(Boolean)
  })
  useAccountStateChanged(
    [AccountStateDomain.DEVTOOLS_INVITATION_DISMISSED],
    () => currentWorkerTrustScope()?.storageAccount,
    () => {
      if (state().kind === 'prompt' && target())
        setDismissed(new Set(machines().map(row => row.status)))
    },
  )

  function review() {
    notifyOtherClients(scopeSignal)
    openDevtools(target()?.route)
  }

  let destination: string | undefined
  async function runSetUp() {
    if (signal.aborted || state().kind === 'applying')
      return
    if (state().kind === 'prompt')
      destination = target()?.destinationId
    setState({ kind: 'applying' })
    try {
      const { status } = await desktopSetup.getDevtools({}, { signal })
      if (signal.aborted)
        return
      if (!status?.destinationId || status.destinationId !== destination)
        throw new Error(VERIFY_MACHINE)
      const record = (value: typeof status) => attention.replace([{
        route: 'desktop',
        label: 'This computer',
        os: value.os,
        online: true,
        loading: false,
        status: value,
      }], false)
      record(status)
      const terminal = status.terminal?.state === SetupCapabilityState.OFF
      const agents = status.agents?.state === SetupCapabilityState.OFF
      if (!terminal && !agents) {
        if (status.terminal?.state === SetupCapabilityState.ON || status.agents?.state === SetupCapabilityState.ON)
          setState({ kind: 'prompt' })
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
      if (signal.aborted)
        return
      const after = response.status
      if (!after || after.destinationId !== destination)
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
      if (!signal.aborted && !isAbortError(err)) {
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

  const prompt = () => state().kind === 'prompt'
  const canSetUp = () => target()?.route === 'desktop' && !target()?.repair

  return (
    <Show when={active() && props.ready && (target() || !prompt())}>
      <aside class={styles.banner} aria-label="Developer tools invitation">
        <div class={prompt() ? styles.prompt : styles.content}>
          <Show when={!prompt()}><Icon icon={Terminal} size="xs" class={styles.icon} /></Show>
          <Switch>
            <Match when={prompt()}>
              <span class={styles.promptLabel}>
                <span class={styles.promptIcon}><Icon icon={Terminal} size="xs" class={styles.icon} /></span>
                <span class={styles.copy}>{canSetUp() ? 'Use lmx and bundled skills outside LeapMux.' : 'Developer tools need setup or repair.'}</span>
              </span>
              <Show
                when={canSetUp()}
                fallback={<button type="button" class={styles.actionButton} onClick={review}>Review…</button>}
              >
                <button type="button" class={styles.actionButton} onClick={() => void runSetUp()}>
                  Set Up
                </button>
              </Show>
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
                        <Show when={failure.sourcePath}><CommandSnippet command={failure.sourcePath} copyLabel="Copy Backup Path" /></Show>
                        <CommandSnippet command={failure.destinationPath} copyLabel="Copy Path" />
                      </div>
                    )}
                  </For>
                  <Show when={s().failed}>
                    <button type="button" class={styles.actionButton} onClick={() => void runSetUp()}>Retry</button>
                  </Show>
                  <button type="button" class={styles.secondaryButton} onClick={() => openDevtools('desktop')}>Details</button>
                  <button type="button" class={styles.secondaryButton} onClick={() => setState({ kind: 'prompt' })}>Done</button>
                </>
              )}
            </Match>
          </Switch>
        </div>
        <Show when={prompt()}>
          <DismissReminder scopeSignal={scopeSignal} />
        </Show>
      </aside>
    </Show>
  )
}
