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
import { formatMachineOS, isReplacement, repairPlan, selectionKey, skillSummary, verifiedMachine } from './repair'
import { SetupDiffView } from './SetupDiffView'

export interface MachineDetailPanelProps {
  machine: SetupMachine
  isNoteResolving: (noteId: string) => boolean
  onRefresh: () => void
  onResolveNotes: (notes: SetupNote[]) => void
  onLoadDiff: (note: SetupNote, signal: AbortSignal) => Promise<SetupSkillDiff[]>
  onClose: () => void
}

interface DiffState {
  loading: boolean
  open: boolean
  diffs: SetupSkillDiff[]
  error?: string | undefined
}

export function RepairButton(props: { machine: SetupMachine, notes: SetupNote[], disabled: boolean, onResolve: (notes: SetupNote[]) => void, section?: boolean }) {
  const count = () => props.notes.filter(isReplacement).length
  const label = () => props.section ? 'Replace all skills' : 'Fix'
  return (
    <Show keyed when={props.notes.length && selectionKey(props.machine, props.notes)}>
      {_key => (
        <Show when={count()} fallback={<button type="button" class="outline" disabled={props.disabled} onClick={() => props.onResolve(props.notes)}>Fix</button>}>
          <ConfirmButton class="outline" disabled={props.disabled} confirmLabel="Confirm fix (saves backups)" onClick={() => props.onResolve(props.notes)}>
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
  const [diffByNote, setDiffByNote] = createSignal<Record<string, DiffState>>({})
  const diffControllers = new Map<string, AbortController>()
  let disposed = false

  function abortDiff(noteId: string) {
    const existing = diffControllers.get(noteId)
    if (existing) {
      existing.abort()
      diffControllers.delete(noteId)
    }
  }

  onCleanup(() => {
    disposed = true
    for (const c of diffControllers.values())
      c.abort()
    diffControllers.clear()
  })

  const status = () => props.machine.status
  const allNotes = (): SetupNote[] => [
    ...(status()?.terminal?.notes ?? []),
    ...(status()?.agents?.notes ?? []),
  ]

  // Prune stale diff state and abort in-flight loads when notes disappear.
  createEffect(() => {
    const ids = allNotes().map(n => n.id)
    const activeIds = new Set(ids)
    for (const noteId of Array.from(diffControllers.keys())) {
      if (!activeIds.has(noteId))
        abortDiff(noteId)
    }
    setDiffByNote((prev) => {
      let changed = false
      const next: Record<string, DiffState> = {}
      for (const [id, state] of Object.entries(prev)) {
        if (activeIds.has(id))
          next[id] = state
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
    if (!note.canDiff || !note.skillName || !note.skillTarget)
      return
    const existing = diffByNote()[note.id]
    if (existing?.open && !existing.error) {
      abortDiff(note.id)
      setDiffByNote(prev => ({
        ...prev,
        [note.id]: { ...existing, loading: false, open: false },
      }))
      return
    }
    abortDiff(note.id)
    const controller = new AbortController()
    diffControllers.set(note.id, controller)
    setDiffByNote(prev => ({
      ...prev,
      [note.id]: { loading: true, open: true, diffs: [] },
    }))
    try {
      const diffs = await props.onLoadDiff(note, controller.signal)
      if (disposed || controller.signal.aborted)
        return
      const diff = diffs[0]
      const expected = note.kind === SetupNoteKind.SKILL_UNMANAGED
        ? 'unmanaged'
        : 'modified'
      if (diffs.length !== 1 || !diff || !note.path || diff.path !== note.path || diff.target !== note.skillTarget
        || diff.name !== note.skillName || diff.state !== expected || (!diff.files.length && expected !== 'unmanaged')) {
        throw new Error('This copy changed. Refresh to check again.')
      }
      setDiffByNote(prev => ({
        ...prev,
        [note.id]: { loading: false, open: true, diffs },
      }))
    }
    catch (err) {
      if (disposed || controller.signal.aborted || isAbortError(err))
        return
      setDiffByNote(prev => ({
        ...prev,
        [note.id]: {
          loading: false,
          open: true,
          diffs: [],
          error: formatErrorMessage(err),
        },
      }))
    }
    finally {
      if (diffControllers.get(note.id) === controller)
        diffControllers.delete(note.id)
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
    const eligible = createMemo(() => new Set(repairPlan(props.machine, cap).notes))
    return (
      <For each={status()?.[cap]?.notes}>
        {(note) => {
          const diff = () => diffByNote()[note.id]
          const busy = () => props.isNoteResolving(note.id)
          const edited = note.kind === SetupNoteKind.SKILL_EDITED
          const line = note.kind === SetupNoteKind.LINE_REMOVED
          const resolve = () => props.onResolveNotes([note])
          return (
            <div class={styles.noteCard} data-testid={`setup-note-${note.id}`}>
              <strong>{note.title}</strong>
              <Show when={note.path}><code class={styles.metadata}>{short(note.path)}</code></Show>
              <Show when={note.message}><div>{note.message}</div></Show>
              <Show when={note.kind === SetupNoteKind.PROFILE_MANUAL && note.manualLine}><CommandSnippet command={note.manualLine} /></Show>
              <div class={styles.noteActions}>
                <Show when={note.canDiff && note.skillTarget && note.skillName && verifiedMachine(props.machine)}>
                  <button type="button" class="outline" aria-expanded={Boolean(diff()?.open)} aria-controls={`diff-${note.id}`} onClick={() => void toggleDiff(note)}>
                    {diff()?.open && !diff()?.error
                      ? 'Hide diff'
                      : 'View diff'}
                  </button>
                </Show>
                <Show when={eligible().has(note)}>
                  <Show
                    when={isReplacement(note)}
                    fallback={(
                      <button type="button" class="outline" disabled={busy()} onClick={resolve}>
                        {line
                          ? (busy()
                              ? 'Adding…'
                              : 'Add it back')
                          : 'Fix'}
                      </button>
                    )}
                  >
                    <ConfirmButton
                      class="outline"
                      disabled={busy()}
                      onClick={resolve}
                      confirmLabel={edited ? 'Confirm reset (saves backup)' : 'Confirm replace (saves backup)'}
                    >
                      {edited ? 'Reset to bundled' : 'Replace with bundled'}
                    </ConfirmButton>
                  </Show>
                </Show>
              </div>
              <Show when={diff()?.open}>
                <div id={`diff-${note.id}`}>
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

      <Show when={props.machine.error}>
        {err => <Alert variant="error">{err()}</Alert>}
      </Show>

      <Show when={!props.machine.online}>
        <p class={styles.mutedState}>This Worker is offline. Bring it online to view or change its developer tools.</p>
      </Show>

      <Show when={status()}>
        {st => (
          <>
            <Show when={st().terminal?.unavailableReason}>
              {reason => (
                <Alert
                  variant="warning"
                  label={st().terminal?.state === SetupCapabilityState.UNAVAILABLE
                    ? 'Terminal unavailable:'
                    : 'Terminal note:'}
                >
                  {reason()}
                </Alert>
              )}
            </Show>
            <Show when={st().agents?.unavailableReason}>
              {reason => (
                <Alert
                  variant="warning"
                  label={st().agents?.state === SetupCapabilityState.UNAVAILABLE
                    ? 'Coding agents unavailable:'
                    : 'Coding agents note:'}
                >
                  {reason()}
                </Alert>
              )}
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
