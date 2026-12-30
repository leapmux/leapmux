import type { JSX } from 'solid-js'
import type { ArtifactPromotion } from './ArtifactActions'
import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import type { ArtifactInlineContext } from './artifactInlineContext'
import type { MarkdownArtifactCandidate } from '~/lib/markdownSegments'
import { createEffect, createMemo, createSignal, Show, useContext } from 'solid-js'
import { Dynamic } from 'solid-js/web'
import { FloatingCommentOverlayContext } from '~/components/review/floatingCommentOverlayContext'
import { DraftCommentsContext } from '~/stores/draftComments.store'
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
  locator?: string | undefined
  measure?: boolean | undefined
  displayHeld?: boolean | undefined
  renderHost?: ((artifactActions: JSX.Element, openInTab: () => (() => void) | undefined) => JSX.Element) | undefined
  children?: JSX.Element
}): JSX.Element {
  const OverlayComponent = useContext(FloatingCommentOverlayContext)
  const [saveError, setSaveError] = createSignal('')
  const locator = () => {
    const candidate = props.candidate
    return props.locator ?? (candidate === undefined
      ? undefined
      : markdownArtifactLocator(candidate))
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
  const canSaveDomain = () => {
    const context = props.context
    const key = locator()
    return context !== undefined
      && !context.workspaceArchived
      && key !== undefined
      && context.save !== undefined
      && context.canSave?.() === true
  }
  const canSave = () => !props.measure && canSaveDomain()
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

  const openSaved = () => {
    const current = address()
    if (current)
      props.context?.open?.(current)
  }

  const tabAction = () => !props.measure && props.context?.open && address()
    ? openSaved
    : undefined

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
    if ((canSave() || (props.measure && canSaveDomain())) && resolvedKind !== undefined) {
      return {
        workerId: context.workerId,
        workspaceId: context.workspaceId,
        pending: {
          kind: resolvedKind,
          title: title(),
          messageId: context.messageId,
          seq: context.messageSeq,
          resolve: props.measure
            ? async () => undefined
            : saveOccurrence,
        },
      }
    }
    return undefined
  }

  const hasActions = () => locator() !== undefined
    && (address() !== undefined || canSaveDomain() || props.context?.failed() === true)
  const showActions = () => !props.measure && hasActions()
  const showChrome = () => props.renderHost === undefined && hasActions()
  const framed = () => props.renderHost === undefined && (props.candidate?.kind === 'table' || delimitedKind() !== undefined)
  const showFrame = () => framed() && hasActions()
  const label = () => occurrenceLabel(props.candidate)

  const renderContent = () => (
    <Show when={delimitedKind() !== undefined} fallback={props.children}>
      <ArtifactDelimited
        address={address()}
        table={localTable()}
        workerId={props.context?.workerId ?? ''}
        visible={!props.measure && props.context?.visible() === true}
        displayHeld={props.displayHeld}
        inline
        nonInteractive={props.measure === true}
        hideCopy={hasActions() && localTable() !== undefined}
        fallback={props.children}
      />
    </Show>
  )

  const renderActions = () => (
    <ArtifactActions
      variant="occurrence"
      nonInteractive={props.measure === true}
      address={address()}
      title={title()}
      open={props.context?.open}
      openAsChild={props.context && !props.context.workspaceArchived
        ? props.context.openAsChild
        : undefined}
      onTurnIntoArtifact={(canSave() || (props.measure && canSaveDomain())) && address() === undefined
        ? () => {
            if (!props.measure)
              void turnIntoArtifact()
          }
        : undefined}
      saving={saving()}
      promotion={promotion()}
      onRetry={props.context?.failed()
        ? props.context.retry
        : undefined}
      leading={(
        <Show when={localTable()}>
          {table => <CopyDelimitedMarkdown table={table()} compact nonInteractive={props.measure === true} />}
        </Show>
      )}
    />
  )

  const renderHostedActions = () => (
    <Show when={showActions()}>
      <span class={artifactHeaderDivider} aria-hidden="true" />
      <Show when={ordinal()}>
        {value => (
          <span class="badge compact" data-variant="secondary">
            v
            {value().toString()}
          </span>
        )}
      </Show>
      {renderActions()}
    </Show>
  )

  const draftComments = useContext(DraftCommentsContext)
  const [wrapperEl, setWrapperEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const [overlayVersion, setOverlayVersion] = createSignal(0)
  createEffect(() => {
    void revision()
    void localTable()
    void props.displayHeld
    setOverlayVersion(v => v + 1)
  })
  const occurrenceReady = () => !props.displayHeld && (delimitedKind() === undefined || localTable() !== undefined || address() !== undefined)
  const occurrenceDrafts = createMemo(() => {
    const workerId = props.context?.workerId
    const ref = revision()?.ref
    if (props.measure || !draftComments || !workerId || !ref?.artifactId || !ref.revisionId)
      return []
    return draftComments.draftsForArtifact(workerId, ref.artifactId, ref.revisionId)
      .map(entry => entry.comment)
  })
  const mountOverlay = () => !props.measure && revision() !== undefined && occurrenceDrafts().length > 0

  return (
    <div
      ref={setWrapperEl}
      style={showFrame()
        ? undefined
        : mountOverlay()
          ? { position: 'relative' }
          : { display: 'contents' }}
      class={showFrame()
        ? artifactOccurrenceFrame
        : undefined}
      data-artifact-id={revision()?.ref?.artifactId}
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
        {host => host()(renderHostedActions(), tabAction)}
      </Show>
      <Show when={!props.measure && (diagnostic() || saveError())}>
        <p role="status">{diagnostic() || saveError()}</p>
      </Show>
      <Show when={showChrome()}>
        <Show
          when={framed()}
          fallback={(
            <div class={artifactOccurrenceBar} aria-hidden={props.measure ? 'true' : undefined}>
              <Show when={ordinal()}>
                {value => (
                  <span class="badge compact" data-variant="secondary">
                    v
                    {value().toString()}
                  </span>
                )}
              </Show>
              {renderActions()}
            </div>
          )}
        >
          <div class={artifactOccurrenceFooter} aria-hidden={props.measure ? 'true' : undefined}>
            <span class={artifactOccurrenceLabel}>
              <span>{label()}</span>
              <Show when={ordinal()}>
                {value => (
                  <span class="badge compact" data-variant="secondary">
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
      <Show when={mountOverlay() && OverlayComponent}>
        <Dynamic
          component={OverlayComponent}
          container={wrapperEl}
          workerId={() => props.context?.workerId ?? ''}
          comments={occurrenceDrafts}
          contentVersion={overlayVersion}
          contentReady={occurrenceReady}
          disabled={props.context?.workspaceArchived}
        />
      </Show>
    </div>
  )
}
