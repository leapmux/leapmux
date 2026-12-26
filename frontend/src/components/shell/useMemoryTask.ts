import type { AgentDraftForm } from '~/stores/draftTabs.store'
import { createEffect, createSignal, on, onCleanup } from 'solid-js'
import { workerMemory } from '~/api/workerRpc'
import { formatErrorMessage } from '~/lib/errors'
import { holdsTask, withoutTaskText } from '~/stores/memoryTask'

/** The prompt of the launcher, as its editor has it. The editor can give a text back in another form than it got it. */
export interface PromptAccess {
  read: () => string
  write: (text: string) => void
}

export interface MemoryTaskOptions {
  form: Pick<AgentDraftForm, 'memoryTask'>
  edit: (patch: Pick<AgentDraftForm, 'memoryTask'>) => void
  workerId: () => string
  workingDir: () => string
  /** Whether the selected machine can answer. */
  isOnline: () => boolean
  /** Undefined until the editor is ready. */
  prompt: () => PromptAccess | undefined
}

/**
 * Keeps the task that writes entries of the shared memory into an AGENTS.md in the prompt of the launcher.
 *
 * The selected machine writes the task, because only this machine deletes the entries of its tasks without a question.
 * So a change of the machine or of the folder needs a new task, which takes the place of the old one. The text that the
 * user wrote beside it stays. A user who deletes the task from the prompt does not get it again. After a reload, the
 * launcher has only the words of the user, and it asks the machine again.
 */
export function useMemoryTask(opts: MemoryTaskOptions) {
  const [failure, setFailure] = createSignal<string>()
  const [attempt, setAttempt] = createSignal(0)

  const task = () => opts.form.memoryTask
  /** Whether the prompt has the task of the selected machine and folder. */
  const isCurrent = () => {
    const now = task()
    return now !== undefined && now.workerId !== '' && now.workerId === opts.workerId() && now.workingDir === opts.workingDir()
  }

  createEffect(on(
    [task, opts.workerId, opts.workingDir, opts.isOnline, opts.prompt, attempt],
    ([now, workerId, workingDir, isOnline, prompt]) => {
      setFailure(undefined)
      if (!now || isCurrent() || !workerId || !workingDir || !isOnline || !prompt)
        return
      if (now.workerId !== '' && !holdsTask(prompt.read(), now)) {
        opts.edit({ memoryTask: undefined })
        return
      }
      const abort = new AbortController()
      onCleanup(() => abort.abort())
      workerMemory.getMemoryIncorporationPrompt(workerId, { workingDir }, { signal: abort.signal }).then(
        (answer) => {
          if (abort.signal.aborted)
            return
          const { taskId } = answer
          const before = prompt.read()
          const at = now.text === ''
            ? -1
            : before.indexOf(now.text)
          if (now.workerId !== '' && at < 0) {
            // The user changed the text of the task, so only its ID changes.
            prompt.write(before.replaceAll(now.taskId, taskId))
            opts.edit({ memoryTask: { ...now, workerId, workingDir, taskId, text: now.text.replaceAll(now.taskId, taskId) } })
            return
          }
          const words = withoutTaskText({ prompt: before, memoryTask: now }).prompt
          const [head, tail] = at < 0
            ? [words.trim() && `${words.trimEnd()}\n\n`, '']
            : [before.slice(0, at), before.slice(at + now.text.length)]
          prompt.write(head + answer.prompt.trim() + tail)
          const after = prompt.read()
          const text = after.startsWith(head) && after.endsWith(tail)
            ? after.slice(head.length, after.length - tail.length)
            : answer.prompt.trim()
          opts.edit({ memoryTask: { ...now, workerId, workingDir, taskId, text } })
        },
        (err: unknown) => {
          if (!abort.signal.aborted)
            setFailure(formatErrorMessage(err))
        },
      )
    },
  ))

  return {
    /** Why the machine gave no task. */
    failure,
    retry: () => setAttempt(n => n + 1),
    /**
     * Launch without the task. Its text leaves the prompt also: without the task, nobody could tell the words of the user
     * from the text of the entries, which may not reach the browser storage.
     */
    drop: () => {
      const [prompt, now] = [opts.prompt(), task()]
      if (prompt && now && holdsTask(prompt.read(), now))
        prompt.write(withoutTaskText({ prompt: prompt.read(), memoryTask: now }).prompt)
      opts.edit({ memoryTask: undefined })
    },
    /** Why the launch must wait. */
    block: (): string | undefined => {
      const now = task()
      if (!now || isCurrent())
        return undefined
      return opts.workingDir()
        ? 'The task for AGENTS.md is not here yet.'
        : `Choose a folder of ${now.repository}. LeapMux then writes the task for AGENTS.md into the prompt.`
    },
  }
}
