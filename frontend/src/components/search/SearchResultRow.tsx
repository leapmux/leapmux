import type { SearchHit, SearchTextSegment } from '~/generated/proto/leapmux/v1/search_pb'
import BookOpen from 'lucide-solid/icons/book-open'
import FileCode from 'lucide-solid/icons/file-code'
import FileText from 'lucide-solid/icons/file-text'
import MessageSquare from 'lucide-solid/icons/message-square'
import MessageSquareCode from 'lucide-solid/icons/message-square-code'
import Zap from 'lucide-solid/icons/zap'
import { For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { SearchDomain } from '~/generated/proto/leapmux/v1/search_pb'
import * as styles from './SearchExperience.css'

export function domainBadgeLabel(hit: SearchHit): string {
  switch (hit.domain) {
    case SearchDomain.CHAT:
      if (hit.isClosed)
        return 'Closed chat'
      if (hit.target.case === 'chat' && hit.target.value.isHistoricalAttempt)
        return 'Earlier attempt'
      return 'Chat'
    case SearchDomain.CODE:
      return hit.target.case === 'code' && hit.target.value.language
        ? hit.target.value.language
        : 'File'
    case SearchDomain.ARTIFACT:
      return 'Artifact'
    case SearchDomain.MEMORY:
      return hit.target.case === 'memory' && hit.target.value.level
        ? hit.target.value.level
        : 'Memory'
    case SearchDomain.REVIEW: {
      if (hit.target.case === 'review') {
        switch (hit.target.value.anchor?.target.case) {
          case 'fileDiff':
            return 'Diff review'
          case 'fileLines':
            return 'File review'
          case 'fileQuote':
            return 'Quote review'
          case 'artifact':
            return 'Artifact review'
          case 'chatMessage':
            return 'Chat review'
          case undefined:
            break
        }
      }
      return 'Review'
    }
    case SearchDomain.AUTOMATION:
      return 'Automation'
    default:
      return 'Result'
  }
}

function domainIcon(domain: SearchDomain) {
  switch (domain) {
    case SearchDomain.CHAT:
      return MessageSquare
    case SearchDomain.CODE:
      return FileCode
    case SearchDomain.ARTIFACT:
      return FileText
    case SearchDomain.MEMORY:
      return BookOpen
    case SearchDomain.REVIEW:
      return MessageSquareCode
    case SearchDomain.AUTOMATION:
      return Zap
    default:
      return FileText
  }
}

export function HighlightedSegments(props: {
  readonly segments: readonly SearchTextSegment[]
  readonly active?: boolean | undefined
}) {
  return (
    <For each={props.segments}>
      {seg => (
        <Show when={seg.matched} fallback={<span>{seg.text}</span>}>
          <mark class={styles.matchMark} classList={{ [styles.matchMarkActive]: Boolean(props.active) }}>
            {seg.text}
          </mark>
        </Show>
      )}
    </For>
  )
}

export interface SearchResultRowProps {
  readonly hit: SearchHit
  readonly selected: boolean
  readonly workerLabel?: string | undefined
  readonly onSelect: () => void
  readonly onOpen: () => void
}

export function SearchResultRow(props: SearchResultRowProps) {
  const subtitle = () => {
    const parts: string[] = []
    if (props.workerLabel)
      parts.push(props.workerLabel)
    if (props.hit.subtitle)
      parts.push(props.hit.subtitle)
    if (props.hit.target.case === 'review' && props.hit.target.value.attachmentNames.length > 0)
      parts.push(`Attachments: ${props.hit.target.value.attachmentNames.join(', ')}`)
    return parts.join(' · ')
  }

  return (
    <button
      type="button"
      class={styles.resultRow}
      classList={{ [styles.resultRowSelected]: props.selected }}
      data-testid="search-result-row"
      data-hit-id={props.hit.hitId}
      data-selected={props.selected ? 'true' : undefined}
      onClick={() => props.onSelect()}
      onDblClick={() => props.onOpen()}
    >
      <div class={styles.resultHeader}>
        <div class={styles.resultTitleGroup}>
          <Icon icon={domainIcon(props.hit.domain)} size="xs" />
          <ClippedText text={props.hit.title || props.hit.hitId} />
        </div>
        <Show when={props.hit.duplicateSummary} fallback={<span class={styles.resultBadge}>{domainBadgeLabel(props.hit)}</span>}>
          {dup => <span class={styles.resultBadge}>{dup()}</span>}
        </Show>
      </div>
      <Show when={subtitle()}>
        {meta => <ClippedText text={meta()} class={styles.resultMeta} />}
      </Show>
      <Show when={props.hit.snippet.length > 0}>
        <div class={styles.resultSnippet}>
          <HighlightedSegments segments={props.hit.snippet} active={props.selected} />
        </div>
      </Show>
    </button>
  )
}
