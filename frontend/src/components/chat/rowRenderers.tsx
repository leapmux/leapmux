import type { JSX } from 'solid-js'
import type { ArtifactGroupPublicationRow } from './model/artifactGroupPublication'
import type { ChatRow } from './model/row'
import type { RowRenderContext } from './renderContext'
import type { ChatRowExtraction } from './rowExtraction'
import CircleExclamationPoint from 'lucide-solid/icons/circle-exclamation-point'
import { createMemo, createSignal } from 'solid-js'
import { ArtifactGroupInline } from '~/components/artifacts/ArtifactGroupInline'
import { ArtifactInline } from '~/components/artifacts/ArtifactInline'
import { assertNever } from '~/lib/assertNever'
import { setWith, setWithout } from '~/lib/immutableCollections'
import { completionMarker } from './assembledMessage'
import { MarkdownText } from './MarkdownText'
import { MarkdownTocHost } from './markdownToc/MarkdownTocHost'
import {
  PlanExecutionMessage,
  renderControlResponseRow,
  ThinkingMessage,
  UnrecognizedMessage,
  UserContentMessage,
  useSharedExpandedState,
} from './messageRenderers'
import { MESSAGE_UI_KEY } from './messageUiKeys'
import { rowDrawsResult } from './model/derivations'
import { toolCallStatusOutcome } from './model/toolCallStatus'
import { flattenNotificationEntries } from './notificationEntries'
import { renderNotificationBlocks } from './notificationRenderers'
import { overlayRenderContext } from './renderContext'
import { ResultDivider } from './resultDividerRenderers'
import { ToolMessage } from './results/ToolMessage'
import { toolOutcomeLabel } from './results/toolOutcomeLabel'
import { ToolStatusHeader } from './results/ToolStatusHeader'
import { toolOutcomeNote } from './toolOutcome'
import { MarkdownPlanLayout } from './widgets/MarkdownPlanLayout'

/** The key of the block state that lists the open subgroups of a group card. */
const OPEN_SUBGROUPS_KEY = 'artifact-group-open-subgroups'

/**
 * A group card, whose open parts live in the state of the message. The card therefore
 * keeps its height when the list unmounts it and mounts it again, and the hidden
 * measurement of the row sees the same open parts.
 */
function ArtifactGroupRow(props: {
  row: ArtifactGroupPublicationRow
  context: RowRenderContext | undefined
}): JSX.Element {
  const [expanded, setExpanded] = useSharedExpandedState(() => props.context, MESSAGE_UI_KEY.ARTIFACT_GROUP_CONTENTS)
  const [localOpen, setLocalOpen] = createSignal('')
  const openSubgroups = createMemo(() =>
    new Set((props.context?.getBlockUiState?.(OPEN_SUBGROUPS_KEY) ?? localOpen()).split(' ').filter(Boolean)))
  const toggleSubgroup = (groupId: string) => {
    const next = [...(openSubgroups().has(groupId)
      ? setWithout(openSubgroups(), groupId)
      : setWith(openSubgroups(), groupId))].join(' ')
    if (props.context?.setBlockUiState)
      props.context.setBlockUiState(OPEN_SUBGROUPS_KEY, next)
    else
      setLocalOpen(next)
  }
  return (
    <ArtifactGroupInline
      publication={props.row}
      context={props.context?.artifact}
      measure={props.context?.premeasureMode}
      expanded={expanded()}
      onToggleExpanded={() => setExpanded(open => !open)}
      openSubgroups={openSubgroups()}
      onToggleSubgroup={toggleSubgroup}
    />
  )
}

/**
 * Draw one row from the shared model.
 *
 * Layer 3 of the render pipeline, and the ONE place a row kind becomes markup. It
 * branches on the kind and on nothing else -- no provider, no tool name, no wire
 * shape -- because layer 1 already answered those.
 *
 * EXHAUSTIVE: a new row kind is a compile error here rather than a row that silently
 * draws nothing.
 */
export function renderRowContent(
  row: ChatRow,
  context: RowRenderContext | undefined,
): JSX.Element {
  switch (row.kind) {
    case 'tool':
      return (
        <ToolMessage
          row={row}
          header={context?.toolHeader}
          {...(context !== undefined
            ? { context }
            : {})}
        />
      )
    case 'notification':
      return renderNotificationBlocks(flattenNotificationEntries(row.thread.entries), context)
    case 'divider':
      return <ResultDivider model={row.divider} />
    case 'artifactPublication':
      return (
        <ArtifactInline
          publication={row}
          context={context?.artifact}
          measure={context?.premeasureMode}
          readiness={context?.readiness}
        />
      )
    case 'artifactGroupPublication':
      return <ArtifactGroupRow row={row} context={context} />
    case 'assistant-text': {
      // Define `artifactBlocks` as a getter on a stable overlay object so
      // reactive `context.artifact` changes do not allocate a new context object
      // or force a Solid `_$mergeProps` spread around MarkdownText.
      const markdownContext = context !== undefined
        ? overlayRenderContext(context, {
            get artifactBlocks() {
              return context.artifact !== undefined
            },
          })
        : undefined
      return (
        <MarkdownTocHost
          context={context}
          initialTopPx={28}
        >
          <MarkdownText
            text={row.text}
            context={markdownContext}
            onOpenDiagram={context?.images?.openImage}
          />
        </MarkdownTocHost>
      )
    }
    case 'assistant-thinking':
      return (
        <ThinkingMessage
          text={row.text}
          {...(context !== undefined
            ? { context }
            : {})}
        />
      )
    case 'assistant-plan':
      return (
        <MarkdownPlanLayout
          toolName="Plan"
          title="Proposed plan"
          planText={row.text}
          {...(context !== undefined
            ? { context }
            : {})}
        />
      )
    case 'user':
      return (
        <UserContentMessage
          text={row.text}
          attachments={row.attachments}
          sender={row.sender}
          fromAutomation={row.fromAutomation}
          {...(context !== undefined
            ? { context }
            : {})}
        />
      )
    case 'plan-execution':
      return (
        <PlanExecutionMessage
          text={row.text}
          {...(context !== undefined
            ? { context }
            : {})}
        />
      )
    case 'control-response':
      return renderControlResponseRow(row.display, context)
    case 'hidden':
      return null
    default:
      return assertNever(row)
  }
}

/**
 * Overlay `completionHeader: true` on a render context without freezing its
 * reactive getters.
 *
 * Every own member of the base is re-stated on the overlay as a FORWARDING
 * descriptor -- a getter reads through to the base on every access, a value is
 * copied once -- and each stays OWN and enumerable. A plain `{...context, …}`
 * overlay evaluates every getter at one pass, so a row that streamed drew the
 * output it held when the interrupted header was built; a prototype overlay keeps
 * the getters live but leaves them off any later spread. This does both.
 */
function withCompletionHeader(context: RowRenderContext | undefined): RowRenderContext {
  return overlayRenderContext<RowRenderContext>(context, { completionHeader: true })
}

/**
 * Draw an extracted row, with the completion chrome every row shares.
 *
 * A row the provider could not read at all draws the shared unrecognized card, so the
 * reader still gets the frame. The interruption and failure headers wrap the drawn row
 * exactly as they wrap a legacy one, because they are LeapMux's own statement about
 * the row rather than any provider's. The failure header does not wrap a row that
 * draws its own failure, because that row already states the same outcome.
 *
 * The completion comes from the EXTRACTION, which read LeapMux's own column and the
 * assembled envelope's own statement in that order. This function derived it from two
 * of its arguments instead, and the scroll rail derived it from one -- so an
 * interrupted thought whose worker column was unset carried its notice in the
 * transcript and lost it under the dot that jumps there.
 */
export function renderExtractedRow(
  extraction: ChatRowExtraction,
  context: RowRenderContext | undefined,
  messageMetadata?: unknown,
): JSX.Element {
  const row = extraction.kind === 'row'
    ? extraction.row
    : null
  // The one row kind the chrome below asks about. Held as its own narrowed binding so
  // the two questions -- does this row take a completion header, and does the outcome
  // note replace its body -- read the role off the same object.
  const toolRow = row?.kind === 'tool'
    ? row
    : null
  const completion = extraction.completion
  // The effective tool outcome can identify a refusal that the stored completion only records as an error.
  const toolOutcome = toolRow === null
    ? null
    : toolCallStatusOutcome(toolRow.call.status)
  // The outcome note is LeapMux's own statement about a tool row, so it is drawn here
  // rather than by any provider.
  const note = toolOutcomeNote(messageMetadata)
  // The note says the agent sent NO result for this call, and LeapMux concluded the
  // outcome itself. The RESULT row then draws no body at all: an empty body reads as
  // "the tool returned nothing", which asserts something the agent never reported.
  // ONE rule for every provider -- ZCode alone used to apply it, inside its own
  // renderer, so the same row on another provider drew "[no output]" beside the note.
  //
  // A suppression FLAG rather than an early return: returning here also skipped the
  // interruption header and the completion marker below, so a row LeapMux marked
  // interrupted drew one bare sentence with nothing saying which tool it belonged to
  // or that the turn had been stopped.
  const bodySuppressed = note !== null && toolRow?.role === 'result'
  // A failed tool row that draws its result supplies its own failure header.
  // A command header states the process exit code.
  // Keep that header when the stored completion reports the same failure.
  // An interruption still needs the shared header.
  // An error completion needs it when the row draws no failure of its own.
  const rowStatesOwnFailure = toolRow !== null && !bodySuppressed && toolRow.call.status === 'failed' && rowDrawsResult(toolRow)
  const toolCompletion = toolRow !== null && (completion === 'interrupted' || (completion === 'error' && !rowStatesOwnFailure))
  const rowContext = toolCompletion
    ? withCompletionHeader(context)
    : context
  // A frame nobody could read still reaches the reader, in the card that says so.
  // The card states WHICH of the two happened: "LeapMux could not render this row"
  // for an extraction that threw, and "LeapMux has no display for this row" for one
  // no reader claimed. Folding them together blamed the provider for a defect in
  // LeapMux. The extraction outcome carries this distinction outside the row model.
  //
  // Built under the `if` rather than as a suppressed value, because a JSX expression
  // CALLS its component: an eagerly built body would run the tool renderer for a row
  // whose body the outcome note replaces.
  let drawn: JSX.Element = null
  if (!bodySuppressed) {
    drawn = extraction.kind === 'row'
      ? renderRowContent(extraction.row, rowContext)
      : (
          <UnrecognizedMessage
            payload={extraction.payload}
            renderFailed={extraction.kind === 'failed'}
            {...(context !== undefined
              ? { context }
              : {})}
          />
        )
  }
  const withNote = note === null
    ? drawn
    : (
        <>
          {drawn}
          <div role="note">{note}</div>
        </>
      )
  if (toolCompletion) {
    return (
      <ToolStatusHeader
        icon={CircleExclamationPoint}
        title={toolOutcomeLabel(toolOutcome ?? (completion === 'interrupted'
          ? 'interrupted'
          : 'failed'))}
        dataToolMessage
      >
        {withNote}
      </ToolStatusHeader>
    )
  }
  // The marker describes incomplete text.
  // A failed tool result states its own failure. A divider states the outcome of the turn.
  // Neither row needs a text marker.
  const marker = (rowStatesOwnFailure || row?.kind === 'divider')
    ? null
    : completionMarker(completion)
  return marker
    ? (
        <>
          {withNote}
          <div role="note">{marker}</div>
        </>
      )
    : withNote
}
