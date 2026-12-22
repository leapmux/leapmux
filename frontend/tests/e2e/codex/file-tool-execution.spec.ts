import type { Locator } from '@playwright/test'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { cssAttributeValue } from '../helpers/cssAttribute'
import { readNativeMessageSnapshot } from '../helpers/nativeMessages'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { exerciseFileToolExecution, runNativeToolTurn } from '../helpers/nativeToolExecution'
import { bashToolCall, codexApplyPatch, editToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { assistantBubbles, fileChangeRow, messageBubbles, readAttached, toolCallRow, toolRows } from '../helpers/ui'
import { codexAppliedFileChange, requireCodexPatchResult } from './appliedFileChange'
import { codexExecContext } from './scenarios'

codexTest.describe('codex tool execution', () => {
  codexTest('file edit triggers file change rendering', async ({ authenticatedCodexWorkspace, native }) => {
    const { page } = native
    const workingDir = authenticatedCodexWorkspace.workingDir
    if (!workingDir)
      throw new Error('The native file proof requires its private working directory.')
    const path = join(workingDir, 'codex-test-file.txt')
    const { resultRequest } = await runNativeToolTurn(native, {
      toolCalls: [
        writeToolCall(native.provider, 'write-call', { path, content: 'codex was here' }),
      ],
      prompt: `Create a file called ${path} with the content "codex was here"`,
      answer: `I created ${path} with the content "codex was here".`,
    })

    // A native Write creates a tool row with its line count and a separate added-line diff.
    // The tool title omits the diff badge, so fileChangeRow cannot identify it.
    // The prompt and scripted answer cannot satisfy these tool and diff locators.
    // The request row heads itself with the newest call of its span, so it states the
    // file and its line count once the result lands. The result row states the outcome.
    const title = toolRows(page).filter({ hasText: 'codex-test-file.txt (1 line)' })
    const tool = messageBubbles(page).filter({ has: title }).first()
    await expect(tool).toBeVisible()
    await expect(tool.getByText('codex-test-file.txt', { exact: true })).toBeVisible()
    await expect(tool.getByText('(1 line)', { exact: true })).toBeVisible()
    const itemId = await tool.getAttribute('data-tool-call-id')
    if (!itemId)
      throw new Error('The visible native file tool contains no item identity.')
    await expect(toolCallRow(page, itemId)).toHaveAttribute('data-tool-status', 'completed')
    await expect(page.locator(`[data-file-diff][data-file-path="${cssAttributeValue(path)}"]:visible`).filter({ hasText: 'codex was here' }).first()).toBeVisible()
    // Check the scripted answer separately from the native tool result.
    await expect(assistantBubbles(page).filter({ hasText: /codex-test-file|codex was here/ }).first()).toBeVisible()
    expect(readFileSync(path, 'utf8')).toBe('codex was here\n')
    requireCodexPatchResult(resultRequest, 'write-call')
    const agent = await currentNativeAgent(native)
    if (agent.agentSessionId.trim() === '')
      throw new Error('The native Codex file proof requires its root session ID.')
    const snapshot = await readNativeMessageSnapshot(native, agent.id)
    const currentMessages = snapshot.messages.filter(message => message.agentSessionId === snapshot.agentSessionId)
    const change = codexAppliedFileChange(currentMessages, snapshot.agentSessionId, itemId, path)
    expect(change.diff).toBe('codex was here\n')
  })
})

/** Compare statistics badges from actual native apply_patch results for one file and multiple files. */
async function badgePresentation(badge: Locator) {
  await expect(badge).toBeVisible()
  return badge.evaluate((element) => {
    const style = globalThis.getComputedStyle(element)
    const title = element.parentElement
    const previous = element.previousElementSibling
    const box = element.getBoundingClientRect()
    // Measure the content. The element itself can be a `display: contents` wrapper, which has no box.
    const content = document.createRange()
    if (previous)
      content.selectNodeContents(previous)
    const previousBox = previous
      ? content.getBoundingClientRect()
      : undefined
    return {
      fontFamily: style.fontFamily,
      fontSize: style.fontSize,
      lineHeight: style.lineHeight,
      titleGap: title
        ? globalThis.getComputedStyle(title).gap
        : null,
      gap: previousBox
        ? Math.round((box.left - previousBox.right) * 100) / 100
        : null,
    }
  })
}

codexTest('file-change statistics keep one presentation for one file and multiple files', async ({ native }) => {
  const { page } = native

  // The files must exist before the patch, so the change is an UPDATE and the
  // diff has both sides to state.
  await runNativeToolTurn(native, {
    toolCalls: [
      bashToolCall(native.provider, 'seed-files', 'printf "old\n" > single.ts; printf "old\n" > first.ts; printf "old\n" > second.ts; ls'),
    ],
    prompt: 'Create the files.',
    answer: 'The files exist now.',
  })

  // Codex reports one fileChange item for each changed file. Compare one row from each turn.
  await runNativeToolTurn(native, {
    toolCalls: [
      editToolCall(native.provider, 'single-edit', { path: 'single.ts', before: 'old', after: 'new' }),
    ],
    prompt: 'Change single.ts.',
    answer: 'I changed single.ts.',
  })

  await runNativeToolTurn(native, {
    toolCalls: [
      editToolCall(native.provider, 'first-edit', { path: 'first.ts', before: 'old', after: 'new' }),
      editToolCall(native.provider, 'second-edit', { path: 'second.ts', before: 'old', after: 'new' }),
    ],
    prompt: 'Change first.ts and second.ts.',
    answer: 'I changed first.ts and second.ts.',
  })

  const single = await badgePresentation(fileChangeRow(page, 'single.ts').getByTestId('git-diff-stats').first())
  const multiple = await badgePresentation(fileChangeRow(page, 'first.ts').getByTestId('git-diff-stats').first())

  expect(single).toEqual(multiple)
  expect(single.titleGap).not.toBe('normal')
  expect(single.gap).toBeGreaterThan(0)
  expect(single.gap, 'the statistics follow the file name directly').toBeLessThan(20)
})

codexTest('reads edits and creates private files with native result and reload proof', async ({ native }) => {
  await exerciseFileToolExecution(codexExecContext(native))
})

for (const { pointer, hasTouch, labelOffset } of [
  { pointer: 'mouse', hasTouch: false, labelOffset: 34 },
  { pointer: 'touch', hasTouch: true, labelOffset: 32 },
]) {
  codexTest.describe(`non-expandable gaps with a ${pointer} pointer`, () => {
    codexTest.use({ hasTouch })

    codexTest('keeps space for the expand control beside a non-expandable gap in both diff views', async ({ native }) => {
      const { page } = native
      const { workingDir } = await currentNativeAgent(native)
      const path = join(workingDir, 'gap.ts')
      const lines = Array.from({ length: 32 }, (_, index) => `const line${index + 1} = ${index + 1}`)
      writeFileSync(path, `${lines.join('\n')}\n`)
      await runNativeToolTurn(codexExecContext(native), {
        toolCalls: [
          codexApplyPatch('edit-gap', [
            '*** Begin Patch',
            `*** Update File: ${path}`,
            '@@',
            '-const line8 = 8',
            '+const line8 = 80',
            '@@',
            '-const line26 = 26',
            '+const line26 = 260',
            '*** End Patch',
            '',
          ].join('\n')),
        ],
        prompt: 'Apply the two scripted changes to gap.ts.',
        answer: 'Both changes were applied.',
      })

      const result = messageBubbles(page).filter({
        has: page.locator(`[data-file-diff][data-file-path="${cssAttributeValue(path)}"]:visible`),
      }).first()
      const diff = result.locator('[data-file-diff]:visible')
      const gap = diff.locator(':is([data-unified], [data-deletions]) [data-gutter] [data-separator="line-info"] [data-separator-wrapper]:visible').last()
      for (const view of ['single', 'split']) {
        await expect(diff.locator('pre[data-diff-type]')).toHaveAttribute('data-diff-type', view)
        await expect(gap.locator('[data-unmodified-lines]')).toBeVisible()
        await expect(gap.locator('[data-expand-button]')).toHaveCount(0)
        const geometry = await readAttached(gap.locator('[data-separator-content]'), 'non-expandable separator geometry', (matches) => {
          const label = matches.find(element => element.isConnected)
          const wrapper = label?.parentElement
          if (!label || !wrapper)
            return null
          const padding = Number.parseFloat(getComputedStyle(wrapper).paddingLeft)
          return {
            labelOffset: label.getBoundingClientRect().left - wrapper.getBoundingClientRect().left - padding,
            dividerWidth: getComputedStyle(wrapper, '::before').borderInlineEndWidth,
          }
        })
        expect(geometry).toEqual({ labelOffset, dividerWidth: '2px' })
        if (view === 'single') {
          await diff.click({ button: 'right' })
          await page.getByRole('menuitem', { name: 'Switch to Split View' }).click()
        }
      }
    })
  })
}

codexTest('renders the native rename destination from the current tagged update record', async ({ native }) => {
  const agent = await currentNativeAgent(native)
  const source = join(agent.workingDir, 'native-before-rename.txt')
  const destination = join(agent.workingDir, 'native-after-rename.txt')
  writeFileSync(source, 'before rename\n')
  await runNativeToolTurn(codexExecContext(native), {
    toolCalls: [
      codexApplyPatch('native-rename', `*** Begin Patch\n*** Update File: ${source}\n*** Move to: ${destination}\n@@\n-before rename\n+after rename\n*** End Patch\n`),
    ],
    prompt: 'Rename the prepared file and update its content through the native patch tool.',
    answer: 'The requested rename completed.',
  })
  expect(existsSync(source)).toBe(false)
  expect(readFileSync(destination, 'utf8')).toBe('after rename\n')
  await expect(native.page.locator(`[data-file-diff][data-file-path="${cssAttributeValue(destination)}"]:visible`).first()).toBeVisible()
})
