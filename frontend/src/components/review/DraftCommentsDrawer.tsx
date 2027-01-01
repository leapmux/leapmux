import type { Component } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import type { PillOptions, PillOptionSpec } from '~/components/common/pillOptions'
import type { ReviewDraftAttachment } from '~/generated/proto/leapmux/v1/git_pb'
import type { WorkspaceDraftComment } from '~/stores/draftComments.store'
import ArrowUpRight from 'lucide-solid/icons/arrow-up-right'
import FileCode from 'lucide-solid/icons/file-code'
import FileText from 'lucide-solid/icons/file-text'
import MessageSquare from 'lucide-solid/icons/message-square'
import Pencil from 'lucide-solid/icons/pencil'
import Pin from 'lucide-solid/icons/pin'
import PinOff from 'lucide-solid/icons/pin-off'
import Terminal from 'lucide-solid/icons/terminal'
import Trash from 'lucide-solid/icons/trash'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, useContext } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { isPillOptions } from '~/components/common/pillOptions'
import { SelectMenu } from '~/components/common/SelectMenu'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { fileAnchorGroupScope } from '~/lib/draftCommentFileAnchor'
import { pluralize } from '~/lib/plural'
import { isEscapeBlockedByFocus } from '~/lib/textInputBehavior'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import {
  getDraftSendDisabledReason,
  previewDraftAttachment,
  sendDraftsWithToast,
} from './draftCommentActions'
import { DraftCommentEditor } from './DraftCommentEditor'
import * as styles from './DraftCommentsDrawer.css'
import { draftTargetPickerProps } from './draftTargetAgent'
import {
  formatCommentRangeLabel,
  InlineCommentAttachments,
} from './InlineCommentAnnotation'
import { TargetAgentPicker } from './TargetAgentPicker'

export type DraftSourceCategory = 'all' | 'files' | 'artifacts' | 'chat' | 'terminal'

/** The filters as pills, or undefined when the drawer has more kinds of comments than a pill group holds. */
function pillsOf(options: readonly PillOptionSpec<DraftSourceCategory>[]): PillOptions<DraftSourceCategory> | undefined {
  return isPillOptions(options) ? options : undefined
}

const GROUP_ICONS = { files: FileCode, artifacts: FileText, chat: MessageSquare, terminal: Terminal } as const

function categoryOf(entry: WorkspaceDraftComment): Exclude<DraftSourceCategory, 'all'> {
  const target = entry.comment.anchor?.target
  if (target?.case === 'artifact')
    return 'artifacts'
  if (target?.case === 'chatMessage')
    return 'chat'
  if (target?.case === 'terminal')
    return 'terminal'
  return 'files'
}

function kindBadgeLabel(entry: WorkspaceDraftComment): string {
  const target = entry.comment.anchor?.target
  switch (target?.case) {
    case 'fileDiff':
      return 'Diff hunk'
    case 'fileLines':
      return 'Lines'
    case 'fileQuote':
      return 'Quote'
    case 'artifact':
      return 'Artifact'
    case 'chatMessage':
      return 'Chat'
    case 'terminal':
      return 'Terminal'
    default:
      return 'Comment'
  }
}

function groupInfoOf(entry: WorkspaceDraftComment): {
  key: string
  title: string
  scopeLabel?: string | undefined
  category: Exclude<DraftSourceCategory, 'all'>
} {
  const fileScope = fileAnchorGroupScope(entry.workerId, entry.comment)
  if (fileScope) {
    return {
      key: fileScope.key,
      title: fileScope.title,
      scopeLabel: fileScope.scopeLabel,
      category: 'files',
    }
  }
  const target = entry.comment.anchor?.target
  switch (target?.case) {
    case 'artifact':
      return {
        key: `artifact:${entry.workerId}:${target.value.artifactId}:${target.value.artifactRevisionId}`,
        title: `${target.value.artifactTitle} · v${target.value.artifactOrdinal.toString()}`,
        category: 'artifacts',
      }
    case 'chatMessage':
      return {
        key: `chat:${entry.workerId}:${target.value.agentId}`,
        title: target.value.agentTitle || target.value.agentId,
        category: 'chat',
      }
    case 'terminal':
      return {
        key: `terminal:${entry.workerId}:${target.value.terminalId}`,
        title: target.value.terminalTitle,
        category: 'terminal',
      }
    default:
      return { key: `other:${entry.workerId}`, title: 'Comments', category: 'files' }
  }
}

export interface DraftCommentsDrawerProps {
  open: boolean
  workspaceId: string
  workspaceArchived?: boolean | undefined
  mobile?: boolean | undefined
  onClose: () => void
  onJump: (entry: WorkspaceDraftComment) => void
  /** Optional predicate reporting whether a comment's anchor could no longer be resolved. */
  isAnchorMoved?: ((entry: WorkspaceDraftComment) => boolean) | undefined
}

export const DraftCommentsDrawer: Component<DraftCommentsDrawerProps> = (props) => {
  const draftComments = useContext(DraftCommentsContext)
  const [pinned, setPinned] = createSignal(false)
  const [category, setCategory] = createSignal<DraftSourceCategory>('all')
  const [editingId, setEditingId] = createSignal<string | undefined>(undefined)
  const [busyId, setBusyId] = createSignal<string | undefined>(undefined)
  const [editError, setEditError] = createSignal<string | undefined>(undefined)

  // Switching workspaces closes an unpinned drawer and resets inline edit state.
  createEffect(on(() => props.workspaceId, () => {
    setEditingId(undefined)
    setEditError(undefined)
    setCategory('all')
    if (props.open && !pinned())
      props.onClose()
  }, { defer: true }))

  // Dismiss on Escape when unpinned and no nested editor/input consumed it.
  createEffect(() => {
    if (!props.open || pinned())
      return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || isEscapeBlockedByFocus(event))
        return
      if (editingId() !== undefined)
        return
      event.preventDefault()
      props.onClose()
    }
    document.addEventListener('keydown', handleKeyDown)
    onCleanup(() => document.removeEventListener('keydown', handleKeyDown))
  })

  const allDrafts = createMemo(() => (props.open ? (draftComments?.allDrafts() ?? []) : []))

  const categoryCounts = createMemo(() => {
    const list = allDrafts()
    const counts = { all: list.length, files: 0, artifacts: 0, chat: 0, terminal: 0 }
    for (const entry of list)
      counts[categoryOf(entry)]++
    return counts
  })

  // Reset active filter to 'all' if the filtered category becomes empty while open.
  createEffect(() => {
    if (!props.open)
      return
    const active = category()
    const counts = categoryCounts()
    if (active !== 'all' && counts[active] === 0)
      setCategory('all')
  })

  const filterOptions = createMemo<PillOptionSpec<DraftSourceCategory>[] | undefined>(() => {
    if (!props.open)
      return undefined
    const counts = categoryCounts()
    const opts: PillOptionSpec<DraftSourceCategory>[] = [
      { key: 'all', label: `All (${counts.all})` },
    ]
    if (counts.files > 0)
      opts.push({ key: 'files', label: `Files (${counts.files})` })
    if (counts.artifacts > 0)
      opts.push({ key: 'artifacts', label: `Artifacts (${counts.artifacts})` })
    if (counts.chat > 0)
      opts.push({ key: 'chat', label: `Chat (${counts.chat})` })
    if (counts.terminal > 0)
      opts.push({ key: 'terminal', label: `Terminal (${counts.terminal})` })
    return opts.length > 1 ? opts : undefined
  })

  const filteredDrafts = createMemo(() => {
    if (!props.open)
      return []
    const active = category()
    if (active === 'all')
      return allDrafts()
    return allDrafts().filter(entry => categoryOf(entry) === active)
  })

  // Clear inline edit state if the edited comment leaves the visible filtered list.
  createEffect(() => {
    if (!props.open)
      return
    const id = editingId()
    if (id !== undefined && !filteredDrafts().some(entry => entry.comment.id === id)) {
      setEditingId(undefined)
      setEditError(undefined)
    }
  })

  const groupedDrafts = createMemo(() => {
    if (!props.open)
      return []
    const groups = new Map<string, {
      key: string
      title: string
      scopeLabel?: string | undefined
      category: Exclude<DraftSourceCategory, 'all'>
      items: WorkspaceDraftComment[]
    }>()
    for (const entry of filteredDrafts()) {
      const info = groupInfoOf(entry)
      const existing = groups.get(info.key)
      if (existing) {
        existing.items.push(entry)
      }
      else {
        groups.set(info.key, { ...info, items: [entry] })
      }
    }
    const list = [...groups.values()]
    const fileTitleCounts = new Map<string, number>()
    for (const g of list) {
      if (g.category === 'files')
        fileTitleCounts.set(g.title, (fileTitleCounts.get(g.title) ?? 0) + 1)
    }
    return list.map(g => (
      g.category === 'files' && g.scopeLabel && (fileTitleCounts.get(g.title) ?? 0) > 1
        ? { ...g, title: `${g.title} · ${g.scopeLabel}` }
        : g
    ))
  })

  const resolvedTarget = createMemo(() => (props.open ? draftComments?.resolvedTargetAgent() : undefined))
  const offlineWorkers = createMemo(() => (props.open ? (draftComments?.offlineDraftWorkers() ?? []) : []))
  const unsupportedWarnings = createMemo(() => {
    if (!props.open)
      return []
    const target = resolvedTarget()
    if (!draftComments || !target)
      return []
    return draftComments.unsupportedAttachmentsFor(target, category() === 'all' ? undefined : filteredDrafts())
  })

  const sendDisabledReason = createMemo<string | undefined>(() => {
    if (!props.open)
      return undefined
    return getDraftSendDisabledReason({
      workspaceArchived: props.workspaceArchived,
      drafts: filteredDrafts(),
      resolvedTarget: resolvedTarget(),
      offlineWorkers: offlineWorkers(),
    })
  })

  const handleDelete = async (entry: WorkspaceDraftComment) => {
    if (!draftComments || busyId())
      return
    setBusyId(entry.comment.id)
    try {
      await draftComments.deleteComment(entry.workerId, entry.comment.id)
      if (editingId() === entry.comment.id)
        setEditingId(undefined)
    }
    catch (err) {
      showWarnToast('Cannot delete the comment', err)
    }
    finally {
      setBusyId(undefined)
    }
  }

  const handlePreviewExisting = (entry: WorkspaceDraftComment, att: ReviewDraftAttachment) =>
    previewDraftAttachment(draftComments, entry.workerId, entry.comment.id, att)

  const handleJump = (entry: WorkspaceDraftComment) => {
    props.onJump(entry)
    if (props.mobile || !pinned())
      props.onClose()
  }

  const handleSend = async () => {
    const target = resolvedTarget()
    if (!draftComments || !target || sendDisabledReason() || draftComments.sending())
      return
    const ids = category() === 'all'
      ? undefined
      : filteredDrafts().map(e => e.comment.id)
    const count = await sendDraftsWithToast(draftComments, target, ids)
    if (count !== undefined && !pinned())
      props.onClose()
  }

  const handleEditSubmit = async (
    entry: WorkspaceDraftComment,
    result: { body: string, newAttachments: readonly FileAttachment[], keepAttachmentIds: string[] },
  ): Promise<boolean> => {
    if (!draftComments)
      return false
    setBusyId(entry.comment.id)
    setEditError(undefined)
    try {
      await draftComments.editComment(entry.workerId, entry.comment, result)
      setEditingId(undefined)
      return true
    }
    catch (err) {
      setEditError(err instanceof Error ? err.message : 'Failed to save comment.')
      return false
    }
    finally {
      setBusyId(undefined)
    }
  }

  return (
    <Show when={props.open}>
      <aside
        class={props.mobile ? styles.drawerMobile : styles.drawerDesktop}
        aria-label="Draft Comments"
        data-testid="draft-comments-drawer"
        data-pinned={pinned() ? 'true' : 'false'}
        data-inline-comment-overlay=""
        data-selection-skip=""
        data-no-tap-select=""
      >
        <header class={styles.drawerHeader}>
          <div class={styles.headerTopRow}>
            <h2 class={styles.headerTitle} data-testid="draft-comments-drawer-title">
              <span>{`Draft Comments (${allDrafts().length})`}</span>
            </h2>
            <div class={styles.headerActions}>
              <Show when={!props.mobile}>
                <IconButton
                  icon={pinned() ? PinOff : Pin}
                  size="sm"
                  title={pinned() ? 'Unpin Drawer' : 'Pin Drawer'}
                  aria-label={pinned() ? 'Unpin Drawer' : 'Pin Drawer'}
                  aria-pressed={pinned()}
                  data-testid="draft-drawer-pin"
                  onClick={() => setPinned(p => !p)}
                />
              </Show>
              <IconButton
                icon={X}
                size="sm"
                title="Close Draft Comments"
                aria-label="Close Draft Comments"
                data-testid="draft-drawer-close"
                onClick={() => props.onClose()}
              />
            </div>
          </div>
          <Show when={filterOptions()}>
            {options => (
              <Show
                when={pillsOf(options())}
                fallback={(
                  <SelectMenu
                    variant="field"
                    ariaLabel="Filter Draft Comments"
                    value={category()}
                    options={options().map(({ key, label }) => ({ value: key, label }))}
                    filter={false}
                    emptyLabel="No filters"
                    triggerTestId="draft-drawer-filter-trigger"
                    data-testid="draft-drawer-filter-menu"
                    onChange={value => setCategory(value as DraftSourceCategory)}
                  />
                )}
              >
                {pills => (
                  <PillGroup
                    label="Filter Draft Comments"
                    options={pills()}
                    selectedKey={category()}
                    onSelect={setCategory}
                    small
                    subtle
                  />
                )}
              </Show>
            )}
          </Show>
        </header>

        <div class={styles.drawerBody} data-testid="draft-comments-drawer-list">
          <Show
            when={groupedDrafts().length > 0}
            fallback={(
              <div class={styles.emptyState} data-testid="draft-comments-drawer-empty">
                <p>No draft comments in this workspace yet.</p>
                <p>Select code, prose, an artifact, a chat message, or terminal output and choose Comment to add one.</p>
              </div>
            )}
          >
            <For each={groupedDrafts()}>
              {group => (
                <section class={styles.groupSection} data-testid="draft-comments-group">
                  <div class={styles.groupHeading}>
                    <Icon
                      icon={GROUP_ICONS[group.category]}
                      size="xs"
                    />
                    <ClippedText text={group.title} />
                  </div>
                  <For each={group.items}>
                    {(entry) => {
                      const isEditing = () => editingId() === entry.comment.id
                      const moved = () => props.isAnchorMoved?.(entry) === true
                      return (
                        <article
                          class={styles.card}
                          data-testid="draft-drawer-card"
                          data-comment-id={entry.comment.id}
                        >
                          <div class={styles.cardHeader}>
                            <button
                              type="button"
                              class={styles.cardLocationButton}
                              data-testid="draft-drawer-location"
                              onClick={() => handleJump(entry)}
                            >
                              <ClippedText text={formatCommentRangeLabel(entry.comment)} />
                            </button>
                            <div class={styles.cardBadges}>
                              <span class="badge compact" data-variant="secondary">
                                {kindBadgeLabel(entry)}
                              </span>
                              <Show when={moved()}>
                                <span class="badge compact" data-variant="warning" data-testid="draft-drawer-anchor-moved">
                                  Anchor moved
                                </span>
                              </Show>
                            </div>
                            <div class={styles.cardActions}>
                              <IconButton
                                icon={ArrowUpRight}
                                size="sm"
                                title="Jump to Location"
                                aria-label="Jump to Location"
                                data-testid="draft-drawer-jump"
                                onClick={() => handleJump(entry)}
                              />
                              <Show when={!props.workspaceArchived && !isEditing()}>
                                <IconButton
                                  icon={Pencil}
                                  size="sm"
                                  title="Edit Comment"
                                  aria-label="Edit Comment"
                                  data-testid="draft-drawer-edit"
                                  state={busyId() === entry.comment.id ? IconButtonState.Disabled : IconButtonState.Enabled}
                                  onClick={() => {
                                    setEditError(undefined)
                                    setEditingId(entry.comment.id)
                                  }}
                                />
                              </Show>
                              <Show when={!props.workspaceArchived}>
                                <IconButton
                                  icon={Trash}
                                  size="sm"
                                  title="Delete Comment"
                                  aria-label="Delete Comment"
                                  data-testid="draft-drawer-delete"
                                  state={busyId() === entry.comment.id || draftComments?.sending() ? IconButtonState.Disabled : IconButtonState.Enabled}
                                  onClick={() => void handleDelete(entry)}
                                />
                              </Show>
                            </div>
                          </div>

                          <Show when={entry.comment.quotedHunk && !isEditing()}>
                            <pre class={styles.quoteExcerpt}>{entry.comment.quotedHunk}</pre>
                          </Show>

                          <Show when={isEditing() && editError()}>
                            {msg => <p class={styles.errorText} role="alert">{msg()}</p>}
                          </Show>

                          <Show
                            when={isEditing()}
                            fallback={(
                              <>
                                <div class={styles.cardBody} data-testid="draft-drawer-card-body">
                                  <MarkdownText text={entry.comment.body} />
                                </div>
                                <InlineCommentAttachments
                                  workerId={entry.workerId}
                                  commentId={entry.comment.id}
                                  attachments={entry.comment.attachments}
                                />
                              </>
                            )}
                          >
                            <DraftCommentEditor
                              mode="edit"
                              initialMarkdown={entry.comment.body}
                              existingAttachments={entry.comment.attachments}
                              submitting={busyId() === entry.comment.id}
                              completionTarget={() => ({
                                workerId: entry.workerId,
                                workspaceId: props.workspaceId,
                                agentId: resolvedTarget()?.agentId,
                                workingDir: resolvedTarget()?.workingDir,
                              })}
                              onPreviewExistingAttachment={att => handlePreviewExisting(entry, att)}
                              onCancel={() => {
                                setEditingId(undefined)
                                setEditError(undefined)
                              }}
                              onSubmit={result => handleEditSubmit(entry, result)}
                            />
                          </Show>
                        </article>
                      )
                    }}
                  </For>
                </section>
              )}
            </For>
          </Show>
        </div>

        <footer class={styles.drawerFooter}>
          <Show when={offlineWorkers().length > 0}>
            <div class={styles.warningBanner} role="status" data-testid="draft-drawer-offline-warning">
              <Icon icon={TriangleExclamationPoint} size="xs" />
              <span>
                {offlineWorkers()
                  .map(w => `${w.workerName} is offline (${pluralize(w.draftCount, 'draft')}). Reconnect to send its comments.`)
                  .join(' ')}
              </span>
            </div>
          </Show>
          <Show when={unsupportedWarnings().length > 0}>
            <div class={styles.warningBanner} role="status" data-testid="draft-drawer-attachment-warning">
              <Icon icon={TriangleExclamationPoint} size="xs" />
              <span>{unsupportedWarnings().join(' ')}</span>
            </div>
          </Show>
          <div class={styles.footerControls}>
            <TargetAgentPicker
              {...draftTargetPickerProps(draftComments, () => undefined, () => category() === 'all' ? undefined : filteredDrafts())}
              disabled={props.workspaceArchived || draftComments?.sending()}
              testId="draft-drawer-target-agent"
            />
            <Tooltip text={sendDisabledReason() ?? `Send to ${resolvedTarget()?.title}`}>
              <button
                type="button"
                class="small"
                aria-busy={draftComments?.sending()}
                disabled={sendDisabledReason() !== undefined || draftComments?.sending()}
                data-testid="draft-drawer-send"
                onClick={() => void handleSend()}
              >
                {`Send ${pluralize(filteredDrafts().length, 'Comment')}`}
              </button>
            </Tooltip>
          </div>
        </footer>
      </aside>
    </Show>
  )
}
