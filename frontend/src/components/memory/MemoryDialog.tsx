import type { Component } from 'solid-js'
import type { LevelKey } from './levelKeys'
import type { MemoryDraft } from './MemoryEntryForm'
import type { MemoryTidyRow, RepositoryRolesGroup } from './MemoryLevels'
import type { MemoryTarget } from './memoryShell'
import type { MemoryPage } from './memoryView'
import type { SaveOutcome } from './useMemorySave'
import type { MemoryEntryView, MemoryRoleView, RoleFile } from '~/generated/proto/leapmux/v1/memory_pb'
import type { KnownAutomation } from '~/stores/automations.store'
import type { MemoryStore } from '~/stores/memory.store'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import Search from 'lucide-solid/icons/search'
import { createEffect, createMemo, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { collectSearchStream, streamSearchMemory } from '~/api/workerSearch'
import { newAutomation, openAutomationDialog, refOf } from '~/components/automation/automationShell'
import { isPaused } from '~/components/automation/automationState'
import { Dialog } from '~/components/common/Dialog'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DiscardDialog } from '~/components/common/DiscardDialog'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { ListWithDetails } from '~/components/common/ListWithDetails'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { NoticeBox } from '~/components/common/NoticeBox'
import { Spinner } from '~/components/common/Spinner'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import { AutomationNews } from '~/generated/proto/leapmux/v1/automation_pb'
import { SearchResultMode, SearchSort } from '~/generated/proto/leapmux/v1/search_pb'
import { saveBytesFile } from '~/lib/fileDownload'
import { pluralize } from '~/lib/plural'
import { generateId } from '~/lib/sync/id'
import { matchesWords, searchWords } from '~/lib/wordSearch'
import { automationsStore, nextDueAt } from '~/stores/automations.store'
import { isUnconfirmed } from '~/stores/memory.store'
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
import { memoryLevelCompletionTarget } from './MemoryTextEditor'
import { createMemoryView, MemoryViewContext, useMemoryView } from './memoryView'
import { RoleDialog } from './RoleDialog'
import { isRepositoryRole, repositoryRoleName, repositoryRolesGroupLabel } from './roleMenu'
import { DeleteRoleDialog, RoleView } from './RoleView'
import { linkable, SameRepositoryDialog } from './SameRepositoryDialog'
import { UnconfirmedNotice } from './UnconfirmedNotice'
import { warnNoAnswer } from './useMemoryWriter'

const NEW_ENTRY = 'new'

const WEEKDAYS_SHORT = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'] as const

function formatShortNextTime(at: Date): string {
  const day = WEEKDAYS_SHORT[at.getDay()]!
  const hours = String(at.getHours()).padStart(2, '0')
  const minutes = String(at.getMinutes()).padStart(2, '0')
  return `${day} ${hours}:${minutes}`
}

function nextTidySummary(list: readonly KnownAutomation[], now: Date): { target: KnownAutomation, detail: string } {
  let bestTarget = list[0]!
  let bestDue: Date | undefined
  for (const known of list) {
    if (isPaused(known.automation))
      continue
    for (const event of known.automation.events) {
      const due = nextDueAt(event, now)
      if (due && (!bestDue || due.getTime() < bestDue.getTime())) {
        bestDue = due
        bestTarget = known
      }
    }
  }
  if (bestDue)
    return { target: bestTarget, detail: formatShortNextTime(bestDue) }
  const allPaused = list.every(known => isPaused(known.automation))
  return { target: bestTarget, detail: allPaused ? 'Paused' : '' }
}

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
        onCancel={view.cancelForm}
        onDirty={view.setDirty}
        completionTarget={() => memoryLevelCompletionTarget(props.level, view.store.workerId())}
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
  const [isComposing, setIsComposing] = createSignal(false)
  const [remoteSearch, setRemoteSearch] = createSignal<{ query: string, ranks: ReadonlyMap<string, number> } | undefined>(undefined)
  /** The search goes over every level, after Enter in the search field. */
  const [everywhere, setEverywhere] = createSignal(false)
  const [focusOn, setFocusOn] = createSignal<string>()
  const [roleForm, setRoleForm] = createSignal<{ role: MemoryRoleView | undefined }>()
  const [deletingRole, setDeletingRole] = createSignal<string>()
  const [linking, setLinking] = createSignal<string>()
  const [importing, setImporting] = createSignal<{ repositoryKey: string | undefined }>()
  const [openingTidy, setOpeningTidy] = createSignal(false)
  const [repoRoles, setRepoRoles] = createSignal<readonly MemoryRoleView[]>([])
  const [repoFile, setRepoFile] = createSignal<RoleFile | undefined>()
  let alive = true
  onCleanup(() => {
    alive = false
  })

  const activeFolder = createMemo(() => props.target.folder ?? memoryShell()?.activeFolder?.())
  createEffect(() => {
    const folder = activeFolder()
    // Re-read when the store status changes (e.g. a Worker comes online).
    store.status()
    if (!folder || !folder.workerId || !folder.directory || typeof store.rolesOfFolder !== 'function') {
      setRepoRoles([])
      setRepoFile(undefined)
      return
    }
    const abort = new AbortController()
    onCleanup(() => abort.abort())
    void store.rolesOfFolder(folder.workerId, folder.directory, abort.signal).then(
      (response) => {
        if (abort.signal.aborted)
          return
        setRepoRoles(response.roles.filter(view => isRepositoryRole(view.roleId)))
        setRepoFile(response.file)
      },
      () => {
        if (abort.signal.aborted)
          return
        setRepoRoles([])
        setRepoFile(undefined)
      },
    )
  })

  const repositoryRolesGroup = createMemo<RepositoryRolesGroup | undefined>(() => {
    const file = repoFile()
    if (!file)
      return undefined
    const roles = repoRoles()
    const fault = file.fault || undefined
    if (roles.length === 0 && !fault)
      return undefined
    return {
      label: repositoryRolesGroupLabel(file),
      roles,
      fault,
    }
  })

  const showPage = (next: MemoryPage) => {
    if (next === page() && !everywhere())
      return
    view.guard.leave(() => {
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
  const repositoryRole = () => {
    const now = level()
    if (!now || levelParts(now).kind !== 'role')
      return undefined
    const id = levelParts(now).id
    if (!isRepositoryRole(id))
      return undefined
    return repoRoles().find(({ roleId }) => roleId === id)
  }
  const isViewingRepositoryRole = () => {
    const now = level()
    return now !== undefined && levelParts(now).kind === 'role' && isRepositoryRole(levelParts(now).id)
  }
  const repoDisplayName = () => {
    const file = repoFile()
    if (!file)
      return ''
    return file.repository
      ? names.nameOf(`repository:${file.repository}`)
      : repositoryRolesGroupLabel(file).replace(/^Roles in /, '')
  }
  const isGone = () => {
    const now = level()
    return now !== undefined && store.status().kind === 'loaded' && names.isGone(now)
  }

  const words = createMemo(() => searchWords(query()))
  // Stream WorkerSearchService/SearchMemory for multilingual stemming/SC<->TC/CJK/Korean matching
  // while keeping instant local `matchesWords` fallback while streaming or when the RPC is unavailable.
  createEffect(() => {
    const trimmed = query().trim()
    const workerId = store.workerId()
    const composing = isComposing()
    if (!trimmed || !workerId || composing) {
      if (!trimmed)
        setRemoteSearch(undefined)
      return
    }
    const abort = new AbortController()
    const timer = setTimeout(() => {
      void collectSearchStream(
        streamSearchMemory(workerId, {
          common: {
            rawQuery: trimmed,
            sort: SearchSort.BEST,
            resultMode: SearchResultMode.RANKED,
            limit: 200,
          },
          includeDeleted: true,
          includeRoles: false,
          includeInstructions: false,
        }, abort.signal),
        undefined,
        abort.signal,
      ).then((res) => {
        if (abort.signal.aborted)
          return
        const ranks = new Map<string, number>()
        let idx = 0
        for (const hit of res.hits) {
          if (hit.target.case === 'memory' && hit.target.value.entryId && !ranks.has(hit.target.value.entryId)) {
            ranks.set(hit.target.value.entryId, idx++)
          }
        }
        setRemoteSearch({ query: trimmed, ranks })
      }).catch(() => {
        // Keep instant local fallback when SearchMemory is unavailable or mocked in unit tests.
      })
    }, SEARCH_DEBOUNCE_MS)
    onCleanup(() => {
      clearTimeout(timer)
      abort.abort()
    })
  })

  const activeRemoteRanks = createMemo(() => {
    const trimmed = query().trim()
    const remote = remoteSearch()
    return trimmed && remote && remote.query === trimmed ? remote.ranks : undefined
  })
  // oxlint-disable-next-line solid/reactivity -- It runs once, after a save also. The user can clear the search before that.
  const searchEverywhere = () => view.guard.leave(() => setEverywhere(words().length > 0))
  const localMatches = (entry: MemoryEntryView) => matchesWords(words(), entry.entry?.title, entry.entry?.text)
  const matches = (entry: MemoryEntryView) => {
    const ranks = activeRemoteRanks()
    if (ranks !== undefined)
      return ranks.has(entry.entryId)
    return localMatches(entry)
  }
  const rankMatchedEntries = (items: readonly MemoryEntryView[]): readonly MemoryEntryView[] => {
    const filtered = items.filter(matches)
    const ranks = activeRemoteRanks()
    if (!ranks || ranks.size === 0 || filtered.length <= 1)
      return filtered
    return [...filtered].sort((a, b) => {
      const ra = ranks.get(a.entryId)
      const rb = ranks.get(b.entryId)
      if (ra !== undefined && rb !== undefined)
        return ra - rb
      if (ra !== undefined)
        return -1
      if (rb !== undefined)
        return 1
      return 0
    })
  }
  const entriesOfPage = createMemo(() => {
    const now = level()
    return everywhere()
      ? store.entries()
      : store.entries().filter(entry => keyOfLevel(entry.entry?.level) === now)
  })
  const shown = createMemo(() => rankMatchedEntries(entriesOfPage()))
  const deleted = createMemo(() => rankMatchedEntries(store.deleted()))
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
    if (isViewingRepositoryRole()) {
      const id = levelParts(now).id
      return { name: repositoryRole()?.role?.name || repositoryRoleName(id), about: '' }
    }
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

  const link = async (keys: readonly string[], changeId = generateId()) => {
    try {
      await store.linkRepositories(keys, changeId)
    }
    catch (err) {
      if (isUnconfirmed(err))
        warnNoAnswer(err, 'the link', () => void link(keys, changeId))
      else
        showWarnToast('LeapMux could not link the repositories again.', err)
    }
  }
  const separate = async (key: string, group = [key, ...names.linkedWith(key)], changeId = generateId()) => {
    try {
      await store.unlinkRepository(key, changeId)
      showInfoToast(`Separated ${names.repositoryLabel(key)}.`, { label: 'Undo', run: () => void link(group) })
    }
    catch (err) {
      if (isUnconfirmed(err))
        warnNoAnswer(err, 'the separation', () => void separate(key, group, changeId))
      else
        showWarnToast('LeapMux could not separate the repositories.', err)
    }
  }

  const incorporateBlock = () => (store.settings()?.enabled === false
    ? 'Turn the shared memory on first, because the agent reports its work there.'
    : view.block())
  // oxlint-disable-next-line solid/reactivity -- It runs once, after the user left the form.
  const incorporate = (key: string) => view.guard.leave(() => {
    props.onClose()
    memoryShell()?.incorporate(names.repositoryLabel(key), [key, ...names.linkedWith(key)])
  })

  const tidyAutomations = createMemo(() => automationsStore.all().filter(
    known => known.automation.news !== AutomationNews.DELETED && known.automation.tidiesMemory,
  ))
  const tidyBlock = () => {
    if (store.status().kind === 'loading')
      return undefined
    if (store.settings()?.enabled === false)
      return 'Turn the shared memory on first.'
    return view.block()
  }
  const openTidy = () => {
    const existing = tidyAutomations()
    if (existing.length > 0) {
      const { target } = nextTidySummary(existing, new Date())
      // oxlint-disable-next-line solid/reactivity -- It runs once, after the user left the form.
      view.guard.leave(() => {
        props.onClose()
        const ref = refOf(target)
        const opener = memoryShell()?.openTidyRuns
        if (opener)
          opener(ref)
        else
          openAutomationDialog({ kind: 'runs', automation: ref })
      })
      return
    }
    if (openingTidy())
      return
    setOpeningTidy(true)
    void store.tidyStatus().then(
      ({ workerId, response }) => {
        if (!alive)
          return
        setOpeningTidy(false)
        const spec = response.spec
        if (!spec)
          return
        // oxlint-disable-next-line solid/reactivity -- It runs once, after the user left the form.
        view.guard.leave(() => {
          props.onClose()
          const opener = memoryShell()?.tidyMemory
          if (opener)
            opener(workerId, spec)
          else
            newAutomation({ workerId, spec })
        })
      },
      (err: unknown) => {
        if (!alive)
          return
        setOpeningTidy(false)
        showWarnToast('LeapMux could not prepare the tidying Automation.', err)
      },
    )
  }
  const tidyRow = createMemo<MemoryTidyRow>(() => {
    const existing = tidyAutomations()
    if (existing.length > 0) {
      const { detail } = nextTidySummary(existing, new Date())
      return {
        label: 'Tidying',
        detail: detail || undefined,
        disabled: false,
        onClick: openTidy,
      }
    }
    const loading = store.status().kind === 'loading' || openingTidy()
    const reason = tidyBlock()
    return {
      label: 'Tidy Up Regularly…',
      disabled: loading || Boolean(reason),
      disabledReason: loading ? undefined : reason,
      onClick: openTidy,
    }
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
        headerActions={(
          <button type="button" class="outline small" onClick={() => setImporting({ repositoryKey: undefined })}>
            Import Memories…
          </button>
        )}
        huge
        data-testid="memory-dialog"
        onClose={() => view.guard.leave(props.onClose)}
      >
        <div class={styles.body}>
          <MemorySwitchCard />
          <ListWithDetails
            list={(
              <MemoryLevels
                levels={levels()}
                repositoryRoles={repositoryRolesGroup()}
                known={store.settings() !== undefined}
                deleted={store.deleted().length}
                agentTitle={props.target.agent?.title}
                page={everywhere() ? USER_LEVEL : page()}
                onPage={showPage}
                onNewRole={() => setRoleForm({ role: undefined })}
                tidy={tidyRow()}
                block={view.block()}
                compact={view.compact()}
              />
            )}
          >
            <div class={styles.details}>
              <div class={styles.heading}>
                <div class={isViewingRepositoryRole() ? styles.repoHeadingText : styles.headingText}>
                  <h3 class={styles.headingName}>{heading().name}</h3>
                  <Show
                    when={isViewingRepositoryRole() && repoFile()}
                    fallback={<p class={styles.muted}>{heading().about}</p>}
                  >
                    <p class={styles.muted}>
                      {'From '}
                      <code class={styles.inlineCode}>.leapmux/conf/roles.yaml</code>
                      {repoDisplayName() ? ` in ${repoDisplayName()}` : ''}
                    </p>
                  </Show>
                </div>
                <Show when={isViewingRepositoryRole() && repoFile() && activeFolder()}>
                  <div class={styles.repoHeadingActions}>
                    <button
                      type="button"
                      class="outline"
                      data-testid="memory-open-roles-file"
                      onClick={() => {
                        const file = repoFile()
                        const folder = activeFolder()
                        if (!file || !folder)
                          return
                        props.onClose()
                        memoryShell()?.openFile?.(folder.workerId, file.path, folder.directory)
                      }}
                    >
                      Open File
                    </button>
                  </div>
                </Show>
                <Show when={level() && !isViewingRepositoryRole() ? level() : undefined}>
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
              <Show when={!isViewingRepositoryRole()}>
                <div class={styles.search}>
                  <Icon icon={Search} size="sm" class={styles.searchIcon} />
                  <input
                    type="search"
                    class={styles.searchField}
                    placeholder="Search the memory"
                    aria-label="Search the memory"
                    value={query()}
                    data-testid="memory-search"
                    onCompositionStart={() => setIsComposing(true)}
                    onCompositionEnd={(e) => {
                      setIsComposing(false)
                      setQuery(e.currentTarget.value)
                    }}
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
              </Show>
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
              <Show when={!everywhere() && (words().length === 0 || isViewingRepositoryRole() || view.editing() === INSTRUCTIONS_FORM) && level()}>
                {key => (
                  <Show
                    when={levelParts(key()).kind !== 'role'}
                    fallback={(
                      <Show
                        when={isViewingRepositoryRole()}
                        fallback={<Show when={role()}>{present => <RoleView role={present()} />}</Show>}
                      >
                        <Show when={repositoryRole()}>
                          {present => <RoleView role={present()} workerId={activeFolder()?.workerId} />}
                        </Show>
                      </Show>
                    )}
                  >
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
              <Show when={(level() && !isViewingRepositoryRole()) || everywhere()}>
                <MemoryEntries entries={shown()} showLevel={everywhere()} focusOn={focusOn()} />
                <Show when={entriesOfPage().length === 0 && words().length === 0 && !isUnread() && view.editing() !== NEW_ENTRY}>
                  <div class={styles.empty}>
                    <strong>No entries yet</strong>
                    <span class={styles.muted}>Agents save here what other agents need. You can also add an entry yourself.</span>
                  </div>
                </Show>
              </Show>
              <Show when={words().length > 0 && page() !== 'agent' && !isViewingRepositoryRole() && (page() === 'deleted' && !everywhere() ? deleted() : shown()).length === 0}>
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
        <DiscardDialog guard={view.guard} what="Text" />
      </Dialog>
    </MemoryViewContext.Provider>
  )
}
