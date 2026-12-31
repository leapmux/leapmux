export type Platform = 'mac' | 'windows' | 'linux'
export type ContextValue = string | boolean | number | undefined

export type CommandInvocation
  = | { source: 'keyboard', event: KeyboardEvent }
    | { source: 'palette' | 'menu' | 'programmatic' }

export interface Command {
  id: string
  title: string
  category?: string
  /** Return `false` to indicate the command did not handle the event so the browser default can proceed. */
  handler: (invocation?: CommandInvocation) => boolean | void | Promise<void>
  /** Override Command Palette availability independently of current-focus keybindings. */
  paletteAvailable?: () => boolean
}

export interface Keybinding {
  key: string
  command: string
  when?: string
  args?: unknown
}

export interface UserKeybindingOverride {
  key: string
  command: string
  when?: string
}
