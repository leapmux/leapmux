import type { Component } from 'solid-js'
import type { MemoryDraft } from './MemoryEntryForm'
import type { SaveOutcome } from './useMemorySave'
import type { MemoryEntry, MemoryEntryView, MemoryFilePassage } from '~/generated/proto/leapmux/v1/memory_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import PenLine from 'lucide-solid/icons/pen-line'
import User from 'lucide-solid/icons/user'
import { createMemo, createSignal, Show } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { AgentProviderIcon } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { age, source, sourcePart } from '~/components/common/sourceLine.css'
import { SubMenu } from '~/components/common/SubMenu'
import { showInfoToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatMentionMarkdown } from '~/lib/mentions/mentionUri'
import { basename } from '~/lib/paths'
import { dangerMenuItem } from '~/styles/shared.css'
import { keyOfLevel, levelOfKey } from './levelKeys'
import * as styles from './memory.css'
import { MemoryConflict } from './MemoryConflict'
import { MemoryEntryForm } from './MemoryEntryForm'
import { entryBranch, writtenText } from './memoryNames'
import { MemoryText } from './MemoryText'
import { memoryLevelCompletionTarget } from './MemoryTextEditor'
import { editChange, isoTime, useMemoryView } from './memoryView'
import { MoveTargets } from './MoveMenu'
import { readersText } from './useMemoryWriter'

/** The entry as text, for the clipboard. */
export function entryAsText({ title, text }: Pick<MemoryEntry, 'title' | 'text'>): string {
  return `${title}\n\n${text}`
}

/** What the view says about the passage of a file that holds the fact of an entry. */
export function passageText({ path, branch, defaultBranch, fileChanged }: MemoryFilePassage): string {
  const file = basename(path) || path
  if (fileChanged)
    return `${file} changed on ${defaultBranch || 'the default branch'} without this passage`
  return !defaultBranch || branch === defaultBranch
    ? `In ${file} on ${branch}`
    : `In ${file} on ${branch}, not on ${defaultBranch} yet`
}

/** Edit an entry, and solve a conflict. The text of the user stays when the entry changes or goes away meanwhile. */
const EntryEditor: Component<{ entry: MemoryEntryView, onDone: () => void }> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- What the user saw at the start of the edit.
  const seen = props.entry
  const [mine, setMine] = createSignal<MemoryDraft>()
  const view = useMemoryView()
  const { store, names } = view
  /** The entry as it is now, also a deleted one. */
  const present = createMemo<MemoryEntryView>(last =>
    [...store.entries(), ...store.deleted()].find(({ entryId }) => entryId === seen.entryId) ?? last, seen)

  let readers: Promise<number> = Promise.resolve(0)
  const save = async (against: MemoryEntryView, draft: MemoryDraft, changeId: string): Promise<SaveOutcome> => {
    const edit = editChange(seen.entryId, against.changeId, draft.title, draft.text)
    // At the same time, so a machine that answers late delays the toast only once.
    readers = store.runningReaders(new Set([seen.entryId]))
    const { conflict } = await store.changeEntries(against.deleted
      ? [{ entryId: seen.entryId, change: { case: 'restoreChangeId', value: '' } }, edit]
      : [edit], changeId)
    return conflict
      ? 'conflict'
      : 'saved'
  }
  const finish = async () => {
    props.onDone()
    const text = readersText(await readers)
    if (text)
      showInfoToast(`Saved. ${text}`)
  }

  const whatHappened = () => {
    const { changedBy, deleted } = present()
    const who = changedBy?.actor.case === 'agent'
      ? names.actorName(changedBy)
      : 'Another device'
    return `${who} ${deleted ? 'deleted' : 'changed'} this entry while you edited it.`
  }

  const completionTarget = () => memoryLevelCompletionTarget(
    keyOfLevel(present().entry?.level ?? seen.entry?.level),
    store.workerId(),
  )

  return (
    <Show
      when={mine()}
      fallback={(
        <MemoryEntryForm
          label={`Edit “${seen.entry?.title}”`}
          title={seen.entry?.title ?? ''}
          text={seen.entry?.text ?? ''}
          maxBytes={MEMORY_LIMITS.entryTextMaxBytes}
          block={view.block()}
          what="the entry"
          onSave={(draft, changeId) => save(seen, draft, changeId)}
          onSaved={() => void finish()}
          onConflict={setMine}
          onCancel={view.cancelForm}
          onDirty={view.setDirty}
          completionTarget={completionTarget}
        />
      )}
    >
      {draft => (
        <MemoryConflict
          text={whatHappened()}
          now={present().deleted
            ? undefined
            : { title: present().entry?.title ?? '', text: present().entry?.text ?? '' }}
          mine={draft()}
          hasTitle
          maxBytes={MEMORY_LIMITS.entryTextMaxBytes}
          block={view.block()}
          what="the entry"
          onKeepTheirs={props.onDone}
          onCancel={view.cancelForm}
          onSaveMine={(next, changeId) => save(present(), next, changeId)}
          onSaved={() => void finish()}
          onConflict={setMine}
          completionTarget={completionTarget}
        />
      )}
    </Show>
  )
}

/** Who wrote an entry, on which branch when that is not merged, and when. */
export const EntrySource: Component<{ entry: MemoryEntryView }> = (props) => {
  const { names } = useMemoryView()
  const provider = () => {
    const actor = props.entry.changedBy?.actor
    if (actor?.case === 'agent')
      return actor.value.provider
    return props.entry.revision <= 1n
      ? props.entry.entry?.importedFrom?.program
      : undefined
  }
  const tab = () => {
    const actor = props.entry.changedBy?.actor
    return actor?.case === 'agent' && actor.value.title
      ? `In the tab “${actor.value.title}”`
      : undefined
  }
  return (
    <span class={sourcePart}>
      <Show when={provider()} keyed fallback={<Icon icon={User} size="xs" />}>
        {id => <AgentProviderIcon provider={id} size={12} />}
      </Show>
      <Tooltip text={tab()}>
        <span>{names.sourceOf(props.entry)}</span>
      </Tooltip>
    </span>
  )
}

export interface MemoryEntryRowProps {
  entry: MemoryEntryView
  /** Says on which level the entry stands, in a list of several levels. */
  showLevel?: boolean
  /** Another mark, such as what one agent knows of the entry. */
  mark?: { text: string, warning: boolean } | undefined
  selected?: boolean
  /** Without it, the row has no checkbox. */
  onSelect?: ((checked: boolean, range: boolean) => void) | undefined
  onDelete: () => void
  onHistory: () => void
}

/** The content of one entry in a list: the entry itself, or its form. */
export const MemoryEntryRow: Component<MemoryEntryRowProps> = (props) => {
  const [menuOpen, setMenuOpen] = createSignal(false)
  const view = useMemoryView()
  const { store, names, writer } = view
  const entry = () => props.entry.entry!
  const editing = () => view.editing() === props.entry.entryId
  const level = () => keyOfLevel(entry().level)

  const isNew = () => {
    const seen = store.seenUntil()
    const { changedAt, changedBy } = props.entry
    return changedBy?.actor.case === 'agent' && changedAt !== undefined && (seen === undefined || timestampDate(changedAt) > seen)
  }
  const passage = () => entry().passage && passageText(entry().passage!)
  const passageMark = () => (
    <Show when={passage()}>
      {text => <span class={`badge compact ${styles.mark}`} data-variant="warning">{text()}</span>}
    </Show>
  )

  const copy = async () => {
    if (await copyTextToClipboard(entryAsText(entry())))
      showInfoToast('Copied the entry.')
  }

  return (
    <Show when={!editing()} fallback={<EntryEditor entry={props.entry} onDone={view.closeForm} />}>
      <div class={styles.cardHead}>
        <Show when={props.onSelect && !props.entry.waiting}>
          <input
            type="checkbox"
            class={styles.select}
            aria-label={`Select “${entry().title}”`}
            checked={props.selected ?? false}
            onClick={e => props.onSelect!(e.currentTarget.checked, e.shiftKey)}
          />
        </Show>
        <ClippedText text={entry().title} class={styles.cardTitle} focusWhenClipped />
        <Show when={props.entry.waiting}><span class="badge compact" data-variant="warning">Not sent yet</span></Show>
        <Show when={isNew()}><span class="badge compact" data-variant="success">New</span></Show>
        <Show when={entry().confirmed && !props.entry.waiting}><span class="badge compact" data-variant="secondary">Confirmed</span></Show>
        <Show when={props.mark}>
          {mark => (
            <span class="badge compact" data-variant={mark().warning ? 'warning' : 'secondary'}>{mark().text}</span>
          )}
        </Show>
        <Show when={!view.compact()}>{passageMark()}</Show>
        <div class={styles.cardActions}>
          <Show when={isNew()}>
            <Tooltip text={view.block()}>
              <button type="button" class="outline small" disabled={writer.busy() || Boolean(view.block())} onClick={() => void writer.undoLatest(props.entry, {})}>Undo</button>
            </Tooltip>
          </Show>
          <Show when={!props.entry.waiting}>
            <IconButton
              icon={PenLine}
              size="md"
              title={view.block() ?? 'Edit'}
              aria-label={`Edit “${entry().title}”`}
              state={view.block()
                ? IconButtonState.Disabled
                : IconButtonState.Enabled}
              onClick={() => view.openForm(props.entry.entryId)}
            />
          </Show>
          <DropdownMenu
            aria-label={`Actions for “${entry().title}”`}
            data-testid="memory-entry-menu"
            onToggle={setMenuOpen}
            trigger={moreHorizontalTrigger({ 'title': 'More', 'data-testid': 'memory-entry-more' })}
          >
            <Show when={menuOpen()}>
              <Show when={!props.entry.waiting}>
                <DisabledReasonMenuItem reason={view.block()} onClick={() => view.openForm(props.entry.entryId)}>Edit</DisabledReasonMenuItem>
                <Show
                  when={!view.block()}
                  fallback={<DisabledReasonMenuItem reason={view.block()} onClick={() => {}}>Move To</DisabledReasonMenuItem>}
                >
                  <SubMenu label="Move To" as="div">
                    <MoveTargets
                      except={level()}
                      title="Move To"
                      onMove={to => void writer.write([{ entryId: props.entry.entryId, expectedChangeId: props.entry.changeId, change: { case: 'moveTo', value: levelOfKey(to) } }], { done: `Moved to ${names.nameOf(to)}.` })}
                    />
                  </SubMenu>
                </Show>
                <button type="button" role="menuitem" onClick={() => props.onHistory()}>History…</button>
              </Show>
              <MentionInChatMenuItem
                text={() => formatMentionMarkdown('memory', props.entry.entryId, entry().title || props.entry.entryId)}
                testId="memory-entry-mention-button"
              />
              <button type="button" role="menuitem" onClick={() => void copy()}>Copy</button>
              <Show when={!props.entry.waiting}>
                <DisabledReasonMenuItem reason={view.block()} class={dangerMenuItem} onClick={() => props.onDelete()}>Delete</DisabledReasonMenuItem>
              </Show>
            </Show>
          </DropdownMenu>
        </div>
      </div>
      <Show when={view.compact()}>{passageMark()}</Show>
      <MemoryText text={entry().text} />
      <div class={source}>
        <Show when={props.showLevel && level()}>
          {key => (
            <>
              <span>{names.nameOf(key())}</span>
              <span aria-hidden="true">·</span>
            </>
          )}
        </Show>
        {/* Each dot belongs to the part before it, so no line starts with a dot. */}
        <span class={sourcePart}>
          <EntrySource entry={props.entry} />
          <span aria-hidden="true">·</span>
        </span>
        <Show when={entryBranch(props.entry)?.mark}>
          {mark => (
            <span class={sourcePart}>
              <Tooltip text={writtenText(props.entry)}>
                <span class={styles.branch}>{mark()}</span>
              </Tooltip>
              <span aria-hidden="true">·</span>
            </span>
          )}
        </Show>
        <Show when={props.entry.changedAt && isoTime(entry().statedAt ?? props.entry.changedAt)} fallback={<span>now</span>}>
          {time => <RelativeTime class={age} timestamp={time()} tooltip={writtenText(props.entry)} />}
        </Show>
      </div>
    </Show>
  )
}
