import type { Component } from 'solid-js'
import type { LevelKey } from './levelKeys'
import type { MemoryDraft } from './MemoryEntryForm'
import type { MemoryTarget } from './memoryShell'
import type { MemoryPage } from './memoryView'
import type { SaveOutcome } from './useMemorySave'
import type { MemoryEntryView, MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore } from '~/stores/memory.store'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import Search from 'lucide-solid/icons/search'
import { createEffect, createMemo, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { Dialog } from '~/components/common/Dialog'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { ListWithDetails } from '~/components/common/ListWithDetails'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { Spinner } from '~/components/common/Spinner'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { saveBytesFile } from '~/lib/fileDownload'
import { pluralize } from '~/lib/plural'
import { generateId } from '~/lib/sync/id'
import { matchesWords, searchWords } from '~/lib/wordSearch'
import { dangerMenuItem } from '~/styles/shared.css'
import { AgentMemory } from './AgentMemory'
import { ImportMemoriesDialog } from './ImportMemoriesDialog'
import { keyOfLevel, levelOfKey, levelParts, USER_LEVEL } from './levelKeys'
import * as styles from './memory.css'
import { MemoryDeleted } from './MemoryDeleted'
import { MemoryEntries } from './MemoryEntries'
import { MemoryEntryForm } from './MemoryEntryForm'
import { INSTRUCTIONS_FORM, MemoryInstructions } from './MemoryInstructions'
import { MemoryLevels } from './MemoryLevels'
import { noticeOf, onlyMachine } from './memoryNotice'
import { memoryShell } from './memoryShell'
import { MemorySwitchCard } from './MemorySwitchCard'
import { createMemoryView, MemoryViewContext, useMemoryView } from './memoryView'
import { NoticeBox } from './NoticeBox'
import { RoleDialog } from './RoleDialog'
import { DeleteRoleDialog, RoleView } from './RoleView'
import { linkable, SameRepositoryDialog } from './SameRepositoryDialog'
import { UnconfirmedNotice } from './UnconfirmedNotice'

const NEW_ENTRY = 'new'

/** The name of an exported file, such as "leapmux-memory-payments-api-2026-12-26.md". */
export function exportFileName(level: string | undefined, now: Date): string {
  const part = (level ?? '').split('/').at(-1)!.replace(/[^\p{L}\p{N}]+/gu, '-').replace(/^-+|-+$/g, '').toLowerCase()
  const day = [now.getFullYear(), now.getMonth() + 1, now.getDate()].map(n => String(n).padStart(2, '0')).join('-')
  return ['leapmux-memory', part, `${day}.md`].filter(Boolean).join('-')
}

/** The form of a new entry, at the top of its level. */
const NewEntry: Component<{ level: LevelKey, onSaved: (entryId: string) => void }> = (props) => {
  const view = useMemoryView()
  // One ID for every attempt, so a repeated one adds nothing twice.
  const entryId = generateId()
  // oxlint-disable-next-line solid/reactivity -- Another level closes the form.
  const level = levelOfKey(props.level)
  const save = async (draft: MemoryDraft, changeId: string): Promise<SaveOutcome> => {
    const { conflict } = await view.store.changeEntries([{ entryId, change: { case: 'add', value: { ...draft, level } } }], changeId)
    if (conflict)
      throw new Error('The memory has another entry with this ID. Copy your text, and add it once more.')
    return 'saved'
  }
  return (
    <div class={styles.card}>
      <MemoryEntryForm
        label="New Entry"
        title=""
        text=""
        maxBytes={MEMORY_LIMITS.entryTextMaxBytes}
        block={view.addBlock()}
        what="the entry"
        onSave={save}
        onSaved={() => {
          props.onSaved(entryId)
          view.closeForm()
        }}
        onCancel={view.closeForm}
        onDirty={view.setDirty}
        data-testid="memory-new-entry"
      />
    </div>
  )
}

export interface MemoryDialogProps {
  store: MemoryStore
  target: MemoryTarget
  onClose: () => void
}

/** The shared memory: its levels at the left, and the entries of one level at the right. */
export const MemoryDialog: Component<MemoryDialogProps> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- One store belongs to one mount of the dialog.
  const view = createMemoryView(props.store)
  const { store, names } = view
  const [page, setPage] = createSignal<MemoryPage>(USER_LEVEL)
  const [query, setQuery] = createSignal('')
  /** The search goes over every level, after Enter in the search field. */
  const [everywhere, setEverywhere] = createSignal(false)
  const [focusOn, setFocusOn] = createSignal<string>()
  const [roleForm, setRoleForm] = createSignal<{ role: MemoryRoleView | undefined }>()
  const [deletingRole, setDeletingRole] = createSignal<string>()
  const [linking, setLinking] = createSignal<string>()
  const [importing, setImporting] = createSignal<{ repositoryKey: string | undefined }>()

  const showPage = (next: MemoryPage) => {
    if (next === page() && !everywhere())
      return
    view.leaveForm(() => {
      setPage(next)
      setEverywhere(false)
      setFocusOn(undefined)
    })
  }

  // ---- What the caller asked for ----

  createEffect(() => {
    const target = props.target
    untrack(() => {
      if (target.agent)
        showPage('agent')
      else if (target.level)
        showPage(target.level)
    })
    // An entry can come with the first load, so this waits for it once.
    let found = target.entryId === undefined
    createEffect(() => {
      if (found)
        return
      const entry = [...store.entries(), ...store.deleted()].find(({ entryId }) => entryId === target.entryId)
      if (!entry)
        return
      found = true
      untrack(() => {
        showPage(entry.deleted
          ? 'deleted'
          : keyOfLevel(entry.entry?.level) ?? USER_LEVEL)
        setQuery('')
        setFocusOn(entry.entryId)
      })
    })
  })

  // ---- The page ----

  const level = () => {
    const now = page()
    return now === 'deleted' || now === 'agent' || everywhere()
      ? undefined
      : now
  }
  const levels = createMemo(() => names.levels(level()))
  const repository = () => {
    const now = level()
    return now && levelParts(now).kind === 'repository'
      ? levelParts(now).id
      : undefined
  }
  const role = () => {
    const now = level()
    return now && levelParts(now).kind === 'role'
      ? store.roles().find(({ roleId }) => roleId === levelParts(now).id)
      : undefined
  }
  const isGone = () => {
    const now = level()
    return now !== undefined && store.status().kind === 'loaded' && names.isGone(now)
  }

  const words = createMemo(() => searchWords(query()))
  // oxlint-disable-next-line solid/reactivity -- It runs once, after a save also. The user can clear the search before that.
  const searchEverywhere = () => view.leaveForm(() => setEverywhere(words().length > 0))
  const matches = (entry: MemoryEntryView) => matchesWords(words(), entry.entry?.title, entry.entry?.text)
  const entriesOfPage = createMemo(() => {
    const now = level()
    return everywhere()
      ? store.entries()
      : store.entries().filter(entry => keyOfLevel(entry.entry?.level) === now)
  })
  const shown = createMemo(() => entriesOfPage().filter(matches))
  const deleted = createMemo(() => store.deleted().filter(matches))
  const isFull = () => level() !== undefined && entriesOfPage().length >= MEMORY_LIMITS.entriesPerLevel
  const addBlock = () => view.addBlock() ?? (isFull()
    ? 'This level is full.'
    : undefined)

  const heading = () => {
    const now = page()
    if (everywhere())
      return { name: 'All Levels', about: `${pluralize(shown().length, 'entry', 'entries')} for “${query().trim()}”` }
    if (now === 'deleted')
      return { name: 'Deleted', about: `LeapMux deletes these entries for good after ${MEMORY_LIMITS.recoverDays} days` }
    if (now === 'agent')
      return { name: props.target.agent?.title ?? 'Agent', about: 'What this agent gets from the shared memory' }
    return { name: names.nameOf(now), about: names.aboutLevel(now) }
  }

  const exportLevel = async (all: boolean) => {
    const now = level()
    try {
      const markdown = await store.export(all || !now
        ? []
        : [levelOfKey(now)])
      const path = await saveBytesFile(new TextEncoder().encode(markdown), exportFileName(all || !now ? undefined : names.nameOf(now), new Date()), 'text/markdown', 'dialog')
      if (path)
        showInfoToast(`Saved to ${path}.`)
    }
    catch (err) {
      showWarnToast('LeapMux could not save the file.', err)
    }
  }

  const link = (keys: readonly string[]) => {
    store.linkRepositories(keys).catch((err: unknown) => showWarnToast('LeapMux could not link the repositories again.', err))
  }
  const separate = async (key: string) => {
    const group = [key, ...names.linkedWith(key)]
    try {
      await store.unlinkRepository(key)
      showInfoToast(`Separated ${names.repositoryLabel(key)}.`, { label: 'Undo', run: () => link(group) })
    }
    catch (err) {
      showWarnToast('LeapMux could not separate the repositories.', err)
    }
  }

  const incorporateBlock = () => (store.settings()?.enabled === false
    ? 'Turn the shared memory on first, because the agent reports its work there.'
    : view.block())
  // oxlint-disable-next-line solid/reactivity -- It runs once, after the user left the form.
  const incorporate = (key: string) => view.leaveForm(() => {
    props.onClose()
    memoryShell()?.incorporate(names.repositoryLabel(key), [key, ...names.linkedWith(key)])
  })

  // ---- The end ----

  // Every change up to the newest one counts as seen, once the user closes the view.
  onCleanup(() => {
    const changes = untrack(() => [...store.entries(), ...store.deleted()]).flatMap(({ changedAt }) => (changedAt ? [timestampDate(changedAt).getTime()] : []))
    if (changes.length > 0)
      void store.markSeen(new Date(changes.reduce((latest, time) => Math.max(latest, time))))
  })

  // A machine that waits for a copy shows only what it has, so an export of it would be no backup.
  const holdsSomething = () => store.entries().length > 0 || store.roles().length > 0 || store.instructions().length > 0
  const only = () => (store.status().kind === 'loaded' && holdsSomething()
    ? onlyMachine(store.machines())
    : undefined)
  /** Nobody read what the page holds, so the view does not say that it is empty. */
  const isUnread = () => {
    const { kind } = store.status()
    return kind === 'loading' || (kind === 'offline' && entriesOfPage().length === 0) || (kind === 'failed' && store.settings() === undefined)
  }

  return (
    <MemoryViewContext.Provider value={view}>
      <Dialog
        title="Memory"
        huge
        data-testid="memory-dialog"
        onClose={() => view.leaveForm(props.onClose)}
      >
        <div class={styles.body}>
          <MemorySwitchCard onImport={() => setImporting({ repositoryKey: undefined })} />
          <ListWithDetails
            list={(
              <MemoryLevels
                levels={levels()}
                known={store.settings() !== undefined}
                deleted={store.deleted().length}
                agentTitle={props.target.agent?.title}
                page={everywhere() ? USER_LEVEL : page()}
                onPage={showPage}
                onNewRole={() => setRoleForm({ role: undefined })}
                block={view.block()}
                compact={view.compact()}
              />
            )}
          >
            <div class={styles.details}>
              <div class={styles.heading}>
                <div class={styles.headingText}>
                  <h3 class={styles.headingName}>{heading().name}</h3>
                  <p class={styles.muted}>{heading().about}</p>
                </div>
                <Show when={level()}>
                  {key => (
                    <div class={styles.headingActions}>
                      <DropdownMenu aria-label="Level Actions" data-testid="memory-level-menu" trigger={moreHorizontalTrigger({ 'title': 'More', 'data-testid': 'memory-level-more' })}>
                        <Show when={!role() && levelParts(key()).kind !== 'role' && !store.instructions().some(({ instructions }) => keyOfLevel(instructions?.level) === key())}>
                          <DisabledReasonMenuItem reason={view.block()} onClick={() => view.openForm(INSTRUCTIONS_FORM)}>Add Instructions</DisabledReasonMenuItem>
                        </Show>
                        <Show when={view.compact() && repository()}>
                          {repo => <DisabledReasonMenuItem reason={incorporateBlock()} onClick={() => incorporate(repo())}>Incorporate into AGENTS.md…</DisabledReasonMenuItem>}
                        </Show>
                        <Show when={view.compact() && role()}>
                          {present => <DisabledReasonMenuItem reason={view.block()} onClick={() => setRoleForm({ role: present() })}>Edit Role…</DisabledReasonMenuItem>}
                        </Show>
                        <Show when={repository()}>
                          {repo => (
                            <>
                              <DisabledReasonMenuItem
                                reason={view.block() ?? (linkable(view, repo()).length === 0
                                  ? 'No other repository holds something.'
                                  : undefined)}
                                onClick={() => setLinking(repo())}
                              >
                                Same Repository As…
                              </DisabledReasonMenuItem>
                              <Show when={names.linkedWith(repo()).length > 0}>
                                <DisabledReasonMenuItem reason={view.block()} onClick={() => void separate(repo())}>Separate Again</DisabledReasonMenuItem>
                              </Show>
                            </>
                          )}
                        </Show>
                        <Show when={repository()}>
                          {repo => <button type="button" role="menuitem" onClick={() => setImporting({ repositoryKey: repo() })}>Import…</button>}
                        </Show>
                        <button type="button" role="menuitem" onClick={() => void exportLevel(false)}>Export…</button>
                        <button type="button" role="menuitem" onClick={() => void exportLevel(true)}>Export All…</button>
                        <Show when={role()}>
                          {present => (
                            <>
                              <hr />
                              <DisabledReasonMenuItem reason={view.block()} class={dangerMenuItem} onClick={() => setDeletingRole(present().roleId)}>Delete Role…</DisabledReasonMenuItem>
                            </>
                          )}
                        </Show>
                      </DropdownMenu>
                      <Show when={!view.compact() && repository()}>
                        {repo => (
                          <Tooltip text={incorporateBlock()}>
                            <button type="button" class="outline" disabled={Boolean(incorporateBlock()) || entriesOfPage().length === 0} onClick={() => incorporate(repo())}>Incorporate into AGENTS.md…</button>
                          </Tooltip>
                        )}
                      </Show>
                      <Show when={!view.compact() && role()}>
                        {present => (
                          <Tooltip text={view.block()}>
                            <button type="button" class="outline" disabled={Boolean(view.block())} onClick={() => setRoleForm({ role: present() })}>Edit Role…</button>
                          </Tooltip>
                        )}
                      </Show>
                      <Tooltip text={addBlock()}>
                        <button type="button" disabled={Boolean(addBlock()) || isGone()} onClick={() => view.openForm(NEW_ENTRY)}>Add Entry</button>
                      </Tooltip>
                    </div>
                  )}
                </Show>
              </div>
              <Show when={noticeOf(store.status(), store.machines())}>
                {notice => (
                  <NoticeBox
                    warning
                    actions={notice().retry && <button type="button" class="outline small" onClick={() => store.retry()}>Retry</button>}
                    data-testid="memory-notice"
                  >
                    {notice().text}
                  </NoticeBox>
                )}
              </Show>
              <UnconfirmedNotice />
              <div class={styles.search}>
                <Icon icon={Search} size="sm" class={styles.searchIcon} />
                <input
                  type="search"
                  class={styles.searchField}
                  placeholder="Search the memory"
                  aria-label="Search the memory"
                  value={query()}
                  data-testid="memory-search"
                  onInput={(e) => {
                    const text = e.currentTarget.value
                    setQuery(text)
                    if (text.trim() === '')
                      setEverywhere(false)
                  }}
                  onKeyDown={(e) => {
                    if (e.isComposing)
                      return
                    if (e.key === 'Enter' && words().length > 0 && page() !== 'deleted' && page() !== 'agent') {
                      e.preventDefault()
                      searchEverywhere()
                    }
                    else if (e.key === 'Escape' && query() !== '') {
                      // Clear the search first. Only an empty one lets the key close the dialog.
                      e.preventDefault()
                      e.stopPropagation()
                      setQuery('')
                      setEverywhere(false)
                    }
                  }}
                />
              </div>
              <Show when={isGone()}>
                <NoticeBox warning>
                  {`This ${levelParts(level()!).kind} does not exist any more. Its entries stand in “Deleted”, or you can move them.`}
                </NoticeBox>
              </Show>
              <Show when={isFull()}>
                <NoticeBox warning>{`This level holds ${MEMORY_LIMITS.entriesPerLevel} entries, the most that it can hold. Delete entries, or move them to another level.`}</NoticeBox>
              </Show>
              <Show when={store.status().kind === 'loading'}>
                <NoticeBox>
                  <Spinner />
                  {' '}
                  Loading the memory…
                </NoticeBox>
              </Show>
              <Show when={view.editing() === NEW_ENTRY && level()}>
                {key => <NewEntry level={key()} onSaved={setFocusOn} />}
              </Show>
              {/* The open form stays during a search, because it holds a text of the user. */}
              <Show when={!everywhere() && (words().length === 0 || view.editing() === INSTRUCTIONS_FORM) && level()}>
                {key => (
                  <Show when={levelParts(key()).kind !== 'role'} fallback={<Show when={role()}>{present => <RoleView role={present()} />}</Show>}>
                    <Show keyed when={key()}>{now => <MemoryInstructions level={now} />}</Show>
                  </Show>
                )}
              </Show>
              <Show when={page() === 'agent' && !everywhere() && props.target.agent}>
                {agent => <AgentMemory agent={agent()} matches={matches} />}
              </Show>
              <Show when={page() === 'deleted' && !everywhere()}>
                <MemoryDeleted entries={deleted()} />
                <Show when={deleted().length === 0 && words().length === 0 && !isUnread()}>
                  <div class={styles.empty}>
                    <strong>Nothing is deleted</strong>
                  </div>
                </Show>
              </Show>
              <Show when={level() || everywhere()}>
                <MemoryEntries entries={shown()} showLevel={everywhere()} focusOn={focusOn()} />
                <Show when={entriesOfPage().length === 0 && words().length === 0 && !isUnread() && view.editing() !== NEW_ENTRY}>
                  <div class={styles.empty}>
                    <strong>No entries yet</strong>
                    <span class={styles.muted}>Agents save here what other agents need. You can also add an entry yourself.</span>
                  </div>
                </Show>
              </Show>
              <Show when={words().length > 0 && page() !== 'agent' && (page() === 'deleted' && !everywhere() ? deleted() : shown()).length === 0}>
                <NoticeBox
                  actions={!everywhere() && page() !== 'deleted' && (
                    <button type="button" class="outline small" onClick={searchEverywhere}>Search All Levels</button>
                  )}
                >
                  {`No entry contains “${query().trim()}”.`}
                </NoticeBox>
              </Show>
              <Show when={only()}>
                {name => (
                  <NoticeBox class={styles.atBottom} actions={<button type="button" class="outline small" onClick={() => void exportLevel(true)}>Export All…</button>} data-testid="memory-only-copy">
                    {`Only ${name()} keeps this memory. Add a second machine, or save a file from time to time. LeapMux can import this file again.`}
                  </NoticeBox>
                )}
              </Show>
            </div>
          </ListWithDetails>
        </div>
        <Show when={roleForm()}>
          {form => (
            <RoleDialog
              role={form().role}
              onSaved={roleId => showPage(`role:${roleId}`)}
              onClose={() => setRoleForm(undefined)}
            />
          )}
        </Show>
        <Show when={deletingRole() !== undefined && store.roles().find(({ roleId }) => roleId === deletingRole())}>
          {present => (
            <DeleteRoleDialog
              role={present()}
              onClose={() => setDeletingRole(undefined)}
            />
          )}
        </Show>
        <Show when={linking()}>
          {key => <SameRepositoryDialog repositoryKey={key()} onClose={() => setLinking(undefined)} />}
        </Show>
        <Show when={importing()}>
          {from => <ImportMemoriesDialog store={store} repositoryKey={from().repositoryKey} onClose={() => setImporting(undefined)} />}
        </Show>
        <Show when={view.leaving()}>
          <ConfirmDialog title="Discard Your Text" confirmLabel="Discard" cancelLabel="Keep Editing" onConfirm={() => view.answerLeaving(true)} onCancel={() => view.answerLeaving(false)}>
            <p>You did not save your text yet.</p>
          </ConfirmDialog>
        </Show>
      </Dialog>
    </MemoryViewContext.Provider>
  )
}
