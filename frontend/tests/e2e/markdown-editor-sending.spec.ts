import type { Page } from '@playwright/test'
import type { ModelScript } from './helpers/modelScriptFixture'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { clearComposer, composerOutline, copyFromComposer, typeKeys } from './helpers/composerScenarios'
import { assistantBubbles, composerEditor, expectSettingsChip, focusComposer, openPlusMenu, PLATFORM_MOD, userBubbles, waitForAgentIdle, waitForSettingsIdle } from './helpers/ui'

/** Send what the composer holds with `chord`, and return the request that reaches the model, as JSON. */
async function sendToModel(page: Page, modelScript: ModelScript, chord = `${PLATFORM_MOD}+Enter`): Promise<string> {
  const step = await modelScript.queue({ text: 'Done.' })
  await page.keyboard.press(chord)
  const { body } = await modelScript.requestAt(step)
  await waitForAgentIdle(page)
  return JSON.stringify(body)
}

/** `text` as it stands in the JSON of a request. */
const inJson = (text: string) => JSON.stringify(text).slice(1, -1)

test.describe('Composer sending', () => {
  test('sends commands and code to the agent as typed', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await focusComposer(page)
    const lines = [
      'cp ~/a ~/b && ls src/**/*.ts *.js',
      'find . -name *test* | head --lines 5',
      'let x = arr[0] as Vec<T>; f(*args, **kwargs) # __init__.py',
    ]
    await page.keyboard.type(modelScript.prompt('Run these:'))
    for (const line of lines) {
      await page.keyboard.press('Enter')
      await page.keyboard.type(line)
    }
    const request = await sendToModel(page, modelScript)
    expect(request).toContain(inJson(lines.join('\n\n')))
    await expect(userBubbles(page).first()).toContainText('cp ~/a ~/b && ls src/**/*.ts')
    await expect(userBubbles(page).first()).toContainText('arr[0] as Vec<T>')
  })

  test('shows a format beside a Korean letter in the message and in the answer', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    const line = '**굵게(bold)**은 좋고 ~~취소(x)~~는 싫다'
    await page.keyboard.type(modelScript.prompt('Read this:'))
    await page.keyboard.press('Enter')
    await page.keyboard.type(line)
    await expect.poll(() => composerOutline(editor)).toContain('p(b(굵게(bold))은 좋고 s(취소(x))는 싫다)')

    const step = await modelScript.queue({ text: '**"인용"**이라고 했고 **「引用」**です' })
    await page.keyboard.press(`${PLATFORM_MOD}+Enter`)
    const { body } = await modelScript.requestAt(step)
    expect(JSON.stringify(body)).toContain(inJson(line))

    const message = userBubbles(page).filter({ hasText: 'Read this:' })
    await expect(message.locator('strong')).toHaveText('굵게(bold)')
    await expect(message.locator('del')).toHaveText('취소(x)')
    const answer = assistantBubbles(page).filter({ hasText: '이라고 했고' })
    await expect(answer.locator('strong')).toHaveText(['"인용"', '「引用」'])
    await expect(answer).not.toContainText('**')
  })

  test('shows single tildes in the message and in the answer', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await focusComposer(page)
    const line = 'mount ~/a:~/b, 3~5분, 약 10~15분'
    await page.keyboard.type(modelScript.prompt('Read this:'))
    await page.keyboard.press('Enter')
    await page.keyboard.type(line)
    const step = await modelScript.queue({ text: 'It takes 20~30분, 약 40~50분, not ~~60분~~.' })
    await page.keyboard.press(`${PLATFORM_MOD}+Enter`)
    const { body } = await modelScript.requestAt(step)
    expect(JSON.stringify(body)).toContain(inJson(line))

    const message = userBubbles(page).filter({ hasText: 'Read this:' })
    await expect(message).toContainText(line)
    const answer = assistantBubbles(page).filter({ hasText: 'It takes' })
    await expect(answer).toContainText('20~30분, 약 40~50분, not 60분.')
    await expect(answer.locator('del')).toHaveText('60분')
  })

  test('sends lists, line breaks, and code blocks in the typed form', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await focusComposer(page)
    await page.keyboard.type(modelScript.prompt('Do this:'))
    await typeKeys(page, '⏎- one⏎⇥two⏎⌫⌫one↵two⏎⏎```js⏎let a = b[0]')
    const request = await sendToModel(page, modelScript)
    expect(request).toContain(inJson('- one\n  - two\n\none  \ntwo\n\n\n```js\nlet a = b[0]\n```'))
  })

  test('starts a list and a code block in one message while Enter sends', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    const menu = await openPlusMenu(page)
    await menu.getByRole('menuitemcheckbox', { name: /^Send with/ }).click()
    const editor = await focusComposer(page)
    // Enter sends, so the line break of the marker needs Shift.
    await typeKeys(page, modelScript.prompt('Do this:').replaceAll('\n', '↵'))
    await typeKeys(page, '↵- one↵- two↵```js⏎let a')
    await expect.poll(() => composerOutline(editor)).toMatch(/\|ul\(li\(p\(one\)\)\|li\(p\(two\)\|pre\[js\]\(let a\)\)\)$/)
    const request = await sendToModel(page, modelScript, 'Enter')
    expect(request).toContain(inJson('- one\n- two\n  ```js\n  let a\n  ```'))
  })
})

test.describe('Composer Shift+Tab', () => {
  for (const [name, keys] of [
    ['a paragraph', 'a'],
    ['a nested list item', '- a⏎⇥b'],
    ['a quote', '> a'],
    ['a heading', '## a'],
    ['an indented line of code', '```⇥a'],
    ['a table', '|2x2| a⇥b'],
  ] as const) {
    test(`toggles the plan mode in ${name}`, async ({ page, authenticatedWorkspace }) => {
      void authenticatedWorkspace
      const editor = await focusComposer(page)
      await typeKeys(page, keys)
      const before = await composerOutline(editor)
      // The agent reports its modes after its start. The key has no effect before that.
      await expectSettingsChip(page, 'Default')
      await page.keyboard.press('Shift+Tab')
      await expectSettingsChip(page, 'Plan Mode')
      // The key has no effect while the agent still applies the change.
      await waitForSettingsIdle(page)
      expect(await composerOutline(editor)).toBe(before)
      await expect(editor).toBeFocused()
      await page.keyboard.press('Shift+Tab')
      await expectSettingsChip(page, 'Default')
      expect(await composerOutline(editor)).toBe(before)
    })
  }

  test('leaves Tab in a paragraph to the focus', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    await page.keyboard.type('a')
    await page.keyboard.press('Tab')
    await expect(editor).not.toBeFocused()
    expect(await composerOutline(editor)).toBe('p(a)')
  })
})

test.describe('Composer clipboard', () => {
  test('copies a part of a block without the markup of the block', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    for (const [keys, selection, copied] of [
      ['# one two', 3, 'two'],
      ['- one arr[0]', 6, 'arr[0]'],
      ['> see ~/a_b', 5, '~/a_b'],
      ['```js⏎let a = "`"', 3, '"`"'],
      ['run `git log -n 1` now', 3, 'now'],
      ['a **bold word** b', 6, '**word** b'],
    ] as const) {
      await clearComposer(page, editor)
      await typeKeys(page, keys)
      // ProseMirror can drop a press while it still reads the one before it, so press again
      // until the selection has grown.
      const selectedLength = () => page.evaluate(async () => {
        await new Promise(requestAnimationFrame)
        return getSelection()!.toString().length
      })
      for (let length = 1; length <= selection; length++) {
        await expect(async () => {
          if (await selectedLength() < length)
            await page.keyboard.press('Shift+ArrowLeft')
          expect(await selectedLength()).toBe(length)
        }).toPass()
      }
      expect(await copyFromComposer(page), keys).toBe(copied)
    }
  })

  test('copies the whole document with its markup', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await focusComposer(page)
    await typeKeys(page, '# one⏎- two arr[0]⏎⏎```js⏎a_b')
    await page.keyboard.press(`${PLATFORM_MOD}+a`)
    expect(await copyFromComposer(page)).toBe('# one\n\n- two arr[0]\n\n```js\na_b\n```')
  })
})

test('a draft comes back exactly after a reload', async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const editor = await focusComposer(page)
  await typeKeys(page, 'find -name *a* Vec<T> &amp; ~/b ~/c⏎⏎ http://x.test/a_b⏎- [ ] one↵- two')
  const before = await composerOutline(editor)
  await page.keyboard.press(`${PLATFORM_MOD}+a`)
  const sent = await copyFromComposer(page)
  // The save of a draft waits for a pause in the typing. A reload flushes it.
  await page.reload()
  await expect(composerEditor(page)).toContainText('find -name')
  await expect.poll(() => composerOutline(composerEditor(page))).toBe(before)
  await focusComposer(page)
  await page.keyboard.press(`${PLATFORM_MOD}+a`)
  expect(await copyFromComposer(page)).toBe(sent)
})
