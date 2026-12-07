import type { SetupMachine } from '~/api/developerTools'
import type { SetupNote, SetupShellStatus, SetupSkillDiff } from '~/generated/proto/leapmux/v1/setup_pb'
import { createSignal, For, onCleanup, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Spinner } from '~/components/common/Spinner'
import { SetupCapabilityState, SetupNoteKind } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './DeveloperTools.css'
import { SetupDiffView } from './SetupDiffView'

export interface MachineDetailPanelProps {
  machine: SetupMachine
  isNoteResolving: (noteId: string) => boolean
  onResolveNote: (noteId: string) => void
  onLoadDiff: (note: SetupNote) => Promise<SetupSkillDiff[]>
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
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const status = () => props.machine.status
  const allNotes = (): SetupNote[] => [
    ...(status()?.terminal?.notes ?? []),
    ...(status()?.agents?.notes ?? []),
  ]

  function shellKey(shell: SetupShellStatus): string {
    return `${shell.shell}:${shell.profilePath}`
  }

  function toggleLine(key: string) {
    setExpandedLines(prev => ({ ...prev, [key]: !prev[key] }))
  }

  async function toggleDiff(note: SetupNote) {
    const existing = diffByNote()[note.id]
    if (existing?.open && !existing.error) {
      setDiffByNote(prev => ({
        ...prev,
        [note.id]: { ...existing, open: false },
      }))
      return
    }
    setDiffByNote(prev => ({
      ...prev,
      [note.id]: { loading: true, open: true, diffs: [] },
    }))
    try {
      const diffs = await props.onLoadDiff(note)
      if (disposed)
        return
      setDiffByNote(prev => ({
        ...prev,
        [note.id]: { loading: false, open: true, diffs },
      }))
    }
    catch (err) {
      if (disposed)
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
          class="outline"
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
            <Show when={st().terminal?.state === SetupCapabilityState.UNAVAILABLE && st().terminal?.unavailableReason}>
              <Alert variant="warning" label="Terminal unavailable:">
                {st().terminal?.unavailableReason}
              </Alert>
            </Show>
            <Show when={st().agents?.state === SetupCapabilityState.UNAVAILABLE && st().agents?.unavailableReason}>
              <Alert variant="warning" label="Coding agents unavailable:">
                {st().agents?.unavailableReason}
              </Alert>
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
                      <div class={styles.shellRowTop}>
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
                    return (
                      <div class={styles.noteCard} data-testid={`setup-note-${note.id}`}>
                        <div class={styles.noteHeader}>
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
                          <For each={diffState()?.diffs ?? []}>
                            {skillDiff => (
                              <For each={skillDiff.files}>
                                {file => (
                                  <div>
                                    <div class={styles.metadata}>{file.relativeFile}</div>
                                    <SetupDiffView diff={file.unifiedDiff} truncated={file.truncated} />
                                  </div>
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
