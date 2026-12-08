import type { SetupMachine } from '~/api/developerTools'
import type { SetupNote, SetupShellStatus, SetupSkillDiff } from '~/generated/proto/leapmux/v1/setup_pb'
import { createEffect, createSignal, For, onCleanup, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Spinner } from '~/components/common/Spinner'
import { SetupCapabilityState, SetupNoteKind } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './DeveloperTools.css'
import { SetupDiffView } from './SetupDiffView'

export interface MachineDetailPanelProps {
  machine: SetupMachine
  isNoteResolving: (noteId: string) => boolean
  onResolveNote: (noteId: string) => void
  onLoadDiff: (note: SetupNote, signal: AbortSignal) => Promise<SetupSkillDiff[]>
  onClose: () => void
}

interface DiffState {
  loading: boolean
  open: boolean
  diffs: SetupSkillDiff[]
  error?: string | undefined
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

  return (
    <section
      class={styles.detailPanel}
      aria-label={`Details for ${props.machine.label}`}
      data-testid="developer-tools-detail"
    >
      <div class={styles.detailHeader}>
        <div class={styles.detailHeaderMain}>
          <h3 class={styles.detailTitle}>{props.machine.label}</h3>
          <Show when={props.machine.os}>
            <span class={styles.mutedState}>{props.machine.os}</span>
          </Show>
        </div>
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
              <h4 class={styles.sectionHeading}>Terminal</h4>
              <Show when={st().terminal?.cliBinDir}>
                <div class={styles.metadata}>
                  CLI directory:
                  {' '}
                  <code>{st().terminal?.cliBinDir}</code>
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
                            <code class={styles.metadata}>{sh.profilePath}</code>
                          </Show>
                          <span class={sh.configured ? styles.okBadge : styles.mutedState}>
                            {sh.configured ? 'Configured' : 'Off'}
                          </span>
                        </div>
                        <Show when={sh.includeLine}>
                          <button
                            type="button"
                            class="outline"
                            onClick={() => toggleLine(key)}
                          >
                            {expandedLines()[key]
                              ? 'Hide line'
                              : 'Show line'}
                          </button>
                        </Show>
                      </div>
                      <Show when={expandedLines()[key] && sh.includeLine}>
                        <CommandSnippet command={sh.includeLine} />
                      </Show>
                    </div>
                  )
                }}
              </For>
            </div>

            <div class={styles.detailSection}>
              <h4 class={styles.sectionHeading}>Coding agents</h4>
              <div class={styles.mutedState}>
                {st().agents?.installedSkills ?? 0}
                {' / '}
                {st().agents?.totalSkills ?? 0}
                {' bundled skills installed'}
                <Show when={(st().agents?.skillTargets.length ?? 0) > 0}>
                  {' · targets: '}
                  <code>{st().agents?.skillTargets.join(', ')}</code>
                </Show>
              </div>
            </div>

            <Show when={allNotes().length > 0}>
              <div class={styles.detailSection}>
                <h4 class={styles.sectionHeading}>Notes</h4>
                <For each={allNotes()}>
                  {(note) => {
                    const isSkillNote = note.kind === SetupNoteKind.SKILL_EDITED || note.kind === SetupNoteKind.SKILL_UNMANAGED
                    const diffState = () => diffByNote()[note.id]
                    const resolving = () => props.isNoteResolving(note.id)
                    const totalDiffFiles = () => (diffState()?.diffs ?? []).reduce((sum, d) => sum + d.files.length, 0)
                    return (
                      <div class={styles.noteCard} data-testid={`setup-note-${note.id}`}>
                        <div class={styles.rowHeader}>
                          <strong>{note.title}</strong>
                          <Show when={note.path}>
                            <code class={styles.metadata}>{note.path}</code>
                          </Show>
                        </div>
                        <Show when={note.message}>
                          <div>{note.message}</div>
                        </Show>

                        <Show when={note.kind === SetupNoteKind.PROFILE_MANUAL && note.manualLine}>
                          <CommandSnippet command={note.manualLine} />
                        </Show>

                        <div class={styles.noteActions}>
                          <Show when={note.kind === SetupNoteKind.LINE_REMOVED && note.canResolve}>
                            <button
                              type="button"
                              class="outline"
                              disabled={resolving()}
                              onClick={() => props.onResolveNote(note.id)}
                            >
                              {resolving()
                                ? 'Adding…'
                                : 'Add it back'}
                            </button>
                          </Show>

                          <Show when={isSkillNote}>
                            <button
                              type="button"
                              class="outline"
                              disabled={diffState()?.loading}
                              onClick={() => void toggleDiff(note)}
                            >
                              {diffState()?.loading
                                ? 'Loading diff…'
                                : (diffState()?.open && !diffState()?.error
                                    ? 'Hide diff'
                                    : 'View diff')}
                            </button>
                          </Show>

                          <Show when={isSkillNote && note.canResolve}>
                            <ConfirmButton
                              class="outline"
                              disabled={resolving()}
                              confirmLabel="Confirm restore (keeps backup)"
                              onClick={() => props.onResolveNote(note.id)}
                            >
                              Restore original
                            </ConfirmButton>
                          </Show>

                          <Show when={note.kind === SetupNoteKind.CONFLICT_CLI && note.canResolve}>
                            <ConfirmButton
                              class="outline"
                              disabled={resolving()}
                              confirmLabel="Confirm replace (keeps backup)"
                              onClick={() => props.onResolveNote(note.id)}
                            >
                              Replace (keeps backup)
                            </ConfirmButton>
                          </Show>
                        </div>

                        <Show when={diffState()?.open}>
                          <Show when={diffState()?.loading}>
                            <Spinner size="xs" />
                          </Show>
                          <Show when={diffState()?.error}>
                            {err => <Alert variant="error">{err()}</Alert>}
                          </Show>
                          <Show when={!diffState()?.loading && !diffState()?.error && totalDiffFiles() === 0}>
                            <div class={styles.mutedState}>No differences found against the bundled skill.</div>
                          </Show>
                          <For each={diffState()?.diffs ?? []}>
                            {skillDiff => (
                              <For each={skillDiff.files}>
                                {file => (
                                  <SetupDiffView
                                    filePath={file.relativeFile}
                                    diff={file.unifiedDiff}
                                    truncated={file.truncated}
                                  />
                                )}
                              </For>
                            )}
                          </For>
                        </Show>
                      </div>
                    )
                  }}
                </For>
              </div>
            </Show>
          </>
        )}
      </Show>
    </section>
  )
}
