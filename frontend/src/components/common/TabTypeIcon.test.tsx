import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabTypeIcon } from './TabTypeIcon'

describe('TabTypeIcon', () => {
  it('renders an icon for TabType.ARTIFACTS', () => {
    const { container } = render(() => (
      <TabTypeIcon
        tab={{
          id: 'lib-1',
          workspaceId: 'ws-1',
          type: TabType.ARTIFACTS,
        }}
      />
    ))
    expect(container.querySelector('svg')).not.toBeNull()
  })
})
