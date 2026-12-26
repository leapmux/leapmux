import type { Component } from 'solid-js'
import type { LevelKey, LevelKind } from './levelKeys'
import type { MemoryDraft } from './MemoryEntryForm'
import { Code } from '@connectrpc/connect'
import PenLine from 'lucide-solid/icons/pen-line'
import { createSignal, Show } from 'solid-js'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { refusalCode } from '~/lib/channelError'
import { keyOfLevel, levelOfKey, levelParts } from './levelKeys'
import * as styles from './memory.css'
import { MemoryConflict } from './MemoryConflict'
import { MemoryEntryForm } from './MemoryEntryForm'
import { MemoryText } from './MemoryText'
import { useMemoryView } from './memoryView'
import { noAnswerText } from './useMemoryWriter'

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
    const save = async (expectedChangeId: string, draft: MemoryDraft, changeId: string) => {
      try {
        await store.setInstructions(levelOfKey(props.level), draft.text, expectedChangeId, changeId)
        view.closeForm()
      }
      catch (err) {
        if (refusalCode(err) !== Code.Aborted)
          throw err
        setMine(draft)
      }
    }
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
            noAnswer={() => `${noAnswerText(store, 'the text')}`}
            onSave={(draft, changeId) => save(initial.changeId, draft, changeId)}
            onCancel={view.closeForm}
            onDirty={view.setDirty}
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
            noAnswer={() => noAnswerText(store, 'the text')}
            onKeepTheirs={view.closeForm}
            onSaveMine={(next, changeId) => save(present()?.changeId ?? '', next, changeId)}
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
