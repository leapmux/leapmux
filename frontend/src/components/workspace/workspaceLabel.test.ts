import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { tabsInWords, workspaceLabel } from './workspaceLabel'

const tabs = (...types: TabType[]) => types.map(type => ({ type }))

describe('tabsInWords', () => {
  it.each<[string, TabType[]]>([
    ['No tabs', []],
    ['1 agent', [TabType.AGENT]],
    ['2 agents, 1 terminal', [TabType.TERMINAL, TabType.AGENT, TabType.AGENT]],
    ['1 agent, 1 file, 2 artifact libraries, 1 usage tab, 1 artifact group', [TabType.ARTIFACT_GROUP, TabType.USAGE, TabType.FILE, TabType.ARTIFACTS, TabType.AGENT, TabType.ARTIFACTS]],
    ['1 tab', [99 as TabType]],
  ])('%s', (want, types) => {
    expect(tabsInWords(tabs(...types))).toBe(want)
  })
})

describe('workspaceLabel', () => {
  it('uses the tabs only in the place of a title that nobody can give', () => {
    const agents = () => tabs(TabType.AGENT)
    expect(workspaceLabel({ kind: 'known', title: 'Release', changeId: 'x' }, agents)).toBe('Release')
    expect(workspaceLabel({ kind: 'known', title: '', changeId: '' }, agents)).toBe('Untitled workspace')
    expect(workspaceLabel({ kind: 'loading' }, agents)).toBe('Loading title…')
    expect(workspaceLabel({ kind: 'unavailable' }, agents)).toBe('1 agent')
  })
})
