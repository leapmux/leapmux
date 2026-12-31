import type { Component } from 'solid-js'
import type { LevelKey, LevelKind } from './levelKeys'
import type { MemoryDraft } from './MemoryEntryForm'
import PenLine from 'lucide-solid/icons/pen-line'
import { createSignal, Show } from 'solid-js'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { keyOfLevel, levelOfKey, levelParts } from './levelKeys'
import * as styles from './memory.css'
import { MemoryConflict } from './MemoryConflict'
import { MemoryEntryForm } from './MemoryEntryForm'
import { MemoryText } from './MemoryText'
import { memoryLevelCompletionTarget } from './MemoryTextEditor'
import { useMemoryView } from './memoryView'
import { savedOrConflict } from './useMemorySave'

/** The form that is open while the user edits the instructions of the present level. */
export const INSTRUCTIONS_FORM = 'instructions'

const READERS: Record<Exclude<LevelKind, 'role'>, string> = {
  user: 'Every agent',
  repository: 'Every agent in the repository',
  workspace: 'Every agent in the workspace',
}

/** What the user tells every agent of a level. A role holds its own instructions. */
export const MemoryInstructions: Component<{ level: LevelKey }> = (props) => {
  const view = useMemoryView()
  const { store } = view
  const present = () => store.instructions().find(({ instructions }) => keyOfLevel(instructions?.level) === props.level)
  const text = () => present()?.instructions?.text ?? ''
  const editing = () => view.editing() === INSTRUCTIONS_FORM

  const Editor: Component = () => {
    // What the user saw at the start of the edit.
    const initial = { text: text(), changeId: present()?.changeId ?? '' }
    const [mine, setMine] = createSignal<MemoryDraft>()
    const save = (expectedChangeId: string, draft: MemoryDraft, changeId: string) =>
      savedOrConflict(store.setInstructions(levelOfKey(props.level), draft.text, expectedChangeId, changeId))
    const completionTarget = () => memoryLevelCompletionTarget(props.level, store.workerId())
    return (
      <Show
        when={mine()}
        fallback={(
          <MemoryEntryForm
            label="Instructions"
            title={undefined}
            text={initial.text}
            maxBytes={MEMORY_LIMITS.instructionsMaxBytes}
            block={view.block()}
            what="the text"
            onSave={(draft, changeId) => save(initial.changeId, draft, changeId)}
            onSaved={view.closeForm}
            onConflict={setMine}
            onCancel={view.cancelForm}
            onDirty={view.setDirty}
            completionTarget={completionTarget}
          />
        )}
      >
        {draft => (
          <MemoryConflict
            text="Another device changed the instructions while you edited them."
            now={present() && { title: '', text: text() }}
            mine={draft()}
            hasTitle={false}
            maxBytes={MEMORY_LIMITS.instructionsMaxBytes}
            block={view.block()}
            what="the text"
            onKeepTheirs={view.closeForm}
            onCancel={view.cancelForm}
            onSaveMine={(next, changeId) => save(present()?.changeId ?? '', next, changeId)}
            onSaved={view.closeForm}
            onConflict={setMine}
            completionTarget={completionTarget}
          />
        )}
      </Show>
    )
  }

  return (
    <Show when={text() || editing()}>
      <section class={styles.card} aria-label="Instructions" data-testid="memory-instructions">
        <div class={styles.cardHead}>
          <span class={styles.cardTitle}>Instructions</span>
          <Show when={!editing()}>
            <div class={styles.cardActions}>
              <IconButton
                icon={PenLine}
                size="md"
                title={view.block() ?? 'Edit'}
                aria-label="Edit Instructions"
                state={view.block()
                  ? IconButtonState.Disabled
                  : IconButtonState.Enabled}
                onClick={() => view.openForm(INSTRUCTIONS_FORM)}
              />
            </div>
          </Show>
        </div>
        <Show when={editing()} fallback={<MemoryText text={text()} formatted />}>
          <Editor />
        </Show>
        <p class={styles.muted}>
          {`Only you can change these. ${READERS[levelParts(props.level).kind as keyof typeof READERS]} reads them at its start.`}
        </p>
      </section>
    </Show>
  )
}
