import type { Component, JSX } from 'solid-js'
import type { SideChatMachine } from './SideChatSettingsMenus'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { DraftCommentSubmitPayload } from '~/components/review/DraftCommentEditor'
import type { SideChatAgent } from '~/components/shell/sideChatTarget'
import type { SideChatSource, SideChatTurn } from '~/generated/proto/leapmux/v1/agent_pb'
import type { CompletionConfig } from '~/lib/completion/types'
import type { SideChatCommentDraft, SideChatConversation } from '~/stores/sideChats.store'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronUp from 'lucide-solid/icons/chevron-up'
import ClipboardPaste from 'lucide-solid/icons/clipboard-paste'
import Copy from 'lucide-solid/icons/copy'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import MessageSquarePlus from 'lucide-solid/icons/message-square-plus'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, For, Match, on, onCleanup, onMount, Show, Switch, untrack, useContext } from 'solid-js'
import { toReviewDraftAttachments } from '~/components/chat/attachments'
import { distFromBottom } from '~/components/chat/chatScrollGeometry'
import { createEditorBinding } from '~/components/chat/markdownEditor/editorBinding'
import { MarkdownEditor } from '~/components/chat/markdownEditor/MarkdownEditor'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { formatDuration } from '~/components/chat/rendererUtils'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { selectionActionTitle } from '~/components/common/selectionDestination'
import { showInfoToast } from '~/components/common/Toast'
import { focusWithoutTooltip, Tooltip } from '~/components/common/Tooltip'
import { DraftCommentEditor } from '~/components/review/DraftCommentEditor'
import { discardBar } from '~/components/review/DraftCommentEditor.css'
import { AnchorMovedBadge, formatAnchorRangeLabel } from '~/components/review/InlineCommentAnnotation'
import { TargetAgentPicker } from '~/components/review/TargetAgentPicker'
import { NO_SIDE_CHAT_AGENT } from '~/components/shell/sideChatTarget'
import { SIDE_CHAT_EXCERPT_MAX_BYTES } from '~/generated/contracts/side-chat'
import { SideChatSourceKind, SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { copyTextToClipboard } from '~/lib/clipboard'
import { extractFileAnchor } from '~/lib/draftCommentFileAnchor'
import { formatBytes } from '~/lib/formatBytes'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { isAbsolute } from '~/lib/paths'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { conversationOrigin, runningTurn, SIDE_CHAT_DELETED, useSideChats } from '~/stores/sideChats.store'
import * as css from './SideChatCard.css'
import { SideChatHostContext } from './sideChatHost'
import { sideChatSettingsLabels, SideChatSettingsMenus } from './SideChatSettingsMenus'
import { sideChatAnchor, sideChatIcon, sideChatLocation, sideChatPreview } from './sideChatSource'
import { SideChatSteps } from './SideChatSteps'

/** How far from the end the reader can be while the newest text still stays in view. */
const AT_END_PX = 80

/** Where the conversation shows. It decides the source, the picker, and the place of the button. */
export type SideChatVariant = 'inline' | 'floating' | 'composer' | 'tab'

/** The state and the actions of one conversation, for its card and for the tab. */
function useConversation(chatId: () => string) {
  const store = useSideChats()
  const conversation = createMemo(() => store.get(chatId()))
  return { store, conversation }
}

function SourceView(props: { source: SideChatSource, variant: SideChatVariant, anchorMoved: boolean | undefined }): JSX.Element {
  const anchor = () => sideChatAnchor(props.source)
  const isCode = () => ['fileDiff', 'fileLines', 'terminal'].includes(anchor()?.target.case ?? '')
  return (
    <Show when={props.source.subject.case !== 'unanchored' || props.source.subject.value.kind !== SideChatSourceKind.BTW}>
      <Show
        // The lines above an inline card show the excerpt, until they hold another text.
        when={props.variant === 'inline' && !props.anchorMoved && anchor()}
        fallback={(
          <div class={css.source} data-testid="side-chat-source">
            <div class={css.sourceLocation}>
              <Icon icon={sideChatIcon(props.source)} size="sm" />
              <ClippedText text={sideChatLocation(props.source)} focusWhenClipped />
            </div>
            <Show when={sideChatPreview(props.source)}>
              {text => <div class={css.excerpt} classList={{ [css.excerptCode]: isCode() }}>{text()}</div>}
            </Show>
          </div>
        )}
      >
        {code => <span class={`badge compact ${css.sourceBadge}`} data-variant="secondary" data-testid="side-chat-source">{formatAnchorRangeLabel(code())}</span>}
      </Show>
      <Show when={props.source.excerptTruncated}>
        <div class={css.note}>{`Only the first ${formatBytes(SIDE_CHAT_EXCERPT_MAX_BYTES)} are included.`}</div>
      </Show>
    </Show>
  )
}

/** A question is Markdown, because the user writes it in a Markdown editor. */
function Question(props: { text: string }): JSX.Element {
  return <div class={css.question} data-testid="side-chat-question"><MarkdownText text={props.text} /></div>
}

function TurnView(props: {
  conversation: SideChatConversation
  turn: SideChatTurn
  machine: SideChatMachine
  agents: readonly SideChatAgent[]
  /** The composer that takes an answer. */
  destination: SelectionDestination | undefined
  /** Why nobody can answer a question now. */
  refusal: string | undefined
  onToggleSteps: () => void
}): JSX.Element {
  const store = useSideChats()
  const host = useContext(SideChatHostContext)
  const draftComments = useContext(DraftCommentsContext)
  const running = () => props.turn.state === SideChatTurnState.RUNNING
  const commentRefusal = () => {
    const workspaceId = props.conversation.workspaceId ?? ''
    if (host?.isWorkspaceArchived(workspaceId))
      return 'Unarchive this workspace to comment.'
    // The Worker would keep the comment, but no list would ever show it.
    if (host && !host.isWorkspaceWritable(workspaceId))
      return 'The workspace of this side chat was deleted.'
    return props.conversation.commentDraft ? 'Finish the open comment first.' : undefined
  }
  const labels = createMemo(() => sideChatSettingsLabels(props.machine, { provider: props.turn.agentProvider, options: props.turn.options }))
  /** The provider shows only when the reader cannot expect it from the agent. */
  const isOtherProvider = createMemo(() => props.agents.find(agent => agent.agentId === props.turn.agentId)?.agentProvider !== props.turn.agentProvider)
  const meta = () => [
    labels().model || props.turn.agentTitle,
    labels().effort,
    formatDuration(Number(props.turn.durationMs)),
    ...(props.turn.state === SideChatTurnState.STOPPED ? ['Stopped'] : []),
  ].filter(Boolean).join(' · ')
  return (
    <div class={css.turn} data-testid="side-chat-turn">
      <Question text={props.turn.question} />
      <SideChatSteps
        chatId={props.conversation.id}
        workerId={props.conversation.workerId ?? ''}
        turn={props.turn}
        onToggle={props.onToggleSteps}
      />
      {/* `aria-busy` holds the announcement back until the turn ends. */}
      <div class={css.answer} aria-live="polite" aria-busy={running()} data-testid="side-chat-answer">
        <Show when={props.turn.answer}>
          {text => <MarkdownText text={text()} />}
        </Show>
        <Show when={props.turn.state === SideChatTurnState.FAILED}>
          <p class={css.failure} data-testid="side-chat-failure">{props.turn.failure}</p>
        </Show>
      </div>
      <Show when={!running()}>
        <div class={css.turnFooter}>
          <Show when={isOtherProvider()}>
            <Tooltip text={agentProviderLabel(props.turn.agentProvider)} ariaLabel>
              <span class={css.provider} role="img" data-testid="side-chat-turn-provider"><AgentProviderIcon provider={props.turn.agentProvider} size={14} /></span>
            </Tooltip>
          </Show>
          <span data-testid="side-chat-turn-meta">{meta()}</span>
          <div class={css.turnActions}>
            <Show when={props.turn.answer}>
              <IconButton icon={Copy} size="sm" title="Copy" data-testid="side-chat-copy" onClick={() => void copyTextToClipboard(props.turn.answer)} />
              <IconButton
                icon={ClipboardPaste}
                size="sm"
                title={selectionActionTitle('Paste into Chat', props.destination?.title)}
                aria-label="Paste into Chat"
                state={props.destination ? IconButtonState.Enabled : IconButtonState.Disabled}
                aria-description={props.destination ? undefined : 'No composer can take the answer now.'}
                data-testid="side-chat-paste"
                onClick={() => props.destination?.insert(props.turn.answer)}
              />
              <Show when={draftComments && sideChatAnchor(props.conversation.source)}>
                <IconButton
                  icon={MessageSquarePlus}
                  size="sm"
                  title={commentRefusal() ?? 'Add as Comment'}
                  aria-label="Add as Comment"
                  state={commentRefusal() === undefined ? IconButtonState.Enabled : IconButtonState.Disabled}
                  data-testid="side-chat-comment"
                  onClick={() => store.startCommentDraft(props.conversation.id, { turnId: props.turn.id, body: props.turn.answer })}
                />
              </Show>
            </Show>
            <Show when={props.turn.state === SideChatTurnState.FAILED}>
              <Tooltip text={props.refusal}>
                <button
                  type="button"
                  class="outline small"
                  disabled={props.conversation.sent !== undefined || runningTurn(props.conversation) !== undefined || props.conversation.deleted || props.refusal !== undefined}
                  data-testid="side-chat-retry-turn"
                  onClick={() => store.askAgain(props.conversation.id, props.turn.id)}
                >
                  Retry
                </button>
              </Tooltip>
            </Show>
          </div>
        </div>
      </Show>
    </div>
  )
}

function CommentEditor(props: { conversation: SideChatConversation, draft: SideChatCommentDraft }): JSX.Element {
  const store = useSideChats()
  const draftComments = useContext(DraftCommentsContext)
  const save = async ({ body, newAttachments }: DraftCommentSubmitPayload): Promise<boolean> => {
    const { conversation: { source, workspaceId, id }, draft } = props
    const anchor = sideChatAnchor(source)
    if (!draftComments || !source || !anchor)
      return false
    // The Worker finds the repository and the branch from this path. It refuses it beside an absolute file.
    const file = extractFileAnchor({ anchor })
    const checkout = file && !isAbsolute(file.filePath) ? file.workingDir : undefined
    await draftComments.addComment(source.workerId, {
      ...(checkout ? { path: checkout } : {}),
      comment: {
        workspaceId: workspaceId ?? '',
        anchor,
        quotedHunk: source.excerpt,
        body,
        attachments: toReviewDraftAttachments(newAttachments),
      },
    })
    store.endCommentDraft(id, draft)
    showInfoToast('Saved as a draft comment.')
    return true
  }
  return (
    <DraftCommentEditor
      mode="create"
      comment={props.draft.comment}
      onSubmit={save}
      onCancel={() => store.endCommentDraft(props.conversation.id, props.draft)}
      completionTarget={() => ({ workerId: props.conversation.source?.workerId, workspaceId: props.conversation.workspaceId })}
    />
  )
}

/** The question field: the first question and each follow-up. */
function QuestionEditor(props: {
  conversation: SideChatConversation
  variant: SideChatVariant
  shouldFocus: () => boolean
  onAsk: () => boolean
}): JSX.Element {
  const store = useSideChats()
  // The editor reports its text again while it unmounts. Solid must not read a prop then: the prop depends on the
  // part that goes away, and Solid would start to clean that part a second time.
  const chatId = untrack(() => props.conversation.id)
  const binding = createEditorBinding({
    value: () => props.conversation.question,
    onChange: markdown => store.setQuestion(chatId, markdown),
  })
  const completion: CompletionConfig = {
    triggers: ['mention', 'emoji', 'character'],
    getTarget: () => {
      const target = store.target(props.conversation.id)
      return {
        workerId: target?.workerId,
        agentId: target?.agentId,
        workingDir: target?.workingDir,
        additionalDirs: target?.additionalDirs,
        workspaceId: props.conversation.workspaceId,
      }
    },
    placement: untrack(() => props.variant) === 'composer' ? 'above' : 'below',
  }
  const first = () => !props.conversation.saved
  return (
    <div class={css.editor}>
      <MarkdownEditor
        surface="side-chat"
        ariaLabel={first() ? 'Question' : 'Follow-up question'}
        placeholder={first() ? 'Ask about this…' : 'Ask a follow-up…'}
        initialMarkdown={props.conversation.question}
        maxHeight={160}
        disabled={props.conversation.deleted}
        disabledPlaceholder={SIDE_CHAT_DELETED}
        suppressAutoFocus={() => !props.shouldFocus()}
        completion={completion}
        onMarkdownChange={binding.onMarkdownChange}
        onDocChange={binding.onDocChange}
        onSend={(markdown) => {
          store.setQuestion(props.conversation.id, markdown)
          return props.onAsk()
        }}
        imperative={{
          contentRef: binding.contentRef,
          readRef: binding.readRef,
        }}
      />
    </div>
  )
}

/** One conversation without the header of a card: the source, the turns, and the editor. */
export const SideChatView: Component<{
  chatId: string
  variant: SideChatVariant
  /** Whether the lines above an inline card no longer hold the text that the chat is about. */
  anchorMoved?: boolean | undefined
  /** Takes the focus from a part that goes away, such as the editor after a question went out. */
  focusHost?: () => void
  /** Whether the editor takes the focus when it mounts. */
  shouldFocus?: () => boolean
  /** Why nobody can ask here. It replaces the editor. */
  askRefusal?: string | undefined
}> = (props) => {
  const { store, conversation } = useConversation(() => props.chatId)
  let scrollEl: HTMLDivElement | undefined
  let root: HTMLDivElement | undefined
  /** What held the focus after the last question went out. */
  let focusAfterAsk: Element | null = null

  const ask = () => {
    const asked = store.ask(props.chatId)
    // The editor goes away with the question, and the focus must stay in the card for Escape.
    if (asked) {
      props.focusHost?.()
      focusAfterAsk = document.activeElement
    }
    return asked
  }
  const turnCount = () => conversation()?.chat?.turns.length ?? 0
  /** Whether a new editor takes the focus. After an answer, it takes the focus only from where the question left it. */
  const shouldFocusEditor = () => {
    const active = document.activeElement
    return props.shouldFocus?.() === true
      || (turnCount() > 0 && root?.contains(active) === true)
      || (focusAfterAsk !== null && active === focusAfterAsk)
  }
  const machine = useAvailableProviders(() => conversation()?.workerId ?? store.target(props.chatId)?.workerId ?? '')
  const settings = createMemo(() => store.settings(props.chatId))
  const refusal = createMemo(() => store.askRefusal(props.chatId))
  const agents = createMemo(() => store.agents(props.chatId))
  const target = createMemo(() => store.target(props.chatId))
  const resolveDestination = useContext(ContextSelectionComposer)
  /** The composer that takes an answer. */
  const destination = createMemo(() => {
    const current = conversation()
    if (!current)
      return undefined
    const origin = conversationOrigin(current)
    return resolveDestination?.({ ...origin, workerId: origin.workerId ?? current.workerId })
  })
  const busy = () => {
    const current = conversation()
    return current !== undefined && (current.sent !== undefined || runningTurn(current) !== undefined)
  }

  // The newest text stays in view while the reader is at the end, and a new question always comes into view. The
  // text grows after the store changes, because a worker renders the Markdown, so the size tells when to scroll.
  let atEnd = true
  const scrollToEnd = () => {
    if (scrollEl && atEnd)
      scrollEl.scrollTop = scrollEl.scrollHeight
  }
  const onScroll = () => {
    if (scrollEl)
      atEnd = distFromBottom(scrollEl) < AT_END_PX
  }
  const observer = createRafResizeObserver(scrollToEnd)
  onCleanup(() => observer?.disconnect())
  // The number stays the same when a turn takes the place of its question.
  const askedCount = createMemo(() => turnCount() + (conversation()?.sent ? 1 : 0))
  createEffect(on(askedCount, () => {
    atEnd = true
    queueMicrotask(scrollToEnd)
  }, { defer: true }))

  const picker = () => (
    <Show when={props.variant !== 'composer'}>
      <TargetAgentPicker
        agents={agents()}
        value={target()?.agentId}
        onChange={agentId => store.setAgent(props.chatId, agentId)}
        label="Side Chat Agent"
        prefix="About:"
        hideBranch
        emptyLabel="No agent"
        disabled={busy()}
        disabledReason={agents().length === 0 ? NO_SIDE_CHAT_AGENT : undefined}
        testId="side-chat-agent"
      />
    </Show>
  )
  const menus = () => (
    <Show when={target()}>
      <div class={css.menus}>
        <SideChatSettingsMenus
          machine={machine}
          workerId={target()?.workerId}
          settings={settings()}
          onChange={choice => store.setChoice(props.chatId, choice)}
        />
      </div>
    </Show>
  )
  // It takes the accessor, because a value would build new buttons, without the focus, for each typed character.
  const askActions = (current: () => SideChatConversation) => (
    <div class={css.footerActions}>
      <Show when={!current().saved}>
        <button
          type="button"
          class="outline small"
          data-testid="side-chat-cancel"
          onClick={() => store.requestClose(props.chatId)}
        >
          Cancel
        </button>
      </Show>
      <Tooltip text={refusal()}>
        <button
          type="button"
          class="small"
          disabled={!current().question.trim() || refusal() !== undefined || current().deleted}
          data-testid="side-chat-ask"
          onClick={ask}
        >
          Ask
        </button>
      </Tooltip>
    </div>
  )

  return (
    <Show when={conversation()}>
      {current => (
        <div class={css.view} ref={root}>
          <div
            class={css.scroll}
            classList={{ [css.scrollFill]: props.variant === 'floating' || props.variant === 'tab' }}
            ref={scrollEl}
            onScroll={onScroll}
            data-testid="side-chat-scroll"
          >
            <div class={css.scrollContent} ref={element => observer?.observe(element)}>
              <Show when={current().source} fallback={<Show when={!current().failure}><div class={css.note} role="status">Loading the side chat…</div></Show>}>
                {source => <SourceView source={source()} variant={props.variant} anchorMoved={props.anchorMoved} />}
              </Show>
              <For each={current().chat?.turns.map(turn => turn.id) ?? []}>
                {id => (
                  <Show when={current().chat?.turns.find(turn => turn.id === id)}>
                    {turn => (
                      <TurnView
                        conversation={current()}
                        turn={turn()}
                        machine={machine}
                        agents={agents()}
                        destination={destination()}
                        refusal={refusal()}
                        onToggleSteps={() => { atEnd = false }}
                      />
                    )}
                  </Show>
                )}
              </For>
              <Show when={current().sent}>
                {sent => (
                  <div class={css.turn} data-testid="side-chat-sent">
                    <Question text={sent().request.question} />
                    <Show when={sent().state !== 'unknown'}>
                      <div class={css.note} role="status">Answering…</div>
                    </Show>
                  </div>
                )}
              </Show>
            </div>
          </div>
          <Show when={current().deleted}>
            <p class={css.failure} role="alert" data-testid="side-chat-deleted">{SIDE_CHAT_DELETED}</p>
          </Show>
          <Show when={current().failure}>
            {message => <p class={css.failure} role="alert" data-testid="side-chat-ask-failure">{message()}</p>}
          </Show>
          <Show when={current().discard}>
            <div class={discardBar} role="group" aria-label="Discard unsent text" data-testid="side-chat-discard-confirm">
              <span role="alert">Discard the unsent text?</span>
              <div class={css.footerActions}>
                <button type="button" class="outline small" data-testid="side-chat-keep-text" onClick={() => store.keepText(props.chatId)}>Keep Editing</button>
                <button type="button" class="small" data-testid="side-chat-discard" onClick={() => store.discardText(props.chatId)}>Discard</button>
              </div>
            </div>
          </Show>
          <Switch>
            <Match when={current().commentDraft} keyed>
              {draft => <CommentEditor conversation={current()} draft={draft} />}
            </Match>
            <Match when={current().sent?.state === 'unknown'}>
              <div class={css.notice}>
                <span class={css.failure} role="alert">The Worker did not confirm the question.</span>
                <button type="button" class="outline small" data-testid="side-chat-retry" onClick={() => store.retry(props.chatId)}>Retry</button>
              </div>
            </Match>
            <Match when={busy()}>
              <div class={css.footer}>
                {picker()}
                <div class={css.footerActions}>
                  <button
                    type="button"
                    class="outline small"
                    disabled={runningTurn(current()) === undefined}
                    data-testid="side-chat-stop"
                    onClick={() => void store.stop(props.chatId)}
                  >
                    Stop
                  </button>
                </div>
              </div>
            </Match>
            <Match when={props.askRefusal && !current().question.trim()}>
              <p class={css.note} data-testid="side-chat-ask-refusal">{props.askRefusal}</p>
            </Match>
            <Match when={current().source}>
              <div class={css.composer}>
                <QuestionEditor
                  conversation={current()}
                  variant={props.variant}
                  shouldFocus={shouldFocusEditor}
                  onAsk={ask}
                />
                <div class={css.footer}>
                  {picker()}
                  {menus()}
                  {askActions(current)}
                </div>
              </div>
            </Match>
          </Switch>
        </div>
      )}
    </Show>
  )
}

/** One side chat with the header of a card. */
export const SideChatCard: Component<{
  chatId: string
  variant: Exclude<SideChatVariant, 'tab'>
  /** Whether the lines above an inline card no longer hold the text that the chat is about. */
  anchorMoved?: boolean | undefined
  /** Takes the card away after the tab opened. Absent for a card inside another tab, which covers nothing of the new one. */
  onOpenedInTab?: (() => void) | undefined
}> = (props) => {
  const host = useContext(SideChatHostContext)
  const { store, conversation } = useConversation(() => props.chatId)
  let root: HTMLDivElement | undefined
  let heading: HTMLElement | undefined
  /** What had the focus before the card took it. */
  let previousFocus: Element | null = null

  const collapsed = () => conversation()?.card?.collapsed === true
  const firstQuestion = () => conversation()?.chat?.turns[0]?.question ?? conversation()?.sent?.request.question ?? conversation()?.question ?? ''
  const focusHost = () => heading?.focus()
  const close = () => void store.requestClose(props.chatId)
  const collapse = (next: boolean) => {
    store.collapse(props.chatId, next)
    focusHost()
  }
  const openInTab = async () => {
    const workerId = conversation()?.workerId
    if (!host || !workerId || !await host.openInTab(workerId, props.chatId) || !props.onOpenedInTab)
      return
    // The user is in the tab now, so the focus must not go back to where the card came from.
    previousFocus = null
    props.onOpenedInTab()
  }
  /** Both bodies of a file can hold this card, and a hidden one must not take the focus. */
  const isShown = () => root !== undefined && root.getClientRects().length > 0
  const shouldFocus = () => {
    if (!isShown())
      return false
    const active = document.activeElement
    if (!store.takeFocus(props.chatId))
      return root?.contains(active) === true
    previousFocus = active
    return true
  }
  /** Runs before the card leaves the document. The focus of a card that goes away would end on the page. */
  const returnFocus = () => {
    if (root?.contains(document.activeElement) && previousFocus instanceof HTMLElement && previousFocus.isConnected)
      focusWithoutTooltip(previousFocus, { preventScroll: true })
  }

  onMount(() => {
    // A question that is on its way has no editor to focus.
    if (conversation()?.sent && shouldFocus())
      focusHost()
  })

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || event.defaultPrevented || isImeKeyEvent(event) || hasOpenMenuPopover())
      return
    const current = conversation()
    if (!current)
      return
    const staysOpen = current.saved || current.sent !== undefined
    // The card has nothing to do for the key, and a dialog around it closes only with a key that nobody took.
    if (collapsed() && staysOpen && !current.discard)
      return
    event.preventDefault()
    event.stopPropagation()
    if (current.discard)
      store.keepText(props.chatId)
    else if (staysOpen)
      collapse(true)
    else
      close()
  }

  return (
    <Show when={conversation()}>
      <div
        ref={(element) => {
          root = element
          onCleanup(returnFocus)
        }}
        class={css.card}
        classList={{ [css.cardFloating]: props.variant === 'floating' }}
        role="group"
        aria-label="Side Chat"
        data-testid="side-chat-card"
        data-side-chat-id={props.chatId}
        data-inline-comment-overlay=""
        data-selection-skip=""
        data-no-tap-select=""
        onKeyDown={onKeyDown}
      >
        <header class={css.header} data-side-chat-header="">
          {/* A floating card moves with the arrow keys while its title has the focus. */}
          <strong
            ref={heading}
            class={css.title}
            tabIndex={props.variant === 'floating' ? 0 : -1}
            aria-description={props.variant === 'floating' ? 'Press the arrow keys to move the card, or Shift and an arrow key to resize it.' : undefined}
          >
            Side Chat
          </strong>
          <span class="badge compact" data-variant="secondary">Read-only</span>
          <Show when={props.anchorMoved}><AnchorMovedBadge /></Show>
          <Show when={collapsed()}>
            <ClippedText class={css.collapsedQuestion} text={firstQuestion()} />
          </Show>
          <div class={css.headerActions}>
            <IconButton
              icon={Maximize2}
              size="sm"
              title={conversation()?.saved ? 'Open in Side Chats' : 'Ask a question first.'}
              aria-label="Open in Side Chats"
              state={conversation()?.saved && host ? IconButtonState.Enabled : IconButtonState.Disabled}
              data-testid="side-chat-open-tab"
              onClick={() => void openInTab()}
            />
            <IconButton
              icon={collapsed() ? ChevronUp : ChevronDown}
              size="sm"
              title={collapsed() ? 'Expand Side Chat' : 'Collapse Side Chat'}
              aria-expanded={!collapsed()}
              data-testid="side-chat-collapse"
              onClick={() => collapse(!collapsed())}
            />
            <IconButton icon={X} size="sm" title="Close Side Chat" data-testid="side-chat-close" onClick={close} />
          </div>
        </header>
        <Show when={!collapsed() || conversation()?.discard}>
          <SideChatView chatId={props.chatId} variant={props.variant} anchorMoved={props.anchorMoved} focusHost={focusHost} shouldFocus={shouldFocus} />
        </Show>
      </div>
    </Show>
  )
}
