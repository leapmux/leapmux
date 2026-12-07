import type { JSX } from 'solid-js'
import type { ArtifactPromotion } from './ArtifactActions'
import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import type { ArtifactInlineContext } from './artifactInlineContext'
import type { MarkdownArtifactCandidate } from '~/lib/markdownSegments'
import { createMemo, createSignal, Show } from 'solid-js'
import { ArtifactActions } from './ArtifactActions'
import { artifactViewAddress } from './artifactData'
import { ArtifactDelimited, CopyDelimitedMarkdown } from './ArtifactDelimited'
import { artifactKindForLocator, artifactTitleForLocator, markdownArtifactLocator } from './artifactDiscovery'
import {
  artifactHeaderDivider,
  artifactOccurrenceBar,
  artifactOccurrenceFooter,
  artifactOccurrenceFrame,
  artifactOccurrenceLabel,
  artifactVersionBadge,
} from './artifacts.css'
import { parseDelimitedTable } from './parseDelimitedTable'

function occurrenceLabel(candidate?: MarkdownArtifactCandidate): string | undefined {
  switch (candidate?.kind) {
    case 'table':
      return 'Markdown table'
    case 'csv':
      return 'CSV table'
    case 'tsv':
      return 'TSV table'
    default:
      return undefined
  }
}

export function ArtifactOccurrence(props: {
  context?: ArtifactInlineContext | undefined
  candidate?: MarkdownArtifactCandidate | undefined
  part?: number | undefined
  locator?: string | undefined
  measure?: boolean | undefined
  displayHeld?: boolean | undefined
  renderHost?: ((artifactActions: JSX.Element) => JSX.Element) | undefined
  children?: JSX.Element
}): JSX.Element {
  const [saveError, setSaveError] = createSignal('')
  const locator = () => {
    const candidate = props.candidate
    return props.locator ?? (candidate === undefined
      ? undefined
      : markdownArtifactLocator(props.part ?? 0, candidate))
  }
  const result = () => {
    const key = locator()
    return key === undefined
      ? undefined
      : props.context?.lookup(key)
  }
  const view = () => {
    const selected = result()?.result
    return selected?.case === 'view'
      ? selected.value
      : undefined
  }
  const revision = () => view()?.revision
  const ordinal = () => {
    const value = revision()?.ordinal
    return value !== undefined && value > 0n
      ? value
      : undefined
  }
  const address = createMemo(() => artifactViewAddress(view()))
  const diagnostic = () => {
    const selected = result()?.result
    return selected?.case === 'diagnostic'
      ? selected.value
      : undefined
  }
  const delimitedKind = () => props.candidate?.kind === 'csv' || props.candidate?.kind === 'tsv'
    ? props.candidate.kind
    : undefined
  const localTable = createMemo(() => {
    const kind = delimitedKind()
    return kind !== undefined && props.candidate !== undefined
      ? parseDelimitedTable(kind, props.candidate.source)
      : undefined
  })
  const kind = () => revision()?.kind ?? artifactKindForLocator(locator(), props.candidate)
  const title = () => revision()?.title || artifactTitleForLocator(locator(), props.candidate)
  const canSave = () => {
    const context = props.context
    const key = locator()
    return !props.measure
      && context !== undefined
      && !context.workspaceArchived
      && key !== undefined
      && context.save !== undefined
      && context.canSave?.() === true
  }
  const saving = () => {
    const key = locator()
    return key !== undefined && props.context?.saving?.(key) === true
  }

  async function saveCandidateView() {
    const context = props.context
    const key = locator()
    if (!context?.save || key === undefined)
      return undefined
    setSaveError('')
    try {
      const saved = await context.save(key)
      if (saved?.result.case === 'view')
        return saved.result.value
      if (saved?.result.case !== 'diagnostic')
        setSaveError('Could not save the artifact. Try again.')
      return undefined
    }
    catch {
      setSaveError('Could not save the artifact. Try again.')
      return undefined
    }
  }

  async function saveOccurrence(): Promise<ArtifactRevisionCandidate | undefined> {
    const context = props.context
    if (!context)
      return undefined
    const saved = await saveCandidateView()
    const meta = saved?.revision
    const ref = meta?.ref
    if (!meta || !ref)
      return undefined
    return {
      ref,
      messageId: context.messageId,
      seq: context.messageSeq,
      title: meta.title,
      kind: meta.kind,
      ordinal: meta.ordinal,
    }
  }

  async function turnIntoArtifact() {
    const saved = await saveCandidateView()
    const nextAddress = artifactViewAddress(saved)
    if (nextAddress !== undefined)
      props.context?.open?.(nextAddress)
  }

  const promotion = (): ArtifactPromotion | undefined => {
    const context = props.context
    if (!context || context.workspaceArchived)
      return undefined
    const observed = revision()
    const ref = observed?.ref
    if (observed && ref && view()?.origin?.messageId === context.messageId) {
      return {
        workerId: context.workerId,
        workspaceId: context.workspaceId,
        candidate: {
          ref,
          messageId: context.messageId,
          seq: context.messageSeq,
          title: observed.title,
          kind: observed.kind,
          ordinal: observed.ordinal,
        },
      }
    }
    const resolvedKind = kind()
    if (canSave() && resolvedKind !== undefined) {
      return {
        workerId: context.workerId,
        workspaceId: context.workspaceId,
        pending: {
          kind: resolvedKind,
          title: title(),
          messageId: context.messageId,
          seq: context.messageSeq,
          resolve: saveOccurrence,
        },
      }
    }
    return undefined
  }

  const showActions = () => !props.measure
    && locator() !== undefined
    && (address() !== undefined || canSave() || props.context?.failed() === true)
  const framed = () => props.renderHost === undefined && (props.candidate?.kind === 'table' || delimitedKind() !== undefined)
  // During premeasure, reserve the frame and non-interactive footer slot for
  // framed occurrences (tables, CSV, TSV) so premeasured height matches the
  // live card without mounting interactive buttons.
  const reserveFramedFooter = () => props.measure === true
    && framed()
    && locator() !== undefined
    && props.context !== undefined
    && !props.context.workspaceArchived
  const showFrame = () => framed() && (showActions() || reserveFramedFooter())
  const label = () => occurrenceLabel(props.candidate)

  const renderContent = () => (
    <Show when={!props.measure && delimitedKind() !== undefined} fallback={props.children}>
      <ArtifactDelimited
        address={address()}
        table={localTable()}
        workerId={props.context?.workerId ?? ''}
        visible={props.context?.visible() === true}
        displayHeld={props.displayHeld}
        hideCopy={showActions() && localTable() !== undefined}
        fallback={props.children}
      />
    </Show>
  )

  const renderActions = () => (
    <ArtifactActions
      variant="occurrence"
      address={address()}
      title={title()}
      open={props.context?.open}
      openAsChild={props.context && !props.context.workspaceArchived
        ? props.context.openAsChild
        : undefined}
      onTurnIntoArtifact={canSave() && address() === undefined
        ? () => { void turnIntoArtifact() }
        : undefined}
      saving={saving()}
      promotion={promotion()}
      onRetry={props.context?.failed()
        ? props.context.retry
        : undefined}
      leading={(
        <Show when={localTable()}>
          {table => <CopyDelimitedMarkdown table={table()} compact />}
        </Show>
      )}
    />
  )

  const renderHostedActions = () => (
    <Show when={showActions()}>
      <span class={artifactHeaderDivider} aria-hidden="true" />
      <Show when={ordinal()}>
        {value => (
          <span class={artifactVersionBadge}>
            v
            {value().toString()}
          </span>
        )}
      </Show>
      {renderActions()}
    </Show>
  )

  return (
    <div
      style={showFrame()
        ? undefined
        : { display: 'contents' }}
      class={showFrame()
        ? artifactOccurrenceFrame
        : undefined}
      data-artifact-revision={revision()?.ref?.revisionId}
      data-artifact-title={revision()?.title || (locator() !== undefined
        ? title()
        : undefined)}
      data-artifact-ordinal={ordinal()?.toString()}
    >
      <Show
        when={props.renderHost}
        fallback={renderContent()}
      >
        {host => host()(renderHostedActions())}
      </Show>
      <Show when={!props.measure && (diagnostic() || saveError())}>
        <p role="status">{diagnostic() || saveError()}</p>
      </Show>
      <Show when={reserveFramedFooter()}>
        <div class={artifactOccurrenceFooter} aria-hidden="true">
          <span class={artifactOccurrenceLabel}>
            <span>{label()}</span>
          </span>
        </div>
      </Show>
      <Show when={props.renderHost === undefined && showActions()}>
        <Show
          when={framed()}
          fallback={(
            <div class={artifactOccurrenceBar}>
              <Show when={ordinal()}>
                {value => (
                  <span class={artifactVersionBadge}>
                    v
                    {value().toString()}
                  </span>
                )}
              </Show>
              {renderActions()}
            </div>
          )}
        >
          <div class={artifactOccurrenceFooter}>
            <span class={artifactOccurrenceLabel}>
              <span>{label()}</span>
              <Show when={ordinal()}>
                {value => (
                  <span class={artifactVersionBadge}>
                    v
                    {value().toString()}
                  </span>
                )}
              </Show>
            </span>
            {renderActions()}
          </div>
        </Show>
      </Show>
    </div>
  )
}
