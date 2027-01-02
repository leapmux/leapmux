import type { LucideIcon } from 'lucide-solid'
import type { SideChatSource } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ReviewCommentAnchor } from '~/generated/proto/leapmux/v1/git_pb'
import FileChartColumn from 'lucide-solid/icons/file-chart-column'
import FileText from 'lucide-solid/icons/file-text'
import Globe from 'lucide-solid/icons/globe'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import Monitor from 'lucide-solid/icons/monitor'
import Quote from 'lucide-solid/icons/quote'
import Target from 'lucide-solid/icons/target'
import Terminal from 'lucide-solid/icons/terminal'
import { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { reviewCommentLines } from '~/lib/reviewMessage'

/** The anchor of a source, which is absent for `/btw`, a goal, a picked element or region, and a plain selection. */
export function sideChatAnchor(source: SideChatSource | undefined): ReviewCommentAnchor | undefined {
  return source?.subject.case === 'anchor' ? source.subject.value : undefined
}

/** A pick's excerpt is a fenced block for the model. Its label already
 * describes the element. Show only additional text that the desktop read. */
export function sideChatPreview(source: SideChatSource): string {
  if (source.subject.case !== 'unanchored')
    return source.excerpt
  const { kind, label } = source.subject.value
  if (kind === SideChatSourceKind.BROWSER_ELEMENT)
    return ''
  if (kind !== SideChatSourceKind.COMPUTER_ELEMENT)
    return source.excerpt

  // FormatPickBlock writes one quoted line. Never interpret desktop text as markup.
  const quoted = /^ocr_untrusted: (".*")$/m.exec(source.excerpt)?.[1]
  if (!quoted)
    return ''
  let text: string
  try {
    text = JSON.parse(quoted)
  }
  catch {
    // Go's %q can use escapes outside JSON, such as \x00.
    text = quoted.slice(1, -1)
  }
  return label.includes(`"${text}"`) ? '' : text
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
      case SideChatSourceKind.COMPUTER_ELEMENT:
        return Monitor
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
