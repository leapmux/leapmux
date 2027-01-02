// A tab payload describes the private content of a viewer. The Worker sends it over the private E2EE channel.
//
// The proto's oneof is awkward to read at a call site (`payload.kind.case`,
// `payload.kind.value`), and every consumer wants the same flat, discriminated
// shape. This module is the one place that translation lives, in both
// directions, so a new tab kind is one file to edit rather than a search.

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import type { ArtifactGroupTabDetails, ArtifactTabDetails, BrowserArtifactDocumentSchema, TabPayload, TabPayloadRegistered, TabPayloadSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { assertNever } from '~/lib/assertNever'

/**
 * A decoded payload, discriminated by tab kind. The `baseRef` of a file is the base branch of a
 * comparison with the merge base, and an absent one means the default base.
 */
export type TabPayloadView
  = | { kind: 'file', workingDir: string, filePath: string, baseRef?: string }
    | {
      kind: 'image'
      workingDir: ''
      /** The agent whose transcript holds the message. */
      agentId: string
      /** Per-agent message seq, the same addressing the scroll rail uses. */
      seq: bigint
      /** Index in `imagesForRow` for a tool result or `mermaidDiagrams` for assistant text. */
      imageIndex: number
      /** Display name for the tab strip. */
      title: string
    }
    | {
      kind: 'artifact'
      workingDir: ''
      address: ArtifactAddress
      /** What the Worker says about the revision. A payload that this client creates has none. */
      details?: ArtifactTabDetails
    }
    | {
      kind: 'artifactGroup'
      workingDir: ''
      address: ArtifactGroupAddress
      /** What the Worker says about the group. A payload that this client creates has none. */
      details?: ArtifactGroupTabDetails
    }
    | { kind: 'artifactLibrary', workingDir: string }
    | { kind: 'usage', workingDir: string }
    | { kind: 'sideChats', workingDir: string }
    | { kind: 'memory' | 'overview' | 'search', workingDir: '' }
    | { kind: 'automation', automationId: string, workingDir: '' }
    | { kind: 'previousAttempt', agentId: string, workingDir: '' }
    | {
      kind: 'browser'
      workingDir: string
      /** The URL the tab opened, and later the last committed URL of its active page. */
      url: string
      title: string
      /** The agent or terminal tab that opened the tab; empty when a user opened it. */
      ownerTabId: string
      /** The agent that may drive the tab besides its owner; empty when none is bound. */
      boundAgentId: string
      /** The network Worker, or empty to use the Worker that runs the browser. */
      networkWorkerId: string
      profileId?: string
      /** When true, the tab previews a file or artifact with network access blocked. */
      offline?: boolean
      /** The Worker's revision. An optimistic creation has no revision yet. */
      revision?: bigint
    }
    | {
      kind: 'computer'
      /** The tab shows a desktop, so it has no folder. */
      workingDir: ''
      workerId: string
      mode: ComputerSessionMode
      displayId: string
      ownerTabId: string
      boundAgentId: string
      /** What the Worker calls the tab. A payload that this client creates has no title. */
      title?: string
    }

/** What the Worker sends beside a payload to label its tab. */
export type TabPayloadDetails = Partial<Pick<TabPayloadRegistered, 'artifactDetails' | 'artifactGroupDetails' | 'computerDetails'>>

/**
 * The tab type that a payload creates.
 *
 * One switch over the view's kinds, so a kind added to `TabPayloadView` is a
 * compile error here rather than a tab that opens as the wrong kind.
 */
export function tabPayloadTypeForView(payload: TabPayloadView): TabType {
  switch (payload.kind) {
    case 'file':
      return TabType.FILE
    case 'image':
      return TabType.IMAGE
    case 'artifact':
      return TabType.ARTIFACT
    case 'artifactGroup':
      return TabType.ARTIFACT_GROUP
    case 'artifactLibrary':
      return TabType.ARTIFACTS
    case 'usage':
      return TabType.USAGE
    case 'sideChats':
      return TabType.SIDE_CHATS
    case 'memory':
      return TabType.MEMORY
    case 'automation':
      return TabType.AUTOMATION
    case 'previousAttempt':
      return TabType.PREVIOUS_ATTEMPT
    case 'overview':
      return TabType.OVERVIEW
    case 'search':
      return TabType.SEARCH
    case 'browser':
      return TabType.BROWSER
    case 'computer':
      return TabType.COMPUTER
    default:
      return assertNever(payload)
  }
}

/**
 * Decode a wire payload. Returns null for an absent payload and for one whose
 * oneof case this client does not know — a tab kind added by a newer peer, which
 * must render as "not supported" rather than as a broken FILE tab.
 *
 * `details` is the event or the reply that holds the payload, with what labels its tab.
 */
export function tabPayloadView(
  payload: TabPayload | undefined,
  { artifactDetails: details, artifactGroupDetails: groupDetails, computerDetails }: TabPayloadDetails = {},
): TabPayloadView | null {
  const kind = payload?.kind
  if (!kind)
    return null
  const workingDir = payload?.workingDir ?? ''
  if (kind.case === 'file') {
    return {
      kind: 'file',
      workingDir,
      filePath: kind.value.filePath,
      ...(kind.value.baseRef
        ? { baseRef: kind.value.baseRef }
        : {}),
    }
  }
  if (kind.case === 'image') {
    return {
      kind: 'image',
      workingDir: '',
      agentId: kind.value.agentId,
      seq: kind.value.seq,
      imageIndex: kind.value.imageIndex,
      title: kind.value.title,
    }
  }
  if (kind.case === 'artifact') {
    const ref = kind.value.ref
    const sourceRef = kind.value.source?.reference
    const hasSource = sourceRef?.case === 'library'
      ? sourceRef.value === true
      : Boolean(sourceRef?.value)
    if (ref?.artifactId && ref.revisionId && hasSource) {
      return {
        kind: 'artifact',
        workingDir: '',
        address: kind.value,
        ...(details
          ? { details }
          : {}),
      }
    }
  }
  if (kind.case === 'artifactGroup') {
    const sourceRef = kind.value.source?.reference
    if (kind.value.ref?.groupId && sourceRef?.value) {
      return {
        kind: 'artifactGroup',
        workingDir: '',
        address: kind.value,
        ...(groupDetails
          ? { details: groupDetails }
          : {}),
      }
    }
  }
  if (kind.case === 'artifactLibrary')
    return { kind: 'artifactLibrary', workingDir }
  if (kind.case === 'usage')
    return { kind: 'usage', workingDir }
  if (kind.case === 'sideChats')
    return { kind: 'sideChats', workingDir }
  if (kind.case === 'memory' || kind.case === 'overview' || kind.case === 'search')
    return { kind: kind.case, workingDir: '' }
  if (kind.case === 'automation' && kind.value.automationId)
    return { kind: 'automation', automationId: kind.value.automationId, workingDir: '' }
  if (kind.case === 'previousAttempt' && kind.value.agentId)
    return { kind: 'previousAttempt', agentId: kind.value.agentId, workingDir: '' }
  if (kind.case === 'browser') {
    return {
      kind: 'browser',
      workingDir,
      url: kind.value.url,
      title: kind.value.title,
      ownerTabId: kind.value.ownerTabId,
      boundAgentId: kind.value.boundAgentId,
      networkWorkerId: kind.value.networkWorkerId,
      ...(kind.value.profileId ? { profileId: kind.value.profileId } : {}),
      ...(kind.value.offline
        ? { offline: true }
        : {}),
      ...(kind.value.revision > 0n
        ? { revision: kind.value.revision }
        : {}),
    }
  }
  if (kind.case === 'computer') {
    return {
      kind: 'computer',
      workingDir: '',
      workerId: kind.value.workerId,
      mode: kind.value.mode,
      displayId: kind.value.displayId,
      ownerTabId: kind.value.ownerTabId,
      boundAgentId: kind.value.boundAgentId,
      ...(computerDetails?.title ? { title: computerDetails.title } : {}),
    }
  }
  return null
}

export function artifactTabPayload(address: ArtifactAddress): MessageInitShape<typeof TabPayloadSchema> {
  return {
    kind: { case: 'artifact', value: address },
  }
}

export function artifactGroupTabPayload(address: ArtifactGroupAddress): MessageInitShape<typeof TabPayloadSchema> {
  return {
    kind: { case: 'artifactGroup', value: address },
  }
}

export function artifactLibraryTabPayload(workingDir: string): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir,
    kind: { case: 'artifactLibrary', value: {} },
  }
}

export function usageTabPayload(workingDir = ''): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir,
    kind: { case: 'usage', value: {} },
  }
}

export function sideChatsTabPayload(workingDir = ''): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir,
    kind: { case: 'sideChats', value: {} },
  }
}

export function utilityTabPayload(kind: 'memory' | 'overview' | 'search'): MessageInitShape<typeof TabPayloadSchema> {
  return { kind: { case: kind, value: {} } }
}

export function automationTabPayload(automationId: string): MessageInitShape<typeof TabPayloadSchema> {
  return { kind: { case: 'automation', value: { automationId } } }
}

export function previousAttemptTabPayload(agentId: string): MessageInitShape<typeof TabPayloadSchema> {
  return { kind: { case: 'previousAttempt', value: { agentId } } }
}

/** Build the FILE case for `registerTabPayload`. */
export function fileTabPayload(filePath: string, workingDir: string, baseRef = ''): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir,
    kind: {
      case: 'file',
      value: { filePath, baseRef },
    },
  }
}

/** Build the IMAGE case for `registerTabPayload`. */
export function imageTabPayload(image: {
  agentId: string
  seq: bigint
  imageIndex: number
  title: string
}): MessageInitShape<typeof TabPayloadSchema> {
  return {
    kind: {
      case: 'image',
      value: {
        agentId: image.agentId,
        seq: image.seq,
        imageIndex: image.imageIndex,
        title: image.title,
      },
    },
  }
}

/**
 * Build the BROWSER case for `registerTabPayload`.
 *
 * It takes no owner: the Worker sets `owner_tab_id` from the caller's tab and
 * refuses a request that states one, so no client can claim another tab's
 * browser.
 */
export function browserTabPayload(browser: {
  /** An http or https URL, or about:blank (empty when initialDocument is set). */
  url: string
  /** The agent that uses this tab as a default. Empty clears the association. */
  boundAgentId: string
  workingDir: string
  /**
   * The Worker whose network carries the tab's connections; empty for the
   * network of the Worker that runs the browser. The Worker refuses its own id.
   */
  networkWorkerId: string
  profileId?: string
  /** Hermetic offline mode (no external/LAN/loopback network access). */
  offline?: boolean
  /** Optional initial HTML or SVG document staged on tab creation. */
  initialDocument?: MessageInitShape<typeof BrowserArtifactDocumentSchema>
}): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir: browser.workingDir,
    kind: {
      case: 'browser',
      value: {
        url: browser.url,
        boundAgentId: browser.boundAgentId,
        networkWorkerId: browser.networkWorkerId,
        ...(browser.profileId ? { profileId: browser.profileId } : {}),
        ...(browser.offline
          ? { offline: true }
          : {}),
        ...(browser.initialDocument !== undefined
          ? { initialDocument: browser.initialDocument }
          : {}),
      },
    },
  }
}

/** Build the COMPUTER case for `registerTabPayload`. */
export function computerTabPayload(computer: {
  workerId: string
  mode: ComputerSessionMode
  displayId?: string
  boundAgentId?: string
}): MessageInitShape<typeof TabPayloadSchema> {
  return {
    kind: {
      case: 'computer',
      value: {
        workerId: computer.workerId,
        mode: computer.mode,
        displayId: computer.displayId ?? '',
        boundAgentId: computer.boundAgentId ?? '',
      },
    },
  }
}
