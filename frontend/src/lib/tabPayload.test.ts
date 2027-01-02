import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ArtifactAddressSchema, ArtifactGroupAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { ArtifactGroupTabDetailsSchema, ArtifactTabDetailsSchema, ComputerTabDetailsSchema, TabPayloadSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import {
  artifactGroupTabPayload,
  artifactLibraryTabPayload,
  artifactTabPayload,
  automationTabPayload,
  browserTabPayload,
  fileTabPayload,
  imageTabPayload,
  previousAttemptTabPayload,
  tabPayloadTypeForView,
  tabPayloadView,
  utilityTabPayload,
} from './tabPayload'

describe('tabPayloadView', () => {
  it('round trips private identities and empty markers without a checkout', () => {
    for (const [init, type, fields] of [
      [utilityTabPayload('memory'), TabType.MEMORY, { kind: 'memory' }],
      [utilityTabPayload('overview'), TabType.OVERVIEW, { kind: 'overview' }],
      [utilityTabPayload('search'), TabType.SEARCH, { kind: 'search' }],
      [automationTabPayload('job'), TabType.AUTOMATION, { kind: 'automation', automationId: 'job' }],
      [previousAttemptTabPayload('old'), TabType.PREVIOUS_ATTEMPT, { kind: 'previousAttempt', agentId: 'old' }],
    ] as const) {
      const bytes = toBinary(TabPayloadSchema, create(TabPayloadSchema, init))
      const view = tabPayloadView(fromBinary(TabPayloadSchema, bytes))
      expect(view).toEqual({ ...fields, workingDir: '' })
      expect(tabPayloadTypeForView(view!)).toBe(type)
    }
    expect(tabPayloadView(create(TabPayloadSchema, automationTabPayload('')))).toBeNull()
    expect(tabPayloadView(create(TabPayloadSchema, previousAttemptTabPayload('')))).toBeNull()
  })

  it('decodes the file branch', () => {
    const payload = create(TabPayloadSchema, fileTabPayload('/repo/a.ts', '/repo'))
    expect(tabPayloadView(payload)).toEqual({ kind: 'file', filePath: '/repo/a.ts', workingDir: '/repo' })
  })

  it('decodes the image branch without a workingDir', () => {
    const payload = create(TabPayloadSchema, imageTabPayload({
      agentId: 'a1',
      seq: 42n,
      imageIndex: 1,
      title: 'Read',
    }))
    expect(tabPayloadView(payload)).toEqual({
      kind: 'image',
      agentId: 'a1',
      seq: 42n,
      imageIndex: 1,
      title: 'Read',
      workingDir: '',
    })
  })

  it('decodes an artifact group with its details, and refuses one without a source', () => {
    const address = create(ArtifactGroupAddressSchema, {
      ref: { groupId: 'g1' },
      source: { reference: { case: 'tabId', value: 'tab-1' } },
    })
    const payload = create(TabPayloadSchema, artifactGroupTabPayload(address))
    const view = tabPayloadView(payload)
    expect(view).toEqual({ kind: 'artifactGroup', workingDir: '', address })
    expect(tabPayloadTypeForView(view!)).toBe(TabType.ARTIFACT_GROUP)

    const details = create(ArtifactGroupTabDetailsSchema, { title: 'Checkout', itemCount: 6, originAgentId: 'agent-1' })
    expect(tabPayloadView(payload, { artifactGroupDetails: details })).toEqual({ kind: 'artifactGroup', workingDir: '', address, details })
    for (const incomplete of [
      create(ArtifactGroupAddressSchema, { ref: { groupId: 'g1' } }),
      create(ArtifactGroupAddressSchema, { ref: { groupId: 'g1' }, source: { reference: { case: 'library', value: false } } }),
      create(ArtifactGroupAddressSchema, { source: { reference: { case: 'library', value: true } } }),
    ]) {
      expect(tabPayloadView(create(TabPayloadSchema, artifactGroupTabPayload(incomplete)))).toBeNull()
    }
  })

  it('decodes library-sourced artifact payloads and artifactLibrary payloads', () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'a1', revisionId: 'r1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const artifactPayload = create(TabPayloadSchema, artifactTabPayload(address))
    expect(tabPayloadView(artifactPayload)).toEqual({
      kind: 'artifact',
      workingDir: '',
      address,
    })

    // The Worker describes the revision beside the payload.
    const details = create(ArtifactTabDetailsSchema, { title: 'Rollout plan', ordinal: 2n, originAgentId: 'agent-1' })
    expect(tabPayloadView(artifactPayload, { artifactDetails: details })).toEqual({
      kind: 'artifact',
      workingDir: '',
      address,
      details,
    })

    const falseLibrary = create(TabPayloadSchema, artifactTabPayload(create(ArtifactAddressSchema, {
      ref: { artifactId: 'a1', revisionId: 'r1' },
      source: {
        reference: { case: 'library', value: false },
      },
    })))
    expect(tabPayloadView(falseLibrary)).toBeNull()

    const libraryPayload = create(TabPayloadSchema, artifactLibraryTabPayload('/repo/wt'))
    const decoded = tabPayloadView(libraryPayload)
    expect(decoded).toEqual({ kind: 'artifactLibrary', workingDir: '/repo/wt' })
    expect(tabPayloadTypeForView(decoded!)).toBe(TabType.ARTIFACTS)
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

    }))
    expect(built.kind.case).toBe('browser')
    expect(built.kind.case === 'browser' && built.kind.value.ownerTabId).toBe('')
  })

  it('states the network Worker of a routed browser tab', () => {
    const built = create(TabPayloadSchema, browserTabPayload({
      url: 'about:blank',
      boundAgentId: '',
      workingDir: '',
      networkWorkerId: 'w-2',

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

  it('takes the title of a Computer tab from what the Worker sends beside the payload', () => {
    const payload = create(TabPayloadSchema, {
      kind: { case: 'computer', value: { workerId: 'w-1', mode: ComputerSessionMode.VIRTUAL, place: 'Virtual', boundAgentId: 'agent-1' } },
    })
    const view = { kind: 'computer', workingDir: '', workerId: 'w-1', mode: ComputerSessionMode.VIRTUAL, displayId: '', ownerTabId: '', boundAgentId: 'agent-1' }
    expect(tabPayloadView(payload)).toEqual(view)
    expect(tabPayloadView(payload, { computerDetails: create(ComputerTabDetailsSchema, { title: 'imac · Virtual' }) })).toEqual({ ...view, title: 'imac · Virtual' })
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

describe('tabPayloadTypeForView', () => {
  it('maps each payload kind to the tab type it creates', () => {
    expect(tabPayloadTypeForView({ kind: 'file', workingDir: '/repo', filePath: '/repo/a.ts' })).toBe(TabType.FILE)
    expect(tabPayloadTypeForView({
      kind: 'image',
      workingDir: '',
      agentId: 'a1',
      seq: 1n,
      imageIndex: 0,
      title: 'Read',
    })).toBe(TabType.IMAGE)
    expect(tabPayloadTypeForView({
      kind: 'artifact',
      workingDir: '',
      address: create(ArtifactAddressSchema, {}),
    })).toBe(TabType.ARTIFACT)
    expect(tabPayloadTypeForView({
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
    expect(() => tabPayloadTypeForView({ kind: 'video' } as unknown as Parameters<typeof tabPayloadTypeForView>[0]))
      .toThrow('unhandled union member: {"kind":"video"}')
  })
})
