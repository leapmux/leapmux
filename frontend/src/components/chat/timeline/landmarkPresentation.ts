import type { LucideIcon } from 'lucide-solid'
import type { EpisodeState } from './episodes'
import type { LandmarkRole } from './landmark'
import Check from 'lucide-solid/icons/check'
import Circle from 'lucide-solid/icons/circle'
import CircleCheck from 'lucide-solid/icons/circle-check'
import CircleSlash from 'lucide-solid/icons/circle-slash'
import CircleX from 'lucide-solid/icons/circle-x'
import FileText from 'lucide-solid/icons/file-text'
import Loader from 'lucide-solid/icons/loader'
import MessageSquare from 'lucide-solid/icons/message-square'
import OctagonExclamationPoint from 'lucide-solid/icons/octagon-exclamation-point'
import Reply from 'lucide-solid/icons/reply'
import Shrink from 'lucide-solid/icons/shrink'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { firstNonEmptyLine } from '../rendererUtils'

export interface LandmarkPresentation {
  label: string
  icon: LucideIcon
  /** WCAG AA semantic token shared by rail marks and foreground icons. */
  tone: string
}

export const EPISODE_WITHOUT_PROMPT_LABEL = 'Before the first prompt'

export const LANDMARK_PRESENTATION = {
  'prompt': {
    label: 'Your message',
    icon: MessageSquare,
    tone: '--primary',
  },
  'answer': {
    label: 'Your response',
    icon: Reply,
    tone: '--primary',
  },
  'turn-waiting': {
    label: 'Agent finished',
    icon: CircleCheck,
    tone: '--success-text',
  },
  'turn-interrupted': {
    label: 'Turn interrupted',
    icon: CircleSlash,
    tone: '--warning-text',
  },
  'turn-failed': {
    label: 'Turn failed',
    icon: CircleX,
    tone: '--danger-text',
  },
  'agent-error': {
    label: 'Agent error',
    icon: OctagonExclamationPoint,
    tone: '--danger-text',
  },
  'turn-continued': {
    label: 'Turn ended',
    icon: Circle,
    tone: '--muted-foreground',
  },
  'report': {
    label: 'Subagent report',
    icon: FileText,
    tone: '--muted-foreground',
  },
  'compaction': {
    label: 'Context compacted',
    icon: Shrink,
    tone: '--muted-foreground',
  },
  'failed-row': {
    label: 'Failed step',
    icon: TriangleExclamationPoint,
    tone: '--danger-text',
  },
} satisfies Record<LandmarkRole, LandmarkPresentation>

export const EPISODE_STATE_PRESENTATION = {
  working: {
    label: 'Working',
    icon: Loader,
    tone: '--primary',
  },
  waiting: LANDMARK_PRESENTATION['turn-waiting'],
  failed: LANDMARK_PRESENTATION['turn-failed'],
  interrupted: LANDMARK_PRESENTATION['turn-interrupted'],
  done: {
    label: 'Done',
    icon: Check,
    tone: '--muted-foreground',
  },
} satisfies Record<EpisodeState, LandmarkPresentation>

/** Single-line display label for an episode prompt, falling back for startless or unresolved episodes. */
export function episodePromptLabel(hasStart: boolean, resolvedLabel: string | undefined): string {
  if (!hasStart)
    return EPISODE_WITHOUT_PROMPT_LABEL
  const line = firstNonEmptyLine(resolvedLabel)
  return line ?? LANDMARK_PRESENTATION.prompt.label
}
