import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { SideChatSourceSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { selectionSource } from '~/test-support/sideChats'
import { sideChatAnchor, sideChatLocation } from './sideChatSource'

type Target = MessageInitShape<typeof ReviewCommentAnchorSchema>['target'] & object

describe('sideChatLocation', () => {
  it.each<[Target, string]>([
    [{ case: 'fileLines', value: { filePath: 'a.go', diffBase: 'working', startLine: 18, endLine: 19 } }, 'a.go, lines 18-19'],
    [{ case: 'fileQuote', value: { filePath: 'notes.md' } }, 'notes.md'],
    [{ case: 'artifact', value: { artifactTitle: 'Report', artifactOrdinal: 2n } }, 'Report v2'],
    [{ case: 'chatMessage', value: { agentTitle: 'Planner', messageSeq: 4n } }, 'Planner, message #4'],
    [{ case: 'terminal', value: { terminalTitle: 'build', lineCount: 1 } }, 'Terminal build, 1 line'],
    [{ case: undefined }, ''],
  ])('describes %o as %s', (target, expected) => {
    const source = create(SideChatSourceSchema, { subject: { case: 'anchor', value: create(ReviewCommentAnchorSchema, { target }) } })
    expect(sideChatLocation(source)).toBe(expected)
  })

  it('uses the label of a source without an anchor', () => {
    expect(sideChatLocation(selectionSource)).toBe('a.go')
    expect(sideChatAnchor(selectionSource)).toBeUndefined()
    expect(sideChatAnchor(undefined)).toBeUndefined()
  })
})
