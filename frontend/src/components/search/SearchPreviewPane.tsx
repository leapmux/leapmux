import type { Theme } from '@pierre/highlights/core'
import type { ChatRow } from '~/components/chat/model/row'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SearchHit, SearchTextSegment } from '~/generated/proto/leapmux/v1/search_pb'
import type { CachedToken } from '~/lib/tokenLines'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { prepareChatRow } from '~/components/chat/rowPreparation'
import { SearchDomain } from '~/generated/proto/leapmux/v1/search_pb'
import {
  ensureHighlightsWasmSync,
  highlightsStatus,
  resolveHighlightsLang,
  tokenizeLines,
  useHighlightsWasm,
} from '~/lib/highlightsEngine'
import { guessLanguage } from '~/lib/languageMap'
import { getLoadedSyntaxTheme, loadSyntaxPair } from '~/lib/syntaxThemes'
import { syntaxThemePair } from '~/lib/syntaxThemeState'
import { mergeLineTokens, toCachedTokens } from '~/lib/tokenLines'
import * as styles from './SearchExperience.css'
import { HighlightedSegments } from './SearchResultRow'
import '~/components/chat/providers'

export interface SearchPreviewPaneProps {
  readonly hit: SearchHit | null
  readonly workerLabel?: string | undefined
  readonly canStep: boolean
  readonly onPrevious: () => void
  readonly onNext: () => void
  readonly onOpen: (hit: SearchHit) => void
}

interface HighlightedTokenPiece {
  readonly text: string
  readonly className?: string | undefined
  readonly matched: boolean
}

function overlaySnippetHighlights(
  tokens: readonly CachedToken[],
  segments: readonly SearchTextSegment[],
): HighlightedTokenPiece[] {
  const out: HighlightedTokenPiece[] = []
  let tokIdx = 0
  let tokOffset = 0
  let segIdx = 0
  let segOffset = 0

  while (tokIdx < tokens.length && segIdx < segments.length) {
    const tok = tokens[tokIdx]!
    const seg = segments[segIdx]!
    const tokRem = tok.content.length - tokOffset
    const segRem = seg.text.length - segOffset
    if (tokRem <= 0) {
      tokIdx++
      tokOffset = 0
      continue
    }
    if (segRem <= 0) {
      segIdx++
      segOffset = 0
      continue
    }
    const take = Math.min(tokRem, segRem)
    const slice = tok.content.slice(tokOffset, tokOffset + take)
    if (slice.length > 0) {
      out.push({
        text: slice,
        className: tok.className,
        matched: seg.matched,
      })
    }
    tokOffset += take
    segOffset += take
    if (tokOffset >= tok.content.length) {
      tokIdx++
      tokOffset = 0
    }
    if (segOffset >= seg.text.length) {
      segIdx++
      segOffset = 0
    }
  }
  return out
}

function extractToolPreviewText(row: Extract<ChatRow, { kind: 'tool' }>): string | null {
  const parts: string[] = []
  const heading = (row.call.title || row.call.label || row.call.name).trim()
  if (heading)
    parts.push(heading)
  if ('result' in row.call && row.call.result) {
    const res = row.call.result as unknown as Record<string, unknown>
    for (const key of ['text', 'output', 'stdout', 'stderr']) {
      const value = res[key]
      if (typeof value === 'string' && value.trim()) {
        parts.push(value.trim())
        break
      }
    }
  }
  return parts.length > 0 ? parts.join('\n') : null
}

function extractNotificationPreviewText(row: Extract<ChatRow, { kind: 'notification' }>): string | null {
  const parts: string[] = []
  for (const entry of row.thread.entries) {
    switch (entry.kind) {
      case 'text':
      case 'status':
      case 'divider':
        if (entry.text.trim())
          parts.push(entry.text.trim())
        break
      case 'subagent-report':
        if (entry.text.trim())
          parts.push(entry.text.trim())
        break
      case 'group':
        if (entry.entry.trim())
          parts.push(`${entry.prefix}: ${entry.entry}`.trim())
        break
      case 'command-output':
        if (entry.command?.trim())
          parts.push(entry.command.trim())
        if (entry.result.output.trim())
          parts.push(entry.result.output.trim())
        break
      case 'auto-review':
        if (entry.action.trim())
          parts.push(entry.action.trim())
        break
      case 'hook':
        if (entry.detail?.trim())
          parts.push(entry.detail.trim())
        break
      case 'retry':
        if (entry.error?.trim())
          parts.push(entry.error.trim())
        break
      default:
        break
    }
  }
  return parts.length > 0 ? parts.join('\n') : null
}

function extractPreviewMessageText(message: AgentChatMessage): string | null {
  try {
    const { extraction } = prepareChatRow(message)
    if (extraction.kind === 'row') {
      const { row } = extraction
      switch (row.kind) {
        case 'assistant-text':
        case 'assistant-thinking':
        case 'assistant-plan':
        case 'plan-execution': {
          const text = row.text.trim()
          if (text)
            return text
          break
        }
        case 'user': {
          const fragments: string[] = []
          const trimmed = row.text.trim()
          if (trimmed)
            fragments.push(trimmed)
          for (const att of row.attachments) {
            const name = att.filename?.trim()
            if (name)
              fragments.push(name)
          }
          if (fragments.length > 0)
            return fragments.join('\n')
          break
        }
        case 'artifactPublication': {
          const joined = [row.title, row.summary, row.fileName].map(v => v.trim()).filter(Boolean).join('\n')
          if (joined)
            return joined
          break
        }
        case 'artifactGroupPublication': {
          const joined = [row.title, row.summary].map(v => v.trim()).filter(Boolean).join('\n')
          if (joined)
            return joined
          break
        }
        case 'tool': {
          const text = extractToolPreviewText(row)
          if (text)
            return text
          break
        }
        case 'notification': {
          const text = extractNotificationPreviewText(row)
          if (text)
            return text
          break
        }
        case 'control-response': {
          const text = row.display.kind === 'label'
            ? row.display.text.trim()
            : row.display.message.trim()
          if (text)
            return text
          break
        }
        case 'hidden':
        case 'divider':
          break
      }
    }
  }
  catch {
    // Fall back to pre-extracted replyText below; never dump raw JSON bytes.
  }
  const reply = message.replyText?.trim()
  return reply && reply.length > 0 ? reply : null
}

function TokenizedLine(props: { readonly tokens: readonly CachedToken[] }) {
  return (
    <For each={props.tokens}>
      {tok => (
        <Show when={tok.className} fallback={tok.content}>
          {cls => <span data-syntax-token="" class={cls()}>{tok.content}</span>}
        </Show>
      )}
    </For>
  )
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
  const [contextMessages, setContextMessages] = createSignal<readonly { seq: bigint, text: string }[]>([])
  const [loadingContext, setLoadingContext] = createSignal(false)
  const [syntaxThemes, setSyntaxThemes] = createSignal<{ light: Theme, dark: Theme } | null>(null)

  useHighlightsWasm(() => props.hit?.target.case === 'code')

  createEffect(() => {
    if (props.hit?.target.case !== 'code')
      return
    const pair = syntaxThemePair()
    const syncLight = getLoadedSyntaxTheme(pair.light)
    const syncDark = getLoadedSyntaxTheme(pair.dark)
    if (syncLight && syncDark) {
      setSyntaxThemes({ light: syncLight, dark: syncDark })
      return
    }
    let cancelled = false
    onCleanup(() => {
      cancelled = true
    })
    void loadSyntaxPair(pair).then((loaded) => {
      if (!cancelled)
        setSyntaxThemes(loaded)
    }).catch(() => {
      // Degrade cleanly to plain text when syntax themes cannot load.
    })
  })

  const tokenizedCodePreview = createMemo<readonly (readonly CachedToken[])[] | null>(() => {
    const current = props.hit
    if (!current || current.target.case !== 'code')
      return null
    const ready = highlightsStatus() === 'ready' || ensureHighlightsWasmSync()
    if (!ready)
      return null
    const themes = syntaxThemes()
    if (!themes)
      return null
    const codeTarget = current.target.value
    const rawLang = codeTarget.language || guessLanguage(codeTarget.relPath || codeTarget.absPath) || ''
    const resolvedLang = resolveHighlightsLang(rawLang)
    if (resolvedLang === 'text')
      return null
    const matchedLineText = current.snippet.map(s => s.text).join('')
    const combined = [...codeTarget.contextBefore, matchedLineText, ...codeTarget.contextAfter].join('\n')
    try {
      const rawLines = tokenizeLines(combined, resolvedLang, themes)
      if (!rawLines)
        return null
      const cached = toCachedTokens(mergeLineTokens(rawLines))
      const expectedLineCount = codeTarget.contextBefore.length + 1 + codeTarget.contextAfter.length
      if (cached.length !== expectedLineCount)
        return null
      return cached
    }
    catch {
      return null
    }
  })

  createEffect(() => {
    const current = props.hit
    setContextMessages([])
    setLoadingContext(false)
    if (!current || current.domain !== SearchDomain.CHAT || current.target.case !== 'chat')
      return

    const ctrl = new AbortController()
    onCleanup(() => ctrl.abort())
    setLoadingContext(true)
    const chatTarget = current.target.value
    void workerAgent.getAgentMessages(
      current.workerId,
      {
        agentId: chatTarget.agentId,
        lookups: [{ seq: chatTarget.seq, precedingRows: 2 }],
        includeReplyText: true,
        includeClosed: Boolean(current.isClosed || chatTarget.isHistoricalAttempt),
      },
      { signal: ctrl.signal },
    ).then((resp) => {
      if (ctrl.signal.aborted)
        return
      const extracted: { seq: bigint, text: string }[] = []
      for (const m of resp.messages) {
        const text = extractPreviewMessageText(m)
        if (text)
          extracted.push({ seq: m.seq, text })
      }
      setContextMessages(extracted)
    }).catch(() => {
      // Fall back to the snippet already included in SearchHit.
    }).finally(() => {
      if (!ctrl.signal.aborted)
        setLoadingContext(false)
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
                  const matchedLinePieces = createMemo<readonly HighlightedTokenPiece[] | null>(() => {
                    const lines = tokenizedCodePreview()
                    if (!lines)
                      return null
                    const matchedTokens = lines[before().length]
                    if (!matchedTokens)
                      return null
                    const segs = hit().snippet
                    if (matchedTokens.map(t => t.content).join('') !== segs.map(s => s.text).join(''))
                      return null
                    return overlaySnippetHighlights(matchedTokens, segs)
                  })
                  return (
                    <pre class={styles.codePreviewPre} data-testid="search-preview-code">
                      <For each={before()}>
                        {(line, i) => {
                          const tokens = () => tokenizedCodePreview()?.[i()]
                          return (
                            <>
                              <span>{`${lineNum() - before().length + i()}  `}</span>
                              <Show when={tokens()} fallback={<span>{line}</span>}>
                                {toks => <TokenizedLine tokens={toks()} />}
                              </Show>
                              {'\n'}
                            </>
                          )
                        }}
                      </For>
                      <span>{`${lineNum()}  `}</span>
                      <Show
                        when={matchedLinePieces()}
                        fallback={<HighlightedSegments segments={hit().snippet} active />}
                      >
                        {pieces => (
                          <For each={pieces()}>
                            {piece => (
                              <Show
                                when={piece.matched}
                                fallback={(
                                  <Show when={piece.className} fallback={<span>{piece.text}</span>}>
                                    {cls => <span data-syntax-token="" class={cls()}>{piece.text}</span>}
                                  </Show>
                                )}
                              >
                                <mark class={styles.matchMark} classList={{ [styles.matchMarkActive]: true }}>
                                  <Show when={piece.className} fallback={piece.text}>
                                    {cls => <span data-syntax-token="" class={cls()}>{piece.text}</span>}
                                  </Show>
                                </mark>
                              </Show>
                            )}
                          </For>
                        )}
                      </Show>
                      {'\n'}
                      <For each={after()}>
                        {(line, i) => {
                          const tokens = () => tokenizedCodePreview()?.[before().length + 1 + i()]
                          return (
                            <>
                              <span>{`${lineNum() + 1 + i()}  `}</span>
                              <Show when={tokens()} fallback={<span>{line}</span>}>
                                {toks => <TokenizedLine tokens={toks()} />}
                              </Show>
                              {'\n'}
                            </>
                          )
                        }}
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

              <Show when={loadingContext()}>
                <div class={styles.resultMeta}>
                  {hit().isClosed ? 'Loading retained closed-chat context…' : 'Loading surrounding chat context…'}
                </div>
              </Show>
              <For each={contextMessages()}>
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
