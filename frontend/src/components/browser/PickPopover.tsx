import type { JSX } from 'solid-js'
import type { BrowserAgentDirectory, BrowserBindSuggestion } from './BrowserBindMenu'
import type { PaneRect, Size } from './browserGeometry'
import type { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentInputDeliveryMode } from '~/lib/sendAgentInput'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import SendHorizontal from 'lucide-solid/icons/send-horizontal'
import X from 'lucide-solid/icons/x'
import { createMemo, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { selectionActionTitle } from '~/components/common/selectionDestination'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { useSideChatStarter } from '~/components/sidechat/sideChatStarter'
import { clamp } from '~/lib/clamp'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { BrowserBindMenu } from './BrowserBindMenu'
import { labeledButton } from './BrowserPane.css'
import * as styles from './PickPopover.css'

/** The gap between the element and the popover, and between the popover and the page area's edge, in CSS px. */
const GAP_PX = 8

/** What the user asked to send. */
export interface PickSend {
  agentId: string
  note: string
  mode: AgentInputDeliveryMode | 'send'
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

/** What the popovers of both panes take from their pane. */
export interface PickPopoverPaneProps {
  /** The element's box in the page area's CSS px; null while no frame is drawn. */
  anchor: () => PaneRect | null
  /** The agent bound to the tab; `''` for none. The popover sends there until the user chooses another. */
  boundAgentId: string
  directory: BrowserAgentDirectory
  /** The To: menu's suggestions; empty when the tab has a binding. */
  suggestions: readonly BrowserBindSuggestion[]
  /**
   * Send the pick. Resolves once the pick waits in the agent's queue, and the
   * pane then closes the popover; rejects when it does not, and the popover
   * stays open for another try.
   */
  onSend: (send: PickSend) => Promise<void>
  /** Close without sending: Esc or the close button. */
  onDismiss: () => void
}

export interface PickPopoverProps extends PickPopoverPaneProps {
  pickId: string
  sideChat: {
    workerId: string
    workingDir?: string | undefined
    kind: SideChatSourceKind
    label: () => string
    excerpt: string
    disabledReason?: string | undefined
  }
  /** The picture of the selection; empty for none. */
  cropPng: Uint8Array
  /** The first part of each test ID, such as `browser-pick`. */
  testIdPrefix: string
  /** The accessible name of the popover. */
  label: string
  /** The kind of the selection, as the heading of the popover. */
  title: string
  /** The selection as the first line states it, such as `button "Save changes"`. */
  headline: string
  /** The ref of the element; `''` for a selection without one. */
  refId: string
  /** What the picture shows, for a screen reader. */
  cropAlt: string
  /** The placeholder of the note. */
  placeholder: string
  /** The selection in the sentences of the buttons, such as `the element`. */
  noun: string
  /** Why the popover cannot bind, send and save in an archived workspace; undefined in any other one. */
  archivedReason: string | undefined
  /** The To: menu opens. */
  onBindMenuOpen?: (() => void) | undefined
  /** Save the picture as an artifact. */
  onSaveCrop?: (() => Promise<void>) | undefined
  /** The lines below the first one, such as the source of the element. */
  children?: JSX.Element
}

/**
 * The popover of a pick, at the element in the page area: the element line,
 * the lines of the pane, the crop, a note, the `To:` menu, and the buttons that
 * send the pick. Each button does a different thing:
 *
 * - While the chosen agent is idle: **Send**. The input queue delivers the
 *   pick at once.
 * - While the agent works: **Steer**, which takes the pick into the running
 *   turn, and **Queue**, which delivers it after the turn.
 *
 * It lives in the pane's page area, not in the top layer, so nothing outside
 * the pane closes it: a click in another tile, or a switch of the tab there,
 * leaves it open. It closes on a send, on Esc, and when the pane ends the pick.
 * A hidden pane hides it with the rest.
 */
export function PickPopover(props: PickPopoverProps) {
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
  const archived = () => props.archivedReason !== undefined
  const testId = (part: string) => `${props.testIdPrefix}-${part}`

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
    const bytes = props.cropPng
    if (bytes.length === 0 || typeof URL.createObjectURL !== 'function')
      return undefined
    const url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: 'image/png' }))
    onCleanup(() => URL.revokeObjectURL(url))
    return url
  })

  const sideChat = useSideChatStarter({
    workerId: () => props.sideChat.workerId,
    label: () => props.sideChat.label(),
    get kind() { return props.sideChat.kind },
    origin: () => ({ agentId: props.boundAgentId || undefined, workingDir: props.sideChat.workingDir || undefined }),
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
  const sideChatRefusal = () => props.sideChat.disabledReason ?? sideChat()?.disabledReason()
  const askInSideChat = () => {
    if (sideChatRefusal() !== undefined)
      return
    const started = sideChat()?.start({
      excerpt: props.sideChat.excerpt,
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
    if (archived() || !destination || sending())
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

  const noAgentReason = () => agentId()
    ? ''
    : 'Choose the agent in To: first.'
  const steerReason = () => canSteer()
    ? `Send ${props.noun} into the running turn.`
    : 'This agent cannot take a message into its running turn.'

  return (
    <section
      ref={popover}
      class={styles.pickPopover}
      role="dialog"
      aria-label={props.label}
      data-testid={testId('popover')}
      data-pick-id={props.pickId}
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
        <span class={styles.pickTitle}>{props.title}</span>
        <div class={styles.pickHeaderActions}>
          <Show when={props.cropPng.length > 0
            ? props.onSaveCrop
            : undefined}
          >
            {saveCrop => (
              <IconButton
                icon={BookmarkPlus}
                size="sm"
                title={archived() ? 'Unarchive this workspace to save artifacts' : 'Save Crop as Artifact'}
                data-testid={testId('save-artifact')}
                state={savingCrop()
                  ? IconButtonState.Loading
                  : archived()
                    ? IconButtonState.Disabled
                    : IconButtonState.Enabled}
                onClick={() => {
                  if (savingCrop() || archived())
                    return
                  setSavingCrop(true)
                  void saveCrop()()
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
                title={sideChatRefusal() ?? selectionActionTitle('Ask in Side Chat', chat().agentTitle())}
                aria-label="Ask in Side Chat…"
                state={sideChatRefusal() === undefined ? IconButtonState.Enabled : IconButtonState.Disabled}
                data-testid={testId('side-chat')}
                onClick={askInSideChat}
              />
            )}
          </Show>
          <IconButton icon={X} size="sm" title="Close" data-testid={testId('close')} onClick={() => props.onDismiss()} />
        </div>
      </header>
      <div class={styles.pickElement} data-testid={testId('element')}>
        <span class={styles.pickElementText}>{props.headline}</span>
        <Show when={props.refId}>
          {refId => <code class={styles.pickRef}>{`@${refId()}`}</code>}
        </Show>
      </div>
      {props.children}
      <Show when={cropUrl()}>
        {url => (
          <img
            class={styles.pickCrop}
            src={url()}
            alt={props.cropAlt}
            data-testid={testId('crop')}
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
        placeholder={props.placeholder}
        data-testid={testId('note')}
        value={noteText()}
        onInput={e => setNoteText(e.currentTarget.value)}
      />
      <noteCompletion.Popover />
      <div class={styles.pickActions}>
        <BrowserBindMenu
          selectedAgentId={agentId()}
          directory={props.directory}
          suggestions={props.suggestions}
          disabledReason={props.archivedReason}
          onOpen={() => props.onBindMenuOpen?.()}
          onSelect={setChosen}
          testId={testId('to')}
        />
        <div class={styles.pickSendButtons} data-testid={testId('send-buttons')}>
          <Show
            when={showRunningActions()}
            fallback={(
              <Tooltip text={props.archivedReason ?? noAgentReason()}>
                <button
                  type="button"
                  class={`small ${labeledButton}`}
                  data-testid={testId('send')}
                  aria-busy={sending()}
                  disabled={archived() || !agentId() || sending()}
                  onClick={() => void send('send')}
                >
                  <Show when={sending()} fallback={<Icon icon={SendHorizontal} size="sm" />}>
                    <Spinner data-testid={testId('send-spinner')} />
                  </Show>
                  <span>Send</span>
                </button>
              </Tooltip>
            )}
          >
            <Tooltip text={props.archivedReason ?? steerReason()}>
              <button
                type="button"
                class="outline small"
                data-testid={testId('steer')}
                disabled={archived() || !canSteer() || sending()}
                onClick={() => void send('steer')}
              >
                Steer
              </button>
            </Tooltip>
            <Tooltip text={props.archivedReason ?? `Send ${props.noun} after the running turn.`}>
              <button
                type="button"
                class="small"
                data-testid={testId('queue')}
                disabled={archived() || sending()}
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
