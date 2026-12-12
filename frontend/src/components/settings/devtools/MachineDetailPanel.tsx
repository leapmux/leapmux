import type { CapabilityKey } from './repair'
import type { SetupMachine } from '~/api/devtools'
import type { SetupNote, SetupShellStatus, SetupSkillDiff } from '~/generated/proto/leapmux/v1/setup_pb'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Spinner } from '~/components/common/Spinner'
import { SetupCapabilityState, SetupCliCommandState, SetupNoteKind } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { flavorFromOs, tildify } from '~/lib/paths'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './Devtools.css'
import { capabilityLabels, formatMachineOS, isReplacement, repairPlan, selectionKey, skillSummary, verifiedMachine } from './repair'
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

export function RepairButton(props: { machine: SetupMachine, notes: SetupNote[], disabled: boolean, onResolve: MachineDetailPanelProps['onResolveNotes'], section?: boolean }) {
  const count = () => props.notes.filter(isReplacement).length
  const resolve = (event: MouseEvent & { currentTarget: HTMLButtonElement }) => {
    if (!props.disabled)
      props.onResolve(props.notes, event.currentTarget)
  }
  const label = () => props.section ? 'Replace all skills' : 'Fix'
  return (
    <Show keyed when={props.notes.length && selectionKey(props.machine, props.notes)}>
      {_key => (
        <Show when={count()} fallback={<button type="button" class="outline" aria-disabled={props.disabled} onClick={resolve}>Fix</button>}>
          <ConfirmButton class="outline" aria-disabled={props.disabled} confirmLabel="Confirm fix (saves backups)" onClick={resolve}>
            {`${label()} (${count()})`}
          </ConfirmButton>
        </Show>
      )}
    </Show>
  )
}

function commandState(state: SetupCliCommandState) {
  switch (state) {
    case SetupCliCommandState.CURRENT: return 'Current'
    case SetupCliCommandState.MISSING: return 'Missing'
    case SetupCliCommandState.OUTDATED: return 'Outdated'
    case SetupCliCommandState.EXTERNAL: return 'External'
    case SetupCliCommandState.CONFLICT: return 'Conflict'
    default: return 'Unknown'
  }
}

export function MachineDetailPanel(props: MachineDetailPanelProps) {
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
        || diff.name !== note.skillName || diff.state !== expected || (!diff.files.length && expected !== 'unmanaged')) {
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
    const plan = () => repairPlan(props.machine, cap)
    const notes = () => cap === 'agents'
      ? plan().replacements
      : plan().notes
    return <RepairButton machine={props.machine} section={cap === 'agents'} notes={notes()} disabled={notes().some(n => props.isNoteResolving(n.id))} onResolve={props.onResolveNotes} />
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
              const resolve = (event: MouseEvent & { currentTarget: HTMLButtonElement }) => {
                if (!busy()) {
                  props.onResolveNotes([
                    note(),
                  ], event.currentTarget)
                }
              }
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
                          ? 'Hide diff'
                          : 'View diff'}
                      </button>
                    </Show>
                    <Show
                      keyed
                      when={eligible().has(id) && selectionKey(props.machine, [
                        note(),
                      ])}
                    >
                      {_selection => (
                        <Show
                          when={isReplacement(note())}
                          fallback={(
                            <button type="button" class="outline" aria-disabled={busy()} onClick={resolve}>
                              {line()
                                ? (busy()
                                    ? 'Adding…'
                                    : 'Add it back')
                                : 'Fix'}
                            </button>
                          )}
                        >
                          <ConfirmButton
                            class="outline"
                            aria-disabled={busy()}
                            onClick={resolve}
                            confirmLabel={edited()
                              ? 'Confirm reset (saves backup)'
                              : 'Confirm replace (saves backup)'}
                          >
                            {edited()
                              ? 'Reset to bundled'
                              : 'Replace with bundled'}
                          </ConfirmButton>
                        </Show>
                      )}
                    </Show>
                  </div>
                  <Show when={diff()?.open}>
                    <div id={`diff-${id}`}>
                      <Show when={diff()?.loading}><Spinner size="xs" /></Show>
                      <Show when={diff()?.error}>{err => <Alert variant="error">{err()}</Alert>}</Show>
                      <For each={diff()?.diffs}>
                        {result => (
                          <For each={result.files} fallback={<div class={styles.mutedState}>File contents match the bundled skill, but LeapMux does not currently track this copy. Replace it to enable automatic updates.</div>}>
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
    >
      <div class={styles.detailHeader}>
        <div class={styles.detailHeaderMain}>
          <h3 class={styles.detailTitle}>{props.machine.label}</h3>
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
                {cmd => (
                  <div class={styles.shellMeta}>
                    <strong>{cmd.command}</strong>
                    <span class={styles.pill}>{commandState(cmd.state)}</span>
                    <code class={styles.metadata}>{short(cmd.path)}</code>
                  </div>
                )}
              </For>
              <Show when={st().terminal?.cliBinDir}>
                <div class={styles.metadata}>
                  CLI directory:
                  {' '}
                  <code>{short(st().terminal?.cliBinDir ?? '')}</code>
                </div>
              </Show>
              <For each={st().terminal?.shells ?? []}>
                {(sh) => {
                  const key = shellKey(sh)
                  return (
                    <div class={styles.shellRow}>
                      <div class={styles.rowHeader}>
                        <div class={styles.shellMeta}>
                          <strong>{sh.label || String(sh.shell)}</strong>
                          <Show when={sh.profilePath}>
                            <code class={styles.metadata}>{short(sh.profilePath)}</code>
                          </Show>
                          <span class={sh.configured ? styles.okBadge : styles.mutedState}>
                            {sh.configured ? 'Configured' : 'Off'}
                          </span>
                        </div>
                        <Show when={sh.includeLine}>
                          <button
                            type="button"
                            class="outline"
                            aria-expanded={Boolean(expandedLines()[key])}
                            aria-controls={`line-${key}`}
                            onClick={() => toggleLine(key)}
                          >
                            {expandedLines()[key]
                              ? 'Hide startup line'
                              : 'Show startup line'}
                          </button>
                        </Show>
                      </div>
                      <Show when={expandedLines()[key] && sh.includeLine}>
                        <div id={`line-${key}`}><CommandSnippet command={sh.includeLine} /></div>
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
                <CommandSnippet command={st().backupDirectory} copyLabel="Copy folder path" />
              </details>
            </Show>
          </>
        )}
      </Show>
    </section>
  )
}
