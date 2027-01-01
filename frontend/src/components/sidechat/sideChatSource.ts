import type { LucideIcon } from 'lucide-solid'
import type { SideChatSource } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ReviewCommentAnchor } from '~/generated/proto/leapmux/v1/git_pb'
import FileChartColumn from 'lucide-solid/icons/file-chart-column'
import FileText from 'lucide-solid/icons/file-text'
import Globe from 'lucide-solid/icons/globe'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import Quote from 'lucide-solid/icons/quote'
import Target from 'lucide-solid/icons/target'
import Terminal from 'lucide-solid/icons/terminal'
import { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { reviewCommentLines } from '~/lib/reviewMessage'

/** The anchor of a source, which is absent for `/btw`, a goal, a Browser element, and a plain selection. */
export function sideChatAnchor(source: SideChatSource | undefined): ReviewCommentAnchor | undefined {
  return source?.subject.case === 'anchor' ? source.subject.value : undefined
}

/** One line that tells the user what a side chat is about, such as "backoff.go, lines 18-19". */
export function sideChatLocation(source: SideChatSource): string {
  if (source.subject.case === 'unanchored')
    return source.subject.value.label
  const anchor = sideChatAnchor(source)
  const target = anchor?.target
  const lines = reviewCommentLines({ anchor })
  const join = (title: string) => lines ? `${title}, ${lines}` : title
  switch (target?.case) {
    case 'fileDiff':
    case 'fileLines':
    case 'fileQuote':
      return join(target.value.filePath)
    case 'artifact':
      return `${target.value.artifactTitle} ${lines}`
    case 'chatMessage':
      return join(target.value.agentTitle)
    case 'terminal':
      return join(`Terminal ${target.value.terminalTitle}`)
    default:
      return ''
  }
}

export function sideChatIcon(source: SideChatSource): LucideIcon {
  if (source.subject.case === 'unanchored') {
    switch (source.subject.value.kind) {
      case SideChatSourceKind.GOAL:
        return Target
      case SideChatSourceKind.BROWSER_ELEMENT:
        return Globe
      case SideChatSourceKind.SELECTION:
        return Quote
      default:
        return MessageCircleQuestionMark
    }
  }
  switch (sideChatAnchor(source)?.target.case) {
    case 'artifact':
      return FileChartColumn
    case 'chatMessage':
      return Quote
    case 'terminal':
      return Terminal
    default:
      return FileText
  }
}
