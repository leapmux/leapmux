import type { CommandTarget } from '~/context/CommandTerminalContext'
import type { ComputerAvailability } from '~/generated/proto/leapmux/v1/computer_pb'

const enable = 'leapmux daemon worker computer enable'

// The Worker quotes custom directories for POSIX or PowerShell. Leave unusual
// arguments for copying when another login shell may interpret them differently.
function runnable(availability: ComputerAvailability | undefined) {
  const base = availability?.enableCommand
  if (base === enable)
    return true
  const prefix = `${enable} --data-dir `
  if (!base?.startsWith(prefix))
    return false
  const path = base.slice(prefix.length)
  const safe = availability?.os === 'windows'
    ? /^(?:'[A-Z]:\\[\w .\\-]+'|[A-Z]:\\[\w.\\-]+)$/i
    : /^(?:'\/[\w ./-]+'|\/[\w./-]+)$/
  return safe.test(path)
}

export function computerSetup(
  availability: ComputerAvailability | undefined,
  target: CommandTarget | undefined,
  option: '--mode control' | '--allow-openh264-download=true',
) {
  return {
    command: `${availability?.enableCommand || enable} ${option}`,
    target: runnable(availability) ? target : undefined,
  }
}
