import type { AddressInfo } from 'node:net'
import type { ManagedNativeScenarioContext, NativeToolOutcome } from '../helpers/nativeScenario'
import { Buffer } from 'node:buffer'
import { writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { expect } from '@playwright/test'
import { chooseQuestionOption, exerciseQuestionAnswer, exerciseQuestionPages, exerciseQuestionPreviews, exerciseTypedQuestionAnswer } from '../helpers/nativeQuestion'
import { exerciseQuestionIsolation } from '../helpers/nativeQuestionIsolation'
import { restoreQuestionEmptySelection } from '../helpers/nativeQuestionRestoration'
import { nativeTextStep, nativeToolOutcome } from '../helpers/nativeScenario'
import { ohMyPiAskFormToolCall } from '../helpers/providerToolCalls'
import { assistantBubbles, controlBanner, controlButton, expectNoControlBanner, savedControlAnswer, sendMessage, waitForAgentIdle, waitForControlBanner } from '../helpers/ui'
import { ohMyPiTest } from '../ohmypi-fixtures'

/**
 * A real native question tool opens the shared question controls. The selected answer must reach the native model.
 *
 * The Worker drives `omp --mode rpc-ui` through its JSON Lines protocol.
 *
 * Oh My Pi's ask tool asks its whole HTML form in one native `form` dialog (omp 19.6.0). The Worker reads a form of
 * choice fields as one question request, and any other form as one form of the elicitation UI, and answers the dialog
 * with the form's data.
 */
ohMyPiTest.describe('control requests for Oh My Pi', () => {
  ohMyPiTest('delivers the answer to a question', async ({ native }) => {
    const { result } = await exerciseQuestionAnswer(native, {
      questions: [
        {
          question: 'Choose a style',
          header: 'Style',
          options: [
            { label: 'Alpha', description: 'Use the first style.' },
            { label: 'Beta', description: 'Use the second style.' },
          ],
        },
      ],
      callId: 'style-question',
      prompt: 'Ask me which style to use.',
      answer: 'Recorded the style.',
      reply: async (banner) => {
        await expect(banner.getByText('Use the second style.', { exact: true })).toBeVisible()
        await chooseQuestionOption('Beta', native)(banner)
      },
    })
    // The dialog reply reaches Oh My Pi, which sends the selected label to the model as the result of the question
    // call. The request also contains the call arguments, which include every option, so only the result proves the
    // selected answer.
    expect(result).toContain('Beta')
    expect(result).not.toContain('Alpha')
    // The saved answer states the question and the chosen label, and exists only
    // after the answer. The question's own row lists every option before any
    // answer, so it cannot prove which one the reader chose.
    await expect(savedControlAnswer(native.page)).toHaveText('Choose a style: Beta')
  })
})

ohMyPiTest('preserves answers across native question pages and reloads', async ({ native }) => {
  await exerciseQuestionPages(native)
})

ohMyPiTest('preserves native option previews in a narrow layout after reload', async ({ native }) => {
  await exerciseQuestionPreviews(native)
})

ohMyPiTest('returns a custom native answer after its draft survives reload', async ({ native }) => {
  await exerciseTypedQuestionAnswer(native)
})

ohMyPiTest('keeps a native question on its owner tab and workspace after reload', async ({ native }) => {
  await exerciseQuestionIsolation(native, { customAnswerDraft: true })
})

ohMyPiTest('clears optional defaults and preserves the empty answer after reload', async ({ native }) => {
  const callId = 'optional-languages'
  const answer = 'The optional languages are empty.'
  const html = '<form><fieldset><legend>Languages</legend><label><input type="checkbox" name="langs" value="go" checked>Go</label><label><input type="checkbox" name="langs" value="rust">Rust</label><label><input type="checkbox" name="langs" value="disabled" checked disabled>Disabled</label></fieldset></form>'
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        ohMyPiAskFormToolCall(callId, html, 'Choose languages'),
      ],
    },
    nativeTextStep(native, answer),
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask the optional languages form and report the answer.'))
  await native.modelScript.waitForSteps(start + 1)
  const banner = await waitForControlBanner(native.page)
  const selected = banner.getByTestId('question-option-Go')
  await expect(selected.locator('input')).toBeChecked()
  await expect(banner.getByTestId('question-option-Disabled')).toHaveCount(0)
  await selected.click()
  await restoreQuestionEmptySelection(native, banner, 'Go')
  await expect(controlButton(native.page, 'submit')).toBeEnabled()
  await controlButton(native.page, 'submit').click()
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)
  const result = await nativeToolOutcome(native, await native.modelScript.requestAt(start + 1), callId)
  expect(result.text).toMatch(/"langs":\s*\[\]/)
  expect(result.text).not.toContain('go')
  expect(result.text).not.toContain('disabled')
  await expect(assistantBubbles(native.page).filter({ hasText: answer }).first()).toBeVisible()
  await expectNoControlBanner(native.page)
})

/** Ask one `ask` form, and return the request that receives its answer, after the reader answered with `fill`. */
async function askOhMyPiForm(native: ManagedNativeScenarioContext, callId: string, html: string, fill: () => Promise<void>): Promise<NativeToolOutcome> {
  const answer = `Recorded the form of ${callId}.`
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        ohMyPiAskFormToolCall(callId, html, 'Complete the form'),
      ],
    },
    nativeTextStep(native, answer),
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask the form and report the answer.'))
  await native.modelScript.waitForSteps(start + 1)
  await waitForControlBanner(native.page)
  await fill()
  await expect(controlButton(native.page, 'allow')).toBeEnabled()
  await controlButton(native.page, 'allow').click()
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)
  await expect(assistantBubbles(native.page).filter({ hasText: answer }).first()).toBeVisible()
  await expectNoControlBanner(native.page)
  return nativeToolOutcome(native, await native.modelScript.requestAt(start + 1), callId)
}

// A form of choice fields appears as questions, with the instruction of its ask call above them.
ohMyPiTest('shows the instruction of a form of choice fields', async ({ native }) => {
  const html = '<form><fieldset><legend>Color</legend>'
    + '<label><input type="radio" name="color" value="red">Red</label>'
    + '<label><input type="radio" name="color" value="blue">Blue</label>'
    + '</fieldset></form>'
  const answer = 'Recorded the color.'
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        ohMyPiAskFormToolCall('color-form', html, 'Pick the color of the release.'),
      ],
    },
    nativeTextStep(native, answer),
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask the color and report it.'))
  await native.modelScript.waitForSteps(start + 1)
  const banner = await waitForControlBanner(native.page)
  await expect(banner.getByTestId('control-question-message')).toHaveText('Pick the color of the release.')
  await chooseQuestionOption('Blue')(banner)
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)
  await expect(assistantBubbles(native.page).filter({ hasText: answer }).first()).toBeVisible()
  const result = await nativeToolOutcome(native, await native.modelScript.requestAt(start + 1), 'color-form')
  expect(result.text).toContain('"color": "blue"')
})

// The context of a form shows as Markdown in the questions, as in the form: its text as it is with its line breaks and
// its bold, italic and code styles, its <pre> block as a code block, its table as a table, and its Mermaid diagram as a
// diagram that the chat's own Mermaid renderer draws.
ohMyPiTest('draws the context of a form of choice fields as Markdown', async ({ native }) => {
  const html = '<form><p>Sessions *live* in memory.<br>- not a list</p>'
    + '<p>Pick a <b>store</b> for <i>sessions</i>, then run <code>a`b</code>.</p>'
    + '<pre>raw\n  code</pre>'
    + '<table><tr><th>Store</th><th>Cost</th></tr><tr><td>SQLite</td><td>0 | free</td></tr></table>'
    + '<pre class="mermaid">flowchart LR\n  Gateway --> Billing</pre>'
    + '<fieldset><legend>Session store</legend>'
    + '<label><input type="radio" name="store" value="sqlite">SQLite</label>'
    + '<label><input type="radio" name="store" value="redis">Redis</label>'
    + '</fieldset></form>'
  const answer = 'Recorded the store.'
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        ohMyPiAskFormToolCall('store-form', html, 'Pick the session store.'),
      ],
    },
    nativeTextStep(native, answer),
  )
  await sendMessage(native.page, native.modelScript.prompt('Ask the store and report it.'))
  await native.modelScript.waitForSteps(start + 1)
  const banner = await waitForControlBanner(native.page)
  const context = banner.getByTestId('control-question-context')
  const paragraph = context.locator('p').first()
  await expect(paragraph).toContainText('Sessions *live* in memory.')
  await expect(paragraph).toContainText('- not a list')
  await expect(paragraph.locator('br')).toHaveCount(1)
  await expect(paragraph.locator('em, strong, code')).toHaveCount(0)
  await expect(context.locator('ul, ol, h1, h2, h3')).toHaveCount(0)
  const styled = context.locator('p').nth(1)
  await expect(styled).toHaveText('Pick a store for sessions, then run a`b.')
  await expect(styled.locator('strong')).toHaveText('store')
  await expect(styled.locator('em')).toHaveText('sessions')
  await expect(styled.locator('code')).toHaveText('a`b')
  expect(await context.locator('pre').first().textContent()).toContain('raw\n  code')
  await expect(context.locator('th')).toHaveText(['Store', 'Cost'])
  await expect(context.locator('td')).toHaveText(['SQLite', '0 | free'])
  const diagram = context.locator('[data-mermaid-block] svg')
  await expect(diagram).toBeVisible()
  await expect(diagram).toContainText('Gateway')
  await chooseQuestionOption('Redis')(banner)
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)
  await expect(assistantBubbles(native.page).filter({ hasText: answer }).first()).toBeVisible()
  const result = await nativeToolOutcome(native, await native.modelScript.requestAt(start + 1), 'store-form')
  expect(result.text).toContain('"store": "redis"')
})

/** A PNG of one pixel, which a form carries in a data URL. */
const ONE_PIXEL_PNG = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='

// A form with text fields and a table of controls goes to the form of the elicitation UI, whole. The form keeps each
// prefilled value, a textarea keeps its line breaks, and omp's "Other" answer of a radio group asks its own text. The
// form states the instruction of the ask call, and the description of a field states that the form shows a picture
// that LeapMux does not show. The answer reaches omp as the form's data, which omp returns to the model as JSON.
ohMyPiTest('answers a form with text fields and a table of controls', async ({ native }) => {
  const html = '<form><p>Configure the release.</p>'
    + `<img src="${ONE_PIXEL_PNG}" alt="The release chart">`
    + '<label>Project <input name="project" value="leapmux" placeholder="A short name"></label>'
    + '<label>Notes <textarea name="notes">\nFirst line\nSecond line</textarea></label>'
    + '<label>Replicas <input type="number" name="replicas" value="3" min="1" max="9"></label>'
    + '<fieldset><legend>Region</legend><label><input type="radio" name="region" value="us" checked>US</label><label><input type="radio" name="region" value="eu">EU</label></fieldset>'
    + '<p>Rate each area</p><table><tr><th>Area</th><th>Low</th><th>High</th></tr><tr><td>Speed</td><td><input type="radio" name="speed" value="low"></td><td><input type="radio" name="speed" value="high"></td></tr></table>'
    + '</form>'
  const result = await askOhMyPiForm(native, 'release-form', html, async () => {
    await expect(controlBanner(native.page).getByText('Complete the form', { exact: true })).toBeVisible()
    const form = native.page.getByTestId('elicitation-form').filter({ visible: true })
    await expect(form).toBeVisible()
    await expect(form.getByText('[The form shows a picture here that LeapMux does not show.]')).toBeVisible()
    await expect(form.locator('img')).toHaveCount(0)
    const project = form.getByLabel('Project', { exact: true })
    await expect(project).toHaveValue('leapmux')
    await expect(project).toHaveAttribute('placeholder', 'A short name')
    await project.fill('leapmux-e2e')
    const notes = form.getByLabel('Notes', { exact: true })
    await expect(notes).toHaveJSProperty('tagName', 'TEXTAREA')
    await expect(notes).toHaveValue('First line\nSecond line')
    const replicas = form.getByLabel('Replicas', { exact: true })
    await expect(replicas).toHaveValue('3')
    await replicas.fill('5')
    await form.getByRole('button', { name: 'Region', exact: true }).click()
    await native.page.getByRole('menuitemradio', { name: 'Other', exact: true }).click()
    await form.getByLabel('Region (Other) *', { exact: true }).fill('APAC')
    await form.getByRole('button', { name: 'Speed', exact: true }).click()
    await native.page.getByRole('menuitemradio', { name: 'High', exact: true }).click()
  })
  for (const entry of [
    '"project": "leapmux-e2e"',
    '"notes": "First line\\nSecond line"',
    '"replicas": 5',
    '"region": "APAC"',
    '"speed": "high"',
  ])
    expect(result.text, 'the form data that omp returns to the model').toContain(entry)
  await expect(savedControlAnswer(native.page)).toContainText('Region (Other): APAC')
})

// omp asks a swipe deck only in a form of cards alone, each with a name of its own. Each card is a choice between its
// yes and its no label, and a card that the reader skips sends nothing. The picture of a card shows beside its question.
// An inline SVG shows through an <img> in a fixed box, so its script never runs and no part of it enters the page. Its
// figure tokens, such as var(--accent), draw in the colours of the theme, and its text in a sans-serif font, as omp's
// own form draws them. A Mermaid diagram shows as a diagram, through the chat's own Mermaid renderer.
ohMyPiTest('answers a swipe deck through the form', async ({ native }) => {
  const html = '<form><p>Review the releases</p><booldeck yes="Ship it" no="Hold">'
    + `<card name="web"><h3>Ship the web app?</h3><img src="${ONE_PIXEL_PNG}" alt="The web app"><p>Tests pass.</p></card>`
    + '<card name="cli" no="Not yet"><p>Ship the CLI?</p></card>'
    + '<card name="docs"><p>Ship the docs?</p><svg viewBox="0 0 10 10"><script>window.svgRan = true</script>'
    + '<circle id="svg-marker" cx="5" cy="5" r="4" fill="var(--accent)" stroke="currentColor"/></svg></card>'
    + '<card name="api"><pre class="mermaid">flowchart LR\n  Gateway --> Billing</pre><p>Ship the API?</p></card>'
    + '</booldeck></form>'
  const result = await askOhMyPiForm(native, 'release-deck', html, async () => {
    const form = native.page.getByTestId('elicitation-form').filter({ visible: true })
    await expect(form).toBeVisible()
    await expect(form.getByText('Tests pass.', { exact: true })).toBeVisible()
    const picture = form.getByRole('img', { name: 'The web app', exact: true })
    await expect(picture).toBeVisible()
    await expect(picture).toHaveAttribute('src', ONE_PIXEL_PNG)
    expect(await picture.evaluate(element => (element as HTMLImageElement).naturalWidth), 'the browser decodes the picture').toBe(1)
    const svg = form.getByTestId('elicitation-picture-card3')
    await expect(svg).toBeVisible()
    expect(await svg.evaluate(element => element.tagName)).toBe('IMG')
    await expect(svg).toHaveAttribute('src', /^data:image\/svg\+xml;base64,/)
    expect(await svg.evaluate(element => (element as HTMLImageElement).decode().then(() => true, () => false)), 'the browser draws the SVG').toBe(true)
    expect((await svg.boundingBox())?.height, 'the box of the SVG is fixed').toBe(240)
    const drawn = await svg.evaluate((element) => {
      const src = (element as HTMLImageElement).src
      return new TextDecoder().decode(Uint8Array.from(atob(src.slice(src.indexOf(',') + 1)), character => character.charCodeAt(0)))
    })
    expect(drawn, 'no figure token stays in the SVG').not.toContain('var(')
    expect(drawn, 'currentColor draws in the foreground, and text in a sans-serif font').toMatch(/^<svg color="#[0-9a-f]{6}" font-family="sans-serif"/)
    const accent = /fill="(#[0-9a-f]{6})"/.exec(drawn)?.[1]
    expect(accent, 'the accent of the theme fills the circle').toBeDefined()
    // The browser paints the circle in the colour of the theme, where an unresolved token would paint it black.
    const painted = await svg.evaluate(async (element) => {
      const image = element as HTMLImageElement
      await image.decode()
      const canvas = document.createElement('canvas')
      canvas.width = 10
      canvas.height = 10
      const context = canvas.getContext('2d')!
      context.drawImage(image, 0, 0, 10, 10)
      return Array.from(context.getImageData(5, 5, 1, 1).data.slice(0, 3))
    })
    const wanted = [1, 3, 5].map(at => Number.parseInt(accent!.slice(at, at + 2), 16))
    for (const [index, channel] of painted.entries())
      expect(Math.abs(channel - wanted[index]!), `the channel ${index} of the painted accent`).toBeLessThanOrEqual(2)
    await expect(native.page.locator('#svg-marker')).toHaveCount(0)
    expect(await native.page.evaluate(() => (window as { svgRan?: boolean }).svgRan), 'the script of the SVG never runs').toBeUndefined()
    const diagram = form.locator('[data-mermaid-block] svg')
    await expect(diagram).toBeVisible()
    await expect(diagram).toContainText('Gateway')
    await expect(diagram).toContainText('Billing')
    await expect(form.getByRole('button', { name: 'Ship the API?', exact: true })).toBeVisible()
    await form.getByRole('button', { name: 'Ship the web app?', exact: true }).click()
    await native.page.getByRole('menuitemradio', { name: 'Ship it', exact: true }).click()
    await form.getByRole('button', { name: 'Ship the CLI?', exact: true }).click()
    await native.page.getByRole('menuitemradio', { name: 'Not yet', exact: true }).click()
  })
  expect(result.text).toContain('"web": true')
  expect(result.text).toContain('"cli": false')
  expect(result.text, 'a skipped card sends nothing').not.toContain('"docs"')
})

// omp's own form dialog loads a card's picture at an http address or at a file path. The Worker loads it the same way, on
// the same machine, and the form shows it as a data URL, so the reader's browser fetches nothing. A card whose picture
// does not load shows with a note in place of the picture that states why, as omp's own form shows it.
ohMyPiTest('shows the card pictures that the Worker loads', async ({ native }, testInfo) => {
  const png = Buffer.from(ONE_PIXEL_PNG.slice(ONE_PIXEL_PNG.indexOf(',') + 1), 'base64')
  let requests = 0
  const server = createServer((_request, response) => {
    requests++
    response.writeHead(200, { 'content-type': 'application/octet-stream' })
    response.end(png)
  })
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve))
  try {
    const url = `http://127.0.0.1:${(server.address() as AddressInfo).port}/web.png`
    const file = testInfo.outputPath('cli.png')
    await writeFile(file, png)
    const html = '<form><booldeck>'
      + `<card name="web"><p>Ship the web app?</p><img src="${url}" alt="The web app"></card>`
      + `<card name="cli"><p>Ship the CLI?</p><img src="${file}" alt="The CLI"></card>`
      + `<card name="docs"><p>Ship the docs?</p><img src="${testInfo.outputPath('missing.png')}" alt="The docs"></card>`
      + '</booldeck></form>'
    const result = await askOhMyPiForm(native, 'loaded-deck', html, async () => {
      const form = native.page.getByTestId('elicitation-form').filter({ visible: true })
      await expect(form).toBeVisible()
      for (const name of ['The web app', 'The CLI']) {
        const picture = form.getByRole('img', { name, exact: true })
        await expect(picture).toBeVisible()
        await expect(picture).toHaveAttribute('src', ONE_PIXEL_PNG)
        expect(await picture.evaluate(element => (element as HTMLImageElement).naturalWidth), 'the browser decodes the picture').toBe(1)
      }
      expect(requests, 'the Worker fetched the picture once').toBe(1)
      await expect(form.getByText(/^\[LeapMux cannot show the picture "The docs": open .*missing\.png: .+\.\]$/)).toBeVisible()
      await expect(form.getByRole('button', { name: 'Ship the docs?', exact: true })).toBeVisible()
      await expect(form.getByRole('img')).toHaveCount(2)
      await form.getByRole('button', { name: 'Ship the web app?', exact: true }).click()
      await native.page.getByRole('menuitemradio', { name: 'Yes', exact: true }).click()
    })
    expect(result.text).toContain('"web": true')
  }
  finally {
    await new Promise(resolve => server.close(resolve))
  }
})
