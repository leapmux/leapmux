import type { DefaultTreeAdapterTypes } from 'parse5'
import type { InlineLinesComposerState } from './TextFileView'
import type { FilePreviewState, HtmlPreviewAnchorHandle } from '~/components/artifacts/ArtifactHtmlPreview'
import type { FileAttachment } from '~/components/chat/attachments'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { ViewerPositionController } from '~/components/common/viewerPosition'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileNavigationTarget } from '~/lib/linkFragments'
import Globe from 'lucide-solid/icons/globe'
import { parse as parseHtml } from 'parse5'
import { batch, createEffect, createMemo, createRenderEffect, createSignal, Show, untrack } from 'solid-js'
import { ArtifactHtmlPreview, LOADING_HTML_PREVIEW_ANCHOR_HANDLE } from '~/components/artifacts/ArtifactHtmlPreview'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { showWarnToast } from '~/components/common/Toast'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { MAX_ARTIFACT_MARKUP_BYTES, MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { formatBytes } from '~/lib/formatBytes'
import { formatAnchorNotFoundMessage, resolveNavigationLineRange } from '~/lib/linkFragments'
import * as styles from './FileViewer.css'
import { TextFileView } from './TextFileView'

/**
 * Resolve the 1-based source line of a real HTML `id` attribute (any element)
 * or `<a name="...">` attribute via `parse5` so comments, `<script>`, `<style>`,
 * text prose, and `data-id` attributes are never mistaken for anchors and HTML
 * character references in attribute values decode naturally.
 */
function findHtmlSourceAnchorLine(bytes: Uint8Array, fragment: string): number | null {
  if (!fragment)
    return null
  const text = new TextDecoder().decode(bytes)
  const document = parseHtml(text, { sourceCodeLocationInfo: true })
  const stack: DefaultTreeAdapterTypes.ChildNode[] = [...document.childNodes].reverse()
  while (stack.length > 0) {
    const node = stack.pop()!
    if ('attrs' in node && Array.isArray(node.attrs)) {
      const isAnchorTag = node.tagName === 'a'
      for (const attr of node.attrs) {
        if ((attr.name === 'id' || (isAnchorTag && attr.name === 'name')) && attr.value === fragment) {
          const line = node.sourceCodeLocation?.attrs?.[attr.name]?.startLine
            ?? node.sourceCodeLocation?.startLine
          if (line !== undefined && line >= 1)
            return line
        }
      }
    }
    if ('content' in node && node.content && Array.isArray(node.content.childNodes)) {
      for (let i = node.content.childNodes.length - 1; i >= 0; i--)
        stack.push(node.content.childNodes[i]!)
    }
    if ('childNodes' in node && Array.isArray(node.childNodes)) {
      for (let i = node.childNodes.length - 1; i >= 0; i--)
        stack.push(node.childNodes[i]!)
    }
  }
  return null
}

export function effectiveHtmlMode(mode: 'preview' | 'source', length: number, total: number) {
  return length === total && total <= MAX_ARTIFACT_MARKUP_BYTES
    ? mode
    : 'source'
}

export function HtmlFileView(props: {
  position?: ViewerPositionController | undefined
  onStaticMount?: ((region: HTMLElement | undefined) => void) | undefined
  bytes: Uint8Array
  filePreview?: FilePreviewState | undefined
  totalSize: number
  filePath: string
  visible: boolean
  mode?: 'source' | 'preview' | undefined
  onModeChange?: ((mode: 'source' | 'preview') => void) | undefined
  onOpenInOfflineBrowserTab?: ((bytes: Uint8Array) => void) | undefined
  readiness?: RenderReadiness | undefined
  isTruncated?: boolean | undefined
  navigationTarget?: FileNavigationTarget | undefined
  onNavigationConsumed?: ((nonce: number) => void) | undefined
  selectionDestination?: SelectionDestination | undefined
  workerId?: string | undefined
  draftComments?: readonly ReviewDraftComment[] | undefined
  activeLinesComposer?: InlineLinesComposerState | undefined
  pendingQuoteTarget?: Extract<SelectionCommentTarget, { kind: 'file_quote' }> | undefined
  onSaveQuoteComment?: ((body: string, attachments: readonly FileAttachment[]) => Promise<boolean>) | undefined
  onCancelQuoteComment?: (() => void) | undefined
  highlightedCommentId?: string | undefined
  onHighlightedCommentHandled?: (() => void) | undefined
  commentsDisabled?: boolean | undefined
}) {
  const initialMode = untrack<'source' | 'preview'>(() => {
    if (props.mode !== undefined)
      return props.mode
    return !props.navigationTarget?.fragment && props.navigationTarget?.lineRange
      ? 'source'
      : 'preview'
  })
  const [internalMode, setInternalMode] = createSignal<'source' | 'preview'>(initialMode)
  const mode = () => props.mode ?? internalMode()
  const selectMode = (next: 'source' | 'preview') => {
    // A controlled mode update can remove the projection before the
    // parent observes its new key. Capture both panes while they exist.
    if (next !== mode())
      props.position?.beforeReplacement()
    batch(() => {
      props.onModeChange?.(next)
      setInternalMode(next)
    })
  }
  untrack(() => {
    if (initialMode === 'source' && props.mode === undefined)
      props.onModeChange?.('source')
  })
  const [anchorHandle, setAnchorHandle] = createSignal<HtmlPreviewAnchorHandle>(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
  const [previewContainerEl, setPreviewContainerEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const [previewMountVersion, setPreviewMountVersion] = createSignal(0)
  const quoteDrafts = createMemo(() =>
    (props.draftComments ?? []).filter(c => c.anchor?.target.case === 'fileQuote'),
  )
  const complete = () => props.bytes.length === props.totalSize
  const eligible = () => complete() && props.totalSize <= MAX_ARTIFACT_MARKUP_BYTES
  const openOffline = createMemo(() => {
    const open = props.onOpenInOfflineBrowserTab
    if (!open || !complete() || props.totalSize === 0 || props.totalSize > MAX_ARTIFACT_SOURCE_BYTES)
      return undefined
    return () => open(props.bytes)
  })
  const effectiveMode = () => effectiveHtmlMode(mode(), props.bytes.length, props.totalSize)
  const previewActive = () => effectiveMode() === 'preview' && props.visible
  let lastHandledNonce = 0
  let cachedAnchorLookup: { bytes: Uint8Array, fragment: string, line: number | null } | undefined
  const lookupHtmlSourceAnchorLine = (bytes: Uint8Array, fragment: string): number | null => {
    if (cachedAnchorLookup && cachedAnchorLookup.bytes === bytes && cachedAnchorLookup.fragment === fragment)
      return cachedAnchorLookup.line
    const line = findHtmlSourceAnchorLine(bytes, fragment)
    cachedAnchorLookup = { bytes, fragment, line }
    return line
  }

  // Reset synchronously before downstream effects whenever preview is hidden/inactive
  // OR `props.bytes` changes so a batched update + navigationTarget never reads a stale
  // `'ready'` handle pointing at a disposed or prior-content ShadowRoot.
  createRenderEffect(() => {
    void props.bytes
    void previewActive()
    setAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
    setPreviewMountVersion(0)
  })

  // Preview-mode navigation: switch immediately on pure line targets, wait for handle
  // readiness for fragments, jump to matching `#id`, fall back to Source on failed preview,
  // source-only anchors (`<a name>`), or line targets, else warn & consume.
  createEffect(() => {
    if (!previewActive() || props.filePreview?.retired)
      return
    const target = props.navigationTarget
    if (!target || target.nonce === lastHandledNonce)
      return
    if (!target.fragment && target.lineRange) {
      selectMode('source')
      return
    }
    const handle = anchorHandle()
    if (handle.status === 'loading')
      return
    if (target.fragment && handle.status === 'ready' && handle.scrollToId(target.fragment)) {
      lastHandledNonce = target.nonce
      props.onNavigationConsumed?.(target.nonce)
      return
    }
    if (target.fragment && (handle.status === 'failed' || lookupHtmlSourceAnchorLine(props.bytes, target.fragment) !== null)) {
      selectMode('source')
      return
    }
    const lineRange = resolveNavigationLineRange(target)
    if (lineRange !== null) {
      selectMode('source')
      return
    }
    showWarnToast(formatAnchorNotFoundMessage(target.fragment))
    lastHandledNonce = target.nonce
    props.onNavigationConsumed?.(target.nonce)
  })

  // Source-mode navigation: real `id` / `<a name>` attributes beat line-range fallback.
  const sourceNavigationTarget = createMemo<FileNavigationTarget | undefined>(() => {
    if (effectiveMode() === 'preview' || props.filePreview?.retired)
      return undefined
    const target = props.navigationTarget
    if (!target || target.nonce === lastHandledNonce)
      return undefined
    if (target.fragment) {
      const anchorLine = lookupHtmlSourceAnchorLine(props.bytes, target.fragment)
      if (anchorLine !== null) {
        return {
          lineRange: { startLine: anchorLine, endLine: anchorLine },
          nonce: target.nonce,
        }
      }
    }
    return target
  })

  return (
    <div>
      <div class={styles.htmlControls}>
        <PillGroup
          label="HTML file view"
          options={[
            {
              key: 'preview',
              label: 'Preview',
              ...(eligible()
                ? {}
                : { disabledReason: 'The file exceeds the preview size limit' }),
            },
            { key: 'source', label: 'Source' },
          ]}
          selectedKey={effectiveMode()}
          onSelect={selectMode}
          small
        />
        <Show when={openOffline()} keyed>
          {open => <IconButton icon={Globe} size="lg" title="Open in Offline Browser Tab" onClick={open} />}
        </Show>
        <Show when={!eligible()}>
          <span role="status">{`HTML preview requires a complete file of ${formatBytes(MAX_ARTIFACT_MARKUP_BYTES)} or less.`}</span>
        </Show>
      </div>
      <Show
        when={effectiveMode() === 'preview'}
        fallback={(
          <TextFileView
            position={props.position}
            viewerReadiness={props.readiness}
            content={props.bytes}
            totalSize={props.totalSize}
            filePath={props.filePath}
            visible={props.visible}
            isTruncated={props.isTruncated}
            navigationTarget={sourceNavigationTarget()}
            onNavigationConsumed={(nonce) => {
              lastHandledNonce = nonce
              props.onNavigationConsumed?.(nonce)
            }}
            selectionDestination={props.selectionDestination}
            workerId={props.workerId}
            draftComments={props.draftComments}
            activeComposer={props.activeLinesComposer}
            highlightedCommentId={props.highlightedCommentId}
            commentsDisabled={props.commentsDisabled}
          />
        )}
      >
        <div ref={setPreviewContainerEl} style={{ position: 'relative' }}>
          <SelectionQuotePopover
            class={styles.htmlPreviewBody}
            destination={props.selectionDestination}
            sourceFilePath={props.filePath}
            active={previewActive()}
          >
            <ArtifactHtmlPreview
              bytes={props.bytes}
              filePreview={props.filePreview}
              onStaticMount={(region) => {
                setPreviewMountVersion(v => (region ? v + 1 : 0))
                props.onStaticMount?.(region)
              }}
              onFragmentNavigation={props.position?.cancelRestore}
              visible={props.visible}
              readiness={props.readiness}
              onAnchorHandle={setAnchorHandle}
              onOpenInOfflineBrowserTab={openOffline()}
            />
          </SelectionQuotePopover>
          <Show when={quoteDrafts().length > 0 || props.pendingQuoteTarget !== undefined}>
            <FloatingCommentOverlay
              container={previewContainerEl}
              workerId={() => props.workerId ?? ''}
              comments={quoteDrafts}
              contentVersion={previewMountVersion}
              contentReady={() => previewMountVersion() > 0}
              pendingTarget={() => props.pendingQuoteTarget}
              onSavePending={props.onSaveQuoteComment}
              onCancelPending={props.onCancelQuoteComment}
              focusedCommentId={() => props.highlightedCommentId}
              onFocusedCommentHandled={props.onHighlightedCommentHandled}
              disabled={props.commentsDisabled}
            />
          </Show>
        </div>
      </Show>
    </div>
  )
}
