import type { Component, JSX } from 'solid-js'
import type { LevelKey, LevelKind } from './levelKeys'
import type { CountedLevel } from './memoryNames'
import type { MemoryPage } from './memoryView'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import Bot from 'lucide-solid/icons/bot'
import Plus from 'lucide-solid/icons/plus'
import Trash from 'lucide-solid/icons/trash'
import { createMemo, For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import * as listStyles from '~/components/common/ListWithDetails.css'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { createKeyedElementRefs } from '~/lib/keyedElementRefs'
import { nextRovingValue } from '~/lib/rovingFocus'
import { LEVEL_ICONS } from './levelIcons'
import * as styles from './memory.css'
import { LEVEL_GROUPS } from './memoryNames'

export interface MemoryLevelsProps {
  levels: readonly CountedLevel[]
  /** Whether a machine with a copy told what each level holds. Before that, the list makes no claim about it. */
  known: boolean
  /** The number of the deleted entries. */
  deleted: number
  /** The agent whose memory the view was opened for. */
  agentTitle: string | undefined
  page: MemoryPage
  onPage: (page: MemoryPage) => void
  onNewRole: () => void
  /** Why nobody can create a role now. */
  block: string | undefined
  /** On a phone, a menu stands in the place of the list. */
  compact: boolean
}

const NEW_ROLE = 'new-role'
/** The groups that show also without a level. */
const GROUPS = ['repository', 'workspace', 'role'] as const satisfies readonly LevelKind[]

/** The levels of the memory, and the deleted entries. */
export const MemoryLevels: Component<MemoryLevelsProps> = (props) => {
  const of = (kind: LevelKind) => props.levels.filter(level => level.kind === kind)
  const pages = createMemo((): MemoryPage[] => [
    ...(props.agentTitle === undefined ? [] : ['agent' as const]),
    ...props.levels.map(({ key }) => key),
    'deleted',
  ])

  const options = (): SelectMenuOption[] => {
    const detail = (count: number | undefined) => props.known && count !== undefined && { detail: { text: () => String(count) } }
    return [
      ...(props.agentTitle === undefined
        ? []
        : [{ value: 'agent', label: props.agentTitle, leading: () => <Icon icon={Bot} size="xs" /> }]),
      ...props.levels.map(({ key, kind, name, count }): SelectMenuOption => {
        const group = LEVEL_GROUPS[kind]
        return { value: key, label: name, ...group !== undefined && { group }, leading: () => <Icon icon={LEVEL_ICONS[kind]} size="xs" />, ...detail(count) }
      }),
      { value: NEW_ROLE, label: 'New Role…', group: 'Roles', pinned: true, disabled: Boolean(props.block), leading: () => <Icon icon={Plus} size="xs" /> },
      { value: 'deleted', label: 'Deleted', group: 'Other', pinned: true, leading: () => <Icon icon={Trash} size="xs" />, ...detail(props.deleted) },
    ]
  }

  const rows = createKeyedElementRefs<MemoryPage, HTMLButtonElement>()
  const onKeyDown = (e: KeyboardEvent) => {
    const next = nextRovingValue(pages(), props.page, e)
    if (next === undefined)
      return
    e.preventDefault()
    props.onPage(next.value)
    rows.get(next.value)?.focus()
  }

  const row = (page: MemoryPage, icon: JSX.Element, name: string, count: number | undefined) => (
    <button
      ref={el => rows.register(page, el)}
      type="button"
      class={listStyles.row}
      classList={{ [listStyles.rowActive]: props.page === page }}
      aria-current={props.page === page
        ? 'true'
        : undefined}
      tabIndex={props.page === page
        ? 0
        : -1}
      data-memory-page={page}
      onClick={() => props.onPage(page)}
    >
      {icon}
      <ClippedText text={name} class={styles.levelName} />
      <Show when={props.known && count !== undefined}><span class={styles.levelCount}>{count}</span></Show>
    </button>
  )
  // The names and the numbers change, but the identity of a row is its key, so the focus stays.
  const levelRow = (key: LevelKey) => {
    const level = createMemo<CountedLevel>(last => props.levels.find(level => level.key === key) ?? last!)
    return <>{row(key, <Icon icon={LEVEL_ICONS[level().kind]} size="xs" class={styles.levelIcon} />, level().name, level().count)}</>
  }

  return (
    <Show
      when={!props.compact}
      fallback={(
        <SelectMenu
          options={options()}
          value={props.page}
          ariaLabel="Level"
          emptyLabel="No levels"
          data-testid="memory-level"
          optionTestIdPrefix="memory-level"
          onChange={value => (value === NEW_ROLE
            ? props.onNewRole()
            : props.onPage(value as MemoryPage))}
        />
      )}
    >
      <nav aria-label="Memory Levels" class={listStyles.list} onKeyDown={onKeyDown} data-testid="memory-levels">
        <Show when={props.agentTitle}>
          {title => row('agent', <Icon icon={Bot} size="xs" class={styles.levelIcon} />, title(), undefined)}
        </Show>
        <For each={of('user').map(({ key }) => key)}>{levelRow}</For>
        <For each={GROUPS}>
          {kind => (
            <>
              <div class={styles.levelHeader}>{LEVEL_GROUPS[kind]}</div>
              <For
                each={of(kind).map(({ key }) => key)}
                fallback={<Show when={props.known && kind !== 'role'}><div class={styles.noLevels}>None with entries</div></Show>}
              >
                {levelRow}
              </For>
            </>
          )}
        </For>
        <Tooltip text={props.block}>
          <button type="button" class={listStyles.row} disabled={Boolean(props.block)} onClick={() => props.onNewRole()}>
            <Icon icon={Plus} size="xs" class={styles.levelIcon} />
            New Role…
          </button>
        </Tooltip>
        <span class={styles.levelSpace} />
        {row('deleted', <Icon icon={Trash} size="xs" class={styles.levelIcon} />, 'Deleted', props.deleted)}
      </nav>
    </Show>
  )
}
