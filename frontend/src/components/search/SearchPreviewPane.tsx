import type { SearchHit } from '~/generated/proto/leapmux/v1/search_pb'
import { createEffect, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { SearchDomain } from '~/generated/proto/leapmux/v1/search_pb'
import * as styles from './SearchExperience.css'
import { HighlightedSegments } from './SearchResultRow'

export interface SearchPreviewPaneProps {
  readonly hit: SearchHit | null
  readonly workerLabel?: string | undefined
  readonly canStep: boolean
  readonly onPrevious: () => void
  readonly onNext: () => void
  readonly onOpen: (hit: SearchHit) => void
}

function openActionLabel(hit: SearchHit): string {
  switch (hit.domain) {
    case SearchDomain.CHAT:
      if (hit.isClosed)
        return 'Preview Closed Chat'
      if (hit.target.case === 'chat' && hit.target.value.isHistoricalAttempt)
        return 'Open Earlier Attempt'
      return 'Open in Chat'
    case SearchDomain.CODE:
      return 'Open File'
    case SearchDomain.ARTIFACT:
      return 'Open Artifact'
    case SearchDomain.MEMORY:
      return 'Open Memory'
    case SearchDomain.REVIEW:
      return 'Open Review'
    case SearchDomain.AUTOMATION:
      return 'Open Automation'
    default:
      return 'Open Result'
  }
}

function reviewAnchorSummary(hit: SearchHit): string | null {
  if (hit.target.case !== 'review')
    return null
  const anchor = hit.target.value.anchor?.target
  if (!anchor)
    return hit.target.value.filePath || null
  switch (anchor.case) {
    case 'fileDiff': {
      const a = anchor.value
      const newSpan = a.newStartLine > 0 ? `New L${a.newStartLine}${a.newEndLine > a.newStartLine ? `–${a.newEndLine}` : ''}` : ''
      const oldSpan = a.oldStartLine > 0 ? `Old L${a.oldStartLine}${a.oldEndLine > a.oldStartLine ? `–${a.oldEndLine}` : ''}` : ''
      return [a.filePath, a.diffBase, oldSpan, newSpan].filter(Boolean).join(' · ')
    }
    case 'fileLines': {
      const a = anchor.value
      const span = a.startLine > 0 ? `L${a.startLine}${a.endLine > a.startLine ? `–${a.endLine}` : ''}` : ''
      return [a.filePath, a.diffBase, span].filter(Boolean).join(' · ')
    }
    case 'fileQuote': {
      const a = anchor.value
      const span = a.startLine > 0 ? `L${a.startLine}${a.endLine > a.startLine ? `–${a.endLine}` : ''}` : ''
      return [a.filePath, span, a.quoteExact ? `“${a.quoteExact}”` : ''].filter(Boolean).join(' · ')
    }
    case 'artifact': {
      const a = anchor.value
      return [a.artifactTitle, a.artifactOrdinal > 0n ? `v${a.artifactOrdinal.toString()}` : '', a.elementLabel, a.quoteExact ? `“${a.quoteExact}”` : ''].filter(Boolean).join(' · ')
    }
    case 'chatMessage': {
      const a = anchor.value
      return [a.agentTitle, a.messageSeq > 0n ? `#${a.messageSeq.toString()}` : '', a.quoteExact ? `“${a.quoteExact}”` : ''].filter(Boolean).join(' · ')
    }
    default:
      return null
  }
}

export function SearchPreviewPane(props: SearchPreviewPaneProps) {
  const [closedPreviewMessages, setClosedPreviewMessages] = createSignal<readonly { seq: bigint, text: string }[]>([])
  const [loadingClosed, setLoadingClosed] = createSignal(false)

  createEffect(() => {
    const current = props.hit
    setClosedPreviewMessages([])
    setLoadingClosed(false)
    if (!current || current.domain !== SearchDomain.CHAT || !current.isClosed || current.target.case !== 'chat')
      return

    const ctrl = new AbortController()
    onCleanup(() => ctrl.abort())
    setLoadingClosed(true)
    const chatTarget = current.target.value
    void workerAgent.getAgentMessages(
      current.workerId,
      {
        agentId: chatTarget.agentId,
        lookups: [{ seq: chatTarget.seq, precedingRows: 2 }],
        includeReplyText: true,
        includeClosed: true,
      },
      { signal: ctrl.signal },
    ).then((resp) => {
      if (ctrl.signal.aborted)
        return
      const decoder = new TextDecoder()
      setClosedPreviewMessages(resp.messages.map(m => ({
        seq: m.seq,
        text: m.replyText && m.replyText.length > 0 ? m.replyText : decoder.decode(m.content),
      })))
    }).catch(() => {
      // Fall back to the snippet already included in SearchHit.
    }).finally(() => {
      if (!ctrl.signal.aborted)
        setLoadingClosed(false)
    })
  })

  return (
    <div class={styles.previewPane} data-testid="search-preview-pane">
      <Show
        when={props.hit}
        fallback={(
          <div class={styles.emptyState}>
            Select a search result to inspect context and jump directly to it.
          </div>
        )}
      >
        {hit => (
          <>
            <div class={styles.previewHeader}>
              <div class={styles.previewHeaderTitle}>
                <div class={styles.previewTitleText}>{hit().title || hit().hitId}</div>
                <div class={styles.previewSubtitleText}>
                  {[props.workerLabel, hit().subtitle].filter(Boolean).join(' · ')}
                  <Show when={(() => {
                    const t = hit().target
                    return t.case === 'chat' && t.value.isHistoricalAttempt
                  })()}
                  >
                    {' '}
                    <span class={styles.resultBadge} data-testid="search-preview-earlier-attempt">Earlier attempt</span>
                  </Show>
                </div>
              </div>
              <div class={styles.previewActions}>
                <button
                  type="button"
                  class="outline"
                  data-testid="search-preview-prev"
                  disabled={!props.canStep}
                  onClick={() => props.onPrevious()}
                >
                  Previous
                </button>
                <button
                  type="button"
                  class="outline"
                  data-testid="search-preview-next"
                  disabled={!props.canStep}
                  onClick={() => props.onNext()}
                >
                  Next
                </button>
                <Show when={!hit().isClosed}>
                  <button
                    type="button"
                    data-testid="search-preview-open"
                    onClick={() => props.onOpen(hit())}
                  >
                    {openActionLabel(hit())}
                  </button>
                </Show>
              </div>
            </div>
            <div class={styles.horizontalDivider} />
            <div class={styles.previewBody}>
              <Show when={(() => {
                const t = hit().target
                return t.case === 'code' ? t.value : null
              })()}
              >
                {(code) => {
                  const lineNum = () => hit().locator?.line ?? 1
                  const before = () => code().contextBefore
                  const after = () => code().contextAfter
                  return (
                    <pre class={styles.codePreviewPre} data-testid="search-preview-code">
                      <For each={before()}>
                        {(line, i) => (
                          <span>{`${lineNum() - before().length + i()}  ${line}\n`}</span>
                        )}
                      </For>
                      <span>{`${lineNum()}  `}</span>
                      <HighlightedSegments segments={hit().snippet} active />
                      {'\n'}
                      <For each={after()}>
                        {(line, i) => (
                          <span>{`${lineNum() + 1 + i()}  ${line}\n`}</span>
                        )}
                      </For>
                    </pre>
                  )
                }}
              </Show>

              <Show when={hit().target.case !== 'code'}>
                <div class={styles.previewCard}>
                  <Show when={reviewAnchorSummary(hit())}>
                    {summary => <div class={styles.resultMeta} data-testid="search-preview-review-anchor">{summary()}</div>}
                  </Show>
                  <HighlightedSegments segments={hit().snippet} active />
                  <Show when={(() => {
                    const t = hit().target
                    return t.case === 'review' && t.value.attachmentNames.length > 0 ? t.value.attachmentNames : null
                  })()}
                  >
                    {names => (
                      <div class={styles.resultMeta} data-testid="search-preview-review-attachments">
                        {`Attachments: ${names().join(', ')}`}
                      </div>
                    )}
                  </Show>
                </div>
              </Show>

              <Show when={hit().isClosed && loadingClosed()}>
                <div class={styles.resultMeta}>Loading retained closed-chat context…</div>
              </Show>
              <For each={closedPreviewMessages()}>
                {msg => (
                  <div class={styles.previewCard}>
                    <div class={styles.resultMeta}>{`Message #${msg.seq.toString()}`}</div>
                    <div>{msg.text}</div>
                  </div>
                )}
              </For>
            </div>
          </>
        )}
      </Show>
    </div>
  )
}
