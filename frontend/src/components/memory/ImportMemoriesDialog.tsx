import type { Component } from 'solid-js'
import type { ImportChoice, ImportGroup, ImportLevel } from './importRows'
import type { LevelKey } from './levelKeys'
import type { MemoryView } from './memoryView'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { ImportableMemory, MemoryProgram } from '~/generated/proto/leapmux/v1/memory_pb'
import type { ImportOrigin, MemoryStore } from '~/stores/memory.store'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { batch, createEffect, createMemo, createSignal, For, Index, on, onCleanup, Show } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { formatNumber } from '~/components/chat/rendererUtils'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { NoticeBox } from '~/components/common/NoticeBox'
import { SelectMenu } from '~/components/common/SelectMenu'
import { age, source } from '~/components/common/sourceLine.css'
import { Spinner } from '~/components/common/Spinner'
import { readOnlyText, textLabel } from '~/components/common/textParts.css'
import { showInfoToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { TriStateCheckbox } from '~/components/common/TriStateCheckbox'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { choicesOf, labelOf, permissionOptions } from '~/components/shell/agentChoices'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { MemoryImportState } from '~/generated/proto/leapmux/v1/memory_pb'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import { formatErrorMessage } from '~/lib/errors'
import { formatBytes } from '~/lib/formatBytes'
import { pluralize } from '~/lib/plural'
import { utf8ByteLength } from '~/lib/validate'
import { tildifyForWorker } from '~/lib/workerPaths'
import { isUnconfirmed } from '~/stores/memory.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import * as styles from './importMemories.css'
import {
  addedEntries,
  choosesLevel,
  entriesOf,
  groupsOf,
  importLevelOf,
  isUsable,
  longestParagraph,
  selectionOf,
  startChoices,
  stateText,
} from './importRows'
import { levelKey, USER_LEVEL } from './levelKeys'
import * as memoryStyles from './memory.css'
import { createMemoryNames, LEVEL_GROUPS, machineName } from './memoryNames'
import { MemoryPanel } from './MemoryPanel'
import { resolveMemoryCompletionTarget } from './MemoryTextEditor'

const FILE = 'file'
const { BOTH_CHANGED, SAVED, TOO_LONG, UNREADABLE } = MemoryImportState

/** The file that the user chose. */
interface ExportedFile {
  name: string
  content: Uint8Array
}

export interface ImportMemoriesDialogProps {
  store: MemoryStore
  /** The repository whose menu opened the dialog. Its notes come first. */
  repositoryKey?: string | undefined
  inline?: MemoryView | undefined
  onClose: () => void
}

const ImportItemTextField: Component<{
  ariaLabel: string
  value: () => string
  readOnly: () => boolean
  workerId: () => string | undefined
  onInput: (next: string) => void
}> = (fieldProps) => {
  const [el, setEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
  const completion = useTextareaCompletion({
    element: el,
    value: () => fieldProps.value(),
    setValue: next => fieldProps.onInput(next),
    config: () => (fieldProps.readOnly()
      ? undefined
      : {
          triggers: ['mention', 'emoji', 'character'],
          getTarget: () => resolveMemoryCompletionTarget({ workerId: fieldProps.workerId() }, undefined),
          prioritizeDurableMentions: true,
          placement: 'below',
        }),
  })
  return (
    <>
      <textarea
        ref={setEl}
        class={memoryStyles.textField}
        aria-label={fieldProps.ariaLabel}
        value={fieldProps.value()}
        readOnly={fieldProps.readOnly()}
        onInput={e => fieldProps.onInput(e.currentTarget.value)}
      />
      <completion.Popover />
    </>
  )
}

/** Copy the notes that an agent program keeps itself, or read an exported file back. */
export const ImportMemoriesDialog: Component<ImportMemoriesDialogProps> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- One store belongs to one mount.
  const store = props.store
  const names = createMemoryNames(store)
  let fileInput!: HTMLInputElement
  let closed = false
  onCleanup(() => {
    closed = true
  })

  // ---- The source ----

  const online = createMemo(() => store.workers().filter(worker => worker.online).map(worker => worker.id))
  const [chosenMachine, setChosenMachine] = createSignal<string>()
  const machine = createMemo(() => chosenMachine() ?? (online().includes(store.workerId())
    ? store.workerId()
    : online()[0] ?? store.workers()[0]?.id ?? ''))
  // A memo, because the list of the machines arrives again without a difference, and an effect below reads the notes anew.
  const isOnline = createMemo(() => online().includes(machine()))
  const [programs, setPrograms] = createSignal<readonly MemoryProgram[]>()
  const [chosenProgram, setChosenProgram] = createSignal<number>()
  const program = () => programs()?.find(({ program }) => program === chosenProgram()) ?? programs()?.find(({ problem }) => problem === '') ?? programs()?.[0]
  const [file, setFile] = createSignal<ExportedFile>()
  const fromFile = () => file() !== undefined
  const sourceName = () => {
    const now = program()
    return fromFile() || !now
      ? 'The file'
      : agentProviderLabel(now.program)
  }
  /** What the list shows, as one value for the effect that reads it. Undefined while nothing can be read. */
  const origin = createMemo((): { origin: ImportOrigin, workerId: string | undefined } | undefined => {
    const exported = file()
    if (exported)
      return { origin: { case: 'exportFile', value: exported.content }, workerId: undefined }
    const now = program()
    return now && now.problem === '' && isOnline()
      ? { origin: { case: 'program', value: now.program }, workerId: machine() }
      : undefined
  }, undefined, { equals: (a, b) => a?.workerId === b?.workerId && a?.origin.case === b?.origin.case && a?.origin.value === b?.origin.value })

  const [failure, setFailure] = createSignal<string>()
  const [attempt, setAttempt] = createSignal(0)

  // ---- The list ----

  const [items, setItems] = createSignal<readonly ImportableMemory[]>()
  const initial = createMemo(() => startChoices(items() ?? [], fromFile()))
  const [choices, setChoices] = createSignal<ReadonlyMap<string, ImportChoice>>(new Map())
  const [openRow, setOpenRow] = createSignal<string>()
  const [notice, setNotice] = createSignal<string>()
  /** An import that stopped: how many of its entries are saved. */
  const [stopped, setStopped] = createSignal<{ text: string, canGoOn: boolean }>()

  createEffect(on([machine, isOnline, attempt], ([workerId, isOnline]) => {
    setPrograms(undefined)
    setFailure(undefined)
    if (!workerId || !isOnline)
      return
    let current = true
    onCleanup(() => {
      current = false
    })
    store.importPrograms(workerId).then(
      next => current && setPrograms(next),
      (err: unknown) => current && setFailure(formatErrorMessage(err)),
    )
  }))

  // A memo, because every read of the store gives a new status, and this effect drops what the user selected.
  const fileWaits = createMemo(() => fromFile() && store.status().kind === 'offline')
  createEffect(on([origin, attempt, fileWaits], ([now, , noReader]) => {
    batch(() => {
      setItems(undefined)
      setChoices(new Map())
      setOpenRow(undefined)
      setNotice(undefined)
      setStopped(undefined)
      setFailure(undefined)
    })
    if (!now || noReader)
      return
    let current = true
    onCleanup(() => {
      current = false
    })
    store.importable(now.origin, now.workerId).then(
      next => current && batch(() => {
        setItems(next)
        setChoices(initial())
      }),
      (err: unknown) => current && setFailure(formatErrorMessage(err)),
    )
  }))

  const choiceOf = (item: ImportableMemory): ImportChoice => choices().get(item.itemId) ?? { selected: false, level: undefined, text: undefined, compared: false }
  const choose = (changed: readonly ImportableMemory[], patch: Partial<ImportChoice>) => {
    const next = new Map(choices())
    for (const item of changed)
      next.set(item.itemId, { ...choiceOf(item), ...patch })
    batch(() => {
      setChoices(next)
      setNotice(undefined)
    })
  }

  createEffect(() => {
    props.inline?.setDirty((items() ?? []).some((item) => {
      const choice = choiceOf(item)
      const start = initial().get(item.itemId)
      return choice.selected !== start?.selected || choice.level !== start?.level
        || (choice.text !== undefined && choice.text !== item.text)
    }))
  })
  const changeSource = (change: () => void) => {
    if (props.inline)
      props.inline.replaceDraft(change)
    else
      change()
  }
  const cancel = () => props.inline ? props.inline.cancelForm() : props.onClose()

  const usable = (item: ImportableMemory) => isUsable(item, choiceOf(item))
  const selected = createMemo(() => (items() ?? []).filter(item => choiceOf(item).selected && usable(item)))
  const groups = createMemo(() => {
    const info = workerInfoStore.workerInfo(machine())
    return groupsOf(items() ?? [], { fromFile: fromFile(), names, folderName: folder => tildifyForWorker(folder, info), first: props.repositoryKey })
  })

  // ---- What stops the import ----

  /** The levels that would hold more entries than they can. */
  const crowded = createMemo(() => {
    const added = new Map<string, number>()
    for (const item of selected()) {
      const level = choiceOf(item).level
      if (level !== undefined)
        added.set(level, (added.get(level) ?? 0) + addedEntries(item))
    }
    const present = new Map(names.levels(undefined).map(({ key, count }) => [key as string, count ?? 0]))
    return [...added].flatMap(([level, count]) => {
      const room = MEMORY_LIMITS.entriesPerLevel - (present.get(level) ?? 0)
      return count > room
        ? [`${level.startsWith('path:') ? 'This repository' : names.nameOf(level as LevelKey)} has room for ${room} more ${room === 1 ? 'entry' : 'entries'}, and you selected ${count}. Select fewer, or choose another level.`]
        : []
    })
  })
  const count = createMemo(() => {
    const inFile = fromFile()
    return selected().reduce((sum, item) => sum + (inFile ? 1 : entriesOf(item)), 0)
  })
  const lacksLevel = (item: ImportableMemory) => choosesLevel(item, fromFile()) && choiceOf(item).level === undefined
  const block = () => {
    if (selected().length === 0)
      return 'Select what LeapMux imports.'
    if (selected().some(lacksLevel))
      return 'Choose a level for each selected item.'
    return crowded()[0]
  }

  /** The whole import would be longer than what an agent reads at its start. */
  const tooMuch = () => {
    const now = program()
    if (fromFile() || !now)
      return undefined
    const bytes = (items() ?? []).reduce((sum, item) => sum + utf8ByteLength(item.text), 0)
    return bytes > MEMORY_LIMITS.startTextMaxBytes
      ? `${sourceName()} has ${pluralize(items()!.length, 'note')} with ${formatBytes(bytes)}. An agent reads at most ${formatBytes(MEMORY_LIMITS.startTextMaxBytes)} at its start. Select only what every agent needs.`
      : undefined
  }

  // ---- The import ----

  const [busy, setBusy] = createSignal(false)

  /** Read the list again after an import that stopped, and say what is saved. The rest stays selected. */
  const continueAfter = async (wanted: readonly ImportableMemory[], now: { origin: ImportOrigin, workerId: string | undefined }, err: unknown) => {
    const reason = isUnconfirmed(err)
      ? `${machineName(err.workerId)} did not answer.`
      : formatErrorMessage(err)
    const total = wanted.reduce((sum, item) => sum + entriesOf(item), 0)
    try {
      const next = await store.importable(now.origin, now.workerId)
      const states = new Map(next.map(item => [item.itemId, item.state]))
      const saved = wanted.filter(item => states.get(item.itemId) === SAVED)
      batch(() => {
        setItems(next)
        // An entry that a refusal stopped is the business of the user, and not of a second try.
        setStopped({
          text: `${saved.reduce((sum, item) => sum + entriesOf(item), 0)} of ${total} ${fromFile() ? 'items' : 'entries'} are saved. ${reason}`,
          canGoOn: isUnconfirmed(err),
        })
      })
    }
    catch {
      setStopped({ text: `${reason} LeapMux does not know how many entries are saved.`, canGoOn: true })
    }
  }

  const run = async () => {
    const now = origin()
    const wanted = selected()
    if (!now || busy() || block() !== undefined)
      return
    props.inline?.guard.setSaving(true)
    batch(() => {
      setBusy(true)
      setStopped(undefined)
      setNotice(undefined)
    })
    try {
      const { entries, others, changed } = await store.importItems(now.origin, wanted.map(item => selectionOf(item, choiceOf(item))), now.workerId)
      const saved = [
        (entries.length > 0 || others === 0) && pluralize(entries.length, 'entry', 'entries'),
        others > 0 && pluralize(others, 'other item'),
      ].filter(Boolean).join(' and ')
      if (changed.length === 0) {
        showInfoToast(`Imported ${saved}.`)
        props.onClose()
        return
      }
      const next = await store.importable(now.origin, now.workerId)
      batch(() => {
        setItems(next)
        choose(wanted, { selected: false })
        choose(changed, { text: undefined })
        const titles = new Intl.ListFormat('en').format(changed.map(({ title }) => `“${title}”`))
        const it = changed.length === 1
          ? 'it'
          : 'them'
        setNotice(`${sourceName()} changed ${titles} meanwhile, so LeapMux did not save ${it}. The list shows the new text.`)
      })
    }
    catch (err) {
      await continueAfter(wanted, now, err)
    }
    finally {
      setBusy(false)
      props.inline?.guard.setSaving(false)
    }
  }

  const readFile = async (chosen: File | undefined) => {
    if (!chosen)
      return
    if (chosen.size > MEMORY_LIMITS.importFileMaxBytes) {
      setNotice(`${chosen.name} is longer than ${formatBytes(MEMORY_LIMITS.importFileMaxBytes)}, so LeapMux does not read it.`)
      return
    }
    try {
      const content = new Uint8Array(await chosen.arrayBuffer())
      if (!closed)
        changeSource(() => setFile({ name: chosen.name, content }))
    }
    catch (err) {
      setNotice(`LeapMux could not open ${chosen.name}. ${formatErrorMessage(err)}`)
    }
  }

  // ---- The menus ----

  const programOptions = createMemo((): SelectMenuOption[] => [
    ...(programs() ?? []).map(({ program, notes }): SelectMenuOption => ({
      value: String(program),
      label: agentProviderLabel(program),
      leading: () => <AgentProviderIcon provider={program} size={14} />,
      detail: { text: () => formatNumber(notes) },
      group: 'Programs',
    })),
    { value: FILE, label: 'Exported File…', group: 'Backup', pinned: true },
  ])
  const machineOptions = createMemo((): SelectMenuOption[] => store.workers()
    .map(({ id, online }) => ({
      value: id,
      label: machineName(id),
      leading: () => <WorkerIcon workerId={id} size="xs" />,
      disabled: !online,
      ...!online && { detail: { text: () => 'Offline' } },
    }))
    .sort((a, b) => Number(a.disabled) - Number(b.disabled) || a.label.localeCompare(b.label)))

  /** The levels for a note. The repository of the note itself stands first. */
  const levelOptions = (own: ImportLevel | undefined): SelectMenuOption[] => [
    { value: USER_LEVEL, label: 'You' },
    ...(own !== undefined && own !== USER_LEVEL
      ? [{ value: own, label: 'Repository' }]
      : []),
    ...names.targets(undefined).filter(({ key }) => key !== own && key !== USER_LEVEL).map(({ key, kind, name }) => ({ value: key, label: name, ...LEVEL_GROUPS[kind] !== undefined && { group: LEVEL_GROUPS[kind] } })),
  ]
  const ownLevel = (item: ImportableMemory): ImportLevel | undefined => {
    if (item.repositoryKey)
      return levelKey('repository', item.repositoryKey)
    const suggested = importLevelOf(item.suggestedLevel)
    return suggested?.startsWith('path:')
      ? suggested
      : undefined
  }

  const LevelMenu: Component<{ items: readonly ImportableMemory[], label: string }> = (menu) => {
    const value = () => {
      const levels = new Set(menu.items.map(item => choiceOf(item).level))
      return levels.size === 1
        ? [...levels][0] ?? ''
        : ''
    }
    const isMixed = () => new Set(menu.items.map(item => choiceOf(item).level)).size > 1
    return (
      <SelectMenu
        options={levelOptions(ownLevel(menu.items[0]!))}
        value={value()}
        ariaLabel={menu.label}
        placeholder={isMixed()
          ? 'Several levels'
          : 'Choose a level'}
        emptyLabel="Choose a level"
        disabled={busy()}
        data-testid="memory-import-level"
        onChange={level => choose(menu.items, { level: level as ImportLevel })}
      />
    )
  }

  // ---- The rows ----

  const roleText = (item: ImportableMemory) => {
    if (item.other.case !== 'role')
      return ''
    const role = item.other.value
    const choices = choicesOf(role.agents[0])
    return [
      role.instructions && 'instructions',
      role.agents.length > 1
        ? `${role.agents.length} agents`
        : choices.provider && agentProviderLabel(choices.provider),
      role.agents.length <= 1 && choices.permissions && labelOf(permissionOptions(undefined, choices), choices.permissions),
    ].filter(Boolean).join(', ')
  }
  const itemTitle = (item: ImportableMemory) => (item.other.case === 'repositoryGroup'
    ? new Intl.ListFormat('en').format(item.other.value.repositoryKeys)
    : item.title)

  const Row: Component<{ item: ImportableMemory }> = (row) => {
    const item = () => row.item
    const choice = () => choiceOf(item())
    const isOpen = () => openRow() === item().itemId
    const canOpen = () => item().text !== '' && item().state !== UNREADABLE
    const state = () => stateText(item(), fromFile())
    const text = () => choice().text ?? item().text
    const details = () => [
      item().text && `${formatNumber(utf8ByteLength(text()))} bytes`,
      !fromFile() && item().parts > 1 && `split into ${item().parts}`,
      roleText(item()),
    ].filter(Boolean).join(' · ')
    return (
      <li class={styles.row} classList={{ [styles.unusable]: !usable(item()) && item().state !== TOO_LONG }} data-memory-import={item().itemId}>
        <div class={styles.selection}>
          <span class={styles.firstLine}>
            <input
              type="checkbox"
              aria-label={`Import “${itemTitle(item())}”`}
              checked={choice().selected && usable(item())}
              disabled={!usable(item()) || busy()}
              onChange={e => choose([item()], { selected: e.currentTarget.checked })}
            />
          </span>
          <div class={styles.main}>
            <Show when={canOpen()} fallback={<span class={styles.plainTitle}>{itemTitle(item())}</span>}>
              <button type="button" class={styles.title} aria-expanded={isOpen()} onClick={() => setOpenRow(isOpen() ? undefined : item().itemId)}>{itemTitle(item())}</button>
            </Show>
            <div class={source}>
              <Show
                when={item().state !== UNREADABLE}
                fallback={fromFile()
                  ? 'LeapMux cannot read this item.'
                  : 'LeapMux cannot read this note.'}
              >
                <Show when={item().modifiedAt}>
                  {time => <RelativeTime class={age} timestamp={timestampDate(time()).toISOString()} suffix=" ago" />}
                </Show>
                <Show when={item().modifiedAt && details() !== ''}><span>·</span></Show>
                <span>{details()}</span>
              </Show>
            </div>
          </div>
        </div>
        <span>
          <Show when={state()}>
            {now => <span class="badge compact" data-variant={now().kind}>{now().text}</span>}
          </Show>
        </span>
        <Show when={choosesLevel(item(), fromFile())} fallback={<span class={styles.level} />}>
          <div class={styles.level}><LevelMenu items={[item()]} label={`Level of “${itemTitle(item())}”`} /></div>
        </Show>
        <Show when={item().state === TOO_LONG && !usable(item())}>
          <div class={styles.details}>
            <NoticeBox warning actions={!isOpen() && <button type="button" class="outline small" onClick={() => setOpenRow(item().itemId)}>Edit</button>}>
              {`“${itemTitle(item())}” has a paragraph of ${formatNumber(longestParagraph(text()))} bytes, and an entry holds ${formatNumber(MEMORY_LIMITS.entryTextMaxBytes)}. Edit it, or leave it out.`}
            </NoticeBox>
          </div>
        </Show>
        <Show when={item().state === BOTH_CHANGED && !choice().compared}>
          <div class={styles.details}>
            <div class={memoryStyles.sideBySide}>
              <div>
                <div class={textLabel}>In LeapMux</div>
                <div class={readOnlyText}>{item().savedText}</div>
              </div>
              <div>
                <div class={textLabel}>
                  {fromFile()
                    ? 'In the file'
                    : `In ${sourceName()}`}
                </div>
                <div class={readOnlyText}>{item().text}</div>
              </div>
            </div>
            <div class={actionsFooter}>
              <button type="button" class="outline small" disabled={busy()} onClick={() => choose([item()], { selected: false, compared: true })}>Keep Mine</button>
              <button type="button" class="small" disabled={busy()} onClick={() => choose([item()], { selected: true, compared: true })}>Use Theirs</button>
            </div>
          </div>
        </Show>
        <Show when={isOpen()}>
          <div class={styles.details}>
            <ImportItemTextField
              ariaLabel={`Text of “${itemTitle(item())}”`}
              value={text}
              readOnly={() => busy() || item().other.case !== undefined || (!usable(item()) && item().state !== TOO_LONG)}
              workerId={() => machine() || undefined}
              onInput={next => choose([item()], { text: next })}
            />
          </div>
        </Show>
      </li>
    )
  }

  const Group: Component<{ group: ImportGroup }> = (list) => {
    const selectable = () => list.group.items.filter(usable)
    const chosen = () => selectable().filter(item => choiceOf(item).selected).length
    const withLevel = () => list.group.items.filter(item => choosesLevel(item, fromFile()))
    return (
      <section aria-label={list.group.name}>
        <div class={`${styles.row} ${styles.groupRow}`}>
          <div class={styles.selection}>
            <span class={styles.firstLine}>
              <TriStateCheckbox
                aria-label={`Import everything of ${list.group.name}`}
                state={chosen() === 0
                  ? 'none'
                  : chosen() === selectable().length ? 'all' : 'some'}
                disabled={selectable().length === 0 || busy()}
                onChange={selected => choose(selectable(), { selected })}
              />
            </span>
            <div class={styles.main}>
              <span class={styles.name}>{list.group.name}</span>
              {' '}
              <span class={memoryStyles.muted}>{list.group.about ?? `${chosen()} of ${list.group.items.length} selected`}</span>
            </div>
          </div>
          <span />
          <Show when={!fromFile() && withLevel().length > 0} fallback={<span class={styles.level} />}>
            <div class={styles.level}><LevelMenu items={withLevel()} label={`Level of ${list.group.name}`} /></div>
          </Show>
        </div>
        <ul class={styles.group}>
          <For each={list.group.items}>{item => <Row item={item} />}</For>
        </ul>
      </section>
    )
  }

  const isLoading = () => !failure() && (fromFile()
    ? !fileWaits() && items() === undefined
    : isOnline() && (programs() === undefined || (origin() !== undefined && items() === undefined)))
  const importLabel = () => {
    const n = count()
    if (n === 0)
      return 'Import'
    if (fromFile())
      return n === 1 ? 'Import 1 Item' : `Import ${n} Items`
    return n === 1 ? 'Import 1 Entry' : `Import ${n} Entries`
  }

  return (
    <MemoryPanel
      inline={Boolean(props.inline)}
      title={fromFile()
        ? 'Import a File'
        : 'Import Memories'}
      class={styles.dialog}
      busy={busy()}
      onClose={cancel}
      data-testid="memory-import"
    >
      <section class={styles.body}>
        <input
          ref={fileInput}
          type="file"
          hidden
          accept=".md,text/markdown,text/plain"
          data-testid="memory-import-file"
          onChange={(e) => {
            const chosen = e.currentTarget.files?.[0]
            // The same file chosen again must fire the next change too.
            e.currentTarget.value = ''
            void readFile(chosen)
          }}
        />
        <Show
          when={!file()}
          fallback={(
            <p class={memoryStyles.muted}>
              {`${file()?.name} · ${formatBytes(file()?.content.length ?? 0)}. It has the entries, the instructions, the roles, and the linked repositories. It has no earlier versions, no deleted entries, and no workspace titles.`}
            </p>
          )}
        >
          <div class={styles.sources}>
            <div>
              <div class={textLabel}>Program</div>
              <SelectMenu
                options={programOptions()}
                value={program() ? String(program()!.program) : ''}
                ariaLabel="Program"
                placeholder="Choose a source"
                emptyLabel="Choose a source"
                disabled={busy()}
                data-testid="memory-import-program"
                onChange={(value) => {
                  if (value === FILE)
                    fileInput.click()
                  else if (Number(value) !== program()?.program)
                    changeSource(() => setChosenProgram(Number(value)))
                }}
              />
            </div>
            <div>
              <div class={textLabel}>Machine</div>
              <SelectMenu
                options={machineOptions()}
                value={machine()}
                ariaLabel="Machine"
                emptyLabel="No machine"
                disabled={busy()}
                data-testid="memory-import-machine"
                onChange={(id) => {
                  if (id !== machine())
                    changeSource(() => setChosenMachine(id))
                }}
              />
            </div>
          </div>
          <p class={memoryStyles.muted}>LeapMux copies the notes that you select. It never changes or deletes a file of the program.</p>
        </Show>

        <Show when={fileWaits()}>
          <NoticeBox warning>No machine is online. Start one of your machines, because it reads the file.</NoticeBox>
        </Show>
        <Show when={!fromFile() && !isOnline()}>
          <NoticeBox warning>
            {machine()
              ? `${machineName(machine())} is offline. Start its Worker, or choose another machine.`
              : 'No machine is online. Start one of your machines, because it has the notes.'}
          </NoticeBox>
        </Show>
        <Show when={isLoading()}>
          <NoticeBox>
            <Spinner />
            {' '}
            {fromFile()
              ? 'Reading the file…'
              : programs() === undefined
                ? `Looking for notes on ${machineName(machine())}…`
                : `Reading the notes of ${sourceName()} on ${machineName(machine())}…`}
          </NoticeBox>
        </Show>
        <Show when={!fromFile() && isOnline() && programs()?.length === 0}>
          <NoticeBox>{`No agent program keeps notes on ${machineName(machine())}.`}</NoticeBox>
        </Show>
        <Show when={!fromFile() && isOnline() && program()?.problem}>
          <NoticeBox warning>{`${sourceName()} stores its notes in a newer form. LeapMux does not know it yet, so it imports nothing.`}</NoticeBox>
        </Show>
        <Show when={failure()}>
          {reason => (
            <NoticeBox
              warning
              actions={fromFile()
                ? (
                    <>
                      <Show when={origin() !== undefined}>
                        <button type="button" class="outline small" onClick={() => setAttempt(n => n + 1)}>Retry</button>
                      </Show>
                      <button type="button" class="outline small" onClick={() => fileInput.click()}>Choose Another File…</button>
                    </>
                  )
                : <button type="button" class="outline small" onClick={() => setAttempt(n => n + 1)}>Retry</button>}
            >
              {reason()}
            </NoticeBox>
          )}
        </Show>
        <Show when={notice()}>{text => <NoticeBox warning>{text()}</NoticeBox>}</Show>
        <Show when={stopped()}>
          {now => (
            <NoticeBox warning actions={now().canGoOn && <button type="button" class="outline small" disabled={busy() || block() !== undefined} onClick={() => void run()}>Import the Rest</button>}>
              {now().text}
            </NoticeBox>
          )}
        </Show>
        <Show when={tooMuch()}>{text => <NoticeBox warning>{text()}</NoticeBox>}</Show>
        <Show when={items()?.length === 0}>
          <NoticeBox>
            {fromFile()
              ? 'This file is empty.'
              : `${sourceName()} has no notes on ${machineName(machine())}.`}
          </NoticeBox>
        </Show>
        <Index each={groups()}>{group => <Group group={group()} />}</Index>
        <For each={crowded()}>{text => <NoticeBox warning>{text}</NoticeBox>}</For>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={cancel}>Cancel</button>
        <Tooltip text={selected().length > 0 ? block() : undefined}>
          <button type="button" disabled={busy() || block() !== undefined} onClick={() => void run()}>
            <Show when={busy()}><Spinner /></Show>
            {importLabel()}
          </button>
        </Tooltip>
      </footer>
    </MemoryPanel>
  )
}
