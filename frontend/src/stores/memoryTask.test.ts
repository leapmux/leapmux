import { describe, expect, it } from 'vitest'
import { holdsTask, newMemoryTask, withoutTaskText } from './memoryTask'

const TEXT = `Write facts of the shared memory of LeapMux into AGENTS.md of this repository.

1. Work on a branch.
2. Report each passage:
   leapmux memory set-file <id> --task task-1

Entries:

[8f2kabcd] The integration tests need Docker
Run \`task test-no-docker\` without it.

[9g3mabcd] The staging Hub runs on port 4327
Ask for the password.`
const task = { repository: 'acme/app', workerId: 'w1', workingDir: '/app', taskId: 'task-1', text: TEXT }
/** Words of the two entries. */
const OF_AN_ENTRY = /Docker|docker|staging|4327|password/

describe('withoutTaskText', () => {
  it.each([
    ['nothing beside the task', TEXT, ''],
    ['words before it', `Be short.\n\n${TEXT}`, 'Be short.'],
    ['words after it', `${TEXT}\n\nAsk me first.\n`, 'Ask me first.'],
    ['words on both sides', `Be short.\n\n${TEXT}\n\nAsk me first.`, 'Be short.\n\nAsk me first.'],
    ['words in the last line', `Please: ${TEXT} Then stop.`, 'Please:\n\nThen stop.'],
  ])('keeps the words of the user: %s', (_, prompt, words) => {
    expect(withoutTaskText({ prompt, memoryTask: task })).toEqual({ prompt: words, memoryTask: newMemoryTask('acme/app') })
  })

  it.each([
    ['an entry in the middle is gone', TEXT.replace(/\[8f2k[^[]*/, ''), 'Be short.\n\nAsk me first.'],
    ['a line in the middle is another one', TEXT.replace('need Docker', 'need Docker, always'), 'Be short.\n\nAsk me first.'],
    ['the editor wrote other spaces', TEXT.replaceAll('\n', '  \n'), 'Be short.\n\nAsk me first.'],
    ['the last line is another one', TEXT.replace('the password.', 'the password of Kim.'), 'Be short.'],
    ['the last entry is gone', TEXT.replace(/\n\n\[9g3m[\s\S]*/, ''), 'Be short.'],
    ['the first line is another one', TEXT.replace('Write facts', 'Write two facts'), 'Ask me first.'],
    ['only the entries are left', TEXT.replace(/^[\s\S]*Entries:\n\n/, ''), 'Ask me first.'],
    ['only one changed line is left', 'Only the password. --task task-1', ''],
  ])('keeps no text of an entry in a task that the user changed: %s', (_, changed, words) => {
    const kept = withoutTaskText({ prompt: `Be short.\n\n${changed}\n\nAsk me first.`, memoryTask: task })
    expect(kept).toEqual({ prompt: words, memoryTask: newMemoryTask('acme/app') })
    expect(kept.prompt).not.toMatch(OF_AN_ENTRY)
  })

  it('does not bring back a task that the user deleted', () => {
    expect(withoutTaskText({ prompt: 'Be short.', memoryTask: task })).toEqual({ prompt: 'Be short.' })
    expect(withoutTaskText({ prompt: '', memoryTask: task })).toEqual({ prompt: '' })
  })

  it('leaves a prompt alone that got no task yet', () => {
    const waits = { prompt: 'Be short.', memoryTask: newMemoryTask('acme/app') }
    expect(withoutTaskText(waits)).toEqual(waits)
    expect(withoutTaskText({ prompt: 'Be short.' })).toEqual({ prompt: 'Be short.' })
  })
})

describe('holdsTask', () => {
  it.each([
    [TEXT, true],
    ['Something else.\nAsk for the password.', true],
    ['Other words. --task task-1', true],
    ['Something else.\n\n', false],
    ['', false],
    ['```\nmy own code\n```', false],
  ])('finds a part of the task in %j', (prompt, expected) => {
    expect(holdsTask(prompt, { ...task, text: `${TEXT}\n\`\`\`\nmake up\n\`\`\`` })).toBe(expected)
  })

  it('finds nothing before the first task', () => {
    expect(holdsTask('Be short.', newMemoryTask('acme/app'))).toBe(false)
  })
})
