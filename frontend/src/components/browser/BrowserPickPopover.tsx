import type { Component } from 'solid-js'
import type { PickPopoverPaneProps } from './PickPopover'
import type { BrowserPick, BrowserSourceLocation } from '~/generated/proto/leapmux/v1/browser_pb'
import { Show } from 'solid-js'
import { formatPickElementLabel, sanitizePickUrlForDisplay } from '~/components/chat/model/browserPickBlock'
import { Tooltip } from '~/components/common/Tooltip'
import { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import * as styles from './BrowserPane.css'
import { PickPopover } from './PickPopover'

/** Why a pick popover cannot bind or send in an archived workspace. */
const ARCHIVED_REASON = 'This workspace is archived. Unarchive it to use this browser.'

/** The element of a pick as the popover's first line states it: `button "Save changes"`. */
export function pickElementLine(pick: Pick<BrowserPick, 'role' | 'name'>): string {
  return formatPickElementLabel(pick.role, pick.name)
}

/** A source location as the popover states it: `src/settings/SaveBar.tsx:37`, or the file alone with no line. */
export function pickSourceLine(source: BrowserSourceLocation): string {
  return source.line > 0
    ? `${source.file}:${source.line}`
    : source.file
}

export interface BrowserPickPopoverProps extends PickPopoverPaneProps {
  pick: BrowserPick
  /** The Worker that runs the browser. */
  workerId: string
  /** The working directory of the Browser tab on that Worker. It finds an agent for a side chat while no agent is bound. */
  workingDir?: string | undefined
  /** The To: menu opens. */
  onBindMenuOpen: () => void
  /** Whether the workspace is archived (disables saving the pick crop and sending picks). */
  archived?: boolean | undefined
  /** Save the pick's element crop image as an artifact. */
  onSaveCrop?: ((pick: BrowserPick) => Promise<void>) | undefined
}

/** The pick popover of a Browser tab, with the source location of the element. */
export const BrowserPickPopover: Component<BrowserPickPopoverProps> = props => (
  <PickPopover
    pickId={props.pick.pickId}
    sideChat={{
      workerId: props.workerId,
      workingDir: props.workingDir,
      kind: SideChatSourceKind.BROWSER_ELEMENT,
      label: () => {
        const address = sanitizePickUrlForDisplay(props.pick.url)
        return `${pickElementLine(props.pick)} on ${address ? `${address.host}${address.path}` : 'the page'}`
      },
      excerpt: props.pick.block,
    }}
    cropPng={props.pick.cropPng}
    testIdPrefix="browser-pick"
    label="Element"
    title="Element"
    headline={pickElementLine(props.pick)}
    refId={props.pick.ref}
    cropAlt={`The picked element: ${pickElementLine(props.pick)}`}
    placeholder="Ask about this element or describe a change…"
    noun="the element"
    archivedReason={props.archived ? ARCHIVED_REASON : undefined}
    anchor={() => props.anchor()}
    boundAgentId={props.boundAgentId}
    directory={props.directory}
    suggestions={props.suggestions}
    onBindMenuOpen={() => props.onBindMenuOpen()}
    onSend={send => props.onSend(send)}
    onSaveCrop={props.onSaveCrop && (() => props.onSaveCrop!(props.pick))}
    onDismiss={() => props.onDismiss()}
  >
    <Show when={props.pick.source?.file ? props.pick.source : undefined}>
      {source => (
        <div class={styles.pickSource} data-testid="browser-pick-source">
          <Show when={source().approximate}>
            <Tooltip text="The framework's metadata may be stale; the line is a hint." ariaLabel>
              <span class={styles.pickApproximate} data-testid="browser-pick-approximate">≈</span>
            </Tooltip>
          </Show>
          <code class={styles.pickSourceFile}>{pickSourceLine(source())}</code>
          <Show when={source().component}>
            {component => <span>{` · <${component()}>`}</span>}
          </Show>
        </div>
      )}
    </Show>
  </PickPopover>
)
