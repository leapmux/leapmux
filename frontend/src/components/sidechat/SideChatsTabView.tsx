import type { Component } from 'solid-js'
import type { SideChatCatalogEntry } from './sideChatCatalog'
import type { SideChatsScope } from './sideChatsTabState'
import type { SideChatsHistoryHandle } from '~/stores/navigationHistory.types'
import type { SideChatRef } from '~/stores/tabMetadata.store'
import ArrowLeft from 'lucide-solid/icons/arrow-left'
import ExternalLink from 'lucide-solid/icons/external-link'
import Trash from 'lucide-solid/icons/trash'
import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, untrack, useContext } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { useViewerWidth } from '~/components/artifacts/useViewerWidth'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { ClippedText } from '~/components/common/ClippedText'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { PaneSplitter } from '~/components/common/PaneSplitter'
import { PillGroup } from '~/components/common/PillGroup'
import { showWarnToast } from '~/components/common/Toast'
import { SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { KEY_SIDE_CHATS_LIST_WIDTH, localStorageGet, localStorageSet } from '~/lib/browserStorage'
import { clamp } from '~/lib/clamp'
import { hasUnsentText, useSideChats } from '~/stores/sideChats.store'
import { SideChatView } from './SideChatCard'
import { createSideChatCatalog } from './sideChatCatalog'
import { SideChatHostContext } from './sideChatHost'
import { sideChatAnchor, sideChatIcon, sideChatLocation } from './sideChatSource'
import { sameSideChat, sideChatsTabState } from './sideChatsTabState'
import * as css from './SideChatsTabView.css'

const NARROW_WIDTH_PX = 560
const MIN_LIST_WIDTH = 200
const MAX_LIST_WIDTH = 520
const DEFAULT_LIST_WIDTH = 350
const MIN_DETAIL_WIDTH = 300

const SCOPES = [{ key: 'workspace', label: 'This workspace' }, { key: 'all', label: 'All' }] as const satisfies readonly { key: SideChatsScope, label: string }[]

function readListWidth(): number {
  const saved = localStorageGet<unknown>(KEY_SIDE_CHATS_LIST_WIDTH)
  return typeof saved === 'number' && Number.isFinite(saved) ? clamp(saved, MIN_LIST_WIDTH, MAX_LIST_WIDTH) : DEFAULT_LIST_WIDTH
}

const rowKey = (ref: SideChatRef) => `${ref.workerId} ${ref.chatId}`
const refOf = ({ workerId, summary }: SideChatCatalogEntry): SideChatRef => ({ workerId, chatId: summary.id })

export interface SideChatsTabViewProps {
  tabId: string
  workspaceId: string
  /** Whether the tab is on the screen. The default is true. */
  visible?: boolean | undefined
  /** The chat that the button of a card asked for. A new `nonce` asks again. */
  target?: (SideChatRef & { nonce: number }) | null | undefined
  onTargetConsumed?: ((nonce: number) => void) | undefined
  /**
   * The user selected another chat, or none. It runs before the selection changes. It does not run for a restore
   * from the history, or for a `target` of a tab that shows no chat.
   */
  onSelectionChange?: ((next: SideChatRef | undefined) => void) | undefined
  onRegisterHistoryHandle?: ((handle: SideChatsHistoryHandle) => (() => void) | void) | undefined
}

/** The Side Chats tab: every saved side chat of the online Workers, and the one that the user selected. */
export const SideChatsTabView: Component<SideChatsTabViewProps> = (props) => {
  const store = useSideChats()
  const host = useContext(SideChatHostContext)
  const isMobile = useIsMobileLayout()
  const state = untrack(() => sideChatsTabState(props.tabId))
  let root!: HTMLElement
  let listElement: HTMLDivElement | undefined
  let detailElement: HTMLDivElement | undefined
  let searchElement: HTMLInputElement | undefined
  const width = useViewerWidth(() => root)
  const narrow = () => isMobile() || width() < NARROW_WIDTH_PX
  const [listWidth, setListWidth] = createSignal(readListWidth())
  const maxListWidth = () => clamp(width() - MIN_DETAIL_WIDTH, MIN_LIST_WIDTH, MAX_LIST_WIDTH)
  const shownListWidth = () => Math.min(listWidth(), maxListWidth())
  const [deleting, setDeleting] = createSignal<SideChatRef>()
  const [deletePending, setDeletePending] = createSignal(false)

  const workers = () => host?.workers() ?? []
  const workerName = (workerId: string) => workers().find(worker => worker.workerId === workerId)?.name ?? workerId
  const catalog = createSideChatCatalog({
    workers,
    workspaceId: () => state.scope() === 'workspace' ? props.workspaceId : '',
    query: state.query,
    visible: () => props.visible !== false,
  })

  const selected = state.selected
  const conversation = createMemo(() => {
    const ref = selected()
    return ref && store.get(ref.chatId)
  })

  /** Calls `apply` to show another chat, after the user agreed to lose the unsent text of the one before. */
  const replaceSelection = (next: SideChatRef | undefined, apply: () => void) => {
    const current = untrack(selected)
    if (sameSideChat(current, next))
      return
    const held = current && untrack(() => store.get(current.chatId))
    // The text of a chat with a card stays in that card, so only a chat of this tab alone can lose it.
    if (current && held && !held.card && hasUnsentText(held)) {
      store.guard(current.chatId, () => {
        apply()
        store.remove(current.chatId)
      })
      return
    }
    apply()
  }
  const select = (next: SideChatRef | undefined) => replaceSelection(next, () => {
    // The history captures the chat that the user leaves, so it must run before the selection changes.
    untrack(() => props.onSelectionChange)?.(next)
    state.setSelected(next)
  })
  const selectUnreported = (next: SideChatRef | undefined) => replaceSelection(next, () => state.setSelected(next))
  const open = (ref: SideChatRef) => {
    select(ref)
    if (narrow())
      queueMicrotask(() => detailElement?.focus())
  }
  const back = () => {
    const current = selected()
    select(undefined)
    if (!selected() && current)
      queueMicrotask(() => focusRow(rowKey(current)))
  }

  // The store holds the selected chat while this view shows it.
  createEffect(on(selected, (ref) => {
    if (!ref)
      return
    onCleanup(store.observe(ref.workerId, ref.chatId))
    // The store forgets a chat that somebody deleted, unless text of the user would be lost.
    createEffect(() => {
      if (!store.get(ref.chatId) && sameSideChat(untrack(selected), ref))
        state.setSelected(undefined)
    })
  }))

  // This must come before the effect for the target: the history then captures the tab before the target applies.
  onMount(() => {
    const release = props.onRegisterHistoryHandle?.({
      capture: () => ({ kind: 'side-chats', chat: untrack(selected) }),
      restore: ({ chat }) => selectUnreported(chat),
    })
    if (release)
      onCleanup(release)
  })

  createEffect(on(() => props.target?.nonce, (nonce) => {
    const target = untrack(() => props.target)
    if (nonce === undefined || !target)
      return
    // Back must not stop at the tab without a chat, because the user asked for this one. The history entry of the
    // tab captures the chat when the user leaves.
    const show = untrack(selected) ? select : selectUnreported
    show({ workerId: target.workerId, chatId: target.chatId })
    props.onTargetConsumed?.(nonce)
  }))

  // One row takes part in the Tab order, and the arrow keys move the focus between the rows.
  const [focusedKey, setFocusedKey] = createSignal<string>()
  const keys = createMemo(() => catalog.entries().map(entry => rowKey(refOf(entry))))
  const tabStop = () => {
    const list = keys()
    const focused = focusedKey()
    const current = selected()
    if (focused && list.includes(focused))
      return focused
    return current && list.includes(rowKey(current)) ? rowKey(current) : list[0]
  }
  function focusRow(key: string | undefined) {
    if (key === undefined)
      return
    setFocusedKey(key)
    listElement?.querySelector<HTMLElement>(`[data-side-chat-row="${CSS.escape(key)}"]`)?.focus()
  }
  const onRowKeyDown = (event: KeyboardEvent, key: string) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey)
      return
    const list = keys()
    const index = list.indexOf(key)
    const targets: Record<string, string | undefined> = { ArrowDown: list[index + 1], ArrowUp: list[index - 1], Home: list[0], End: list.at(-1) }
    if (!(event.key in targets))
      return
    event.preventDefault()
    focusRow(targets[event.key])
  }

  const entryByKey = createMemo(() => new Map(catalog.entries().map(entry => [rowKey(refOf(entry)), entry])))
  const Row = (rowProps: { key: string }) => {
    const entry = () => entryByKey().get(rowProps.key)
    return (
      <Show when={entry()}>
        {current => (
          <button
            type="button"
            class={css.row}
            tabIndex={tabStop() === rowProps.key ? 0 : -1}
            aria-current={sameSideChat(selected(), refOf(current())) ? 'true' : undefined}
            data-side-chat-row={rowProps.key}
            data-testid="side-chats-row"
            onFocus={() => setFocusedKey(rowProps.key)}
            onKeyDown={event => onRowKeyDown(event, rowProps.key)}
            onClick={() => open(refOf(current()))}
          >
            <span class={css.rowIcon}><Show when={current().summary.source}>{source => <Icon icon={sideChatIcon(source())} size="sm" />}</Show></span>
            <ClippedText text={current().summary.firstQuestion} />
            <span class={css.rowAge}><RelativeTime timestamp={new Date(Number(current().summary.lastAskedAtMs)).toISOString()} /></span>
            <ClippedText
              class={css.rowSecondary}
              text={[current().summary.source ? sideChatLocation(current().summary.source!) : '', ...(workers().length > 1 ? [workerName(current().workerId)] : [])].filter(Boolean).join(' · ')}
            />
            <Show when={current().summary.lastTurnState === SideChatTurnState.RUNNING}>
              <span class={`badge compact ${css.rowBadge}`} data-variant="secondary">Answering</span>
            </Show>
            <Show when={current().summary.lastTurnState === SideChatTurnState.FAILED}>
              <span class={`badge compact ${css.rowBadge}`} data-variant="danger">Failed</span>
            </Show>
          </button>
        )}
      </Show>
    )
  }

  const showLabel = () => {
    switch (sideChatAnchor(conversation()?.source)?.target.case) {
      case 'fileDiff':
      case 'fileLines':
      case 'fileQuote':
        return 'Show in File'
      case 'chatMessage':
        return 'Show in Chat'
      case 'artifact':
        return 'Show Artifact'
      case 'terminal':
        return 'Show Terminal'
      default:
        return undefined
    }
  }
  const askRefusal = () => {
    const ref = selected()
    if (!ref)
      return undefined
    return store.workspaceRefusal()
      ?? (store.agents(ref.chatId).length === 0 ? `Open an agent on ${workerName(ref.workerId)} to ask a follow-up.` : undefined)
  }
  const detailTitle = () => conversation()?.chat?.turns[0]?.question
    ?? catalog.entries().find(entry => sameSideChat(refOf(entry), selected()))?.summary.firstQuestion
    ?? 'Side Chat'

  const deleteChat = async (ref: SideChatRef) => {
    // The list can reload before the Worker answers, and then it has no row for the chat.
    const list = keys()
    const index = list.indexOf(rowKey(ref))
    setDeletePending(true)
    try {
      await workerAgent.deleteSideChat(ref.workerId, { chatId: ref.chatId })
      if (sameSideChat(selected(), ref))
        state.setSelected(undefined)
      store.remove(ref.chatId)
      setDeleting(undefined)
      // The button that opened the dialog went away with the chat. The dialog closes before the microtask.
      queueMicrotask(() => {
        if (document.activeElement !== document.body)
          return
        const next = list[index + 1] ?? list[index - 1]
        if (next === undefined)
          searchElement?.focus()
        else
          focusRow(next)
      })
    }
    catch (error) {
      showWarnToast('Could not delete the side chat.', error)
    }
    finally {
      setDeletePending(false)
    }
  }

  const emptyText = () => state.query().trim()
    ? 'No side chat matches.'
    : 'No side chats yet. Select some text and choose Ask in Side Chat.'

  return (
    <section ref={root} class={css.root} aria-label="Side Chats" data-testid="side-chats-tab">
      <Show when={!narrow() || !selected()}>
        <header class={css.header}>
          <h2 class={css.title} classList={{ [css.titleNarrow]: narrow() }}>Side Chats</h2>
          <input
            ref={searchElement}
            type="search"
            class={css.search}
            classList={{ [css.searchNarrow]: narrow() }}
            aria-label="Search side chats"
            placeholder="Search side chats…"
            value={state.query()}
            data-testid="side-chats-search"
            onInput={event => state.setQuery(event.currentTarget.value)}
          />
          <PillGroup label="Side chat scope" options={SCOPES} selectedKey={state.scope()} onSelect={state.setScope} small />
        </header>
      </Show>
      <div class={css.panes}>
        <div
          ref={listElement}
          class={css.list}
          classList={{ [css.narrowPane]: narrow(), [css.hiddenPane]: narrow() && selected() !== undefined }}
          style={narrow() ? undefined : { width: `${shownListWidth()}px` }}
          data-testid="side-chats-list"
        >
          <ul class={css.rows} aria-label="Side Chats">
            <For each={keys()}>{key => <li><Row key={key} /></li>}</For>
          </ul>
          <Show when={catalog.hasMore()}>
            <button type="button" class={`outline small ${css.loadMore}`} data-testid="side-chats-load-more" onClick={catalog.loadMore}>Load More</button>
          </Show>
          <Show when={catalog.entries().length === 0}>
            <Show
              when={catalog.loading()}
              fallback={<Show when={catalog.failures().length === 0}><p class={css.message} data-testid="side-chats-empty">{emptyText()}</p></Show>}
            >
              <p class={css.message} role="status">Loading side chats…</p>
            </Show>
          </Show>
          <For each={catalog.failures()}>
            {worker => (
              <div class={css.failure} role="alert" data-testid="side-chats-failure">
                <span>{`Could not load the side chats of ${worker.name}. ${worker.error}`}</span>
                <button type="button" class="outline small" onClick={() => catalog.retry(worker.workerId)}>Retry</button>
              </div>
            )}
          </For>
          <Show when={catalog.offline().length > 0}>
            <p class={css.message} data-testid="side-chats-offline">{`Offline: ${catalog.offline().map(worker => worker.name).join(', ')}`}</p>
          </Show>
        </div>
        <Show when={!narrow()}>
          <PaneSplitter
            aria-label="Width of the list"
            width={shownListWidth()}
            min={MIN_LIST_WIDTH}
            max={maxListWidth()}
            onWidthChange={setListWidth}
            onCommit={next => void localStorageSet(KEY_SIDE_CHATS_LIST_WIDTH, next)}
          />
        </Show>
        <div
          ref={detailElement}
          class={css.detail}
          classList={{ [css.narrowPane]: narrow(), [css.hiddenPane]: narrow() && selected() === undefined }}
          tabIndex={-1}
          data-testid="side-chats-detail"
        >
          <Show when={selected()} keyed fallback={<p class={css.message}>Select a side chat to read it.</p>}>
            {ref => (
              <>
                <header class={css.detailHeader} classList={{ [css.detailHeaderNarrow]: narrow() }}>
                  <Show when={narrow()}>
                    <button type="button" class={`ghost small ${css.labeled}`} data-testid="side-chats-back" onClick={back}>
                      <Icon icon={ArrowLeft} size="sm" />
                      Back to Side Chats
                    </button>
                  </Show>
                  <div class={css.detailTitle} classList={{ [css.detailTitleNarrow]: narrow() }}>
                    <ClippedText text={detailTitle()} />
                    <span class="badge compact" data-variant="secondary">Read-only</span>
                  </div>
                  <div class={css.detailActions}>
                    <Show when={host && showLabel()}>
                      {label => (
                        <button type="button" class={`outline small ${css.labeled}`} data-testid="side-chats-show-source" onClick={() => host!.showSource(ref.chatId)}>
                          <Show when={!narrow()}><Icon icon={ExternalLink} size="sm" /></Show>
                          {label()}
                        </button>
                      )}
                    </Show>
                    <IconButton icon={Trash} size="sm" title="Delete Side Chat…" data-testid="side-chats-delete" onClick={() => setDeleting(ref)} />
                  </div>
                </header>
                <div class={css.detailBody}>
                  <SideChatView chatId={ref.chatId} variant="tab" askRefusal={askRefusal()} focusHost={() => detailElement?.focus()} />
                  <Show when={conversation()?.deleted}>
                    <button
                      type="button"
                      class={`outline small ${css.loadMore}`}
                      data-testid="side-chats-discard-deleted"
                      onClick={() => {
                        state.setSelected(undefined)
                        store.remove(ref.chatId)
                      }}
                    >
                      Discard
                    </button>
                  </Show>
                </div>
              </>
            )}
          </Show>
        </div>
      </div>
      <Show when={deleting()} keyed>
        {ref => (
          <ConfirmDialog
            title="Delete Side Chat"
            confirmLabel="Delete"
            danger
            busy={deletePending()}
            onConfirm={() => void deleteChat(ref)}
            onCancel={() => setDeleting(undefined)}
            data-testid="side-chats-delete-dialog"
            confirmTestId="side-chats-delete-confirm"
          >
            <p>This deletes the questions and the answers of this side chat from the Worker. You cannot undo this.</p>
          </ConfirmDialog>
        )}
      </Show>
    </section>
  )
}
