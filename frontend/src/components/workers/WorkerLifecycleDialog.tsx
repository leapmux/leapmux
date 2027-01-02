import type { Component } from 'solid-js'
import type { AffectedTab, WorkerLifecycleController, WorkerLifecycleTarget } from '~/components/shell/workerLifecycle'
import { createMemo, For, onCleanup, Show } from 'solid-js'
import * as dialog from '~/components/chat/AgentRestartDialog.css'
import { Dialog } from '~/components/common/Dialog'
import { WorkerRef } from '~/components/common/EntityRef'
import { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SshBinarySource } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerLifecycleAction as Action, WorkerLaunchKind as Kind } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { compareWorkerBuild, formatBuildLabel, orderBuilds } from '~/lib/buildComparison'
import { pluralize } from '~/lib/plural'
import { getBackendBuildInfo } from '~/lib/systemInfo'
import { formatSshTargetSummary } from './sshHostFormat'
import * as styles from './WorkerLifecycleDialog.css'
import { BuildComparisonGrid } from './WorkerVersionDialogs'

function route(target: WorkerLifecycleTarget) {
  if (target.ssh)
    return `SSH via ${target.ssh.gateway.info.name || target.ssh.gateway.id} · ${formatSshTargetSummary(target.ssh.entry.host)}`
  switch (target.info.launchKind) {
    case Kind.DESKTOP: return target.desktop ? 'This device · LeapMux Desktop' : 'LeapMux Desktop on another device'
    case Kind.LOGIN: return 'Login service'
    case Kind.BOOT: return 'Boot service'
    case Kind.CONTAINER: return 'Worker container'
    case Kind.FOREGROUND: return 'Foreground'
    default: return 'Worker'
  }
}

function recovery(target: WorkerLifecycleTarget) {
  switch (target.info.launchKind) {
    case Kind.DESKTOP: return 'Turn on Run local Worker on this device in Preferences → Desktop.'
    case Kind.SSH: return 'Choose Connect SSH to start the Worker again. Sign in separately if SSH asks.'
    case Kind.CONTAINER: return 'Check the container logs. Recreate the container to change images.'
    case Kind.FOREGROUND: return 'Rerun the original command on the host. An external process manager may start it again.'
    case Kind.LOGIN: return 'Run leapmux daemon worker start on the host with the same instance settings, or wait for the next eligible login.'
    case Kind.BOOT: return target.info.os === 'windows'
      ? 'Run leapmux daemon worker start with the same instance settings. Repair can require the account password and administrator approval.'
      : 'Run leapmux daemon worker start on the host with the same instance settings. You may need sudo.'
    default: return ''
  }
}

function activity(row: AffectedTab) {
  if (row.type === TabType.AGENT) {
    if (row.activity === AgentActivityState.WAITING_FOR_USER)
      return 'Agent · Waiting for input'
    if (row.activity === AgentActivityState.WORKING)
      return 'Agent · Working'
    return row.live ? 'Agent · Idle' : 'Agent · Saved'
  }
  if (row.type === TabType.TERMINAL) {
    return `Terminal · ${row.live
      ? pluralize(row.processes, 'process', 'processes')
      : 'Saved'}`
  }
  if (row.type === TabType.BROWSER)
    return row.live ? 'Browser · Open' : 'Browser · Saved'
  if (row.type === TabType.COMPUTER)
    return row.live ? 'Computer · Open' : 'Computer · Saved'
  if (row.type === TabType.ARTIFACT_GROUP)
    return 'Artifact group · Saved'
  if (row.type === TabType.SIDE_CHATS)
    return 'Side chats · Saved'
  if (row.type === TabType.PREVIOUS_ATTEMPT)
    return 'Previous attempt · Saved'
  const kind = TabType[row.type]!.toLowerCase()
  return `${kind.slice(0, 1).toUpperCase()}${kind.slice(1)} · Saved`
}

export const WorkerLifecycleDialog: Component<{ controller: WorkerLifecycleController }> = (props) => {
  let cancel!: HTMLButtonElement
  // The dialog stays mounted while the review replaces its controls.
  function restoreOnRemoval(control: HTMLElement) {
    onCleanup(() => {
      if (document.activeElement !== control)
        return
      queueMicrotask(() => {
        if (!control.isConnected && cancel.isConnected && document.activeElement === document.body)
          cancel.focus()
      })
    })
  }
  const view = () => props.controller.result()
  const phase = () => view()?.phase
  const selected = () => view()?.selection
  const target = () => selected()?.target
  const stop = () => selected()?.action === Action.STOP
  const refresh = () => selected()?.action === Action.REFRESH_AND_RESTART
  const review = () => {
    const state = view()
    return state?.phase === 'review'
      ? state.selection.review
      : undefined
  }
  const pending = () => phase() === 'submitting' || phase() === 'waiting'
  const candidate = () => selected()?.stage?.build
  const order = () => orderBuilds(target()?.info.build, candidate())
  const stats = createMemo(() => {
    const tabs = review()?.tabs ?? []
    const workspaces = new Set(tabs.map(t => t.workspaceId).filter(Boolean))
    const working = tabs.filter(t => t.activity === AgentActivityState.WORKING).length
    const waiting = tabs.filter(t => t.activity === AgentActivityState.WAITING_FOR_USER).length
    const processes = tabs.reduce((total, t) => total + t.processes, 0)
    const tasks = tabs.reduce((total, t) => total + t.tasks, 0)
    return {
      title: `${pluralize(tabs.length, 'tab')} across ${pluralize(workspaces.size, 'workspace')}`,
      detail: [
        `${working} working`,
        `${waiting} waiting for input`,
        pluralize(processes, 'shell process', 'shell processes'),
        ...(tasks
          ? [
              pluralize(tasks, 'background task'),
            ]
          : []),
      ].join(' · '),
      active: working + waiting + processes + tasks > 0,
    }
  })
  const confirmLabel = () => {
    if (stop())
      return 'Stop Worker'
    if (!refresh()) {
      return stats().active
        ? 'Stop Work and Restart'
        : 'Restart Worker'
    }
    const action = order() === 'newer'
      ? 'Downgrade'
      : order() === 'older'
        ? 'Update'
        : 'Refresh'
    return stats().active
      ? `Stop Work, ${action} and Restart`
      : `${action} & Restart`
  }
  const title = () => {
    switch (phase()) {
      case 'unconfirmed': return stop()
        ? 'Stop unconfirmed'
        : 'Restart unconfirmed'
      case 'auth': return 'SSH authentication required'
      case 'key': return 'SSH host key verification required'
      case 'worker-key': return 'Worker key verification required'
      case 'result': return stop()
        ? 'Stop result'
        : 'Restart result'
      default: return stop()
        ? 'Stop Worker'
        : 'Restart Worker'
    }
  }
  const recoveryAction = () => phase() === 'auth' || phase() === 'key' || phase() === 'worker-key'
  return (
    <Show when={view()}>
      <Dialog
        class={dialog.restartDialog}
        data-testid="worker-lifecycle-dialog"
        title={title()}
        initialFocus={() => cancel}
        onClose={props.controller.dismiss}
      >
        <section class={dialog.restartBody}>
          <div>
            <strong>
              <Show when={selected()}>
                {sel => <WorkerRef workerId={sel().id} label={sel().name} size="sm" />}
              </Show>
            </strong>
            <Show when={target()}>{t => <div>{route(t())}</div>}</Show>
            <div class={styles.workerId}>{selected()?.id}</div>
          </div>
          <Show when={!stop() && target()?.ssh && (review() || phase() === 'staging' || phase() === 'checking' || phase() === 'stale')}>
            <BuildComparisonGrid
              comparison={compareWorkerBuild(target()?.info.build, getBackendBuildInfo())}
              target={refresh()
                ? formatBuildLabel(candidate())
                : 'Installed binary'}
            />
            <Show when={target()?.info.reviewableLifecycleActions.includes(Action.REFRESH_AND_RESTART) && target()?.ssh?.target.config?.binarySource !== SshBinarySource.EXISTING}>
              <label class={styles.check}>
                <input
                  ref={restoreOnRemoval}
                  type="checkbox"
                  data-testid="worker-lifecycle-refresh"
                  checked={refresh()}
                  onChange={event => props.controller.checkAgain(event.currentTarget.checked)}
                />
                <span>Refresh remote LeapMux binary before restarting</span>
              </label>
              <div class={dialog.muted}>Selecting Refresh uploads or downloads a private temporary copy. Cancel removes it. The installed binary stays in place until shutdown.</div>
            </Show>
            <Show when={candidate() && (order() === 'newer' || order() === 'unknown')}>
              <div class={dialog.warning}>
                {order() === 'newer'
                  ? 'This will downgrade the Worker to the older build shown above.'
                  : 'The build order is unknown. Refreshing may install an older version.'}
              </div>
            </Show>
          </Show>
          <Show when={view()?.message}>{message => <div role="status" aria-live="polite">{message()}</div>}</Show>
          <Show when={review()}>
            {r => (
              <>
                <section class={styles.impact} data-testid="worker-lifecycle-impact">
                  <strong>{stats().title}</strong>
                  <div class={dialog.muted}>{stats().detail}</div>
                  <div class={styles.heading}>60-second review</div>
                  <Show when={r().tabs.length}>
                    <details>
                      <summary class={styles.summary}>View Affected Tabs</summary>
                      <div class={styles.rows}>
                        <For each={r().tabs}>
                          {(row, index) => (
                            <>
                              <Show when={r().tabs[index() - 1]?.workspaceId !== row.workspaceId}>
                                <div class={styles.heading}>{row.workspace}</div>
                              </Show>
                              <div class={styles.row} data-testid="worker-lifecycle-tab">
                                <span>{row.label}</span>
                                <span class={styles.activity}>{activity(row)}</span>
                              </div>
                            </>
                          )}
                        </For>
                      </div>
                    </details>
                  </Show>
                </section>
                <div class={dialog.warning}>
                  All work on this Worker will stop, including new work. Agents and shells will end. Browser and Computer sessions and tunnels will close. You may lose unsaved work.
                </div>
                <Show when={target()?.desktop}>
                  <strong>This turns off “Run local Worker on this device” for this Hub account. LeapMux Desktop locks saved SSH credentials.</strong>
                </Show>
                <Show when={r().receipt.bridgeCount}>
                  <div>
                    {pluralize(r().receipt.bridgeCount, 'SSH bridge')}
                    {' '}
                    will disconnect. Detached remote work keeps running.
                  </div>
                </Show>
                <Show when={stop() && target()?.ssh}>
                  <div>Automatic starts pause until you reconnect this SSH host.</div>
                </Show>
                <Show when={!stop()}>
                  <div>LeapMux will start a new Worker process and verify that it reconnects.</div>
                </Show>
                <div>Registration, credentials and saved history stay on the Worker. Its Hub stays online.</div>
              </>
            )}
          </Show>
          <Show when={(review() || phase() === 'unconfirmed' || phase() === 'result') && target()}>
            {t => (
              <div>
                <div class={styles.heading}>
                  {stop()
                    ? 'To start again'
                    : 'If it does not reconnect'}
                </div>
                {recovery(t())}
              </div>
            )}
          </Show>
        </section>
        <footer class={dialog.restartFooter}>
          <Show when={phase() === 'stale'}>
            <button ref={restoreOnRemoval} type="button" class="outline" onClick={() => props.controller.checkAgain()}>Check Again</button>
          </Show>
          <Show when={phase() === 'unconfirmed'}>
            <button ref={restoreOnRemoval} type="button" class="outline" onClick={() => void props.controller.checkStatus()}>Check Status</button>
          </Show>
          <Show when={recoveryAction()}>
            <button ref={restoreOnRemoval} type="button" class="outline" onClick={() => void props.controller.separate()}>
              {phase() === 'auth'
                ? 'Sign In'
                : phase() === 'worker-key'
                  ? 'Verify Worker Key'
                  : 'Verify Key'}
            </button>
          </Show>
          <button type="button" class="outline" ref={cancel} data-testid="worker-lifecycle-cancel" onClick={() => props.controller.dismiss()}>
            {pending()
              ? 'Dismiss'
              : phase() === 'result' || recoveryAction() || phase() === 'unconfirmed'
                ? 'Done'
                : 'Cancel'}
          </button>
          <Show when={review()}>
            <button
              type="button"
              data-variant="danger"
              ref={restoreOnRemoval}
              data-testid="worker-lifecycle-confirm"
              onClick={(event) => {
                if (!event.currentTarget.closest('dialog[data-closing]'))
                  void props.controller.confirm()
              }}
            >
              {confirmLabel()}
            </button>
          </Show>
        </footer>
      </Dialog>
    </Show>
  )
}
