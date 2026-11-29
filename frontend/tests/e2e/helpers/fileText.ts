import { existsSync, readFileSync } from 'node:fs'

/**
 * The text of a file, or '' while the file does not exist, such as the output
 * file of a command that has not written it yet.
 */
export function readTextIfPresent(path: string): string {
  return existsSync(path)
    ? readFileSync(path, 'utf8')
    : ''
}
