import { createStableContext } from '~/lib/createStableContext'

export interface CommandTarget {
  workerId: string
  title: string
  /** Preferences use the focused tile. A pane always specifies its own tab. */
  tabId?: string | undefined
  launcher?: { workspaceId: string, tileId: string }
}

/** A rectangle in page pixels. */
export interface PageRect {
  left: number
  top: number
  width: number
  height: number
}

export interface CommandRequest {
  /** The command, its buttons and the problem that it solves. A floating terminal does not cover them when it can. */
  avoid?: PageRect | undefined
  /** Called when the terminal printed nothing for a moment, and when it ends or closes. */
  onSettled?: (() => void) | undefined
}

export interface CommandTerminals {
  canOpen: (target: CommandTarget) => boolean
  open: (target: CommandTarget, command: string, request?: CommandRequest) => void
  /** Calls `onSettled` of a page that appears again for the terminal of its command. Returns whether one exists. */
  follow?: (target: CommandTarget, command: string, onSettled: () => void) => boolean
  /** Stops calling this `onSettled` of a page that no longer exists. */
  forget?: (onSettled: () => void) => void
}

export const CommandTerminalContext = createStableContext<CommandTerminals>('context/CommandTerminalContext')
