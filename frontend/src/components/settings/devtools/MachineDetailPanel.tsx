import type { SetupNote, SetupShellStatus, SetupSkillDiff } from '~/generated/proto/leapmux/v1/setup_pb'
import type { CapabilityKey, SetupMachine } from '~/lib/devtoolsRepair'
import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { WorkerRef } from '~/components/common/EntityRef'
import { Spinner } from '~/components/common/Spinner'
import { SetupCapabilityState, SetupCliCommandState, SetupNoteKind } from '~/generated/proto/leapmux/v1/setup_pb'
import { capabilityLabels, isReplacement, repairPlan, selectionKey, skillSummary, verifiedMachine } from '~/lib/devtoolsRepair'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { formatMachineOS } from '~/lib/machineOs'
import { flavorFromOs, tildify } from '~/lib/paths'
import * as styles from './Devtools.css'
import { RepairButton, RepairTrigger } from './RepairButton'
import { SetupDiffView } from './SetupDiffView'

export interface MachineDetailPanelProps {
  machine: SetupMachine
  isNoteResolving: (noteId: string) => boolean
  onRefresh: () => void
  onResolveNotes: (notes: SetupNote[], button: HTMLButtonElement) => void
  onLoadDiff: (note: SetupNote, signal: AbortSignal) => Promise<SetupSkillDiff[]>
  onClose: () => void
}

interface DiffState {
  loading: boolean
  open: boolean
  diffs: SetupSkillDiff[]
  error?: string | undefined
}

function commandStatus(state: SetupCliCommandState) {
  switch (state) {
    case SetupCliCommandState.CURRENT: return { label: 'Current', variant: 'success' }
    case SetupCliCommandState.MISSING: return { label: 'Missing', variant: 'warning' }
    case SetupCliCommandState.OUTDATED: return { label: 'Outdated', variant: 'warning' }
    case SetupCliCommandState.EXTERNAL: return { label: 'External', variant: 'secondary' }
    case SetupCliCommandState.CONFLICT: return { label: 'Conflict', variant: 'danger' }
    default: return { label: 'Unknown', variant: 'secondary' }
  }
}

export function MachineDetailPanel(props: MachineDetailPanelProps) {
  const panelId = createUniqueId()
  const [expandedLines, setExpandedLines] = createSignal<Record<string, boolean>>({})
  const [diffByKey, setDiffByKey] = createSignal<Record<string, DiffState>>({})
  const diffControllers = new Map<string, AbortController>()

  function abortDiff(key: string) {
    const existing = diffControllers.get(key)
    if (existing) {
      existing.abort()
      diffControllers.delete(key)
    }
  }

  onCleanup(() => {
    for (const c of diffControllers.values())
      c.abort()
    diffControllers.clear()
  })

  const status = () => props.machine.status
  // A Desktop row omits `workerId` so it stays distinct from remote Worker routes,
  // while its local Worker ID (Solo or local Distributed Worker) rides in
  // `status.workerId` or the deduplicated local alias list.
  const terminalWorkerId = () =>
    props.machine.workerId
    || props.machine.status?.workerId
    || props.machine.localWorkerAliasIds?.[0]
    || props.machine.aliasWorkerIds?.[0]
  function diffKey(note: SetupNote) {
    const machine = props.machine
    if (!note.canDiff || !note.skillName || !note.skillTarget || !note.path || !verifiedMachine(machine))
      return
    return JSON.stringify([
      machine.route,
      machine.status?.destinationId,
      machine.status?.workerId,
      note.id,
      note.kind,
      note.path,
      note.skillTarget,
      note.skillName,
    ])
  }

  const activeDiffKeys = createMemo(() => {
    const keys = new Set<string>()
    for (const notes of [status()?.terminal?.notes, status()?.agents?.notes]) {
      for (const note of notes ?? []) {
        const key = diffKey(note)
        if (key)
          keys.add(key)
      }
    }
    return keys
  })

  // Cancel and prune diffs when the inspected copy or access to it changes.
  createEffect(() => {
    const activeKeys = activeDiffKeys()
    for (const key of diffControllers.keys()) {
      if (!activeKeys.has(key))
        abortDiff(key)
    }
    setDiffByKey((prev) => {
      let changed = false
      const next: Record<string, DiffState> = {}
      for (const [key, state] of Object.entries(prev)) {
        if (activeKeys.has(key))
          next[key] = state
        else
          changed = true
      }
      return changed
        ? next
        : prev
    })
  })

  function shellKey(shell: SetupShellStatus): string {
    return `${shell.shell}:${shell.profilePath}`
  }

  function toggleLine(key: string) {
    setExpandedLines(prev => ({ ...prev, [key]: !prev[key] }))
  }

  async function toggleDiff(note: SetupNote) {
    const key = diffKey(note)
    if (!key)
      return
    const existing = diffByKey()[key]
    if (existing?.open && !existing.error) {
      abortDiff(key)
      setDiffByKey(prev => ({
        ...prev,
        [key]: { ...existing, loading: false, open: false },
      }))
      return
    }
    abortDiff(key)
    const controller = new AbortController()
    diffControllers.set(key, controller)
    const stale = () => controller.signal.aborted || !activeDiffKeys().has(key)
    setDiffByKey(prev => ({
      ...prev,
      [key]: { loading: true, open: true, diffs: [] },
    }))
    try {
      const diffs = await props.onLoadDiff(note, controller.signal)
      if (stale())
        return
      const diff = diffs[0]
      const expected = note.kind === SetupNoteKind.SKILL_UNMANAGED
        ? 'unmanaged'
        : 'modified'
      if (diffs.length !== 1 || !diff || diff.path !== note.path || diff.target !== note.skillTarget
        || diff.name !== note.skillName || diff.state !== expected) {
        throw new Error('This copy changed. Refresh to check again.')
      }
      setDiffByKey(prev => ({
        ...prev,
        [key]: { loading: false, open: true, diffs },
      }))
    }
    catch (err) {
      if (stale() || isAbortError(err))
        return
      setDiffByKey(prev => ({
        ...prev,
        [key]: {
          loading: false,
          open: true,
          diffs: [],
          error: formatErrorMessage(err),
        },
      }))
    }
    finally {
      if (diffControllers.get(key) === controller)
        diffControllers.delete(key)
    }
  }

  const short = (path: string) => tildify(path, status()?.home, flavorFromOs(props.machine.os))
  const sectionId = (cap: CapabilityKey) => `setup-${props.machine.route}-${cap}`
  function sectionAction(cap: CapabilityKey) {
    const plan = createMemo(() => repairPlan(props.machine, cap))
    const notes = createMemo(() => cap === 'agents'
      ? plan().replacements
      : plan().notes)
    return (
      <RepairButton
        machine={props.machine}
        label={cap === 'agents'
          ? 'Replace All Skills'
          : 'Fix'}
        notes={notes()}
        disabled={notes().some(n => props.isNoteResolving(n.id))}
        onResolve={props.onResolveNotes}
      />
    )
  }

  function renderNotes(cap: CapabilityKey) {
    const notesById = createMemo(() => new Map(status()?.[cap]?.notes.map(note => [note.id, note])))
    const eligible = createMemo(() => new Set(repairPlan(props.machine, cap).notes.map(note => note.id)))
    const noteIds = () => Array.from(notesById().keys())
    return (
      <For each={noteIds()}>
        {id => (
          <Show when={notesById().get(id)}>
            {(note) => {
              const key = createMemo(() => diffKey(note()))
              const diff = () => {
                const currentKey = key()
                return currentKey
                  ? diffByKey()[currentKey]
                  : undefined
              }
              const busy = () => props.isNoteResolving(id)
              const edited = () => note().kind === SetupNoteKind.SKILL_EDITED
              const line = () => note().kind === SetupNoteKind.LINE_REMOVED
              return (
                <div class={styles.noteCard} data-testid={`setup-note-${id}`}>
                  <strong>{note().title}</strong>
                  <Show when={note().path}><code class={styles.metadata}>{short(note().path)}</code></Show>
                  <Show when={note().message}><div>{note().message}</div></Show>
                  <Show when={note().kind === SetupNoteKind.PROFILE_MANUAL && note().manualLine}><CommandSnippet command={note().manualLine} /></Show>
                  <div class={styles.noteActions}>
                    <Show when={key()}>
                      <button type="button" class="outline" aria-expanded={Boolean(diff()?.open)} aria-controls={`diff-${id}`} onClick={() => void toggleDiff(note())}>
                        {diff()?.open && !diff()?.error
                          ? 'Hide Diff'
                          : 'View Diff'}
                      </button>
                    </Show>
                    <RepairTrigger
                      resetKey={eligible().has(id) && selectionKey(props.machine, [
                        note(),
                      ])}
                      confirm={isReplacement(note())}
                      disabled={busy()}
                      class="outline"
                      label={isReplacement(note())
                        ? (edited()
                            ? 'Reset to Bundled'
                            : 'Replace with Bundled')
                        : (line()
                            ? (busy()
                                ? 'Adding…'
                                : 'Add It Back')
                            : 'Fix')}
                      confirmLabel={edited()
                        ? 'Confirm Reset (Saves Backup)'
                        : 'Confirm Replace (Saves Backup)'}
                      onTrigger={button => props.onResolveNotes([
                        note(),
                      ], button)}
                    />
                  </div>
                  <Show when={diff()?.open}>
                    <div id={`diff-${id}`}>
                      <Show when={diff()?.loading}><Spinner size="xs" /></Show>
                      <Show when={diff()?.error}>{err => <Alert variant="error">{err()}</Alert>}</Show>
                      <For each={diff()?.diffs}>
                        {result => (
                          <For
                            each={result.files}
                            fallback={(
                              <div class={styles.mutedState}>
                                {result.state === 'unmanaged'
                                  ? 'File contents match the bundled skill, but LeapMux does not currently track this copy. Replace it to enable automatic updates.'
                                  : 'File contents match the bundled skill, but the tracked skill metadata differs. Reset to Bundled to sync tracking.'}
                              </div>
                            )}
                          >
                            {file => <SetupDiffView filePath={file.relativeFile} diff={file.unifiedDiff} truncated={file.truncated} />}
                          </For>
                        )}
                      </For>
                    </div>
                  </Show>
                </div>
              )
            }}
          </Show>
        )}
      </For>
    )
  }

  return (
    <section
      class={styles.detailPanel}
      id={`setup-${props.machine.route}`}
      aria-label={`Details for ${props.machine.label}`}
      data-testid="devtools-detail"
      data-command-context
    >
      <div class={styles.detailHeader}>
        <div class={styles.detailHeaderMain}>
          <h3 class={styles.detailTitle}>
            <Show when={props.machine.workerId} fallback={props.machine.label}>
              {id => (
                <WorkerRef
                  workerId={id()}
                  label={props.machine.label}
                  {...(props.machine.os
                    ? { os: props.machine.os }
                    : {})}
                  size="sm"
                />
              )}
            </Show>
          </h3>
          <Show when={props.machine.os}>
            <span class={styles.mutedState}>{formatMachineOS(props.machine.os)}</span>
          </Show>
        </div>
        <Show when={props.machine.online}>
          <button type="button" class="outline" disabled={props.machine.loading} aria-label={`Refresh ${props.machine.label}`} onClick={() => props.onRefresh()}>Refresh</button>
        </Show>
        <button
          type="button"
          class={`outline ${styles.detailCloseButton}`}
          onClick={() => props.onClose()}
        >
          Close
        </button>
      </div>

      <Show when={!props.machine.online}>
        <p class={styles.mutedState}>This Worker is offline. Bring it online to view or change its developer tools.</p>
      </Show>

      <Show when={verifiedMachine(props.machine)}>
        <CommandSnippet
          command="leapmux setup"
          target={terminalWorkerId() ? { workerId: terminalWorkerId()!, title: 'Developer Tools' } : undefined}
          onSettled={() => {
            if (props.machine.online && !props.machine.loading)
              props.onRefresh()
          }}
        />
      </Show>

      <Show when={status()}>
        {st => (
          <>
            <Show when={st().terminal?.unavailableReason || st().agents?.unavailableReason}>
              <div class={styles.resultMessages}>
                <For each={['terminal', 'agents'] as const}>
                  {cap => (
                    <Show when={st()[cap]?.unavailableReason}>
                      {reason => (
                        <div class={styles.resultWarning}>
                          <strong>
                            {capabilityLabels[cap]}
                            {st()[cap]?.state === SetupCapabilityState.UNAVAILABLE
                              ? ' unavailable:'
                              : ' note:'}
                          </strong>
                          {' '}
                          {reason()}
                        </div>
                      )}
                    </Show>
                  )}
                </For>
              </div>
            </Show>

            <div class={styles.detailSection}>
              <div class={styles.rowHeader}>
                <h4 id={sectionId('terminal')} tabIndex={-1} class={styles.sectionHeading}>Terminal</h4>
                {sectionAction('terminal')}
              </div>
              <For each={st().terminal?.cliCommands}>
                {(cmd) => {
                  const status = () => commandStatus(cmd.state)
                  return (
                    <div class={styles.shellMeta}>
                      <strong>{cmd.command}</strong>
                      <span class="badge compact" data-variant={status().variant}>{status().label}</span>
                      <code class={styles.metadata}>{short(cmd.path)}</code>
                    </div>
                  )
                }}
              </For>
              <Show when={st().terminal?.cliBinDir}>
                <div class={styles.metadata}>
                  CLI directory:
                  {' '}
                  <code>{short(st().terminal?.cliBinDir ?? '')}</code>
                </div>
              </Show>
              <For each={st().terminal?.shells ?? []}>
                {(sh, index) => {
                  const key = shellKey(sh)
                  const lineId = () => `${panelId}-line-${index()}`
                  return (
                    <div class={styles.shellRow}>
                      <div class={styles.rowHeader}>
                        <div class={styles.shellMeta}>
                          <strong>{sh.label || String(sh.shell)}</strong>
                          <Show when={sh.profilePath}>
                            <code class={styles.metadata}>{short(sh.profilePath)}</code>
                          </Show>
                          <span class="badge compact" data-variant={sh.configured ? 'success' : 'secondary'}>
                            {sh.configured ? 'Configured' : 'Off'}
                          </span>
                        </div>
                        <Show when={sh.includeLine}>
                          <button
                            type="button"
                            class="outline"
                            aria-expanded={Boolean(expandedLines()[key])}
                            aria-controls={lineId()}
                            onClick={() => toggleLine(key)}
                          >
                            {expandedLines()[key]
                              ? 'Hide Startup Line'
                              : 'Show Startup Line'}
                          </button>
                        </Show>
                      </div>
                      <Show when={expandedLines()[key] && sh.includeLine}>
                        <div id={lineId()}><CommandSnippet command={sh.includeLine} /></div>
                      </Show>
                    </div>
                  )
                }}
              </For>
              {renderNotes('terminal')}
            </div>
            <div class={styles.detailSection}>
              <div class={styles.rowHeader}>
                <h4 id={sectionId('agents')} tabIndex={-1} class={styles.sectionHeading}>Coding agents</h4>
                {sectionAction('agents')}
              </div>
              <Show when={st().agents?.skillHealth}>{health => <div class={styles.mutedState}>{skillSummary(health())}</div>}</Show>
              <For each={st().agents?.skillTargets}>{path => <code class={styles.metadata}>{short(path)}</code>}</For>
              {renderNotes('agents')}
            </div>
            <Show when={st().backupDirectory}>
              <details>
                <summary>Backup folder</summary>
                <CommandSnippet command={st().backupDirectory} copyLabel="Copy Folder Path" />
              </details>
            </Show>
          </>
        )}
      </Show>
    </section>
  )
}
