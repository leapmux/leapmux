import type { WorkspaceTitle } from '~/lib/workspaceTitle'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { pluralize } from '~/lib/plural'
import { workspaceTitleText } from '~/lib/workspaceTitle'

const TAB_NOUNS: Record<TabType, readonly [singular: string, plural?: string]> = {
  [TabType.UNSPECIFIED]: ['tab'],
  [TabType.AGENT]: ['agent'],
  [TabType.TERMINAL]: ['terminal'],
  [TabType.FILE]: ['file'],
  [TabType.IMAGE]: ['image'],
  [TabType.ARTIFACT]: ['artifact'],
  [TabType.ARTIFACT_GROUP]: ['artifact group'],
  [TabType.ARTIFACTS]: ['artifact library', 'artifact libraries'],
  [TabType.BROWSER]: ['browser'],
  [TabType.COMPUTER]: ['computer'],
  [TabType.USAGE]: ['usage tab'],
  [TabType.SIDE_CHATS]: ['side chats tab'],
  [TabType.MEMORY]: ['memory tab'],
  [TabType.AUTOMATION]: ['automation tab'],
  [TabType.PREVIOUS_ATTEMPT]: ['previous attempt tab'],
  [TabType.OVERVIEW]: ['overview tab'],
  [TabType.SEARCH]: ['search tab'],
}

/** The tabs of a workspace in words, such as "2 agents, 1 terminal". The Hub knows nothing else about a tab. */
export function tabsInWords(tabs: readonly { readonly type: TabType }[]): string {
  const counts = new Map<TabType, number>()
  for (const { type } of tabs)
    counts.set(type, (counts.get(type) ?? 0) + 1)
  if (counts.size === 0)
    return 'No tabs'
  return [...counts]
    .sort(([a], [b]) => a - b)
    .map(([type, count]) => pluralize(count, ...(TAB_NOUNS[type] ?? TAB_NOUNS[TabType.UNSPECIFIED])))
    .join(', ')
}

/** What identifies a workspace for the user: its title, or its tabs while nobody can give the title. */
export function workspaceLabel(title: WorkspaceTitle, tabs: () => readonly { readonly type: TabType }[]): string {
  return title.kind === 'unavailable'
    ? tabsInWords(tabs())
    : workspaceTitleText(title)
}
