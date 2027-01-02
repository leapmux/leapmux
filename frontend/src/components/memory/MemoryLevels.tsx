import type { Component, JSX } from 'solid-js'
import type { LevelKey, LevelKind } from './levelKeys'
import type { CountedLevel } from './memoryNames'
import type { MemoryNoticeItem } from './memoryNotices'
import type { MemoryPage } from './memoryView'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import Bot from 'lucide-solid/icons/bot'
import BrushCleaning from 'lucide-solid/icons/brush-cleaning'
import FileInput from 'lucide-solid/icons/file-input'
import FileText from 'lucide-solid/icons/file-text'
import Plus from 'lucide-solid/icons/plus'
import RotateCcwClock from 'lucide-solid/icons/rotate-ccw-clock'
import Trash from 'lucide-solid/icons/trash'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createMemo, For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import * as listStyles from '~/components/common/ListWithDetails.css'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { createKeyedElementRefs } from '~/lib/keyedElementRefs'
import { nextRovingValue } from '~/lib/rovingFocus'
import { LEVEL_ICONS } from './levelIcons'
import { levelKey } from './levelKeys'
import * as styles from './memory.css'
import { LEVEL_GROUPS } from './memoryNames'
import { isRepositoryRole, repositoryRoleName } from './roleMenu'

export interface MemoryTidyRow {
  label: string
  detail?: string | undefined
  disabled: boolean
  disabledReason?: string | undefined
  onClick: () => void
}

export interface RepositoryRolesGroup {
  label: string
  roles: readonly MemoryRoleView[]
  fault?: string | undefined
}

export interface MemoryLevelsProps {
  levels: readonly CountedLevel[]
  /** Roles from `.leapmux/conf/roles.yaml` of the active repository, if the file has roles or a fault. */
  repositoryRoles?: RepositoryRolesGroup | undefined
  /** Whether a machine with a copy told what each level holds. Before that, the list makes no claim about it. */
  known: boolean
  /** The number of the deleted entries. */
  deleted: number
  /** The agent whose memory the view was opened for. */
  agentTitle: string | undefined
  page: MemoryPage
  onPage: (page: MemoryPage) => void
  onNewRole: () => void
  /** A tab keeps its global actions with the levels. The fallback dialog has its own header. */
  tabActions: {
    importMemories: () => void
    notices: () => readonly MemoryNoticeItem[]
    openVersions: (noticeId: string) => void
  } | undefined
  /** The Tidy Up Regularly… / Tidying action row below New Role…. */
  tidy?: MemoryTidyRow | undefined
  /** Why nobody can create a role now. */
  block: string | undefined
  /** On a phone, a menu stands in the place of the list. */
  compact: boolean
}

const NEW_ROLE = 'new-role'
const IMPORT_MEMORIES = 'import-memories'
const VERSION_PREFIX = 'versions:'
const TIDY_MEMORY = 'tidy-memory'
const REPO_FAULT = 'repo-roles-fault'
/** The groups that show also without a level. */
const GROUPS = ['repository', 'workspace', 'role'] as const satisfies readonly LevelKind[]

/** Format a `RoleFile.fault` string for display in the repository roles group. */
export function roleFileFaultText(fault: string): string {
  const trimmed = fault.trim()
  const sentence = /[.!?]$/.test(trimmed) ? trimmed : `${trimmed}.`
  return trimmed.startsWith('line ')
    ? `roles.yaml has a fault in ${sentence}`
    : `roles.yaml has a fault: ${sentence}`
}

/** The levels of the memory, repository roles, and the deleted entries. */
export const MemoryLevels: Component<MemoryLevelsProps> = (props) => {
  const userLevels = createMemo(() => props.levels.filter(level => !(level.kind === 'role' && isRepositoryRole(level.key.slice('role:'.length)))))
  const of = (kind: LevelKind) => userLevels().filter(level => level.kind === kind)
  const repoGroup = () => {
    const group = props.repositoryRoles
    return group && (group.roles.length > 0 || Boolean(group.fault))
      ? group
      : undefined
  }
  const pages = createMemo((): MemoryPage[] => [
    ...(props.agentTitle === undefined ? [] : ['agent' as const]),
    ...userLevels().map(({ key }) => key),
    ...(repoGroup()?.roles.map(({ roleId }) => levelKey('role', roleId)) ?? []),
    'deleted',
  ])

  const options = (): SelectMenuOption[] => {
    const detail = (count: number | undefined) => props.known && count !== undefined && { detail: { text: () => String(count) } }
    const repo = repoGroup()
    return [
      ...(props.agentTitle === undefined
        ? []
        : [{ value: 'agent', label: props.agentTitle, leading: () => <Icon icon={Bot} size="xs" /> }]),
      ...userLevels().map(({ key, kind, name, count }): SelectMenuOption => {
        const group = LEVEL_GROUPS[kind]
        return { value: key, label: name, ...group !== undefined && { group }, leading: () => <Icon icon={LEVEL_ICONS[kind]} size="xs" />, ...detail(count) }
      }),
      { value: NEW_ROLE, label: 'New Role…', group: 'Roles', pinned: true, disabled: Boolean(props.block), leading: () => <Icon icon={Plus} size="xs" /> },
      ...(repo
        ? [
            ...repo.roles.map(({ roleId, role }): SelectMenuOption => ({
              value: levelKey('role', roleId),
              label: role?.name || repositoryRoleName(roleId),
              group: repo.label,
              leading: () => <Icon icon={FileText} size="xs" />,
            })),
            ...(repo.fault
              ? [{
                  value: REPO_FAULT,
                  label: roleFileFaultText(repo.fault),
                  group: repo.label,
                  disabled: true,
                  leading: () => <Icon icon={TriangleExclamationPoint} size="xs" />,
                }]
              : []),
          ]
        : []),
      ...(props.tabActions
        ? [{ value: IMPORT_MEMORIES, label: 'Import Memories…', group: 'Other', pinned: true, leading: () => <Icon icon={FileInput} size="xs" /> }]
        : []),
      ...(props.tidy
        ? [{
            value: TIDY_MEMORY,
            label: props.tidy.label,
            group: 'Other',
            pinned: true,
            disabled: props.tidy.disabled,
            leading: () => <Icon icon={BrushCleaning} size="xs" />,
            ...(props.tidy.detail ? { detail: { text: () => props.tidy!.detail! } } : {}),
          }]
        : []),
      { value: 'deleted', label: 'Deleted', group: 'Other', pinned: true, leading: () => <Icon icon={Trash} size="xs" />, ...detail(props.deleted) },
      ...(props.tabActions?.notices().map(({ noticeId, title }) => ({
        value: VERSION_PREFIX + noticeId,
        label: title,
        group: 'Versions',
        leading: () => <Icon icon={RotateCcwClock} size="xs" />,
      })) ?? []),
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
    const level = createMemo<CountedLevel>(last => userLevels().find(level => level.key === key) ?? last!)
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
          onChange={(value) => {
            if (value === NEW_ROLE)
              props.onNewRole()
            else if (value === IMPORT_MEMORIES)
              props.tabActions?.importMemories()
            else if (value.startsWith(VERSION_PREFIX))
              props.tabActions?.openVersions(value.slice(VERSION_PREFIX.length))
            else if (value === TIDY_MEMORY)
              props.tidy?.onClick()
            else if (value !== REPO_FAULT)
              props.onPage(value as MemoryPage)
          }}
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
        <Show when={repoGroup()}>
          {group => (
            <>
              <div class={styles.levelHeader} data-testid="memory-repo-roles-header">{group().label}</div>
              <For each={group().roles}>
                {role => row(
                  levelKey('role', role.roleId),
                  <Icon icon={FileText} size="xs" class={styles.levelIcon} />,
                  role.role?.name || repositoryRoleName(role.roleId),
                  undefined,
                )}
              </For>
              <Show when={group().fault}>
                {fault => (
                  <div class={styles.repoFaultRow} role="alert" data-testid="memory-repo-roles-fault">
                    <Icon icon={TriangleExclamationPoint} size="xs" />
                    <span>{roleFileFaultText(fault())}</span>
                  </div>
                )}
              </Show>
            </>
          )}
        </Show>
        <span class={styles.levelSpace} />
        <Show when={props.tabActions} keyed>
          {actions => (
            <>
              <Show when={actions.notices().length > 0}>
                <DropdownMenu
                  aria-label="Versions"
                  trigger={trigger => (
                    <button type="button" class={listStyles.row} {...trigger}>
                      <Icon icon={RotateCcwClock} size="xs" class={styles.levelIcon} />
                      <span class={styles.levelName}>Versions</span>
                    </button>
                  )}
                >
                  <For each={actions.notices()}>
                    {item => <button type="button" role="menuitem" onClick={() => actions.openVersions(item.noticeId)}>{item.title}</button>}
                  </For>
                </DropdownMenu>
              </Show>
              <button type="button" class={listStyles.row} onClick={actions.importMemories}>
                <Icon icon={FileInput} size="xs" class={styles.levelIcon} />
                <span class={styles.levelName}>Import Memories…</span>
              </button>
            </>
          )}
        </Show>
        <Show when={props.tidy !== undefined}>
          <Tooltip text={props.tidy?.disabledReason}>
            <button
              type="button"
              class={listStyles.row}
              disabled={props.tidy?.disabled}
              data-testid="memory-tidy-button"
              onClick={() => props.tidy?.onClick()}
            >
              <Icon icon={BrushCleaning} size="xs" class={styles.levelIcon} />
              <span class={styles.levelName}>{props.tidy?.label}</span>
              <Show when={props.tidy?.detail}>
                {detail => <span class={styles.levelCount}>{detail()}</span>}
              </Show>
            </button>
          </Tooltip>
        </Show>
        {row('deleted', <Icon icon={Trash} size="xs" class={styles.levelIcon} />, 'Deleted', props.deleted)}
      </nav>
    </Show>
  )
}
