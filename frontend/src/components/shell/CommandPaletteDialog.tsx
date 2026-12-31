import type { Component, JSX } from 'solid-js'
import type { PaletteContent, PaletteEntry } from './commandPalette'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import FileIcon from 'lucide-solid/icons/file'
import GitBranch from 'lucide-solid/icons/git-branch'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import Search from 'lucide-solid/icons/search'
import Zap from 'lucide-solid/icons/zap'
import { createMemo, createSignal, Show } from 'solid-js'
import { Dialog } from '~/components/common/Dialog'
import { TabRefIcons } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import { SelectMenuPanel } from '~/components/common/SelectMenu'
import { LEVEL_ICONS } from '~/components/memory/levelIcons'
import { DiffStatsBadge } from '~/components/tree/gitStatusUtils'
import { ignoreRepeatsUntilRelease } from '~/lib/heldKey'
import { getPrimaryShortcutHintText } from '~/lib/shortcuts/display'
import { searchStore } from '~/stores/search.store'
import { shownFiles } from './commandPalette'
import * as styles from './CommandPaletteDialog.css'
import { historyFallbackIcon } from './NavigationHistoryPopover'

const COMMANDS = 'Commands'
const SEARCH_EVERYTHING_ID = '__search_everything__'

/** One search field for everything that the user can open: a prompt, a workspace, a tab, an entry of the memory, a file, or a command. */
export const CommandPaletteDialog: Component<{
  content: PaletteContent
  /** Whether two quick taps of Shift open the palette, for the hint. */
  doubleTapShift: boolean
  onOpenPreferences: () => void
  onSearchEverything?: ((query: string) => void) | undefined
  onClose: () => void
}> = (props) => {
  const [query, setQuery] = createSignal('')
  let search: HTMLInputElement | undefined

  const option = (group: string, entry: PaletteEntry, extra: Partial<SelectMenuOption> = {}): SelectMenuOption => ({
    value: entry.id,
    label: entry.label,
    group,
    ...(entry.detail === undefined
      ? {}
      : { detail: { text: () => entry.detail! } }),
    ...extra,
  })
  const icon = (glyph: typeof FileIcon): (() => JSX.Element) => () => <Icon icon={glyph} size="sm" />

  // The options stay the same objects while the user types, so the rows of the list stay also.
  const all = createMemo(() => {
    const { approvals, history, workspaces, tabs, memory, files, commands } = props.content
    const places = `Workspaces and tabs (${tabs.length} open)`
    return {
      before: [
        ...approvals.map(entry => option('Needs attention', entry, { leading: icon(MessageCircleQuestionMark) })),
        ...history.map(entry => option('Navigation History', entry, {
          leading: entry.tab
            ? () => <TabRefIcons tab={entry.tab!} />
            : icon(historyFallbackIcon(entry.kind)),
        })),
        ...workspaces.map(entry => option(places, entry, { leading: icon(entry.isAutomation ? Zap : GitBranch) })),
        ...tabs.map(entry => option(places, entry, { leading: () => <TabRefIcons tab={entry.tab} /> })),
      ],
      memory: memory.map(entry => option('Memory', entry, { leading: icon(LEVEL_ICONS[entry.level]) })),
      files: new Map(files.map(entry => [entry, option('Changed branch files', entry, {
        leading: icon(FileIcon),
        detail: {
          text: () => '',
          render: () => <DiffStatsBadge stats={{ added: entry.linesAdded, deleted: entry.linesDeleted, untracked: 0 }} />,
        },
      })])),
      after: commands.map(entry => option(COMMANDS, entry)),
    }
  })
  const options = createMemo(() => {
    const trimmed = query().trim()
    const base = [
      ...all().before,
      ...(trimmed === ''
        ? []
        : all().memory),
      ...shownFiles(props.content.files, query()).map(entry => all().files.get(entry)!),
      ...all().after,
    ]
    if (trimmed !== '') {
      base.push({
        value: SEARCH_EVERYTHING_ID,
        label: `Search Everything for “${trimmed}”`,
        leading: icon(Search),
        pinned: true,
        dividerBefore: true,
        testId: 'command-palette-search-everything',
      })
    }
    return base
  })
  const runs = createMemo(() => new Map(
    Object.values(props.content).flatMap((entries: PaletteEntry[]) => entries.map(entry => [entry.id, entry.run] as const)),
  ))

  function select(id: string) {
    if (id === SEARCH_EVERYTHING_ID) {
      const q = query().trim()
      ignoreRepeatsUntilRelease({ key: 'Enter' })
      props.onClose()
      if (props.onSearchEverything)
        props.onSearchEverything(q)
      else
        searchStore.openDialog(q)
      return
    }
    const run = runs().get(id)
    if (!run)
      return
    // The key that selected the entry can still be down. The place that opens must not get its repeats.
    ignoreRepeatsUntilRelease({ key: 'Enter' })
    // The open dialog keeps the focus from everything behind it, so close it first.
    props.onClose()
    run()
  }

  return (
    <Dialog
      title="Command Palette"
      class={styles.palette}
      data-testid="command-palette"
      // Not `autoFocus` of the panel, which waits for the next frame: a fast user types before it.
      initialFocus={() => search}
      onClose={props.onClose}
    >
      <SelectMenuPanel
        ariaLabel="Command Palette"
        options={options()}
        value=""
        onSelect={select}
        filter
        filterRef={el => search = el}
        query={query}
        setQuery={setQuery}
        // Enter right after the palette opened must not run a command, such as Close Active Tab.
        canStartOn={({ group }) => group !== COMMANDS}
        filterPlaceholder="Search tabs, files, and commands…"
        filterAriaLabel="Search the command palette"
        filterTestId="command-palette-search"
        headerLeading={<Icon icon={Search} size="sm" class={styles.searchIcon} />}
        headerTrailing={<kbd class={styles.escape} aria-hidden="true">Esc</kbd>}
        optionTestIdPrefix="command-palette-option"
        footer={(
          <div class={styles.footer}>
            <span class={styles.hint}>
              Open with
              <Show when={props.doubleTapShift}>
                <kbd>Shift</kbd>
                <kbd>Shift</kbd>
              </Show>
              <Show when={getPrimaryShortcutHintText('app.commandPalette')}>
                {keys => (
                  <>
                    {props.doubleTapShift
                      ? 'or'
                      : ''}
                    <kbd>{keys()}</kbd>
                  </>
                )}
              </Show>
            </span>
            <button
              type="button"
              class={styles.preferences}
              data-testid="command-palette-preferences"
              onClick={() => {
                props.onClose()
                props.onOpenPreferences()
              }}
            >
              Preferences
            </button>
          </div>
        )}
      />
    </Dialog>
  )
}
