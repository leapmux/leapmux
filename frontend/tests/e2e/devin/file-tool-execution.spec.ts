import { Buffer } from 'node:buffer'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { currentNativeAgent, nativeToolOutcome } from '../helpers/nativeScenario'
import { exerciseFileToolExecution, runNativeToolSteps } from '../helpers/nativeToolExecution'
import { writeToolCall } from '../helpers/providerToolCalls'

devinTest('reads and changes actual scratch bytes through native file tools', async ({ native }) => {
  await exerciseFileToolExecution(native)
})

// A client that offers its own filesystem breaks each of these operations: Devin then reads a part of a file, a file that is
// not UTF-8, and a new directory through the client.
devinTest('reads the wanted lines, keeps foreign bytes and creates a new directory', async ({ native }) => {
  const { workingDir } = await currentNativeAgent(native)
  writeFileSync(join(workingDir, 'lines.txt'), Array.from({ length: 50 }, (_, index) => `row-${index + 1}-end`).join('\n'))
  // "café" in Latin-1, and a line to replace.
  const latin1 = Buffer.from([
    0x63,
    0x61,
    0x66,
    0xE9,
    0x0A,
    0x6F,
    0x6C,
    0x64,
    0x0A,
  ])
  writeFileSync(join(workingDir, 'latin1.txt'), latin1)
  const created = join(workingDir, 'new', 'nested', 'file.txt')
  const start = await runNativeToolSteps(native, {
    prompt: 'Run the three scripted file operations.',
    steps: [
      {
        toolCalls: [
          {
            id: 'devin-read-part',
            name: 'read',
            arguments: {
              file_path: join(workingDir, 'lines.txt'),
              offset: 20,
              limit: 2,
            },
          },
        ],
      },
      {
        toolCalls: [
          {
            id: 'devin-edit-latin1',
            name: 'edit',
            arguments: {
              file_path: join(workingDir, 'latin1.txt'),
              old_string: 'old',
              new_string: 'new',
            },
          },
        ],
      },
      {
        toolCalls: [
          writeToolCall(native.provider, 'devin-write-nested', { path: created, content: 'created\n' }),
        ],
      },
    ],
    answer: 'The three file operations ended.',
  })
  const part = (await nativeToolOutcome(native, await native.modelScript.requestAt(start + 1), 'devin-read-part')).text
  expect(part).toContain('row-20-end')
  expect(part).toContain('row-21-end')
  expect(part).not.toContain('row-1-end')
  expect(part).not.toContain('row-22-end')
  expect(readFileSync(join(workingDir, 'latin1.txt'))).toEqual(latin1)
  expect(readFileSync(created, 'utf8')).toBe('created\n')
})
