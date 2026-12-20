import type { Component } from 'solid-js'
import type { PillOptions } from '~/components/common/pillOptions'
import type { RestartReview, RestartScope, RestartTarget } from '~/components/shell/agentRestart'
import { createEffect, createMemo, For, Show, untrack } from 'solid-js'
import { Dialog } from '~/components/common/Dialog'
import { PillGroup } from '~/components/common/PillGroup'
import { targetTitle } from '~/components/shell/agentRestart'
import { GatewayRestartService } from '~/generated/proto/leapmux/v1/worker_system_pb'
import * as styles from './AgentRestartDialog.css'

function count(n: number, noun: string) {
  return `${n} ${noun}${n === 1
    ? ''
    : 's'}`
}

function activity(target: RestartTarget) {
  if (target.kind === 'gateway')
    return []
  const facts = target.snapshot
  return [
    facts.turnActive && 'Working',
    facts.promptPending && 'Waiting for an answer',
    facts.backgroundWork && 'Background work',
    facts.otherWork && 'The agent still has work in progress.',
  ].filter(Boolean)
}

function targetLabel(target: RestartTarget, result: boolean, duplicate: boolean) {
  if (target.kind === 'gateway') {
    const { receipt, workerName } = target.primary
    const service = receipt.service === GatewayRestartService.LAUNCH_AGENT
      ? 'ai.hermes.gateway'
      : 'hermes-gateway.service'
    return (
      <span class={styles.target}>
        <strong>{workerName}</strong>
        <Show when={!result}>
          <span>{service}</span>
          <span>
            {receipt.profiles.length === 1
              ? 'Profile'
              : 'Profiles'}
            {' '}
            ·
            {' '}
            {receipt.profiles.map(p => p.label).join(', ')}
          </span>
          <For each={target.routes}>
            {route => (
              <>
                <Show when={route !== target.primary}>
                  <span>
                    {route.workerName}
                    {' '}
                    shares this gateway.
                  </span>
                </Show>
                <For each={route.receipt.profiles}>
                  {profile => (
                    <For each={profile.agentIds}>
                      {id => (
                        <span class={styles.muted}>
                          {route.candidates.get(id)}
                          {' '}
                          ·
                          {' '}
                          {profile.label}
                        </span>
                      )}
                    </For>
                  )}
                </For>
                <Show when={!route.receipt.profiles.some(p => p.agentIds.length)}>
                  <span>No verified Hermes tabs here.</span>
                  <span>{`All Workers excludes ${route.workerName}. No live tab was verified.`}</span>
                </Show>
              </>
            )}
          </For>
        </Show>
      </span>
    )
  }
  const { title, agentId, workspaceName, workerName } = target.placement
  return (
    <span class={styles.target}>
      <strong>
        {title}
        {duplicate && ` (${agentId})`}
      </strong>
      <span class={styles.muted}>
        {workspaceName}
        {' '}
        ·
        {' '}
        {workerName}
      </span>
      <Show when={!result}>
        <span>{activity(target).join(' · ') || (target.snapshot.stopped ? 'Stopped' : 'Idle')}</span>
      </Show>
    </span>
  )
}

export const AgentRestartDialog: Component<{ review: RestartReview }> = (props) => {
  const review = untrack(() => props.review)
  const { origin, providerName, workerName, phase, scope, selected, check, results } = review
  const gateway = review.kind === 'gateway'
  const login = review.kind === 'login'
  const noun = gateway ? 'gateway' : 'tab'
  const testId = (suffix: string) => (login ? 'input-recovery-' : 'agent-restart-') + suffix
  const reviewing = () => phase() === 'review'
  const pending = () => phase() === 'pending'
  const done = () => phase() === 'results'
  const title = () => login
    ? 'Recover login'
    : gateway
      ? 'Restart Hermes Gateway'
      : done()
        ? `${providerName} Restart Results`
        : 'Restart Agent'
  const choice = (key: RestartScope, label: string) => ({
    key,
    label: `${label}\n${check(key).checking
      ? 'Checking…'
      : count(check(key).targets.length, noun)}`,
  })
  const options = (): PillOptions<RestartScope> => {
    const worker = choice('worker', 'This Worker')
    const all = choice('all', 'All Workers')
    return gateway
      ? [worker, all]
      : [
          choice('tab', 'This Tab'),
          worker,
          all,
        ]
  }
  const busy = createMemo(() => selected().filter(target => activity(target).length > 0))
  const cleanup = createMemo(() => selected().flatMap(target => target.kind === 'gateway' && target.primary.receipt.hasSharedCleanup
    ? [target.primary.workerName]
    : []))
  const stale = () => selected().some(review.stale)
  const multiple = () => scope() === 'all' || (!gateway && scope() === 'worker')
  const duplicates = createMemo(() => {
    const seen = new Set<string>()
    const repeated = new Set<string>()
    for (const target of done()
      ? selected()
      : check().targets) {
      const name = targetTitle(target)
      if (seen.has(name))
        repeated.add(name)
      seen.add(name)
    }
    return repeated
  })
  const summary = () => {
    if (check().checking)
      return gateway ? 'Checking gateway…' : 'Checking affected tabs…'
    if (!check().targets.length) {
      return gateway
        ? 'No eligible gateways.'
        : `No eligible ${providerName} tabs.`
    }
    const n = selected().length
    if (gateway) {
      const profiles = selected().reduce((sum, t) => sum + (t.kind === 'gateway'
        ? t.primary.receipt.profiles.length
        : 0), 0)
      return `${count(n, noun)} ${scope() === 'worker'
        ? `on ${workerName}`
        : 'selected'} · ${count(profiles, 'profile')}`
    }
    const workers = new Map(selected().flatMap(target => target.kind === 'gateway'
      ? []
      : [
          [target.placement.workerId, target.placement.workerName] as const,
        ]))
    const coverage = workers.size === 1
      ? workers.values().next().value
      : count(workers.size, 'Worker')
    return `${count(n, `${providerName} tab`)} on ${coverage}`
  }
  const primary = () => {
    if (login)
      return 'Recover login'
    if (busy().length)
      return 'Stop Work and Restart'
    const label = gateway ? 'Gateway' : 'Tab'
    return `Restart ${selected().length > 1
      ? count(selected().length, label)
      : label}`
  }
  const resultSummary = () => {
    const n = results().length
    const successes = results().filter(row => ['ready', 'restarted', 'recovered'].includes(row.status)).length
    if (gateway) {
      return n === 1 && successes === 1
        ? 'Gateway ready. Check your clients.'
        : `${successes} of ${count(n, noun)} ready`
    }
    return `${login ? 'Recovered' : 'Restarted'} ${successes} of ${count(n, `${providerName} tab`)}.`
  }
  const progress = () => {
    const targets = selected()
    const completed = review.completed()
    if (gateway) {
      const next = targets[completed]
      return `Restarting ${next
        ? targetTitle(next)
        : workerName} · ${Math.min(completed + 1, targets.length)} of ${targets.length}…`
    }
    return `Recovering login · ${targets.length === 1
      ? targetTitle(targets[0]!)
      : `${completed} of ${targets.length} complete`}…`
  }
  let cancel!: HTMLButtonElement
  let finish!: HTMLButtonElement
  createEffect(() => {
    if (done())
      finish.focus()
  })
  const canRefresh = () => check().targets.some(review.stale) || (!check().unsupported && check().errors.length > 0)
  return (
    <Dialog
      title={title()}
      class={styles.restartDialog}
      onClose={review.cancel}
      initialFocus={() => done()
        ? finish
        : cancel}
      busy={login && pending()}
      data-testid={testId('dialog')}
    >
      <section class={styles.restartBody}>
        <Show when={reviewing()}>
          <div>
            <strong>{providerName}</strong>
            {' · '}
            {origin
              ? `${origin.title} · ${origin.workspaceName} · ${workerName}`
              : `${workerName} · Worker owner`}
          </div>
          <Show when={!gateway}>
            <div>
              {login
                ? `Use each Worker’s current ${providerName} login. Only tabs with login issues are included.`
                : `Only ${providerName} tabs will restart. Conversations and settings stay in place.`}
            </div>
          </Show>
          <div class={styles.scopes}>
            <PillGroup label={login ? 'Login recovery scope' : 'Restart scope'} options={options()} selectedKey={scope()} onSelect={review.chooseScope} />
          </div>
          <div role="status" aria-live="polite" data-testid={testId('summary')}>
            <strong>{summary()}</strong>
            <Show when={review.excluded().size}>{` · ${review.excluded().size} excluded`}</Show>
            <Show when={check().errors.length && !check().checking}>
              <div>
                {check().incomplete
                  ? 'Incomplete · recovery disabled'
                  : `${check().targets.length} verified`}
              </div>
              <For each={check().errors}>{message => <div>{message}</div>}</For>
            </Show>
            <Show when={stale()}><div>{gateway ? 'Review expired or changed.' : 'A tab changed. Retry checks.'}</div></Show>
          </div>
          <Show when={gateway && selected().length}>
            <div class={styles.warning}>
              <div>All profiles are affected. Chats, bots and jobs may stop, even outside LeapMux.</div>
              <Show when={cleanup().length}>
                <div>
                  Shared cleanup on
                  {' '}
                  {new Intl.ListFormat('en').format(cleanup())}
                  {' '}
                  can stop service processes and commands left by other exited Hermes gateways on this OS account.
                </div>
              </Show>
            </div>
          </Show>
          <Show when={busy().length}>
            <div class={styles.warning}>
              {count(busy().length, 'tab')}
              {' '}
              {busy().length === 1
                ? 'has'
                : 'have'}
              {' '}
              active work.
              <For each={busy().slice(0, 2)}>
                {target => (
                  <div>
                    {targetTitle(target)}
                    {' '}
                    ·
                    {' '}
                    {activity(target).join(' · ')}
                  </div>
                )}
              </For>
              {login ? 'Recovery' : 'Restarting'}
              {' '}
              stops turns, background tasks and subagents, including work that starts before shutdown.
            </div>
          </Show>
          <details>
            <summary>{`View affected ${noun}s`}</summary>
            <ul class={styles.targetList} data-testid={testId('targets')}>
              <For each={check().targets}>
                {target => (
                  <li>
                    <Show when={multiple()} fallback={targetLabel(target, false, false)}>
                      <label class={styles.row}>
                        <input
                          type="checkbox"
                          checked={!review.excluded().has(target.key)}
                          disabled={!review.canToggle(target)}
                          onChange={() => review.toggle(target.key)}
                        />
                        {targetLabel(target, false, duplicates().has(targetTitle(target)))}
                        <Show when={review.stale(target)}>
                          <span>
                            Unavailable. Check again to include this
                            {noun}
                            .
                          </span>
                        </Show>
                      </label>
                    </Show>
                  </li>
                )}
              </For>
            </ul>
            <Show when={login}>Healthy tabs and later login issues are excluded.</Show>
          </details>
          <div class={styles.muted}>
            <Show
              when={gateway}
              fallback={(
                <>
                  <Show when={login && !busy().length}>Recovery stops work and subagents, including work that starts before shutdown. </Show>
                  {login ? 'Conversations and manual pauses stay in place. Unsent input can continue.' : 'Manual pauses stay in place.'}
                  {' '}
                  Failed or uncertain inputs won’t be retried.
                </>
              )}
            >
              <Show when={scope() === 'all'}>Only your gateways with verified Hermes tabs are included. </Show>
              New work can delay restart. Clients may need to reconnect. Review expires after 60 seconds.
            </Show>
          </div>
        </Show>
        <Show when={pending()}>
          <div role="status">{progress()}</div>
          <Show when={gateway}>Waiting for a replacement to serve the reviewed profiles.</Show>
        </Show>
        <Show when={done()}>
          <strong role="status" data-testid={testId('result-summary')}>{resultSummary()}</strong>
          <ul class={styles.targetList} data-testid={testId('results')}>
            <For each={results()}>
              {row => (
                <li>
                  <div class={styles.row}>
                    {targetLabel(row.target, true, duplicates().has(targetTitle(row.target)))}
                    <strong>{row.status[0]!.toUpperCase() + row.status.slice(1)}</strong>
                  </div>
                  {row.message}
                  <Show when={login && row.status === 'unconfirmed'}> Check this tab before trying again.</Show>
                </li>
              )}
            </For>
          </ul>
        </Show>
      </section>
      <footer class={styles.restartFooter}>
        <Show when={!done()} fallback={<button type="button" ref={finish} onClick={review.cancel}>Done</button>}>
          <Show when={reviewing() && canRefresh()}>
            <button type="button" class="outline" onClick={review.recheck}>{gateway ? 'Check Again' : 'Retry checks'}</button>
          </Show>
          <button type="button" class="outline" ref={cancel} disabled={pending() && login} onClick={review.cancel}>
            {pending() && gateway
              ? 'Dismiss'
              : 'Cancel'}
          </button>
          <Show when={reviewing() || login}>
            <button
              type="button"
              disabled={!review.canSubmit()}
              data-variant={busy().length || gateway
                ? 'danger'
                : undefined}
              onClick={(event) => {
                if (!event.currentTarget.closest('dialog[data-closing]'))
                  void review.submit()
              }}
            >
              {primary()}
            </button>
          </Show>
        </Show>
      </footer>
    </Dialog>
  )
}
