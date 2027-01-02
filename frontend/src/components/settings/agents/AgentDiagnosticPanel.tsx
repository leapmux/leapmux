import type { JSX } from 'solid-js'
import type {
  AgentLaunchEnvironment,
  AgentProvider,
  AgentProviderDiagnostic,
} from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentCheckEntry, AgentReadinessBadge } from '~/lib/agentReadiness'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Copy from 'lucide-solid/icons/copy'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createEffect, createMemo, createSignal, For, Match, Show, Switch } from 'solid-js'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { Alert } from '~/components/common/Alert'
import { ClippedText } from '~/components/common/ClippedText'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { HintText } from '~/components/common/HintText'
import { Icon } from '~/components/common/Icon'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Spinner } from '~/components/common/Spinner'
import { AgentProviderReadiness } from '~/generated/proto/leapmux/v1/agent_pb'
import { useCopyButton } from '~/hooks/useCopyButton'
import {
  agentAlertVariant,
  agentReadinessBadge,
  agentSignInLabel,
  checkFailedBadge,
  describeAgentModels,
  formatLaunchPath,
  isAgentFault,
  isNotInstalledAgent,
  orderedDiagnosticProviders,
  selectedExecutablePath,
} from '~/lib/agentReadiness'
import { formatAgentReport } from './agentReport'
import * as styles from './Agents.css'

export interface AgentDiagnosticPanelProps {
  workerId?: string
  workerName: string
  workerVersion?: string | undefined
  workerOs?: string | undefined
  environment: AgentLaunchEnvironment | undefined
  diagnostics: ReadonlyMap<AgentProvider, AgentCheckEntry>
  checking: boolean
  onCheckWorker: () => void
  onCheckAgent: (provider: AgentProvider) => void
}

function ModelsValue(props: { diagnostic: AgentProviderDiagnostic }) {
  const summary = createMemo(() => describeAgentModels(props.diagnostic))
  return (
    <Show when={summary()} fallback="Not available">
      {info => (
        <>
          {info().countText}
          <Show when={info().defaultModel}>
            {value => (
              <>
                {'. Default: '}
                <code class={styles.mono}>{value()}</code>
              </>
            )}
          </Show>
        </>
      )}
    </Show>
  )
}

function DiagnosticFieldTable(props: { diagnostic: AgentProviderDiagnostic }) {
  const d = () => props.diagnostic
  return (
    <dl class={styles.kvList}>
      <Show when={d().commands.length > 0}>
        <dt class={styles.kvTerm}>Commands</dt>
        <dd class={styles.kvValue}>
          <For each={d().commands}>
            {(cmd, index) => (
              <>
                <Show when={index() > 0}>{', '}</Show>
                <code class={styles.mono}>{cmd}</code>
              </>
            )}
          </For>
        </dd>
      </Show>
      <Show when={d().commandOverride}>
        {override => (
          <>
            <dt class={styles.kvTerm}>Set on this Worker</dt>
            <dd class={styles.kvValue}>
              <code class={styles.mono}>{override()}</code>
            </dd>
          </>
        )}
      </Show>
      <Show when={d().shellFunction}>
        <dt class={styles.kvTerm}>Runs through</dt>
        <dd class={styles.kvValue}>An alias or a function of the shell</dd>
      </Show>
      <dt class={styles.kvTerm}>Programs</dt>
      <dd class={styles.kvValue}>
        <Show when={d().executables.length > 0} fallback="None">
          <div class={styles.entryList}>
            <For each={d().executables}>
              {exec => (
                <div class={styles.entryLine}>
                  <span class={styles.mono}>{exec.path}</span>
                  <Show when={exec.selected}>
                    <span class="badge compact" data-variant="secondary">Used</span>
                  </Show>
                </div>
              )}
            </For>
          </div>
        </Show>
      </dd>
      <dt class={styles.kvTerm}>Version</dt>
      <dd class={styles.kvValue}>
        <Show
          when={d().version}
          fallback={d().versionError || 'Unknown'}
        >
          {ver => <span class={styles.mono}>{ver()}</span>}
        </Show>
      </dd>
      <dt class={styles.kvTerm}>Sign-in</dt>
      <dd class={styles.kvValue}>{agentSignInLabel(d().signIn)}</dd>
      <Show when={d().variables.length > 0}>
        <dt class={styles.kvTerm}>Variables</dt>
        <dd class={styles.kvValue}>
          <div class={styles.entryList}>
            <For each={d().variables}>
              {variable => (
                <div class={styles.entryLine}>
                  <span class={styles.mono}>{variable.name}</span>
                  <span class="badge compact" data-variant="secondary">
                    {variable.set
                      ? 'Set'
                      : 'Not set'}
                  </span>
                </div>
              )}
            </For>
          </div>
        </dd>
      </Show>
      <dt class={styles.kvTerm}>Models</dt>
      <dd class={styles.kvValue}>
        <ModelsValue diagnostic={d()} />
      </dd>
    </dl>
  )
}

interface AgentRowHeaderProps {
  provider: AgentProvider
  name: string
  expanded: boolean
  badge: AgentReadinessBadge
  meta?: JSX.Element
  onToggle: () => void
  onRefresh: () => void
}

function AgentRowHeader(props: AgentRowHeaderProps) {
  return (
    <div class={styles.agentLine}>
      <button
        type="button"
        class={styles.agentToggle}
        aria-expanded={props.expanded}
        onClick={() => props.onToggle()}
      >
        <Icon
          icon={props.expanded
            ? ChevronDown
            : ChevronRight}
          size="xs"
          class={styles.machineIcon}
          aria-hidden="true"
        />
        <AgentProviderIcon provider={props.provider} size={16} />
        <span class={styles.machineLabel}>{props.name}</span>
      </button>
      <span class="badge compact" data-variant={props.badge.variant}>{props.badge.label}</span>
      {props.meta}
      <span class={styles.agentRefresh}>
        <RefreshButton
          title="Check Again"
          iconSize="xs"
          onClick={() => props.onRefresh()}
        />
      </span>
    </div>
  )
}

// Only the provider registry supplies command candidates. The hint can narrow
// that list but can never supply a program, a path, or an argument.
function signInCommand(diagnostic: AgentProviderDiagnostic) {
  if (diagnostic.readiness !== AgentProviderReadiness.SIGNED_OUT || diagnostic.commandOverride || diagnostic.shellFunction)
    return
  return diagnostic.commands.find(command => /^[a-z][a-z0-9._-]*$/i.test(command) && diagnostic.hint.includes(`\`${command}\``))
}

interface AgentDiagnosticRowProps {
  workerId?: string | undefined
  provider: AgentProvider
  entry: AgentCheckEntry
  expanded: boolean
  onToggle: () => void
  onCheckAgent: () => void
}

function AgentDiagnosticRow(props: AgentDiagnosticRowProps) {
  const name = () => agentProviderLabel(props.provider)
  const errorEntry = () => (props.entry.status === 'error'
    ? props.entry
    : undefined)
  const doneEntry = () => (props.entry.status === 'done'
    ? props.entry
    : undefined)

  return (
    <div class={styles.agentCard} data-testid={`agent-diagnostic-row-${props.provider}`} data-command-context>
      <Switch>
        <Match when={props.entry.status === 'checking'}>
          <div class={styles.agentLine}>
            <AgentProviderIcon provider={props.provider} size={16} />
            <span class={styles.machineLabel}>{name()}</span>
            <span class={styles.checkingInline}>
              <Spinner size="xs" />
              Checking…
            </span>
          </div>
        </Match>
        <Match when={errorEntry()}>
          {(errEntry) => {
            const badge = checkFailedBadge()
            return (
              <>
                <AgentRowHeader
                  provider={props.provider}
                  name={name()}
                  expanded={props.expanded}
                  badge={badge}
                  onToggle={props.onToggle}
                  onRefresh={props.onCheckAgent}
                />
                <Show when={props.expanded}>
                  <Alert variant="danger" label={`${badge.label}.`} class={styles.alertBlock}>
                    {errEntry().error}
                  </Alert>
                </Show>
              </>
            )
          }}
        </Match>
        <Match when={doneEntry()}>
          {(done) => {
            const diag = () => done().diagnostic
            const badge = () => agentReadinessBadge(diag())
            const selectedPath = () => selectedExecutablePath(diag())
            const fault = () => isAgentFault(done())
            return (
              <>
                <AgentRowHeader
                  provider={props.provider}
                  name={name()}
                  expanded={props.expanded}
                  badge={badge()}
                  onToggle={props.onToggle}
                  onRefresh={props.onCheckAgent}
                  meta={(
                    <>
                      <Show when={diag().version}>
                        {ver => <span class={styles.agentVersion}>{ver()}</span>}
                      </Show>
                      <Show
                        when={diag().shellFunction}
                        fallback={(
                          <Show when={selectedPath()}>
                            {path => <ClippedText text={path()} class={styles.agentPathMono} />}
                          </Show>
                        )}
                      >
                        <span class={styles.agentPath}>Alias or function of the shell</span>
                      </Show>
                    </>
                  )}
                />
                <Show when={props.expanded}>
                  <Show when={fault() && (diag().error || diag().hint)}>
                    <Alert variant={agentAlertVariant(done())} label={`${badge().label}.`} class={styles.alertBlock}>
                      <Show when={diag().error}>
                        {err => <span class={styles.mono}>{err()}</span>}
                      </Show>
                      <Show when={diag().hint}>
                        {hint => (
                          <span
                            class={diag().error
                              ? styles.alertLine
                              : undefined}
                          >
                            <HintText text={hint()} />
                          </span>
                        )}
                      </Show>
                    </Alert>
                  </Show>
                  <Show when={signInCommand(diag())}>
                    {command => (
                      <CommandSnippet
                        command={command()}
                        target={props.workerId ? { workerId: props.workerId, title: `${name()} Sign In` } : undefined}
                        onSettled={props.onCheckAgent}
                      />
                    )}
                  </Show>
                  <DiagnosticFieldTable diagnostic={diag()} />
                </Show>
              </>
            )
          }}
        </Match>
      </Switch>
    </div>
  )
}

export function AgentDiagnosticPanel(props: AgentDiagnosticPanelProps) {
  const [expandedMap, setExpandedMap] = createSignal<Record<number, boolean>>({})
  const seenFaults = new Set<AgentProvider>()

  createEffect(() => {
    const map = props.diagnostics
    const toExpand: AgentProvider[] = []
    for (const [provider, entry] of map.entries()) {
      if (entry.status === 'checking') {
        seenFaults.delete(provider)
        continue
      }
      if (isAgentFault(entry) && !seenFaults.has(provider)) {
        seenFaults.add(provider)
        toExpand.push(provider)
      }
    }
    if (toExpand.length > 0) {
      setExpandedMap((prev) => {
        const next = { ...prev }
        for (const p of toExpand)
          next[p] = true
        return next
      })
    }
  })

  const toggleExpanded = (provider: AgentProvider) => {
    setExpandedMap(prev => ({
      ...prev,
      [provider]: !prev[provider],
    }))
  }

  const orderedProviders = createMemo(() => orderedDiagnosticProviders(props.diagnostics))

  const installedProviders = createMemo(() => orderedProviders().filter((p) => {
    const entry = props.diagnostics.get(p)
    if (!entry)
      return false
    return !(entry.status === 'done' && isNotInstalledAgent(entry.diagnostic))
  }))

  const notInstalledNames = createMemo(() => {
    const names: string[] = []
    for (const p of orderedProviders()) {
      const entry = props.diagnostics.get(p)
      if (entry?.status === 'done' && isNotInstalledAgent(entry.diagnostic))
        names.push(agentProviderLabel(p))
    }
    names.sort((a, b) => a.localeCompare(b))
    return names
  })

  const { copied, copy } = useCopyButton(() => formatAgentReport(
    { version: props.workerVersion, os: props.workerOs },
    props.environment,
    props.diagnostics,
  ))

  return (
    <div class={styles.detailPanel} data-testid="agent-diagnostic-panel">
      <div class={styles.agentDetailHeader}>
        <h4 class={styles.detailTitle}>{props.workerName}</h4>
        <div class={styles.detailActions}>
          <button
            type="button"
            class="outline"
            disabled={props.checking}
            aria-busy={props.checking}
            onClick={() => props.onCheckWorker()}
          >
            <Show when={props.checking} fallback={<Icon icon={RefreshCw} size="xs" aria-hidden="true" />}>
              <Spinner size="xs" />
            </Show>
            {' '}
            Check Again
          </button>
          <button
            type="button"
            class="outline"
            onClick={() => void copy()}
          >
            <Icon
              icon={copied()
                ? Check
                : Copy}
              size="xs"
              aria-hidden="true"
            />
            {' '}
            {copied()
              ? 'Copied'
              : 'Copy Report'}
          </button>
        </div>
      </div>

      <Show when={props.environment}>
        {env => (
          <div class={styles.detailSection}>
            <div class={styles.sectionHeading}>Environment</div>
            <Show when={env().shell || (!env().error && env().path.length > 0)}>
              <dl class={styles.kvList}>
                <Show when={env().shell}>
                  <dt class={styles.kvTerm}>Shell</dt>
                  <dd class={styles.kvValue}>
                    <span class={styles.mono}>{env().shell}</span>
                    <Show when={env().loginShell}>{' (login shell)'}</Show>
                  </dd>
                </Show>
                <Show when={!env().error && env().path.length > 0}>
                  <dt class={styles.kvTerm}>PATH</dt>
                  <dd class={styles.kvValue}>
                    <span class={styles.mono}>{formatLaunchPath(env().path, props.workerOs, env().pathSeparator)}</span>
                  </dd>
                </Show>
              </dl>
            </Show>
            <Show when={env().error}>
              {err => <Alert variant="danger">{err()}</Alert>}
            </Show>
          </div>
        )}
      </Show>

      <Show when={installedProviders().length > 0}>
        <div class={styles.detailSection}>
          <div class={styles.sectionHeading}>Installed agents</div>
          <For each={installedProviders()}>
            {(provider) => {
              const entry = () => props.diagnostics.get(provider)
              return (
                <Show when={entry()}>
                  {current => (
                    <AgentDiagnosticRow
                      workerId={props.workerId}
                      provider={provider}
                      entry={current()}
                      expanded={Boolean(expandedMap()[provider])}
                      onToggle={() => toggleExpanded(provider)}
                      onCheckAgent={() => props.onCheckAgent(provider)}
                    />
                  )}
                </Show>
              )
            }}
          </For>
        </div>
      </Show>

      <Show when={notInstalledNames().length > 0}>
        <div class={styles.detailSection}>
          <div class={styles.sectionHeading}>Not installed</div>
          <p class={styles.helpText}>{notInstalledNames().join(', ')}</p>
          <p class={styles.helpText}>
            To use one of these agents, install it on this Worker, or add its folder to the
            {' '}
            <code>PATH</code>
            {' '}
            of the login shell. Then check again.
          </p>
        </div>
      </Show>
    </div>
  )
}
