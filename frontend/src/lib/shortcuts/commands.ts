import type { Command, CommandInvocation } from './types'
import { createLogger } from '~/lib/logger'

/** Shared by the command registry, slash completion and the palette. */
export const PICKER_COMMANDS = [
  { mode: 'emoji', id: 'chat.insertEmoji', title: 'Insert Emoji', description: 'Open the visual emoji picker' },
  { mode: 'unicode', id: 'chat.insertUnicode', title: 'Insert Unicode Character', description: 'Open the visual Unicode character picker' },
] as const
export type PickerMode = typeof PICKER_COMMANDS[number]['mode']

const log = createLogger('shortcuts')

export type CommandExecutedListener = (id: string, invocation?: CommandInvocation) => void

const commands = new Map<string, Command>()
const executedListeners = new Set<CommandExecutedListener>()

/**
 * Subscribe to registered command executions. Returns an unsubscribe function.
 */
export function onCommandExecuted(listener: CommandExecutedListener): () => void {
  executedListeners.add(listener)
  return () => {
    executedListeners.delete(listener)
  }
}

/**
 * Register a command. Returns an unregister function.
 * If a command with the same ID already exists, it is replaced.
 */
export function registerCommand(cmd: Command): () => void {
  commands.set(cmd.id, cmd)
  return () => {
    // Only delete if it's still the same command instance
    if (commands.get(cmd.id) === cmd)
      commands.delete(cmd.id)
  }
}

export function unregisterCommand(id: string): void {
  commands.delete(id)
}

export function executeCommand(id: string, invocation?: CommandInvocation): boolean {
  const cmd = commands.get(id)
  if (!cmd) {
    log.warn(`Unknown command: ${id}`)
    return false
  }
  let handled = true
  try {
    const result = cmd.handler(invocation)
    if (result instanceof Promise)
      result.catch((err: unknown) => log.warn(`Command ${id} failed`, err))
    else if (result === false)
      handled = false
  }
  catch (err) {
    log.warn(`Command ${id} threw`, err)
  }
  if (handled) {
    for (const listener of [...executedListeners]) {
      try {
        listener(id, invocation)
      }
      catch (err) {
        log.warn(`Command execution listener failed for ${id}`, err)
      }
    }
  }
  return handled
}

export function getCommand(id: string): Command | undefined {
  return commands.get(id)
}

export function getAllCommands(): Command[] {
  return [
    ...commands.values(),
  ]
}

/** Clear all commands — mainly useful for tests. */
export function resetCommands(): void {
  commands.clear()
  executedListeners.clear()
}
