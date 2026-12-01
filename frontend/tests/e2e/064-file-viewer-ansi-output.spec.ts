import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createTestDirectory } from './helpers/runDirectory'
import { treeRow } from './helpers/ui'
import { showWorkspaceWithAgents } from './helpers/workspace'

test.describe('file viewer ANSI output', () => {
  /**
   * A `.log` file renders through ReadResultView's Pierre `File` surface with
   * `lang: 'ansi'`. Verify in a real browser that ANSI escape sequences are
   * stripped and colored token spans paint inside `diffs-container`'s open
   * Shadow DOM in both light and dark modes.
   */
  test('colours the ANSI escapes of a log file in light and dark modes', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-ansi-log-')
    writeFileSync(join(dir, 'build.log'), 'plain start\n\x1B[31mERROR failed\x1B[0m\nplain end\n')
    await showWorkspaceWithAgents(page, leapmuxServer, 'ANSI Log', { workingDir: dir })

    await treeRow(page, 'build.log').click()

    const container = page.locator('[data-testid="file-viewer-content"]:visible diffs-container[data-pierre-highlighted="true"]')
    await expect(container).toHaveCount(1)

    const error = container.locator('[data-line] span', { hasText: 'ERROR failed' }).first()
    const plain = container.locator('[data-line] span', { hasText: 'plain start' }).first()
    await expect(error).toBeVisible()
    await expect(plain).toBeVisible()
    // The raw escape sequence is gone from the rendered lines.
    await expect(error).toHaveText('ERROR failed')
    await expect(container).not.toContainText('[31m')

    const colourOf = (token: typeof error) => token.evaluate(element => getComputedStyle(element).color)
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme })
      await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)
      await expect
        .poll(async () => (await colourOf(error)) !== (await colourOf(plain)), {
          message: `${colorScheme}: ANSI red span paints a distinct color from plain text`,
        })
        .toBe(true)
    }
  })
})
