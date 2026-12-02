import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import { fireEvent, render } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { BackgroundTaskRole } from '~/generated/proto/leapmux/v1/agent_pb'
import { SubagentLink } from './SubagentLink'

function row(over: Partial<BackgroundTaskItem> = {}): BackgroundTaskItem {
  return {
    role: BackgroundTaskRole.CHILD_TASK,
    rowKey: 'child',
    kind: 'subagent',
    childAgentId: 'child-agent',
    title: 'Child',
    activity: '',
    status: 'running',
    ...over,
  }
}

describe('SubagentLink', () => {
  it('opens the tab of a row that owns a transcript', () => {
    const item = row()
    const open = vi.fn()
    const { getByTestId } = render(() => (
      <SubagentLink
        row={item}
        navigation={{
          row: () => item,
          open,
        }}
        testId="link"
        fallback="plain"
      >
        Child
      </SubagentLink>
    ))
    const link = getByTestId('link')
    expect(link.tagName).toBe('BUTTON')
    expect(link).toHaveTextContent('Child')
    fireEvent.click(link)
    expect(open).toHaveBeenCalledExactlyOnceWith(item)
  })

  it.each([
    ['no row', undefined, true],
    [
      'a row with no transcript',
      row({ childAgentId: '' }),
      true,
    ],
    [
      'a shell row',
      row({ kind: 'shell' }),
      true,
    ],
    [
      'a host with no opener',
      row(),
      false,
    ],
  ] as const)('draws the fallback for %s', (_name, item, withOpener) => {
    const { queryByTestId, container } = render(() => (
      <SubagentLink
        row={item}
        navigation={withOpener
          ? {
              row: () => item,
              open: vi.fn(),
            }
          : {
              row: () => item,
            }}
        testId="link"
        fallback="plain"
      >
        Child
      </SubagentLink>
    ))
    expect(queryByTestId('link')).toBeNull()
    expect(container.textContent).toBe('plain')
  })
})
