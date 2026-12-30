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
import Trash from 'lucide-solid/icons/trash'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, useContext } from 'solid-js'
import { toReviewDraftAttachments } from '~/components/chat/attachments'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { isPillOptions } from '~/components/common/pillOptions'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { pluralize } from '~/lib/plural'
import { isEscapeBlockedByFocus } from '~/lib/textInputBehavior'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { DraftCommentEditor } from './DraftCommentEditor'
import * as styles from './DraftCommentsDrawer.css'
import {
  formatCommentRangeLabel,
  InlineCommentAttachments,
  triggerAttachmentDownload,
} from './InlineCommentAnnotation'
import { TargetAgentPicker } from './TargetAgentPicker'

export type DraftSourceCategory = 'all' | 'files' | 'artifacts' | 'chat'

function categoryOf(entry: WorkspaceDraftComment): Exclude<DraftSourceCategory, 'all'> {
  const target = entry.comment.anchor?.target
  if (target?.case === 'artifact')
    return 'artifacts'
  if (target?.case === 'chatMessage')
    return 'chat'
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
    default:
      return 'Comment'
  }
}

function groupInfoOf(entry: WorkspaceDraftComment): { key: string, title: string, category: Exclude<DraftSourceCategory, 'all'> } {
  const target = entry.comment.anchor?.target
  switch (target?.case) {
    case 'fileDiff':
      return { key: `file:${entry.workerId}:${target.value.filePath}`, title: target.value.filePath, category: 'files' }
    case 'fileLines':
      return { key: `file:${entry.workerId}:${target.value.filePath}`, title: target.value.filePath, category: 'files' }
    case 'fileQuote':
      return { key: `file:${entry.workerId}:${target.value.filePath}`, title: target.value.filePath, category: 'files' }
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

  const allDrafts = createMemo(() => draftComments?.allDrafts() ?? [])

  const categoryCounts = createMemo(() => {
    let files = 0
    let artifacts = 0
    let chat = 0
    for (const entry of allDrafts()) {
      const cat = categoryOf(entry)
      if (cat === 'files')
        files++
      else if (cat === 'artifacts')
        artifacts++
      else
        chat++
    }
    return { all: allDrafts().length, files, artifacts, chat }
  })

  // Reset active filter to 'all' if the filtered category becomes empty.
  createEffect(() => {
    const active = category()
    const counts = categoryCounts()
    if (active !== 'all' && counts[active] === 0)
      setCategory('all')
  })

  const filterOptions = createMemo<PillOptions<DraftSourceCategory> | undefined>(() => {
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
    return opts.length > 1 && isPillOptions(opts) ? opts : undefined
  })

  const filteredDrafts = createMemo(() => {
    const active = category()
    if (active === 'all')
      return allDrafts()
    return allDrafts().filter(entry => categoryOf(entry) === active)
  })

  const groupedDrafts = createMemo(() => {
    const groups = new Map<string, { key: string, title: string, category: Exclude<DraftSourceCategory, 'all'>, items: WorkspaceDraftComment[] }>()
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
    return [...groups.values()]
  })

  const resolvedTarget = createMemo(() => draftComments?.resolvedTargetAgent())
  const offlineWorkers = createMemo(() => draftComments?.offlineDraftWorkers() ?? [])
  const unsupportedWarnings = createMemo(() => {
    const target = resolvedTarget()
    if (!draftComments || !target)
      return []
    return draftComments.unsupportedAttachmentsFor(target, filteredDrafts())
  })

  const sendDisabledReason = createMemo<string | undefined>(() => {
    if (props.workspaceArchived)
      return 'Unarchive this workspace to send comments.'
    if (filteredDrafts().length === 0)
      return 'No draft comments to send.'
    if (!resolvedTarget())
      return 'No writable agent in this workspace.'
    const offlineIds = new Set(offlineWorkers().map(w => w.workerId))
    const blocked = filteredDrafts().find(entry => offlineIds.has(entry.workerId))
    if (blocked) {
      const info = offlineWorkers().find(w => w.workerId === blocked.workerId)
      return `${info?.workerName || blocked.workerId} is offline.`
    }
    return undefined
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

  const handlePreviewExisting = async (entry: WorkspaceDraftComment, att: ReviewDraftAttachment) => {
    if (!draftComments)
      return
    const full = await draftComments.getAttachment(entry.workerId, entry.comment.id, att.id)
    if (full)
      triggerAttachmentDownload(full)
  }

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
    try {
      const count = await draftComments.sendDrafts(target, ids)
      if (count > 0)
        showInfoToast(`Sent ${pluralize(count, 'draft comment')} to ${target.title}.`)
      if (!pinned())
        props.onClose()
    }
    catch (err) {
      showWarnToast('Cannot send draft comments', err)
    }
  }

  const handleEditSubmit = async (
    entry: WorkspaceDraftComment,
    result: { body: string, newAttachments: readonly FileAttachment[], keepAttachmentIds: string[] },
  ) => {
    if (!draftComments)
      return
    setBusyId(entry.comment.id)
    setEditError(undefined)
    try {
      await draftComments.updateComment(entry.workerId, {
        comment: {
          id: entry.comment.id,
          workspaceId: entry.comment.workspaceId,
          repoRoot: entry.comment.repoRoot,
          branchName: entry.comment.branchName,
          anchor: entry.comment.anchor,
          quotedHunk: entry.comment.quotedHunk,
          body: result.body,
          attachments: toReviewDraftAttachments(result.newAttachments),
        },
        keepAttachmentIds: result.keepAttachmentIds,
      })
      setEditingId(undefined)
    }
    catch (err) {
      setEditError(err instanceof Error ? err.message : 'Failed to save comment.')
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
            {opts => (
              <PillGroup
                label="Filter Draft Comments"
                options={opts()}
                selectedKey={category()}
                onSelect={setCategory}
                small
                subtle
              />
            )}
          </Show>
        </header>

        <div class={styles.drawerBody} data-testid="draft-comments-drawer-list">
          <Show
            when={groupedDrafts().length > 0}
            fallback={(
              <div class={styles.emptyState} data-testid="draft-comments-drawer-empty">
                <p>No draft comments in this workspace yet.</p>
                <p>Select code, prose, an artifact, or a chat message and choose Comment to add one.</p>
              </div>
            )}
          >
            <For each={groupedDrafts()}>
              {group => (
                <section class={styles.groupSection} data-testid="draft-comments-group">
                  <div class={styles.groupHeading}>
                    <Icon
                      icon={group.category === 'files'
                        ? FileCode
                        : group.category === 'artifacts'
                          ? FileText
                          : MessageSquare}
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
                              onPreviewExistingAttachment={att => void handlePreviewExisting(entry, att)}
                              onCancel={() => {
                                setEditingId(undefined)
                                setEditError(undefined)
                              }}
                              onSubmit={result => void handleEditSubmit(entry, result)}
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
              drafts={filteredDrafts()}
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
