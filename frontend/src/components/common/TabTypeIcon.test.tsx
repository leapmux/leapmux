import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabTypeIcon } from './TabTypeIcon'

describe('TabTypeIcon', () => {
  it('renders distinct icons for TabType.ARTIFACT and TabType.ARTIFACTS', () => {
    const library = render(() => (
      <TabTypeIcon
        tab={{
          id: 'lib-1',
          workspaceId: 'ws-1',
          type: TabType.ARTIFACTS,
        }}
      />
    ))
    const viewer = render(() => (
      <TabTypeIcon
        tab={{
          id: 'art-1',
          workspaceId: 'ws-1',
          type: TabType.ARTIFACT,
        }}
      />
    ))
    const libSvg = library.container.querySelector('svg')
    const viewerSvg = viewer.container.querySelector('svg')
    expect(libSvg).not.toBeNull()
    expect(viewerSvg).not.toBeNull()
    expect(libSvg?.innerHTML).not.toBe(viewerSvg?.innerHTML)
  })
})
