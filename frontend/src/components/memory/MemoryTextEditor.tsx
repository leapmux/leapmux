import type { Component } from 'solid-js'
import type { LevelKey } from './levelKeys'
import type { MemoryView } from './memoryView'
import type { CompletionTargetContext } from '~/lib/completion/types'
import { createSignal, createUniqueId, useContext } from 'solid-js'
import { MarkdownEditor } from '~/components/chat/markdownEditor/MarkdownEditor'
import { formatNumber } from '~/components/chat/rendererUtils'
import { textLabel } from '~/components/common/textParts.css'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { utf8ByteLength } from '~/lib/validate'
import { errorText } from '~/styles/shared.css'
import { levelParts } from './levelKeys'
import * as styles from './memory.css'
import { MemoryViewContext } from './memoryView'

/** Resolve completion target for memory editors, falling back to `MemoryViewContext` workerId. */
export function resolveMemoryCompletionTarget(
  explicit: CompletionTargetContext | undefined,
  view: MemoryView | undefined,
): CompletionTargetContext {
  const workerId = explicit?.workerId ?? (view?.store?.workerId?.() || undefined)
  return {
    ...explicit,
    workerId,
    ...(workerId && !explicit?.agentId && explicit?.provider === undefined
      ? { provider: AgentProvider.UNSPECIFIED }
      : {}),
  }
}

/** Build a completion target carrying Worker and level-derived workspace context for memory forms. */
export function memoryLevelCompletionTarget(
  level: LevelKey | undefined,
  workerId: string | undefined,
): CompletionTargetContext {
  const parts = level ? levelParts(level) : undefined
  return {
    workerId: workerId || undefined,
    workspaceId: parts?.kind === 'workspace' ? (parts.id || undefined) : undefined,
  }
}

/** The editor starts with some lines, grows with its text, and then scrolls. */
const MIN_HEIGHT_PX = 88
const MAX_HEIGHT_PX = 352

export interface MemoryTextEditorProps {
  /** The visible and accessible name of the field. */
  label: string
  /** The text at the start. Each part of it that the user does not edit stays as it is, byte for byte. */
  initialText: string
  maxBytes: number
  readOnly: boolean
  /** Whether the editor takes the focus when it is ready. */
  autoFocus: boolean
  focusRef?: (focus: () => void) => void
  /**
   * Reports the text with each edit, and not after a pause as `onMarkdownChange` of the editor does. A text of the memory
   * is short enough for this, and the form can then save it at any moment.
   */
  onChange: (text: string) => void
  /** The user pressed Cmd/Ctrl+Enter. */
  onSave: () => void
  /** Optional target context for `@`/`:`/`&` completion (durable entities prioritized). */
  completionTarget?: (() => CompletionTargetContext) | undefined
}

/** The Markdown editor for an entry and for instructions. The label is above it, and the count of its bytes is below. */
export const MemoryTextEditor: Component<MemoryTextEditorProps> = (props) => {
  const view = useContext(MemoryViewContext)
  const ids = { label: createUniqueId(), size: createUniqueId() }
  const initialText = props.initialText
  const [size, setSize] = createSignal(utf8ByteLength(initialText))
  const tooLong = () => size() > props.maxBytes
  let read = () => initialText
  // The editor changes the loaded document itself before it is ready, for example to give an ID to a heading.
  let ready = false

  return (
    <div class={styles.editorField}>
      <div class={textLabel} id={ids.label}>{props.label}</div>
      <MarkdownEditor
        surface="memory"
        completion={{
          triggers: ['mention', 'emoji', 'character'],
          getTarget: () => resolveMemoryCompletionTarget(props.completionTarget?.(), view),
          prioritizeDurableMentions: true,
          placement: 'below',
        }}
        initialMarkdown={initialText}
        placeholder=""
        ariaLabelledBy={ids.label}
        ariaDescribedBy={ids.size}
        ariaInvalid={tooLong()}
        disabled={props.readOnly}
        suppressAutoFocus={() => !props.autoFocus}
        minHeight={MIN_HEIGHT_PX}
        maxHeight={MAX_HEIGHT_PX}
        onDocChange={() => {
          if (!ready)
            return
          const text = read()
          setSize(utf8ByteLength(text))
          props.onChange(text)
        }}
        allowEmptySend
        onSend={() => {
          props.onSave()
          // The text stays in the editor. The form closes after a save.
          return false
        }}
        imperative={{
          readRef: (readLive) => { read = readLive },
          focusRef: focus => props.focusRef?.(() => focus()),
          onReady: () => { ready = true },
        }}
      />
      <div id={ids.size} class={`${styles.fieldSize} ${tooLong() ? errorText : styles.muted}`}>
        {`${formatNumber(size())} of ${formatNumber(props.maxBytes)} bytes`}
      </div>
    </div>
  )
}
