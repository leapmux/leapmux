import type { AgentDraftForm } from '~/stores/draftTabs.store'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { newMemoryTask } from '~/stores/memoryTask'
import { settle } from '~/test-support/async'
import { memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'

vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { useMemoryTask } = await import('./useMemoryTask')

const EMPTY = newMemoryTask('github.com/acme/app')
const taskFor = (folder: string) => `Write facts into AGENTS.md. --task task-of-${folder}`
let dispose: (() => void) | undefined

/** The editor of the test gives a task back with one more space, as the real one can give a text back in another form. */
function launcher({ prompt = '', ready = true, withTask = true, task = EMPTY } = {}) {
  return createRoot((end) => {
    dispose = end
    const [form, setForm] = createStore<Pick<AgentDraftForm, 'memoryTask'>>(withTask
      ? { memoryTask: task }
      : {})
    const [workerId, setWorkerId] = createSignal('')
    const [workingDir, setWorkingDir] = createSignal('')
    const [online, setOnline] = createSignal(true)
    const editor = { text: prompt }
    const access = {
      read: () => editor.text,
      write: (text: string) => {
        editor.text = text.replace(/ +--task/g, '  --task')
      },
    }
    const [promptAccess, setPromptAccess] = createSignal(ready ? access : undefined)
    const state = useMemoryTask({ form, edit: patch => setForm(patch), workerId, workingDir, isOnline: online, prompt: promptAccess })
    return {
      form,
      editor,
      state,
      setOnline,
      setReady: () => setPromptAccess(access),
      async at(worker: string, folder: string) {
        setWorkerId(worker)
        setWorkingDir(folder)
        await settle()
      },
    }
  })
}

afterEach(() => {
  dispose?.()
  memoryMachines.clear()
})

describe('useMemoryTask', () => {
  it('does nothing in a launcher without the task', async () => {
    const machine = memoryMachine('a')
    const { at, state, editor } = launcher({ withTask: false })
    await at('a', '/app')
    expect(machine.calls).toEqual([])
    expect(state.block()).toBeUndefined()
    expect(editor.text).toBe('')
  })

  it('waits for a folder, and then asks the machine for the task', async () => {
    const machine = memoryMachine('a')
    const { at, state, editor, form } = launcher()
    expect(state.block()).toBe('Choose a folder of github.com/acme/app. LeapMux then writes the task for AGENTS.md into the prompt.')
    await at('a', '')
    expect(machine.calls).toEqual([])
    const asked = at('a', '/app')
    expect(state.block()).toBe('The task for AGENTS.md is not here yet.')
    await asked
    expect(machine.requestsOf('getMemoryIncorporationPrompt')).toEqual([{ workingDir: '/app' }])
    expect(editor.text).toBe(taskFor('/app').replace(' --task', '  --task'))
    expect(state.block()).toBeUndefined()
    expect(form.memoryTask).toEqual({ repository: 'github.com/acme/app', workerId: 'a', workingDir: '/app', taskId: 'task-of-/app', text: editor.text })
  })

  it('waits for the editor and for the machine', async () => {
    const machine = memoryMachine('a')
    const { at, setReady, setOnline, editor } = launcher({ ready: false })
    setOnline(false)
    await at('a', '/app')
    setReady()
    await settle()
    expect(machine.calls).toEqual([])
    setOnline(true)
    await settle()
    expect(editor.text).toContain('task-of-/app')
  })

  it('replaces the task after a change of the machine or the folder, and keeps the text around it', async () => {
    memoryMachine('a')
    memoryMachine('b')
    const { at, editor } = launcher({ prompt: 'Be short.' })
    await at('a', '/app')
    expect(editor.text).toMatch(/^Be short\.\n\nWrite facts/)
    editor.text += '\n\nAsk me first.'
    await at('b', '/other')
    expect(editor.text).toBe(`Be short.\n\n${taskFor('/other').replace(' --task', '  --task')}\n\nAsk me first.`)
  })

  it('changes only the ID in a task that the user changed', async () => {
    memoryMachine('a')
    memoryMachine('b')
    const { at, editor, form } = launcher()
    await at('a', '/app')
    editor.text = 'Only the first fact.  --task task-of-/app'
    await at('b', '/app2')
    expect(editor.text).toBe('Only the first fact.  --task task-of-/app2')
    await at('a', '/app3')
    expect(editor.text).toBe('Only the first fact.  --task task-of-/app3')
    // The storage needs the text of the machine, to tell the words of the user from it.
    expect(form.memoryTask).toMatchObject({ workerId: 'a', taskId: 'task-of-/app3', text: taskFor('/app3').replace(' --task', '  --task') })
  })

  it('replaces also a changed task when the user asks for another repository', async () => {
    memoryMachine('b')
    const text = 'Write facts into AGENTS.md.\nEntry of the first repository\n--task task-1'
    const { at, editor, form } = launcher({
      prompt: `Be short.\n\n${text.replace('Entry', 'Changed entry')}`,
      task: { ...EMPTY, repository: 'github.com/acme/other', taskId: 'task-1', text },
    })
    await at('b', '/other')
    expect(editor.text).toBe(`Be short.\n\n${taskFor('/other').replace(' --task', '  --task')}`)
    expect(form.memoryTask).toMatchObject({ repository: 'github.com/acme/other', workerId: 'b', taskId: 'task-of-/other' })
  })

  it('writes the task of another repository also after the user deleted the first one', async () => {
    memoryMachine('b')
    const { at, editor, state } = launcher({ prompt: 'Be short.', task: { ...EMPTY, taskId: 'task-1', text: 'Write facts. --task task-1' } })
    expect(state.block(), 'the first task is not the one of this repository').toContain('Choose a folder')
    await at('b', '/other')
    expect(editor.text).toBe(`Be short.\n\n${taskFor('/other').replace(' --task', '  --task')}`)
  })

  it('does not bring back a task that the user deleted', async () => {
    const machine = memoryMachine('a')
    const { at, editor, form, state } = launcher()
    await at('a', '/app')
    editor.text = 'Something else.'
    await at('a', '/other')
    expect(editor.text).toBe('Something else.')
    expect(form.memoryTask).toBeUndefined()
    expect(state.block()).toBeUndefined()
    expect(machine.requestsOf('getMemoryIncorporationPrompt')).toHaveLength(1)
  })

  it('says why no task came, and lets the user retry or go on without it', async () => {
    const machine = memoryMachine('a')
    machine.before = () => {
      throw refused(Code.FailedPrecondition, 'The shared memory has no entry for this repository.')
    }
    const { at, state, editor } = launcher()
    await at('a', '/app')
    expect(state.failure()).toBe('The shared memory has no entry for this repository.')
    expect(state.block()).toBe('The task for AGENTS.md is not here yet.')
    state.retry()
    await settle()
    expect(machine.requestsOf('getMemoryIncorporationPrompt')).toHaveLength(2)
    state.drop()
    expect(state.block()).toBeUndefined()
    expect(state.failure()).toBeUndefined()
    expect(editor.text).toBe('')
  })

  it('removes the task of the last machine with the button, and keeps the words of the user', async () => {
    memoryMachine('a')
    memoryMachine('b').before = () => {
      throw refused(Code.FailedPrecondition, 'The shared memory has no entry for this repository.')
    }
    const { at, state, editor, form } = launcher({ prompt: 'Be short.' })
    await at('a', '/app')
    await at('b', '/other')
    expect(editor.text).toContain('task-of-/app')
    state.drop()
    expect(editor.text).toBe('Be short.')
    expect(form.memoryTask).toBeUndefined()
  })

  it('drops an answer that comes after another choice', async () => {
    const machine = memoryMachine('a')
    memoryMachine('b')
    let answer = () => {}
    machine.before = () => new Promise<void>((resolve) => {
      answer = resolve
    })
    const { at, editor } = launcher()
    await at('a', '/slow')
    await at('b', '/app')
    answer()
    await settle()
    expect(editor.text).toContain('task-of-/app')
    expect(editor.text).not.toContain('/slow')
  })
})
