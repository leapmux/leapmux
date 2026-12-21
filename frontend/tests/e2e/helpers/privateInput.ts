import type { ChildProcess } from 'node:child_process'

/** Keep fixture secrets off command lines and report a broken pipe without printing its contents. */
export function withPrivateInput<T>(child: ChildProcess, input: string, completion: Promise<T>): Promise<T> {
  const failed = new Promise<never>((_, reject) => {
    if (!child.stdin) {
      reject(new Error('The fixture requires a private input pipe.'))
      return
    }
    child.stdin.once('error', reject)
    child.stdin.end(input)
  })
  return Promise.race([completion, failed])
}
