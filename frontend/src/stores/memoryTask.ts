/**
 * The task that writes entries of the shared memory into the AGENTS.md of a repository, in the prompt of a launcher.
 *
 * The task holds the text of each entry, and no such text may reach the browser storage. So a prompt that leaves its
 * launcher keeps only the words of the user, and the next launcher asks a machine for the task again. See `useMemoryTask`.
 */

export interface MemoryTask {
  /** The name of the repository. */
  repository: string
  /** The machine that wrote the task of this repository, and the folder that it is for. Empty until the task is here. */
  workerId: string
  workingDir: string
  /**
   * The task that a machine wrote into the prompt. The user can change it there. Without a machine, it can be the one of
   * another repository, which the task of this one replaces.
   */
  taskId: string
  text: string
}

/** The prompt of a launcher, and the task that it holds. */
export interface PromptWithTask {
  prompt: string
  memoryTask?: MemoryTask | undefined
}

/** A task that no machine wrote yet. */
export function newMemoryTask(repository: string): MemoryTask {
  return { repository, workerId: '', workingDir: '', taskId: '', text: '' }
}

function linesOf(text: string): string[] {
  return text.split('\n').map(line => line.trim())
}

/** A line such as "```" also stands in prompts that have nothing to do with the task. */
const HAS_WORDS = /[\p{L}\p{N}]/u

/** Whether a part of the task is still in the prompt. The user can change the task, or delete it. */
export function holdsTask(prompt: string, { taskId, text }: MemoryTask): boolean {
  if (taskId === '')
    return false
  const own = new Set(linesOf(text).filter(line => HAS_WORDS.test(line)))
  return prompt.includes(taskId) || linesOf(prompt).some(line => own.has(line))
}

/**
 * The words before and after a task that the user changed. The first and the last line of the task say where it begins
 * and ends. When the user changed one of the two, nobody can tell the words beside it from the words of an entry, so
 * they are left out.
 */
function wordsBeside(prompt: string, text: string): string[] {
  const task = linesOf(text).filter(Boolean)
  const own = new Set(task)
  const lines = linesOf(prompt)
  const first = lines.findIndex(line => own.has(line))
  const last = lines.findLastIndex(line => own.has(line))
  const written = prompt.split('\n')
  return [
    first >= 0 && lines[first] === task[0]
      ? written.slice(0, first).join('\n')
      : '',
    last >= 0 && lines[last] === task.at(-1)
      ? written.slice(last + 1).join('\n')
      : '',
  ]
}

/**
 * The prompt with only the words of the user. The task that it held becomes one that no machine wrote yet, so the next
 * launcher gets it again. A task that the user deleted from the prompt does not come back.
 */
export function withoutTaskText({ prompt, memoryTask: task }: PromptWithTask): PromptWithTask {
  if (!task || task.taskId === '')
    return { prompt, memoryTask: task }
  const at = task.text === ''
    ? -1
    : prompt.indexOf(task.text)
  if (at < 0 && !holdsTask(prompt, task))
    return { prompt }
  const words = at < 0
    ? wordsBeside(prompt, task.text)
    : [prompt.slice(0, at), prompt.slice(at + task.text.length)]
  return {
    prompt: words.map(part => part.trim()).filter(Boolean).join('\n\n'),
    memoryTask: newMemoryTask(task.repository),
  }
}
