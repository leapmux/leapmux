// The client half of `leapmux.v1.TabPayload`: what a FILE, IMAGE or BROWSER tab
// needs to resolve WHAT IT SHOWS, kept on the worker behind the E2EE channel
// because the hub must never see it.
//
// The proto's oneof is awkward to read at a call site (`payload.kind.case`,
// `payload.kind.value`), and every consumer wants the same flat, discriminated
// shape. This module is the one place that translation lives, in both
// directions, so a new tab kind is one file to edit rather than a search.

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { TabPayload, TabPayloadSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { assertNever } from '~/lib/assertNever'

/** A decoded payload, discriminated by tab kind. */
export type TabPayloadView
  = | { kind: 'file', workingDir: string, filePath: string }
    | {
      kind: 'image'
      workingDir: string
      /** The agent whose transcript holds the message. */
      agentId: string
      /** Per-agent message seq, the same addressing the scroll rail uses. */
      seq: bigint
      /** Which image of that message, in `imagesForRow` order. */
      imageIndex: number
      /** Display name for the tab strip. */
      title: string
    }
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
      /** The Worker's revision. An optimistic creation has no revision yet. */
      revision?: bigint
    }

/**
 * Decode a wire payload. Returns null for an absent payload and for one whose
 * oneof case this client does not know — a tab kind added by a newer peer, which
 * must render as "not supported" rather than as a broken FILE tab.
 */
export function tabPayloadView(payload: TabPayload | undefined): TabPayloadView | null {
  const kind = payload?.kind
  if (!kind)
    return null
  const workingDir = payload?.workingDir ?? ''
  if (kind.case === 'file')
    return { kind: 'file', workingDir, filePath: kind.value.filePath }
  if (kind.case === 'image') {
    return {
      kind: 'image',
      workingDir,
      agentId: kind.value.agentId,
      seq: kind.value.seq,
      imageIndex: kind.value.imageIndex,
      title: kind.value.title,
    }
  }
  if (kind.case === 'browser') {
    return {
      kind: 'browser',
      workingDir,
      url: kind.value.url,
      title: kind.value.title,
      ownerTabId: kind.value.ownerTabId,
      boundAgentId: kind.value.boundAgentId,
      networkWorkerId: kind.value.networkWorkerId,
      ...(kind.value.revision > 0n
        ? { revision: kind.value.revision }
        : {}),
    }
  }
  return null
}

/**
 * The tab type that a payload creates.
 *
 * One switch over the view's kinds, so a kind added to `TabPayloadView` is a
 * compile error here rather than a tab that opens as the wrong kind.
 */
export function tabTypeOfPayload(view: TabPayloadView): TabType {
  switch (view.kind) {
    case 'file':
      return TabType.FILE
    case 'image':
      return TabType.IMAGE
    case 'browser':
      return TabType.BROWSER
    default:
      return assertNever(view)
  }
}

/** Build the FILE case for `registerTabPayload`. */
export function fileTabPayload(filePath: string, workingDir: string): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir,
    kind: {
      case: 'file',
      value: { filePath },
    },
  }
}

/** Build the IMAGE case for `registerTabPayload`. */
export function imageTabPayload(image: {
  agentId: string
  seq: bigint
  imageIndex: number
  title: string
  workingDir: string
}): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir: image.workingDir,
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
  /** An http or https URL, or about:blank. */
  url: string
  /** The agent that may drive the tab besides its owner; empty binds none. */
  boundAgentId: string
  workingDir: string
  /**
   * The Worker whose network carries the tab's connections; empty for the
   * network of the Worker that runs the browser. The Worker refuses its own id.
   */
  networkWorkerId: string
  /**
   * The named profile that the tab runs in; empty for a fresh, isolated
   * context. The Worker refuses a profile to an agent.
   */
  profile: string
}): MessageInitShape<typeof TabPayloadSchema> {
  return {
    workingDir: browser.workingDir,
    kind: {
      case: 'browser',
      value: {
        url: browser.url,
        boundAgentId: browser.boundAgentId,
        networkWorkerId: browser.networkWorkerId,
        profile: browser.profile,
      },
    },
  }
}
