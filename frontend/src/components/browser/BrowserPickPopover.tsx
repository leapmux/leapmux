import type { Component } from 'solid-js'
import type { BrowserAgentDirectory, BrowserBindSuggestion } from './BrowserBindMenu'
import type { PaneRect, Size } from './browserGeometry'
import type { BrowserPick, BrowserSourceLocation } from '~/generated/proto/leapmux/v1/browser_pb'
import type { AgentInputDeliveryMode } from '~/lib/sendAgentInput'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import SendHorizontal from 'lucide-solid/icons/send-horizontal'
import X from 'lucide-solid/icons/x'
import { createMemo, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { formatPickElementLabel, sanitizePickUrlForDisplay } from '~/components/chat/model/browserPickBlock'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { selectionActionTitle } from '~/components/common/selectionDestination'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { useSideChatStarter } from '~/components/sidechat/sideChatStarter'
import { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { clamp } from '~/lib/clamp'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { BrowserBindMenu } from './BrowserBindMenu'
import * as styles from './BrowserPane.css'

/** The gap between the element and the popover, and between the popover and the page area's edge, in CSS px. */
const GAP_PX = 8

/** What the user asked to send. */
export interface PickSend {
  agentId: string
  note: string
  mode: AgentInputDeliveryMode | 'send'
}

/** Why a pick popover cannot bind or send in an archived workspace. */
const ARCHIVED_REASON = 'This workspace is archived. Unarchive it to use this browser.'

/** The element of a pick as the popover's first line states it: `button "Save changes"`. */
export function pickElementLine(pick: Pick<BrowserPick, 'role' | 'name'>): string {
  return formatPickElementLabel(pick.role, pick.name)
}

/** A source location as the popover states it: `src/settings/SaveBar.tsx:37`, or the file alone with no line. */
export function pickSourceLine(source: BrowserSourceLocation): string {
  return source.line > 0
    ? `${source.file}:${source.line}`
    : source.file
}

/**
 * Where the popover goes in the page area, in its CSS px: below the element,
 * else above it, else as low as it fits, and inside the area across. With no
 * element box, it goes at the top, centered.
 */
export function pickPopoverPlace(box: PaneRect | null, popover: Size, area: Size): { left: number, top: number } {
  const maxLeft = Math.max(GAP_PX, area.width - popover.width - GAP_PX)
  if (!box) {
    return {
      left: clamp((area.width - popover.width) / 2, GAP_PX, maxLeft),
      top: GAP_PX,
    }
  }
  const left = clamp(box.x, GAP_PX, maxLeft)
  const below = box.y + box.height + GAP_PX
  if (below + popover.height + GAP_PX <= area.height)
    return { left, top: below }
  const above = box.y - GAP_PX - popover.height
  if (above >= GAP_PX)
    return { left, top: above }
  return {
    left,
    top: Math.max(GAP_PX, area.height - popover.height - GAP_PX),
  }
}

export interface BrowserPickPopoverProps {
  pick: BrowserPick
  /** The Worker that runs the browser. */
  workerId: string
  /** The working directory of the Browser tab on that Worker. It finds an agent for a side chat while no agent is bound. */
  workingDir?: string | undefined
  /** The element's box in the page area's CSS px; null while no frame is drawn. */
  anchor: () => PaneRect | null
  /** The agent bound to the tab; `''` for none. The popover sends there until the user chooses another. */
  boundAgentId: string
  directory: BrowserAgentDirectory
  /** The To: menu's suggestions; empty when the tab has a binding. */
  suggestions: readonly BrowserBindSuggestion[]
  /** The To: menu opens. */
  onBindMenuOpen: () => void
  /**
   * Send the pick. Resolves once the pick waits in the agent's queue, and the
   * pane then closes the popover; rejects when it does not, and the popover
   * stays open for another try.
   */
  onSend: (send: PickSend) => Promise<void>
  /** Whether the workspace is archived (disables saving the pick crop and sending picks). */
  archived?: boolean | undefined
  /** Save the pick's element crop image as an artifact. */
  onSaveCrop?: ((pick: BrowserPick) => Promise<void>) | undefined
  /** Close without sending: Esc or the close button. */
  onDismiss: () => void
}

/**
 * The popover of a pick, at the element in the page area: the element line,
 * the source location, the crop, a note, the `To:` menu, and the buttons that
 * send the pick. Each button does a different thing:
 *
 * - While the chosen agent is idle: **Send**. The input queue delivers the
 *   pick at once.
 * - While the agent works: **Steer**, which takes the pick into the running
 *   turn, and **Queue**, which delivers it after the turn.
 *
 * It lives in the pane's page area, not in the top layer, so nothing outside
 * the pane closes it: a click in another tile, or a switch of the tab there,
 * leaves it open. It closes on a send, on Esc, and on a navigation of the
 * page, which the pane watches. A hidden pane hides it with the rest.
 */
export const BrowserPickPopover: Component<BrowserPickPopoverProps> = (props) => {
  let popover!: HTMLElement
  let note!: HTMLTextAreaElement
  const [noteEl, setNoteEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
  const [place, setPlace] = createSignal({ left: GAP_PX, top: GAP_PX })
  const [noteText, setNoteText] = createSignal('')
  // The agent that the user chose here. Until the user chooses, the popover
  // follows the binding, so a binding made elsewhere meanwhile takes effect.
  const [chosen, setChosen] = createSignal<string>()
  const [pendingMode, setPendingMode] = createSignal<PickSend['mode']>()
  const [savingCrop, setSavingCrop] = createSignal(false)
  const sending = () => pendingMode() !== undefined

  const selectedAgent = createMemo(() => {
    const id = chosen() ?? props.boundAgentId
    return id ? props.directory.agents().find(agent => agent.id === id) : undefined
  })
  const agentId = () => selectedAgent()?.id ?? ''
  const working = () => agentId() !== '' && props.directory.isWorking(agentId())
  const canSteer = () => agentId() !== '' && props.directory.canSteer(agentId())
  const showRunningActions = () => {
    const mode = pendingMode()
    return mode === undefined
      ? working()
      : mode !== 'send'
  }

  // The crop as an object URL, released with the popover.
  const cropUrl = createMemo(() => {
    const bytes = props.pick.cropPng
    if (bytes.length === 0 || typeof URL.createObjectURL !== 'function')
      return undefined
    const url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: 'image/png' }))
    onCleanup(() => URL.revokeObjectURL(url))
    return url
  })

  const sideChat = useSideChatStarter({
    workerId: () => props.workerId,
    label: () => {
      const address = sanitizePickUrlForDisplay(props.pick.url)
      return `${pickElementLine(props.pick)} on ${address ? `${address.host}${address.path}` : 'the page'}`
    },
    kind: SideChatSourceKind.BROWSER_ELEMENT,
    origin: () => ({ agentId: props.boundAgentId || undefined, workingDir: props.workingDir || undefined }),
  })
  /** The picked element in the viewport. An element without a box leaves the place of the popover. */
  const pickedRect = () => {
    const box = props.anchor()
    const area = popover.parentElement?.getBoundingClientRect()
    return box && area
      ? new DOMRect(area.left + box.x, area.top + box.y, box.width, box.height)
      : popover.getBoundingClientRect()
  }
  /** The side chat takes the note along. It gets no image, because a side chat has no attachments. */
  const askInSideChat = () => {
    const started = sideChat()?.start({
      excerpt: props.pick.block,
      question: noteText(),
      rect: pickedRect(),
      element: popover,
    })
    if (started)
      props.onDismiss()
  }

  const reposition = () => {
    const area = popover.parentElement?.getBoundingClientRect()
    if (!area)
      return
    const own = popover.getBoundingClientRect()
    setPlace(pickPopoverPlace(props.anchor(), own, area))
  }

  const send = async (mode: PickSend['mode']) => {
    const destination = agentId()
    if (props.archived || !destination || sending())
      return
    setPendingMode(mode)
    try {
      await props.onSend({
        agentId: destination,
        note: noteText(),
        mode,
      })
    }
    catch {
      // The pane told the user why; the popover stays for another try.
    }
    finally {
      setPendingMode(undefined)
    }
  }

  onMount(() => {
    reposition()
    const observer = createRafResizeObserver(reposition)
    if (popover.parentElement)
      observer?.observe(popover.parentElement)
    observer?.observe(popover)
    onCleanup(() => observer?.disconnect())
    note.focus({ preventScroll: true })
  })

  const noteCompletion = useTextareaCompletion({
    element: noteEl,
    value: noteText,
    setValue: setNoteText,
    config: () => ({
      triggers: ['mention', 'emoji', 'character'],
      getTarget: () => {
        const target = selectedAgent()
        return {
          workerId: target?.workerId || undefined,
          agentId: target?.id || undefined,
          workingDir: target?.workingDir || undefined,
          additionalDirs: target?.additionalDirs,
          workspaceId: target?.workspaceId || undefined,
        }
      },
      placement: 'above',
    }),
  })

  const archivedReason = () => (props.archived
    ? ARCHIVED_REASON
    : undefined)
  const noAgentReason = () => agentId()
    ? ''
    : 'Choose the agent in To: first.'
  const steerReason = () => canSteer()
    ? 'Send the element into the running turn.'
    : 'This agent cannot take a message into its running turn.'

  return (
    <section
      ref={popover}
      class={styles.pickPopover}
      role="dialog"
      aria-label="Element"
      data-testid="browser-pick-popover"
      data-pick-id={props.pick.pickId}
      style={{ left: `${place().left}px`, top: `${place().top}px` }}
      onKeyDown={(e) => {
        // A menu inside the popover handles its own Escape first and stops it.
        if (e.key !== 'Escape' || e.defaultPrevented || e.isComposing || hasOpenMenuPopover())
          return
        e.preventDefault()
        e.stopPropagation()
        props.onDismiss()
      }}
    >
      <header class={styles.pickHeader}>
        <span class={styles.pickTitle}>Element</span>
        <div class={styles.pickHeaderActions}>
          <Show when={props.pick.cropPng.length > 0
            ? props.onSaveCrop
            : undefined}
          >
            {saveCrop => (
              <IconButton
                icon={BookmarkPlus}
                size="sm"
                title={props.archived ? 'Unarchive this workspace to save artifacts' : 'Save Crop as Artifact'}
                data-testid="browser-pick-save-artifact"
                state={savingCrop()
                  ? IconButtonState.Loading
                  : props.archived
                    ? IconButtonState.Disabled
                    : IconButtonState.Enabled}
                onClick={() => {
                  if (savingCrop() || props.archived)
                    return
                  setSavingCrop(true)
                  void saveCrop()(props.pick)
                    .catch(() => {})
                    .finally(() => setSavingCrop(false))
                }}
              />
            )}
          </Show>
          <Show when={sideChat()}>
            {chat => (
              <IconButton
                icon={MessageCircleQuestionMark}
                size="sm"
                title={chat().disabledReason() ?? selectionActionTitle('Ask in Side Chat', chat().agentTitle())}
                aria-label="Ask in Side Chat…"
                state={chat().disabledReason() === undefined ? IconButtonState.Enabled : IconButtonState.Disabled}
                data-testid="browser-pick-side-chat"
                onClick={askInSideChat}
              />
            )}
          </Show>
          <IconButton icon={X} size="sm" title="Close" data-testid="browser-pick-close" onClick={() => props.onDismiss()} />
        </div>
      </header>
      <div class={styles.pickElement} data-testid="browser-pick-element">
        <span class={styles.pickElementText}>{pickElementLine(props.pick)}</span>
        <code class={styles.pickRef}>{`@${props.pick.ref}`}</code>
      </div>
      <Show when={props.pick.source?.file ? props.pick.source : undefined}>
        {source => (
          <div class={styles.pickSource} data-testid="browser-pick-source">
            <Show when={source().approximate}>
              <Tooltip text="The framework's metadata may be stale; the line is a hint." ariaLabel>
                <span class={styles.pickApproximate} data-testid="browser-pick-approximate">≈</span>
              </Tooltip>
            </Show>
            <code class={styles.pickSourceFile}>{pickSourceLine(source())}</code>
            <Show when={source().component}>
              {component => <span>{` · <${component()}>`}</span>}
            </Show>
          </div>
        )}
      </Show>
      <Show when={cropUrl()}>
        {url => (
          <img
            class={styles.pickCrop}
            src={url()}
            alt={`The picked element: ${pickElementLine(props.pick)}`}
            data-testid="browser-pick-crop"
          />
        )}
      </Show>
      <textarea
        ref={(el) => {
          note = el
          setNoteEl(el)
        }}
        class={styles.pickNote}
        aria-label="Note to the agent"
        placeholder="Ask about this element or describe a change…"
        data-testid="browser-pick-note"
        value={noteText()}
        onInput={e => setNoteText(e.currentTarget.value)}
      />
      <noteCompletion.Popover />
      <div class={styles.pickActions}>
        <BrowserBindMenu
          selectedAgentId={agentId()}
          directory={props.directory}
          suggestions={props.suggestions}
          disabledReason={archivedReason()}
          onOpen={() => props.onBindMenuOpen()}
          onSelect={setChosen}
          testId="browser-pick-to"
        />
        <div class={styles.pickSendButtons} data-testid="browser-pick-send-buttons">
          <Show
            when={showRunningActions()}
            fallback={(
              <Tooltip text={archivedReason() ?? noAgentReason()}>
                <button
                  type="button"
                  class={`small ${styles.labeledButton}`}
                  data-testid="browser-pick-send"
                  aria-busy={sending()}
                  disabled={Boolean(props.archived) || !agentId() || sending()}
                  onClick={() => void send('send')}
                >
                  <Show when={sending()} fallback={<Icon icon={SendHorizontal} size="sm" />}>
                    <Spinner data-testid="browser-pick-send-spinner" />
                  </Show>
                  <span>Send</span>
                </button>
              </Tooltip>
            )}
          >
            <Tooltip text={archivedReason() ?? steerReason()}>
              <button
                type="button"
                class="outline small"
                data-testid="browser-pick-steer"
                disabled={Boolean(props.archived) || !canSteer() || sending()}
                onClick={() => void send('steer')}
              >
                Steer
              </button>
            </Tooltip>
            <Tooltip text={archivedReason() ?? 'Send the element after the running turn.'}>
              <button
                type="button"
                class="small"
                data-testid="browser-pick-queue"
                disabled={Boolean(props.archived) || sending()}
                onClick={() => void send('queue')}
              >
                Queue
              </button>
            </Tooltip>
          </Show>
        </div>
      </div>
    </section>
  )
}
