import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabPayloadSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { browserTabPayload, fileTabPayload, imageTabPayload, tabPayloadView, tabTypeOfPayload } from './tabPayload'

describe('tabPayloadView', () => {
  it('decodes the file branch', () => {
    const payload = create(TabPayloadSchema, fileTabPayload('/repo/a.ts', '/repo'))
    expect(tabPayloadView(payload)).toEqual({ kind: 'file', filePath: '/repo/a.ts', workingDir: '/repo' })
  })

  it('decodes the image branch', () => {
    const payload = create(TabPayloadSchema, imageTabPayload({
      agentId: 'a1',
      seq: 42n,
      imageIndex: 1,
      title: 'Read',
      workingDir: '/repo',
    }))
    expect(tabPayloadView(payload)).toEqual({
      kind: 'image',
      agentId: 'a1',
      seq: 42n,
      imageIndex: 1,
      title: 'Read',
      workingDir: '/repo',
    })
  })

  it('decodes the browser branch, through its wire form', () => {
    const built = create(TabPayloadSchema, {
      workingDir: '/repo',
      kind: {
        case: 'browser',
        value: {
          url: 'http://localhost:5173/settings',
          title: 'Settings',
          boundAgentId: 'agent-1',
          networkWorkerId: 'w-route',
        },
      },
    })
    const payload = fromBinary(TabPayloadSchema, toBinary(TabPayloadSchema, built))
    expect(tabPayloadView(payload)).toEqual({
      kind: 'browser',
      url: 'http://localhost:5173/settings',
      title: 'Settings',
      ownerTabId: '',
      boundAgentId: 'agent-1',
      workingDir: '/repo',
      networkWorkerId: 'w-route',
    })
  })

  // The Worker sets the owner from the caller's tab and refuses a request that
  // states one, so the builder never writes it.
  it('builds a browser payload that states no owner', () => {
    const built = create(TabPayloadSchema, browserTabPayload({
      url: 'about:blank',
      boundAgentId: '',
      workingDir: '',
      networkWorkerId: '',
      profile: '',
    }))
    expect(built.kind.case).toBe('browser')
    expect(built.kind.case === 'browser' && built.kind.value.ownerTabId).toBe('')
  })

  it('states the profile of a browser tab', () => {
    const built = create(TabPayloadSchema, browserTabPayload({
      url: 'about:blank',
      boundAgentId: '',
      workingDir: '',
      networkWorkerId: '',
      profile: 'work',
    }))
    const payload = fromBinary(TabPayloadSchema, toBinary(TabPayloadSchema, built))
    expect(payload.kind.case === 'browser' && payload.kind.value.profile).toBe('work')
  })

  it('states the network Worker of a routed browser tab', () => {
    const built = create(TabPayloadSchema, browserTabPayload({
      url: 'about:blank',
      boundAgentId: '',
      workingDir: '',
      networkWorkerId: 'w-2',
      profile: '',
    }))
    const payload = fromBinary(TabPayloadSchema, toBinary(TabPayloadSchema, built))
    expect(payload.kind.case === 'browser' && payload.kind.value.networkWorkerId).toBe('w-2')
  })

  it('reads the owner that the Worker stored', () => {
    const payload = create(TabPayloadSchema, {
      workingDir: '/repo',
      kind: {
        case: 'browser',
        value: { url: 'about:blank', ownerTabId: 'agent-7', boundAgentId: '' },
      },
    })
    expect(tabPayloadView(payload)).toMatchObject({ kind: 'browser', ownerTabId: 'agent-7' })
  })

  it('returns null for an absent payload', () => {
    expect(tabPayloadView(undefined)).toBeNull()
  })

  it('returns null for a payload stating no kind', () => {
    // A tab kind a newer peer registered. Returning a half-built `file` view
    // would render it as an empty FILE tab, which is worse than saying nothing.
    expect(tabPayloadView(create(TabPayloadSchema, { workingDir: '/repo' }))).toBeNull()
  })
})

describe('tabTypeOfPayload', () => {
  it('maps each payload kind to the tab type it creates', () => {
    expect(tabTypeOfPayload({ kind: 'file', workingDir: '/repo', filePath: '/repo/a.ts' })).toBe(TabType.FILE)
    expect(tabTypeOfPayload({
      kind: 'image',
      workingDir: '/repo',
      agentId: 'a1',
      seq: 1n,
      imageIndex: 0,
      title: 'Read',
    })).toBe(TabType.IMAGE)
    expect(tabTypeOfPayload({
      kind: 'browser',
      workingDir: '/repo',
      networkWorkerId: '',
      url: 'about:blank',
      title: '',
      ownerTabId: '',
      boundAgentId: '',
    })).toBe(TabType.BROWSER)
  })

  // The switch is exhaustive at compile time; the throw is its backstop for a
  // value that reaches it despite the types.
  it('throws for a kind it does not know', () => {
    expect(() => tabTypeOfPayload({ kind: 'video' } as unknown as Parameters<typeof tabTypeOfPayload>[0]))
      .toThrow('unhandled union member: {"kind":"video"}')
  })
})
