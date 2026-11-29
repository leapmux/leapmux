import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { buildManifest, unavailableManifest } from './site-release-manifest.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { githubRelease } from './test-support/release-fixture.mjs'
import { codingAgentMatrixDimensions, findDuplicateTopH1, findOrphanH2Headings, themeColors, verifyAgentIndex, verifyAgentPage, verifyAgentPages, verifyBuiltSiteArtifacts, verifyCodingAgentProviderCount, verifyCodingAgentSite, verifyHomePage, verifyInternalAnchors, verifyReleaseLinks, verifyReverseProxySamples, verifySecurityTxt, verifyThemeColors } from './verify-coding-agent-site.mjs'

const require = createRequire(new URL('../frontend/package.json', import.meta.url))
const { JSDOM } = require('jsdom')

const SUPPORT_STATES = [
  { id: 'supported', symbol: '✅', label: 'Supported' },
  { id: 'agent-limit', symbol: '🚫', label: 'The agent does not offer it' },
  { id: 'leapmux-limit', symbol: '🚧', label: 'LeapMux does not support it yet' },
]
const CELL_DETAIL = 'Maintainer evidence that the website must never show.'
const PROVIDER_DETAIL = 'Provider evidence that stays with the maintainers.'

const features = {
  groups: [
    { id: 'tools', label: 'Tools' },
  ],
  features: [
    {
      id: 'mcp-input-request',
      label: 'MCP input request',
      description: 'Collects requested fields.',
      showInMatrix: true,
      group: 'tools',
    },
  ],
}
const checklist = {
  supportStates: SUPPORT_STATES,
  providerGroups: [
    [
      {
        id: 'pi',
        label: 'Pi',
        url: 'https://pi.dev/',
        icon: '/icons/agents/pi.svg',
        userNote: 'Provider note.',
        detailNote: PROVIDER_DETAIL,
      },
    ],
  ],
  cells: {
    'mcp-input-request': {
      pi: { support: 'agent-limit', userNote: 'Cell-specific **value**. See [the issue](https://pi.dev/issues/1).', detailNote: CELL_DETAIL },
    },
  },
}
const html = `
<p>LeapMux supports <span data-agent-provider-count>1</span> providers.</p>
<div class="provider-logos"><a href="https://pi.dev/">
  <img src="/icons/agents/pi.svg" alt="Pi"><span class="provider-hover-label">Pi</span>
</a></div>
<ul class="feature-matrix-legend" role="list"><li><span aria-hidden="true">✅</span> Supported</li><li><span aria-hidden="true">🚫</span> The agent does not offer it</li><li><span aria-hidden="true">🚧</span> LeapMux does not support it yet</li></ul>
<div class="feature-matrix"><table aria-label="Coding agent feature matrix, part 1 of 1">
  <thead><tr><th>Feature</th><th><a href="https://pi.dev/">
    <img src="/icons/agents/pi.svg" alt="Pi"><span class="provider-hover-label">Pi</span>
  </a><a href="#note-provider-pi">†</a></th></tr></thead>
  <tbody><tr class="feature-group-header"><th scope="rowgroup" colspan="2">Tools</th></tr>
    <tr><th scope="row"><a href="#feature-mcp-input-request">MCP input request</a></th>
    <td><span role="img" aria-label="The agent does not offer it">🚫</span><a href="#note-pi-mcp-input-request">†</a></td></tr></tbody>
</table></div>
<section class="feature-matrix-definitions"><dl>
  <dt id="feature-mcp-input-request">MCP input request</dt><dd>Collects requested fields.</dd>
</dl></section>
<section class="feature-matrix-notes">
  <div id="note-provider-pi"><strong>Pi:</strong><p>Provider note.</p></div>
  <div id="note-pi-mcp-input-request"><strong><span aria-hidden="true">🚫</span> Pi — MCP input request:</strong><p>Cell-specific <strong>value</strong>. See <a href="https://pi.dev/issues/1">the issue</a>.</p></div>
</section>
`

const SECOND_GROUP_BODY = `<tbody><tr class="feature-group-header"><th scope="rowgroup">Conversation</th>
    <td class="feature-group-logo" aria-hidden="true"><span class="provider-link"><img src="/icons/agents/pi.svg" alt=""><span class="provider-hover-label">Pi</span></span></td></tr>
    <tr><th scope="row"><a href="#feature-agent-questions">Agent questions</a></th><td><span role="img" aria-label="Supported">✅</span></td></tr></tbody>`

/** A second published feature in a second group, so the repeated group header exists. */
function withSecondGroup() {
  const extendedFeatures = structuredClone(features)
  extendedFeatures.groups.push({ id: 'conversation', label: 'Conversation' })
  extendedFeatures.features.push({
    id: 'agent-questions',
    label: 'Agent questions',
    description: 'Asks the user.',
    showInMatrix: true,
    group: 'conversation',
  })
  const extendedChecklist = structuredClone(checklist)
  extendedChecklist.cells['agent-questions'] = {
    pi: { support: 'supported', userNote: '', detailNote: '' },
  }
  const extendedHtml = html
    .replace('</tbody>', `</tbody>${SECOND_GROUP_BODY}`)
    .replace('</dl>', '<dt id="feature-agent-questions">Agent questions</dt><dd>Asks the user.</dd></dl>')
  return { features: extendedFeatures, checklist: extendedChecklist, html: extendedHtml }
}

function withHiddenFeature() {
  const extendedFeatures = structuredClone(features)
  extendedFeatures.features.push({
    id: 'basic-chat',
    label: 'Basic chat',
    description: 'Receives a prompt and returns an answer.',
    showInMatrix: false,
  })
  const extendedChecklist = structuredClone(checklist)
  extendedChecklist.cells['basic-chat'] = {
    pi: { support: 'agent-limit', userNote: '', detailNote: 'A test-only detail note that must stay off the website.' },
  }
  return { features: extendedFeatures, checklist: extendedChecklist }
}

describe('verifyCodingAgentSite', () => {
  it('accepts the generated table, legend, definitions, and user notes', () => {
    expect(verifyCodingAgentSite(html, features, checklist)).toEqual([])
  })

  it('rejects a missing provider count', () => {
    const invalid = html.replace('<span data-agent-provider-count>1</span>', 'one')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('the page contains no generated provider count')
  })

  it.each(['0', '2', '26', '', '01', '1 provider'])('rejects an incorrect provider count: %s', (count) => {
    const invalid = html.replace('data-agent-provider-count>1', `data-agent-provider-count>${count}`)
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain(`provider count 1 is ${JSON.stringify(count)}, expected 1`)
  })

  it('checks every provider count on the page', () => {
    const invalid = `${html}<span data-agent-provider-count>26</span>`
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('provider count 2 is "26", expected 1')
  })

  it('accepts multiple provider counts from the same source', () => {
    const valid = `${html}<span data-agent-provider-count>1</span>`
    expect(verifyCodingAgentSite(valid, features, checklist)).toEqual([])
  })

  it('preserves code examples with angle brackets and command-line flags', () => {
    const expected = structuredClone(checklist)
    expected.cells['mcp-input-request'].pi.userNote = 'Call `tools.<name>(arguments)` with `--no-extensions`.'
    const valid = html.replace('Cell-specific <strong>value</strong>. See <a href="https://pi.dev/issues/1">the issue</a>.', 'Call <code>tools.&lt;name&gt;(arguments)</code> with <code>--no-extensions</code>.')
    expect(verifyCodingAgentSite(valid, features, expected)).toEqual([])
    const missing = valid.replace('tools.&lt;name&gt;(arguments)', 'tools.(arguments)')
    expect(verifyCodingAgentSite(missing, features, expected)).toContain('cell note for pi/mcp-input-request differs from source')
  })

  it('omits test-only rows, definitions, and their notes from the rendered count', () => {
    const extended = withHiddenFeature()
    expect(verifyCodingAgentSite(html, extended.features, extended.checklist)).toEqual([])
    expect(codingAgentMatrixDimensions(extended.features, extended.checklist)).toEqual({ features: 1, cells: 1 })
  })

  it('rejects a test-only row in the published table', () => {
    const extended = withHiddenFeature()
    const invalid = html.replace('</tbody>', '<tr><th scope="row"><a href="#feature-basic-chat">Basic chat</a></th><td>✅</td></tr></tbody>')
    expect(verifyCodingAgentSite(invalid, extended.features, extended.checklist))
      .toContain('table 1 has 2 feature rows, expected 1')
  })

  it('rejects a test-only feature definition on the website', () => {
    const extended = withHiddenFeature()
    const invalid = html.replace('</dl>', '<dt id="feature-basic-chat">Basic chat</dt><dd>Receives a prompt and returns an answer.</dd></dl>')
    expect(verifyCodingAgentSite(invalid, extended.features, extended.checklist))
      .toContain('hidden feature basic-chat appears in feature definitions')
  })

  it('rejects a test-only cell note on the website', () => {
    const extended = withHiddenFeature()
    const invalid = `${html}<div id="note-pi-basic-chat">A test-only cell note.</div>`
    expect(verifyCodingAgentSite(invalid, extended.features, extended.checklist))
      .toContain('hidden cell note for pi/basic-chat appears on the website')
  })

  it('rejects a changed evidence URL with the same visible text', () => {
    expect(verifyCodingAgentSite(html.replace('https://pi.dev/issues/1', 'https://pi.dev/wrong'), features, checklist))
      .toContain('cell note for pi/mcp-input-request differs from source')
  })

  it('rejects a changed provider note', () => {
    expect(verifyCodingAgentSite(html.replace('<p>Provider note.</p>', '<p>Provider.</p>'), features, checklist))
      .toContain('provider note for pi differs from source')
  })

  it('rejects a changed cell note', () => {
    expect(verifyCodingAgentSite(html.replace('<strong>value</strong>', '<strong>other</strong>'), features, checklist))
      .toContain('cell note for pi/mcp-input-request differs from source')
  })

  it('rejects a missing hover label', () => {
    expect(verifyCodingAgentSite(html.replace('<span class="provider-hover-label">Pi</span>', ''), features, checklist))
      .toContain('provider logo 1 has no hover label')
  })

  it('rejects a feature cell without a scoped row header', () => {
    const invalid = html.replace(
      '<th scope="row"><a href="#feature-mcp-input-request">MCP input request</a></th>',
      '<td><a href="#feature-mcp-input-request">MCP input request</a></td>',
    )
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 has no row header for mcp-input-request')
  })

  it('rejects a matrix table without an accessible name', () => {
    const invalid = html.replace(' aria-label="Coding agent feature matrix, part 1 of 1"', '')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 has no accessible name')
  })

  it('rejects a note link without a target', () => {
    const invalid = html.replace('<div id="note-pi-mcp-input-request">', '<div id="elsewhere">')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('matrix note link has no target: note-pi-mcp-input-request')
  })
})

describe('verifyCodingAgentSite support states', () => {
  it('rejects a cell that shows the symbol of another state', () => {
    const invalid = html.replace('aria-label="The agent does not offer it">🚫</span>', 'aria-label="The agent does not offer it">🚧</span>')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 has wrong support for pi/mcp-input-request')
  })

  it('rejects a cell whose label differs from its state', () => {
    const invalid = html.replace('aria-label="The agent does not offer it"', 'aria-label="LeapMux does not support it yet"')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 has wrong support for pi/mcp-input-request')
  })

  it('rejects a cell whose symbol has no image role and label', () => {
    const invalid = html.replace('<span role="img" aria-label="The agent does not offer it">🚫</span>', '🚫')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 has wrong support for pi/mcp-input-request')
  })

  it('rejects a cell that shows two symbols', () => {
    const invalid = html.replace('aria-label="The agent does not offer it">🚫</span>', 'aria-label="The agent does not offer it">🚫✅</span>')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 has wrong support for pi/mcp-input-request')
  })

  it('rejects a page without the legend', () => {
    const invalid = html.replace(/<ul class="feature-matrix-legend"[^>]*>[\s\S]*?<\/ul>/, '')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('the page contains no support legend')
  })

  it('rejects a legend entry that differs from its state', () => {
    const invalid = html.replace('<li><span aria-hidden="true">🚫</span> The agent does not offer it</li>', '<li><span aria-hidden="true">🚫</span> Not offered</li>')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('legend entry 2 reads "🚫 Not offered", expected "🚫 The agent does not offer it"')
  })

  it('rejects a legend with a missing or an extra entry', () => {
    const missing = html.replace('<li><span aria-hidden="true">🚧</span> LeapMux does not support it yet</li>', '')
    expect(verifyCodingAgentSite(missing, features, checklist))
      .toContain('expected 3 legend entries, found 2')
    const extra = html.replace('</ul>', '<li>Extra</li></ul>')
    expect(verifyCodingAgentSite(extra, features, checklist))
      .toContain('expected 3 legend entries, found 4')
  })

  it('rejects a legend symbol that screen readers announce twice', () => {
    const invalid = html.replace('<li><span aria-hidden="true">✅</span> Supported</li>', '<li><span>✅</span> Supported</li>')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('legend entry 1 must hide its symbol from assistive technology')
  })

  it('rejects a legend that lost its list role, because list-style none drops the role in Safari', () => {
    const invalid = html.replace('<ul class="feature-matrix-legend" role="list">', '<ul class="feature-matrix-legend">')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('the support legend must have the list role')
  })

  it('rejects a note label whose symbol screen readers announce as an emoji name', () => {
    const invalid = html.replace('<strong><span aria-hidden="true">🚫</span> Pi', '<strong>🚫 Pi')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('note label of pi/mcp-input-request must hide the symbol of its state from assistive technology')
  })

  it('rejects a note label that shows the symbol of another state', () => {
    const invalid = html.replace('<strong><span aria-hidden="true">🚫</span> Pi', '<strong><span aria-hidden="true">🚧</span> Pi')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('note label of pi/mcp-input-request must hide the symbol of its state from assistive technology')
  })

  it('rejects a table name that calls a part of the roster a group, because a group is a set of features', () => {
    const invalid = html.replace('feature matrix, part 1 of 1', 'feature matrix, group 1 of 1')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 names itself a group, but a group is a set of features')
  })
})

describe('verifyCodingAgentSite user notes', () => {
  it('rejects a cell with a user note and no note link', () => {
    const invalid = html.replace('<a href="#note-pi-mcp-input-request">†</a>', '')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 omits the cell note for pi/mcp-input-request')
  })

  it('rejects a note link for a cell that has no user note', () => {
    const second = withSecondGroup()
    const invalid = second.html.replace('<span role="img" aria-label="Supported">✅</span>', '<span role="img" aria-label="Supported">✅</span><a href="#note-pi-agent-questions">†</a>')
    expect(verifyCodingAgentSite(invalid, second.features, second.checklist))
      .toContain('table 1 links a note for pi/agent-questions that has no user note')
  })

  it('rejects a provider with a user note and no note link', () => {
    const invalid = html.replace('<a href="#note-provider-pi">†</a>', '')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 omits the provider note for pi')
  })

  it('rejects the detail note of a cell on the page', () => {
    expect(verifyCodingAgentSite(`${html}<p>${CELL_DETAIL}</p>`, features, checklist))
      .toContain('detail note of pi/mcp-input-request appears on the website')
  })

  it('rejects the detail note of a provider on the page', () => {
    expect(verifyCodingAgentSite(`${html}<p>${PROVIDER_DETAIL}</p>`, features, checklist))
      .toContain('detail note of provider pi appears on the website')
  })

  it('rejects the detail note of a hidden feature on the page', () => {
    const extended = withHiddenFeature()
    expect(verifyCodingAgentSite(`${html}<p>A test-only detail note that must stay off the website.</p>`, extended.features, extended.checklist))
      .toContain('detail note of pi/basic-chat appears on the website')
  })

  it('finds a detail note that the page breaks over lines or wraps in markup', () => {
    const wrapped = `${html}<p>Maintainer evidence that the\n  <em>website</em> must never show.</p>`
    expect(verifyCodingAgentSite(wrapped, features, checklist))
      .toContain('detail note of pi/mcp-input-request appears on the website')
  })

  it('accepts a detail note that equals its user note, because the page shows only the user note', () => {
    const same = structuredClone(checklist)
    same.cells['mcp-input-request'].pi.detailNote = same.cells['mcp-input-request'].pi.userNote
    expect(verifyCodingAgentSite(html, features, same)).toEqual([])
  })

  it('ignores a detail note shorter than 15 characters, which can occur by chance', () => {
    const short = structuredClone(checklist)
    short.cells['mcp-input-request'].pi.detailNote = 'Collects'
    expect(verifyCodingAgentSite(html, features, short)).toEqual([])
  })
})

describe('verifyCodingAgentSite detail note leaks', () => {
  const FLAG_SENTENCE = 'Version 1.2 of the agent ignores the `--flag` option, as the [upstream issue](https://pi.dev/issues/9) shows.'
  const FLAG_SENTENCE_RENDERED = 'Version 1.2 of the agent ignores the <code>--flag</code> option, as the <a href="https://pi.dev/issues/9">upstream issue</a> shows.'
  const PROTOCOL_SENTENCE = 'The maintainers checked the native protocol on 2026-10-05 and found no such field.'
  const SHORT_SENTENCE = 'The browser spec confirms the refusal.'
  const detailed = (detailNote, userNote) => {
    const next = structuredClone(checklist)
    next.cells['mcp-input-request'].pi.detailNote = detailNote
    if (userNote !== undefined)
      next.cells['mcp-input-request'].pi.userNote = userNote
    return next
  }
  const leak = 'detail note of pi/mcp-input-request appears on the website'
  /** Put content in the notes section, which is one of the elements that the shortcode renders. */
  const inMatrix = content => html.replace(/<\/section>\s*$/, `${content}</section>`)

  it('finds a detail note that the page renders as Markdown', () => {
    const next = detailed(`${FLAG_SENTENCE} ${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}`)
    const rendered = inMatrix(`<p>${FLAG_SENTENCE_RENDERED} ${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}</p>`)
    expect(verifyCodingAgentSite(rendered, features, next)).toContain(leak)
  })

  it('finds a detail note that the page prints as Markdown source', () => {
    const next = detailed(`${FLAG_SENTENCE} ${PROTOCOL_SENTENCE}`)
    expect(verifyCodingAgentSite(`${html}<pre>${FLAG_SENTENCE} ${PROTOCOL_SENTENCE}</pre>`, features, next)).toContain(leak)
  })

  it('finds a copy that misses the last sentence', () => {
    const next = detailed(`${FLAG_SENTENCE} ${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}`)
    const partial = inMatrix(`<p>${FLAG_SENTENCE_RENDERED} ${PROTOCOL_SENTENCE}</p>`)
    expect(verifyCodingAgentSite(partial, features, next)).toContain(leak)
  })

  it('finds one sentence of at least 40 characters', () => {
    const next = detailed(`${FLAG_SENTENCE} ${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}`)
    expect(verifyCodingAgentSite(inMatrix(`<p>${PROTOCOL_SENTENCE}</p>`), features, next)).toContain(leak)
  })

  it('finds a paragraph of short sentences that the page copies', () => {
    const paragraph = 'Short one here. Short two here. Short three here.'
    const next = detailed(`${PROTOCOL_SENTENCE}\n\n${paragraph}`)
    expect(verifyCodingAgentSite(inMatrix(`<p>${paragraph}</p>`), features, next)).toContain(leak)
  })

  it('ignores a sentence under 40 characters, which can occur by chance', () => {
    const next = detailed(`${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}`)
    expect(verifyCodingAgentSite(inMatrix(`<p>${SHORT_SENTENCE}</p>`), features, next)).toEqual([])
  })

  it('accepts a detail sentence that the user note of the cell also holds, because the page shows that note', () => {
    const shared = 'The agent sends no compaction result, so LeapMux shows no notice.'
    const next = detailed(`${shared} ${PROTOCOL_SENTENCE}`, shared)
    const page = html.replace('Cell-specific <strong>value</strong>. See <a href="https://pi.dev/issues/1">the issue</a>.', shared)
    expect(verifyCodingAgentSite(page, features, next)).toEqual([])
  })

  it('accepts a detail sentence that the provider note holds', () => {
    const shared = 'The provider note states a long sentence that a cell detail note repeats.'
    const next = detailed(`${shared} ${PROTOCOL_SENTENCE}`)
    next.providerGroups[0][0].userNote = shared
    const page = html.replace('<p>Provider note.</p>', `<p>${shared}</p>`)
    expect(verifyCodingAgentSite(page, features, next)).toEqual([])
  })

  it('accepts a detail sentence that the hand-written docs prose around the matrix also holds', () => {
    const next = detailed(`${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}`)
    expect(verifyCodingAgentSite(`${html}<ul><li>${PROTOCOL_SENTENCE}</li></ul>`, features, next)).toEqual([])
  })

  it('accepts a detail sentence that a feature definition also holds', () => {
    const next = detailed(`${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}`)
    const described = structuredClone(features)
    described.features[0].description = PROTOCOL_SENTENCE
    const page = html.replace('<dd>Collects requested fields.</dd>', `<dd>${PROTOCOL_SENTENCE}</dd>`)
    expect(verifyCodingAgentSite(page, described, next)).toEqual([])
  })

  it('still finds a whole detail note in the docs prose around the matrix', () => {
    const next = detailed(`${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}`)
    expect(verifyCodingAgentSite(`${html}<p>${PROTOCOL_SENTENCE} ${SHORT_SENTENCE}</p>`, features, next)).toContain(leak)
  })

  it('reports each leaking note once', () => {
    const next = detailed(`${PROTOCOL_SENTENCE} ${FLAG_SENTENCE}`)
    const leaking = inMatrix(`<p>${PROTOCOL_SENTENCE}</p><p>${FLAG_SENTENCE_RENDERED}</p>`)
    expect(verifyCodingAgentSite(leaking, features, next).filter(error => error === leak)).toHaveLength(1)
  })
})

describe('verifyCodingAgentSite feature groups', () => {
  it('accepts a group header on each group, with logos on every group after the first', () => {
    const second = withSecondGroup()
    expect(verifyCodingAgentSite(second.html, second.features, second.checklist)).toEqual([])
  })

  it('rejects a table with a missing group body', () => {
    const second = withSecondGroup()
    expect(verifyCodingAgentSite(html.replace('</dl>', '<dt id="feature-agent-questions">Agent questions</dt><dd>Asks the user.</dd></dl>'), second.features, second.checklist))
      .toContain('table 1 has 1 feature groups, expected 2')
  })

  it('rejects a group header that is not a row group header', () => {
    const invalid = html.replace('<th scope="rowgroup" colspan="2">Tools</th>', '<td colspan="2">Tools</td>')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 group 1 has no row group header')
  })

  it('rejects a wrong group name', () => {
    const invalid = html.replace('>Tools</th>', '>Utilities</th>')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 group 1 is named "Utilities", expected "Tools"')
  })

  it('rejects a first group header that does not span the table', () => {
    const invalid = html.replace('colspan="2"', 'colspan="1"')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 group 1 header spans 1 columns, expected 2')
  })

  it('rejects logos on the first group header, because the table head shows them', () => {
    const invalid = html.replace('<th scope="rowgroup" colspan="2">Tools</th>', '<th scope="rowgroup">Tools</th><td aria-hidden="true"><img src="/icons/agents/pi.svg" alt=""></td>')
    expect(verifyCodingAgentSite(invalid, features, checklist))
      .toContain('table 1 group 1 header must not repeat the provider logos')
  })

  it('rejects a repeated header with too few logos', () => {
    const second = withSecondGroup()
    const invalid = second.html.replace(/<td class="feature-group-logo"[\s\S]*?<\/span><\/span><\/td>/, '')
    expect(verifyCodingAgentSite(invalid, second.features, second.checklist))
      .toContain('table 1 group 2 header has 0 logos, expected 1')
  })

  it('rejects a repeated header logo that is a link, because the table head owns the links', () => {
    const second = withSecondGroup()
    const invalid = second.html.replace('<span class="provider-link"><img src="/icons/agents/pi.svg" alt="">', '<a class="provider-link" href="https://pi.dev/"><img src="/icons/agents/pi.svg" alt="">')
      .replace('Pi</span></span></td></tr>', 'Pi</span></a></td></tr>')
    expect(verifyCodingAgentSite(invalid, second.features, second.checklist))
      .toContain('table 1 group 2 header logo 1 must not be a link')
  })

  it('rejects a repeated header logo with alternative text, which would announce the provider twice', () => {
    const second = withSecondGroup()
    const invalid = second.html.replace('<img src="/icons/agents/pi.svg" alt=""><span class="provider-hover-label">Pi</span></span></td></tr>', '<img src="/icons/agents/pi.svg" alt="Pi"><span class="provider-hover-label">Pi</span></span></td></tr>')
    expect(verifyCodingAgentSite(invalid, second.features, second.checklist))
      .toContain('table 1 group 2 header logo 1 must have an empty alt')
  })

  it('rejects a repeated header cell that screen readers can reach', () => {
    const second = withSecondGroup()
    const invalid = second.html.replace('<td class="feature-group-logo" aria-hidden="true">', '<td class="feature-group-logo">')
    expect(verifyCodingAgentSite(invalid, second.features, second.checklist))
      .toContain('table 1 group 2 header logo 1 must be hidden from assistive technology')
  })

  it('rejects a repeated header logo with the wrong icon or hover label', () => {
    const second = withSecondGroup()
    expect(verifyCodingAgentSite(second.html.replace('<img src="/icons/agents/pi.svg" alt=""><span class="provider-hover-label">Pi</span></span></td></tr>', '<img src="/icons/agents/other.svg" alt=""><span class="provider-hover-label">Pi</span></span></td></tr>'), second.features, second.checklist))
      .toContain('table 1 group 2 header logo 1 has the wrong icon')
    expect(verifyCodingAgentSite(second.html.replace('alt=""><span class="provider-hover-label">Pi</span></span></td></tr>', 'alt=""><span class="provider-hover-label">Other</span></span></td></tr>'), second.features, second.checklist))
      .toContain('table 1 group 2 header logo 1 has the wrong hover label')
  })

  it('rejects a feature row under the wrong group', () => {
    const second = withSecondGroup()
    const row = '<tr><th scope="row"><a href="#feature-agent-questions">Agent questions</a></th><td><span role="img" aria-label="Supported">✅</span></td></tr>'
    const invalid = second.html.replace(row, '').replace('</tbody>', `${row}</tbody>`)
    expect(verifyCodingAgentSite(invalid, second.features, second.checklist))
      .toContain('table 1 group 1 holds rows [mcp-input-request, agent-questions], expected [mcp-input-request]')
  })
})

describe('verifyCodingAgentProviderCount', () => {
  it('accepts a count without a feature table', () => {
    expect(verifyCodingAgentProviderCount('<span data-agent-provider-count>1</span>', checklist)).toEqual([])
  })

  it('counts providers from every source group', () => {
    const extended = {
      providerGroups: [
        [
          { id: 'a' },
        ],
        [
          { id: 'b' },
          { id: 'c' },
        ],
      ],
    }
    expect(verifyCodingAgentProviderCount('<span data-agent-provider-count>3</span>', extended)).toEqual([])
    expect(verifyCodingAgentProviderCount('<span data-agent-provider-count>1</span>', extended))
      .toContain('provider count 1 is "1", expected 3')
  })

  it('rejects a page without the generated count', () => {
    expect(verifyCodingAgentProviderCount('<p>Three providers.</p>', checklist))
      .toContain('the page contains no generated provider count')
  })
})

// The pages that the templates generate from the matrix: the landing page, the index of the
// agents, and the page of each agent. Three providers in two roster parts, and two published
// features whose order in the features list differs from the order of their groups.
const SITE_AMP_DETAIL = 'The stream protocol of Amp has no question tool, as its protocol reference states.'
const siteFeatures = {
  groups: [
    { id: 'conversation', label: 'Conversation' },
    { id: 'tools', label: 'Tools' },
  ],
  features: [
    {
      id: 'mcp-input-request',
      label: 'MCP input request',
      description: 'Collects requested fields.',
      showInMatrix: true,
      group: 'tools',
    },
    {
      id: 'agent-questions',
      label: 'Agent questions',
      description: 'Asks the user.',
      showInMatrix: true,
      group: 'conversation',
    },
    {
      id: 'basic-chat',
      label: 'Basic chat',
      description: 'Receives a prompt and returns an answer.',
      showInMatrix: false,
    },
  ],
}
const siteChecklist = {
  supportStates: SUPPORT_STATES,
  providerGroups: [
    [
      {
        id: 'pi',
        label: 'Pi',
        url: 'https://pi.dev/',
        icon: '/icons/agents/pi.svg',
        userNote: 'Provider note with a [link](https://pi.dev/packages).',
        detailNote: PROVIDER_DETAIL,
      },
      {
        id: 'amp',
        label: 'Amp',
        url: 'https://ampcode.com/',
        icon: '/icons/agents/amp.svg',
        userNote: '',
        detailNote: '',
      },
    ],
    [
      {
        id: 'kilo',
        label: 'Kilo',
        url: 'https://kilo.ai/',
        icon: '/icons/agents/kilo.svg',
        userNote: '',
        detailNote: '',
      },
    ],
  ],
  cells: {
    'mcp-input-request': {
      pi: { support: 'agent-limit', userNote: 'Cell-specific **value**. See [the issue](https://pi.dev/issues/1).', detailNote: CELL_DETAIL },
      amp: { support: 'supported', userNote: '', detailNote: '' },
      kilo: { support: 'leapmux-limit', userNote: 'Planned.', detailNote: 'The Kilo integration lacks the form renderer for this request.' },
    },
    'agent-questions': {
      pi: { support: 'supported', userNote: '', detailNote: '' },
      amp: { support: 'agent-limit', userNote: 'Amp asks no question.', detailNote: SITE_AMP_DETAIL },
      kilo: { support: 'supported', userNote: '', detailNote: '' },
    },
    'basic-chat': {
      pi: { support: 'supported', userNote: '', detailNote: '' },
      amp: { support: 'supported', userNote: '', detailNote: '' },
      kilo: { support: 'supported', userNote: '', detailNote: '' },
    },
  },
}
const LEGEND_ENTRIES = '<li><span aria-hidden="true">✅</span> Supported</li><li><span aria-hidden="true">🚫</span> The agent does not offer it</li><li><span aria-hidden="true">🚧</span> LeapMux does not support it yet</li>'
const AMP_ICONS = alt => `<img class="lm-theme-light" src="/icons/agents/amp.svg" alt="${alt}"><img class="lm-theme-dark" src="/icons/agents/dark/amp.svg" alt="${alt}">`

const homeHtml = `
<h1>Run a fleet of coding agents on machines you own.</h1>
<p>Claude Code, Codex, and <span data-agent-provider-more-count>1</span> more agents work side by side.</p>
<div class="lm-hero-agents">
  <ul class="lm-hero-agent-list" role="list">
    <li><a class="lm-hero-agent" href="/agents/pi/"><img src="/icons/agents/pi.svg" alt=""><span>Pi</span></a></li>
    <li><a class="lm-hero-agent" href="/agents/amp/">${AMP_ICONS('')}<span>Amp</span></a></li>
  </ul>
  <a class="lm-hero-agents-more" href="/agents/">+<span data-agent-provider-rest-count>1</span> more agents</a>
</div>
<h2><span data-agent-provider-count>3</span> agents, and every cell of the matrix is tested</h2>
<p>A matrix of <span data-agent-matrix-cell-count>6</span> cells.</p>
<figure class="lm-matrix-excerpt">
  <table><thead><tr><th scope="col">Feature</th>
    <th scope="col" data-provider="pi"><a class="provider-link" href="/agents/pi/"><img src="/icons/agents/pi.svg" alt="Pi"></a></th>
    <th scope="col" data-provider="amp"><a class="provider-link" href="/agents/amp/">${AMP_ICONS('Amp')}</a></th>
  </tr></thead>
  <tbody>
    <tr data-feature="mcp-input-request"><th scope="row">MCP input request</th><td><span role="img" aria-label="The agent does not offer it">🚫</span></td><td><span role="img" aria-label="Supported">✅</span></td></tr>
    <tr data-feature="agent-questions"><th scope="row">Agent questions</th><td><span role="img" aria-label="Supported">✅</span></td><td><span role="img" aria-label="The agent does not offer it">🚫</span></td></tr>
  </tbody></table>
  <ul class="lm-matrix-excerpt-legend" role="list">${LEGEND_ENTRIES}</ul>
</figure>
`

describe('verifyHomePage', () => {
  const verify = page => verifyHomePage(page, siteFeatures, siteChecklist)

  it('accepts the counts, the agent logos, and the matrix excerpt that the matrix gives', () => {
    expect(verify(homeHtml)).toEqual([])
  })

  it('rejects each count that differs from the matrix', () => {
    expect(verify(homeHtml.replace('data-agent-provider-count>3<', 'data-agent-provider-count>31<')))
      .toEqual(['provider count 1 is "31", expected 3'])
    expect(verify(homeHtml.replace('data-agent-provider-more-count>1<', 'data-agent-provider-more-count>3<')))
      .toEqual(['count of the other providers 1 is "3", expected 1'])
    expect(verify(homeHtml.replace('data-agent-matrix-cell-count>6<', 'data-agent-matrix-cell-count>9<')))
      .toEqual(['matrix cell count 1 is "9", expected 6'])
    // The hidden feature does not count: three providers and two published features give six cells.
    expect(verify(homeHtml.replace('data-agent-matrix-cell-count>6<', 'data-agent-matrix-cell-count>9<'))).not.toEqual([])
  })

  it('rejects a page without the provider count', () => {
    expect(verify(homeHtml.replace('<span data-agent-provider-count>3</span>', '3')))
      .toEqual(['the page contains no generated provider count'])
  })

  it('writes a large cell count with a thousands separator', () => {
    const providers = Array.from({ length: 40 }, (_, index) => ({
      id: `agent-${index}`,
      label: `Agent ${index}`,
      url: 'https://example.com/',
      icon: `/icons/agents/agent-${index}.svg`,
      userNote: '',
      detailNote: '',
    }))
    const large = {
      supportStates: SUPPORT_STATES,
      providerGroups: [providers],
      cells: Object.fromEntries(siteFeatures.features.map(feature => [
        feature.id,
        Object.fromEntries(providers.map(provider => [
          provider.id,
          { support: 'supported', userNote: '', detailNote: '' },
        ])),
      ])),
    }
    const manyFeatures = structuredClone(siteFeatures)
    for (let index = 0; index < 28; index++) {
      manyFeatures.features.push({
        id: `feature-${index}`,
        label: `Feature ${index}`,
        description: `Does thing ${index}.`,
        showInMatrix: true,
        group: 'tools',
      })
      large.cells[`feature-${index}`] = large.cells['agent-questions']
    }
    // 40 providers and 30 published features give 1,200 cells.
    const cellError = count => verifyHomePage(`<span data-agent-matrix-cell-count>${count}</span>`, manyFeatures, large).filter(error => error.startsWith('matrix cell count'))
    expect(cellError('1,200')).toEqual([])
    expect(cellError('1200')).toEqual(['matrix cell count 1 is "1200", expected 1,200'])
  })

  it('rejects an agent logo that leads to the site of another product', () => {
    expect(verify(homeHtml.replace('<a class="lm-hero-agent" href="/agents/pi/">', '<a class="lm-hero-agent" href="https://pi.dev/">')))
      .toEqual(['hero agent 1 must link to /agents/pi/'])
  })

  it('rejects agent logos that are not the first providers of the matrix, in its order', () => {
    const swapped = homeHtml
      .replace('<li><a class="lm-hero-agent" href="/agents/pi/"><img src="/icons/agents/pi.svg" alt=""><span>Pi</span></a></li>', '<li><a class="lm-hero-agent" href="/agents/kilo/"><img src="/icons/agents/kilo.svg" alt=""><span>Kilo</span></a></li>')
    expect(verify(swapped)).toEqual([
      'hero agent 1 must link to /agents/kilo/'.replace('kilo', 'pi'),
      'hero agent 1 differs from pi',
    ])
    expect(verify(homeHtml.replace('<span>Pi</span>', '<span>Pie</span>'))).toEqual(['hero agent 1 differs from pi'])
    expect(verify(homeHtml.replace('/icons/agents/dark/amp.svg" alt=""', '/icons/agents/dark/pi.svg" alt=""'))).toEqual(['hero agent 2 has a mismatched dark icon'])
  })

  it('rejects a hero without a logo, and a hero with more logos than providers', () => {
    expect(verify(homeHtml.replace(/<ul class="lm-hero-agent-list"[\s\S]*?<\/ul>/, ''))).toContain('the hero shows no agent logo')
    const extra = '<li><a class="lm-hero-agent" href="/agents/x/"><img src="/icons/agents/x.svg" alt=""><span>X</span></a></li>'
    const tooMany = homeHtml
      .replace('</ul>\n  <a class="lm-hero-agents-more"', `<li><a class="lm-hero-agent" href="/agents/kilo/"><img src="/icons/agents/kilo.svg" alt=""><span>Kilo</span></a></li>${extra}</ul>\n  <a class="lm-hero-agents-more"`)
    expect(verify(tooMany)).toContain('the hero shows 4 agent logos, but the matrix has 3 providers')
  })

  it('checks the count of the agents that the logos leave out', () => {
    const more = '<a class="lm-hero-agents-more" href="/agents/">+<span data-agent-provider-rest-count>1</span> more agents</a>'
    expect(verify(homeHtml.replace('data-agent-provider-rest-count>1<', 'data-agent-provider-rest-count>23<')))
      .toEqual(['the hero must state once that 1 more agents exist'])
    expect(verify(homeHtml.replace(more, ''))).toEqual(['the hero must state once that 1 more agents exist'])
    expect(verify(homeHtml.replace(more, `${more}${more}`))).toEqual(['the hero must state once that 1 more agents exist'])
    expect(verify(homeHtml.replace('<a class="lm-hero-agents-more" href="/agents/">', '<a class="lm-hero-agents-more" href="/docs/">')))
      .toEqual(['the count of the other agents must link to /agents/'])
  })

  it('accepts no count of other agents when the logos show every agent, and rejects a count of zero', () => {
    const kilo = '<li><a class="lm-hero-agent" href="/agents/kilo/"><img src="/icons/agents/kilo.svg" alt=""><span>Kilo</span></a></li>'
    const more = '<a class="lm-hero-agents-more" href="/agents/">+<span data-agent-provider-rest-count>1</span> more agents</a>'
    const all = homeHtml.replace('</ul>\n  <a class="lm-hero-agents-more"', `${kilo}</ul>\n  <a class="lm-hero-agents-more"`)
    expect(verify(all.replace(more, ''))).toEqual([])
    expect(verify(all.replace('data-agent-provider-rest-count>1<', 'data-agent-provider-rest-count>0<')))
      .toEqual(['the hero must not count more agents, because its logos show every agent'])
  })

  it('rejects a page without the matrix excerpt', () => {
    expect(verify(homeHtml.replace(/<figure class="lm-matrix-excerpt">[\s\S]*<\/figure>/, ''))).toEqual(['the page contains no matrix excerpt'])
  })

  it('rejects excerpt columns that are not the first providers of the matrix', () => {
    expect(verify(homeHtml.replace('data-provider="pi"', 'data-provider="kilo"'))).toContain('matrix excerpt column 1 must be the provider pi')
    expect(verify(homeHtml.replace('<th scope="col" data-provider="pi"><a class="provider-link" href="/agents/pi/">', '<th scope="col" data-provider="pi"><a class="provider-link" href="https://pi.dev/">')))
      .toEqual(['matrix excerpt column 1 must link to /agents/pi/'])
    expect(verify(homeHtml.replace('<img src="/icons/agents/pi.svg" alt="Pi">', '<img src="/icons/agents/pi.svg" alt="">')))
      .toEqual(['matrix excerpt column 1 has the wrong logo'])
    expect(verify(homeHtml.replace(/<th scope="col" data-provider[\s\S]*?<\/tr><\/thead>/, '</tr></thead>'))).toContain('the matrix excerpt has no provider column')
  })

  it('rejects an excerpt row that the matrix does not publish, and an excerpt without a row', () => {
    expect(verify(homeHtml.replace('data-feature="agent-questions"', 'data-feature="basic-chat"')))
      .toEqual(['the matrix excerpt shows basic-chat, which the matrix does not publish'])
    expect(verify(homeHtml.replace('data-feature="agent-questions"', 'data-feature="no-such-feature"')))
      .toEqual(['the matrix excerpt shows no-such-feature, which the matrix does not publish'])
    expect(verify(homeHtml.replace(/<tbody>[\s\S]*<\/tbody>/, '<tbody></tbody>'))).toEqual(['the matrix excerpt has no feature row'])
  })

  it('rejects an excerpt cell that differs from its source cell', () => {
    const wrongState = homeHtml.replace('<tr data-feature="agent-questions"><th scope="row">Agent questions</th><td><span role="img" aria-label="Supported">✅</span></td>', '<tr data-feature="agent-questions"><th scope="row">Agent questions</th><td><span role="img" aria-label="The agent does not offer it">🚫</span></td>')
    expect(verify(wrongState)).toEqual(['the matrix excerpt has wrong support for pi/agent-questions'])
    const wrongLabel = homeHtml.replace('<th scope="row">Agent questions</th>', '<th scope="row">Questions</th>')
    expect(verify(wrongLabel)).toEqual(['matrix excerpt row agent-questions has a wrong row header'])
    const missingCell = homeHtml.replace('<td><span role="img" aria-label="Supported">✅</span></td><td><span role="img" aria-label="The agent does not offer it">🚫</span></td></tr>', '<td><span role="img" aria-label="Supported">✅</span></td></tr>')
    expect(verify(missingCell)).toEqual([
      'matrix excerpt row agent-questions has 1 cells, expected 2',
      'the matrix excerpt has wrong support for amp/agent-questions',
    ])
  })

  it('checks the legend of the excerpt', () => {
    expect(verify(homeHtml.replace('<li><span aria-hidden="true">🚧</span> LeapMux does not support it yet</li></ul>\n</figure>', '</ul>\n</figure>')))
      .toEqual(['matrix excerpt: expected 3 legend entries, found 2'])
    expect(verify(homeHtml.replace('<ul class="lm-matrix-excerpt-legend" role="list">', '<ul class="lm-matrix-excerpt-legend">')))
      .toEqual(['matrix excerpt: the support legend must have the list role'])
  })

  it('finds a detail note in the excerpt', () => {
    expect(verify(homeHtml.replace('</figure>', `<p>${CELL_DETAIL}</p></figure>`)))
      .toEqual(['detail note of pi/mcp-input-request appears on the website'])
  })
})

const agentIndexHtml = `
<p>LeapMux runs <span data-agent-provider-count>3</span> coding agents.</p>
<ul class="lm-agent-cards" role="list">
  <li><a class="lm-agent-card" href="/agents/pi/" data-agent="pi"><span class="lm-agent-card-icon"><img src="/icons/agents/pi.svg" alt=""></span><span class="lm-agent-card-name">Pi</span><span class="lm-agent-card-count">1 of 2 features</span></a></li>
  <li><a class="lm-agent-card" href="/agents/amp/" data-agent="amp"><span class="lm-agent-card-icon">${AMP_ICONS('')}</span><span class="lm-agent-card-name">Amp</span><span class="lm-agent-card-count">1 of 2 features</span></a></li>
  <li><a class="lm-agent-card" href="/agents/kilo/" data-agent="kilo"><span class="lm-agent-card-icon"><img src="/icons/agents/kilo.svg" alt=""></span><span class="lm-agent-card-name">Kilo</span><span class="lm-agent-card-count">1 of 2 features</span></a></li>
</ul>
`

describe('verifyAgentIndex', () => {
  const verify = page => verifyAgentIndex(page, siteFeatures, siteChecklist)

  it('accepts one card for each provider, with the number of features that work', () => {
    expect(verify(agentIndexHtml)).toEqual([])
  })

  it('counts only the published features that the agent supports', () => {
    // Pi supports the hidden feature also, and it still counts one of two.
    expect(verify(agentIndexHtml.replace('data-agent="pi"><span class="lm-agent-card-icon"><img src="/icons/agents/pi.svg" alt=""></span><span class="lm-agent-card-name">Pi</span><span class="lm-agent-card-count">1 of 2 features', 'data-agent="pi"><span class="lm-agent-card-icon"><img src="/icons/agents/pi.svg" alt=""></span><span class="lm-agent-card-name">Pi</span><span class="lm-agent-card-count">2 of 3 features')))
      .toEqual(['agent card 1 must read "1 of 2 features"'])
    const none = structuredClone(siteChecklist)
    none.cells['mcp-input-request'].amp.support = 'leapmux-limit'
    expect(verifyAgentIndex(agentIndexHtml, siteFeatures, none)).toEqual(['agent card 2 must read "0 of 2 features"'])
  })

  it('rejects a missing card, a card out of order, and a card that leads elsewhere', () => {
    expect(verify(agentIndexHtml.replace(/<li><a class="lm-agent-card" href="\/agents\/kilo\/"[\s\S]*?<\/li>/, '')))
      .toEqual(['expected 3 agent cards, found 2'])
    expect(verify(agentIndexHtml.replace('href="/agents/pi/" data-agent="pi"', 'href="https://pi.dev/" data-agent="pi"')))
      .toEqual(['agent card 1 must be pi and link to /agents/pi/'])
    expect(verify(agentIndexHtml.replace('<span class="lm-agent-card-name">Pi</span>', '<span class="lm-agent-card-name">Kilo</span>')))
      .toEqual(['agent card 1 differs from pi'])
    expect(verify(agentIndexHtml.replace('<img src="/icons/agents/kilo.svg" alt="">', '<img src="/icons/agents/pi.svg" alt="">')))
      .toEqual(['agent card 3 differs from kilo'])
  })

  it('rejects a page without cards, and a page with a wrong provider count', () => {
    expect(verify('<p><span data-agent-provider-count>3</span></p>')).toEqual(['expected 3 agent cards, found 0'])
    expect(verify(agentIndexHtml.replace('data-agent-provider-count>3<', 'data-agent-provider-count>2<')))
      .toEqual(['provider count 1 is "2", expected 3'])
  })
})

/** The page of one agent, as layouts/agents/page.html and _partials/agent-page-body.html render it. */
const featureLink = (id, label) => `<a href="/docs/reference/supported-agents/#feature-${id}">${label}</a>`
const piPageHtml = `
<main id="content" class="lm-agent-page">
  <header class="lm-agent-header"><h1>Pi in LeapMux</h1></header>
  <div class="content">
    <p>LeapMux runs the Pi command-line program on a machine that you own.</p>
    <ul><li><strong>Tested features that work:</strong> 1 of 2</li></ul>
    <h3>Conversation</h3>
    <table><thead><tr><th>Feature</th><th>Support</th><th>Note</th></tr></thead>
      <tbody><tr><td>${featureLink('agent-questions', 'Agent questions')}</td><td>✅ Supported</td><td></td></tr></tbody></table>
    <h3>Tools</h3>
    <table><thead><tr><th>Feature</th><th>Support</th><th>Note</th></tr></thead>
      <tbody><tr><td>${featureLink('mcp-input-request', 'MCP input request')}</td><td>🚫 The agent does not offer it</td><td>Cell-specific <strong>value</strong>. See <a href="https://pi.dev/issues/1">the issue</a>.</td></tr></tbody></table>
    <h2>Notes about Pi<span id="notes-about-pi"></span><a href="#notes-about-pi" class="subheading-anchor" aria-label="Permalink for this section"></a></h2>
    <p>Provider note with a <a href="https://pi.dev/packages">link</a>.</p>
    <h2>Next steps</h2>
  </div>
</main>
`
const ampPageHtml = `
<main id="content" class="lm-agent-page">
  <header class="lm-agent-header"><h1>Amp in LeapMux</h1></header>
  <div class="content">
    <ul><li><strong>Tested features that work:</strong> 1 of 2</li></ul>
    <table><tbody><tr><td>${featureLink('agent-questions', 'Agent questions')}</td><td>🚫 The agent does not offer it</td><td>Amp asks no question.</td></tr></tbody></table>
    <table><tbody><tr><td>${featureLink('mcp-input-request', 'MCP input request')}</td><td>✅ Supported</td><td></td></tr></tbody></table>
    <h2>Next steps</h2>
  </div>
</main>
`

describe('verifyAgentPage', () => {
  const [pi, amp] = siteChecklist.providerGroups[0]
  const verifyPi = page => verifyAgentPage(page, pi, siteFeatures, siteChecklist)
  const verifyAmp = page => verifyAgentPage(page, amp, siteFeatures, siteChecklist)

  it('accepts the rows, the notes, and the count of an agent, with and without a provider note', () => {
    expect(verifyPi(piPageHtml)).toEqual([])
    expect(verifyAmp(ampPageHtml)).toEqual([])
  })

  it('rejects a page of another layout', () => {
    expect(verifyPi('<main><h1>Pi in LeapMux</h1></main>')).toEqual(['the page has no agent content'])
  })

  it('rejects a wrong title and a wrong count of features that work', () => {
    expect(verifyPi(piPageHtml.replace('<h1>Pi in LeapMux</h1>', '<h1>Pi</h1>'))).toEqual(['the title must read "Pi in LeapMux"'])
    expect(verifyPi(piPageHtml.replace('1 of 2</li>', '2 of 2</li>'))).toEqual(['the page must state "Tested features that work: 1 of 2"'])
    // The hidden feature is no row, and it does not count.
    expect(verifyPi(piPageHtml.replace('1 of 2</li>', '2 of 3</li>'))).toEqual(['the page must state "Tested features that work: 1 of 2"'])
  })

  it('rejects rows that do not follow the order of the feature groups', () => {
    // The features list states the tools feature first, and the groups state the conversation group first.
    const listOrder = ampPageHtml
      .replace(`<tr><td>${featureLink('agent-questions', 'Agent questions')}</td><td>🚫 The agent does not offer it</td><td>Amp asks no question.</td></tr>`, '@@first@@')
      .replace(`<tr><td>${featureLink('mcp-input-request', 'MCP input request')}</td><td>✅ Supported</td><td></td></tr>`, `<tr><td>${featureLink('agent-questions', 'Agent questions')}</td><td>🚫 The agent does not offer it</td><td>Amp asks no question.</td></tr>`)
      .replace('@@first@@', `<tr><td>${featureLink('mcp-input-request', 'MCP input request')}</td><td>✅ Supported</td><td></td></tr>`)
    expect(verifyAmp(listOrder)).toEqual([
      'feature row 1 must be agent-questions',
      'wrong support for agent-questions',
      'the note of agent-questions differs from source',
      'feature row 2 must be mcp-input-request',
      'wrong support for mcp-input-request',
      'the note of mcp-input-request differs from source',
    ])
  })

  it('rejects a missing row and a row that links no definition', () => {
    expect(verifyAmp(ampPageHtml.replace(/<table><tbody><tr><td><a href="\/docs\/reference\/supported-agents\/#feature-mcp-input-request">[\s\S]*?<\/table>/, '')))
      .toEqual(['expected 2 feature rows, found 1'])
    expect(verifyAmp(ampPageHtml.replace(featureLink('mcp-input-request', 'MCP input request'), 'MCP input request')))
      .toEqual(['feature row 2 must be mcp-input-request'])
  })

  it('rejects a support state that differs from the source cell', () => {
    expect(verifyAmp(ampPageHtml.replace('<td>✅ Supported</td>', '<td>🚧 LeapMux does not support it yet</td>'))).toEqual(['wrong support for mcp-input-request'])
    expect(verifyAmp(ampPageHtml.replace('<td>✅ Supported</td>', '<td>✅</td>'))).toEqual(['wrong support for mcp-input-request'])
  })

  it('rejects a note that differs from the user note, a changed link, and a note on a cell that has none', () => {
    expect(verifyAmp(ampPageHtml.replace('Amp asks no question.', 'Amp asks questions.'))).toEqual(['the note of agent-questions differs from source'])
    expect(verifyAmp(ampPageHtml.replace('<td>Amp asks no question.</td>', '<td></td>'))).toEqual(['the note of agent-questions differs from source'])
    expect(verifyAmp(ampPageHtml.replace('<td>✅ Supported</td><td></td>', '<td>✅ Supported</td><td>Works well.</td>'))).toEqual(['the note of mcp-input-request differs from source'])
    expect(verifyPi(piPageHtml.replace('https://pi.dev/issues/1', 'https://pi.dev/issues/2'))).toEqual(['the note of mcp-input-request differs from source'])
  })

  it('rejects a missing or changed provider note, and a provider note that the provider does not have', () => {
    expect(verifyPi(piPageHtml.replace('<p>Provider note with a <a href="https://pi.dev/packages">link</a>.</p>', '<p>Another note.</p>')))
      .toEqual(['the provider note differs from source'])
    expect(verifyPi(piPageHtml.replace(/<h2>Notes about Pi[\s\S]*?<\/p>/, ''))).toEqual(['the provider note differs from source'])
    expect(verifyAmp(ampPageHtml.replace('<h2>Next steps</h2>', '<h2>Notes about Amp</h2><p>A note.</p><h2>Next steps</h2>')))
      .toEqual(['the page shows a provider note, but the provider has no user note'])
  })

  it('finds a detail note on the page, also the note of another agent', () => {
    expect(verifyPi(piPageHtml.replace('<h2>Next steps</h2>', `<p>${CELL_DETAIL}</p><h2>Next steps</h2>`)))
      .toEqual(['detail note of pi/mcp-input-request appears on the website'])
    expect(verifyPi(piPageHtml.replace('<h2>Next steps</h2>', `<p>${SITE_AMP_DETAIL}</p><h2>Next steps</h2>`)))
      .toEqual(['detail note of amp/agent-questions appears on the website'])
    expect(verifyPi(piPageHtml.replace('<h2>Next steps</h2>', `<p>${PROVIDER_DETAIL}</p><h2>Next steps</h2>`)))
      .toEqual(['detail note of provider pi appears on the website'])
  })
})

describe('verifyAgentPages', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const kiloPageHtml = ampPageHtml
    .replace('Amp in LeapMux', 'Kilo in LeapMux')
    .replace('<td>🚫 The agent does not offer it</td><td>Amp asks no question.</td>', '<td>✅ Supported</td><td></td>')
    .replace(`${featureLink('mcp-input-request', 'MCP input request')}</td><td>✅ Supported</td><td></td>`, `${featureLink('mcp-input-request', 'MCP input request')}</td><td>🚧 LeapMux does not support it yet</td><td>Planned.</td>`)

  function builtAgentPages() {
    const publicDir = scratch.create('agent-pages')
    writeFiles(publicDir, {
      'agents/index.html': agentIndexHtml,
      'agents/pi/index.html': piPageHtml,
      'agents/pi/index.md': '# Pi in LeapMux\n',
      'agents/amp/index.html': ampPageHtml,
      'agents/amp/index.md': '# Amp in LeapMux\n',
      'agents/kilo/index.html': kiloPageHtml,
      'agents/kilo/index.md': '# Kilo in LeapMux\n',
    })
    return publicDir
  }

  it('accepts the index, and the page and the Markdown export of each provider', () => {
    expect(verifyAgentPages(builtAgentPages(), siteFeatures, siteChecklist)).toEqual([])
  })

  it('rejects a build without the index', () => {
    expect(verifyAgentPages(scratch.create('agent-pages'), siteFeatures, siteChecklist)).toEqual(['agents/index.html: missing built HTML page'])
  })

  it('reports a missing page, a missing Markdown export, and an error of one page with its path', () => {
    const publicDir = builtAgentPages()
    rmSync(join(publicDir, 'agents/kilo/index.html'))
    rmSync(join(publicDir, 'agents/amp/index.md'))
    writeFileSync(join(publicDir, 'agents/pi/index.html'), piPageHtml.replace('1 of 2</li>', '2 of 2</li>'))
    writeFileSync(join(publicDir, 'agents/index.html'), agentIndexHtml.replace('data-agent-provider-count>3<', 'data-agent-provider-count>4<'))
    expect(verifyAgentPages(publicDir, siteFeatures, siteChecklist)).toEqual([
      'agents/index.html: provider count 1 is "4", expected 3',
      'agents/pi/index.html: the page must state "Tested features that work: 1 of 2"',
      'agents/amp/index.md: missing generated Markdown companion',
      'agents/kilo/index.html: missing built HTML page',
    ])
  })
})

describe('verifyReleaseLinks', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const PRERELEASE = githubRelease({ tag: 'prerelease-20261129-005600', version: '0.0.1-dev' })
  const STABLE = githubRelease({ tag: 'v1.2.3', version: '1.2.3' })
  const prereleaseOnly = buildManifest([PRERELEASE])
  const noRelease = '# LeapMux release index.\n# channel: stable\n# status: none\n'

  /** The release index of one channel, as layouts/_partials/release-index.txt renders it. */
  function releaseIndex(release) {
    return [
      '# LeapMux release index.',
      `# channel: ${release.channel}`,
      '# status: released',
      ...Object.entries(release.assets).map(([role, asset]) => `${role} ${asset.sha256} ${asset.size} ${asset.url}`),
      '',
    ].join('\n')
  }

  /** The pages that offer a download, for the default channel of a manifest. */
  function builtSite(manifest) {
    const publicDir = scratch.create('release-links')
    const release = manifest.channels[manifest.default_channel]
    const installer = release.assets['desktop-macos-arm64-dmg']
    const { tap, desktop_cask: desktopCask, cli_cask: cliCask } = release.homebrew
    writeFiles(publicDir, {
      'index.html': `<a class="lm-download-option" data-platform="default" href="/download/">Download LeapMux</a><a class="lm-download-option" data-platform="macos" href="${installer.url}" data-lm-download-file="${installer.name}">Download for Mac</a>`,
      'download/index.html': [
        ...Object.entries(release.assets).map(([role, asset]) => `<a class="lm-file-link" href="${asset.url}" data-asset-role="${role}">${asset.name}</a>`),
        `<pre><code>brew install --cask ${tap}/${desktopCask}</code></pre>`,
        `<pre><code>brew install ${tap}/${cliCask}</code></pre>`,
      ].join('\n'),
      'docs/index.html': '<p>No download here.</p>',
      'releases/stable.txt': manifest.channels.stable
        ? releaseIndex(manifest.channels.stable)
        : noRelease,
      'releases/prerelease.txt': manifest.channels.prerelease
        ? releaseIndex(manifest.channels.prerelease)
        : noRelease.replace('stable', 'prerelease'),
    })
    return publicDir
  }

  it('accepts the links, the commands, and the indexes of a build with one pre-release', () => {
    expect(verifyReleaseLinks(builtSite(prereleaseOnly), prereleaseOnly)).toEqual([])
  })

  it('accepts a build with both channels, where the pages offer the stable release', () => {
    const both = buildManifest([PRERELEASE, STABLE])
    expect(both.default_channel).toBe('stable')
    expect(verifyReleaseLinks(builtSite(both), both)).toEqual([])
  })

  it('rejects a page that still offers the files of an older release', () => {
    // CI keeps only the newest three pre-releases, so a link to an older one stops working.
    const older = buildManifest([
      githubRelease({ tag: 'prerelease-20261101-000000', version: '0.0.1-dev' }),
    ])
    const errors = verifyReleaseLinks(builtSite(older), prereleaseOnly)
    expect(errors).toContain('index.html: the link of LeapMuxDesktop_0.0.1-dev_arm64.dmg differs from the release manifest')
    expect(errors).toContain('download/index.html: the link of cli-linux-amd64-tar differs from the release manifest')
    expect(errors).toContain('releases/prerelease.txt: differs from the release manifest')
  })

  it('rejects a link to a file that the manifest does not hold', () => {
    const publicDir = builtSite(prereleaseOnly)
    writeFileSync(join(publicDir, 'index.html'), '<a href="https://example.com/x.dmg" data-lm-download-file="LeapMuxDesktop_9.9.9_arm64.dmg">Download</a><a href="https://example.com/y" data-asset-role="desktop-macos-x64-dmg">Intel</a>')
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([
      'index.html: offers LeapMuxDesktop_9.9.9_arm64.dmg, which the release manifest does not hold',
      'index.html: offers desktop-macos-x64-dmg, which the release manifest does not hold',
    ])
  })

  it('rejects a download page that lacks a file or a Homebrew command', () => {
    const publicDir = builtSite(prereleaseOnly)
    const page = readFileSync(join(publicDir, 'download/index.html'), 'utf8')
    writeFileSync(join(publicDir, 'download/index.html'), page
      .split('\n')
      .filter(line => !line.includes('data-asset-role="cli-windows-amd64-zip"') && !line.includes('--cask'))
      .join('\n'))
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([
      'download/index.html: offers no link for cli-windows-amd64-zip',
      'download/index.html: lacks the command "brew install --cask leapmux/tap/leapmux-desktop@prerelease"',
    ])
    rmSync(join(publicDir, 'download/index.html'))
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual(['download/index.html: missing built HTML page'])
  })

  it('rejects a release index that is absent, incomplete, or filled for a channel without a release', () => {
    const publicDir = builtSite(prereleaseOnly)
    const index = readFileSync(join(publicDir, 'releases/prerelease.txt'), 'utf8')
    writeFileSync(join(publicDir, 'releases/prerelease.txt'), index.split('\n').filter(line => !line.startsWith('cli-macos-arm64-tar ')).join('\n'))
    writeFileSync(join(publicDir, 'releases/stable.txt'), index)
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([
      'releases/stable.txt: must state "status: none" and hold no file, because the manifest has no stable release',
      'releases/prerelease.txt: differs from the release manifest',
    ])
    rmSync(join(publicDir, 'releases/prerelease.txt'))
    writeFileSync(join(publicDir, 'releases/stable.txt'), '# channel: stable\n')
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([
      'releases/stable.txt: must state "status: none" and hold no file, because the manifest has no stable release',
      'releases/prerelease.txt: missing release index',
    ])
  })

  it('accepts the lines of an index in any order', () => {
    const publicDir = builtSite(prereleaseOnly)
    const lines = readFileSync(join(publicDir, 'releases/prerelease.txt'), 'utf8').split('\n')
    writeFileSync(join(publicDir, 'releases/prerelease.txt'), lines.toReversed().join('\n'))
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([])
  })

  it.each([
    ['no manifest', null],
    [
      'a manifest that states no release',
      unavailableManifest('offline'),
    ],
  ])('requires a build with %s to offer no direct link and no file in an index', (_name, manifest) => {
    const publicDir = scratch.create('release-links')
    writeFiles(publicDir, {
      'index.html': '<a class="lm-download-option" data-platform="default" href="/download/">Download LeapMux</a>',
      'download/index.html': '<a class="lm-file-link" href="https://github.com/leapmux/leapmux/releases">Apple Silicon (.dmg)</a>',
      'releases/stable.txt': noRelease,
      'releases/prerelease.txt': noRelease.replace('stable', 'prerelease'),
    })
    expect(verifyReleaseLinks(publicDir, manifest)).toEqual([])
    // The pages of a build that had release data must not survive into a build that has none.
    const stale = builtSite(prereleaseOnly)
    const errors = verifyReleaseLinks(stale, manifest)
    expect(errors).toContain('index.html: offers LeapMuxDesktop_0.0.1-dev_arm64.dmg, which the release manifest does not hold')
    expect(errors).toContain('download/index.html: offers cli-linux-amd64-tar, which the release manifest does not hold')
    expect(errors).toContain('releases/prerelease.txt: must state "status: none" and hold no file, because the manifest has no prerelease release')
  })
})

describe('verifySecurityTxt', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const NOW = new Date('2026-11-29T05:00:00Z')

  function withSecurityTxt(lines) {
    const publicDir = scratch.create('security-txt')
    writeFiles(publicDir, { '.well-known/security.txt': `${lines.join('\n')}\n` })
    return publicDir
  }
  const fields = (overrides = {}) => Object.entries({
    Contact: 'https://github.com/leapmux/leapmux/security/advisories/new',
    Expires: '2027-05-29T05:00:00Z',
    Canonical: 'https://leapmux.dev/.well-known/security.txt',
    ...overrides,
  }).filter(([, value]) => value !== undefined).map(([name, value]) => `${name}: ${value}`)

  it('accepts a contact, the canonical URL, and an expiry date within one year', () => {
    expect(verifySecurityTxt(withSecurityTxt(fields()), NOW)).toEqual([])
    expect(verifySecurityTxt(withSecurityTxt(fields({ Contact: 'mailto:security@example.com' })), NOW)).toEqual([])
    expect(verifySecurityTxt(withSecurityTxt([
      '# A comment.',
      ...fields(),
      'Preferred-Languages: en',
    ]), NOW)).toEqual([])
  })

  it('rejects a build without the file', () => {
    expect(verifySecurityTxt(scratch.create('security-txt'), NOW)).toEqual(['.well-known/security.txt: missing security contact file'])
  })

  it('rejects a missing or an insecure contact, and a wrong canonical URL', () => {
    expect(verifySecurityTxt(withSecurityTxt(fields({ Contact: undefined })), NOW))
      .toEqual(['.well-known/security.txt: Contact must be an https:// or a mailto: address'])
    expect(verifySecurityTxt(withSecurityTxt(fields({ Contact: 'http://example.com/report' })), NOW))
      .toEqual(['.well-known/security.txt: Contact must be an https:// or a mailto: address'])
    expect(verifySecurityTxt(withSecurityTxt(fields({ Canonical: 'https://leapmux.dev/security.txt' })), NOW))
      .toEqual(['.well-known/security.txt: Canonical must be the URL of this file'])
  })

  it('rejects an expiry date that is absent, malformed, past, or more than one year ahead', () => {
    const expires = value => verifySecurityTxt(withSecurityTxt(fields({ Expires: value })), NOW)
    expect(expires(undefined)).toEqual(['.well-known/security.txt: Expires must be a date'])
    expect(expires('next year')).toEqual(['.well-known/security.txt: Expires must be a date'])
    expect(expires('2026-11-28T05:00:00Z')).toEqual(['.well-known/security.txt: Expires lies in the past'])
    // The moment of the check itself is not ahead of it.
    expect(expires('2026-11-29T05:00:00Z')).toEqual(['.well-known/security.txt: Expires lies in the past'])
    expect(expires('2026-11-29T05:00:01Z')).toEqual([])
    expect(expires('2027-11-30T05:00:00Z')).toEqual([])
    expect(expires('2027-11-30T05:00:01Z')).toEqual(['.well-known/security.txt: Expires lies more than one year ahead'])
  })

  it('reads the first value of a field that occurs twice', () => {
    expect(verifySecurityTxt(withSecurityTxt([
      ...fields(),
      'Expires: 2020-01-01T00:00:00Z',
    ]), NOW)).toEqual([])
  })
})

describe('themeColors', () => {
  it('gives each plain color as hex, under the name that the token stylesheet writes', () => {
    expect(themeColors({
      '--primary': 'rgb(13 148 136)',
      '--primary-foreground': 'rgb(255 255 255)',
      '--lm-danger-subtle': 'rgb(253 235 233)',
      '--lm-opencode-inner': '#4B4646',
      '--background': 'rgb(0 0 0)',
    })).toEqual({
      'primary': '#0d9488',
      'primary-foreground': '#ffffff',
      'danger-subtle': '#fdebe9',
      'opencode-inner': '#4b4646',
      'background': '#000000',
    })
  })

  it('leaves out a value with an alpha part and a value that refers to another variable', () => {
    expect(themeColors({
      '--lm-bg-translucent': 'rgba(255, 254, 252, 0.5)',
      '--scrollbar-thumb': 'rgb(from var(--muted-foreground) r g b / 0.35)',
      '--scrollbar-track': 'transparent',
      '--half': 'rgb(13 148 136 / 0.5)',
    })).toEqual({})
    expect(themeColors({})).toEqual({})
  })
})

describe('verifyThemeColors', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const THEME = {
    light: {
      '--background': 'rgb(255 254 252)',
      '--primary': 'rgb(13 148 136)',
      '--scrollbar-thumb': 'rgb(from var(--muted-foreground) r g b / 0.35)',
    },
    dark: {
      '--background': 'rgb(26 25 23)',
      '--primary': 'rgb(20 184 166)',
      '--lm-opencode-inner': '#4B4646',
    },
  }
  // The stylesheet as the build writes it: the defaults of Hextra, then the tokens of the site.
  const HEXTRA = ':root{--primary-hue:212deg;--primary-saturation:100%;--primary-lightness:50%}.dark{--primary-hue:204deg;--primary-saturation:100%;--primary-lightness:50%}'
    + ':root{--hx-color-primary-600:hsl(var(--primary-hue) var(--primary-saturation) calc(calc(var(--primary-lightness) / 50) * 45))}'
  const tokens = (overrides = {}) => {
    const values = {
      lightBackground: '#fffefc',
      lightPrimary: '#0d9488',
      darkBackground: '#1a1917',
      darkPrimary: '#14b8a6',
      darkOpencode: '#4b4646',
      lightScale: '--primary-hue:174.67deg;--primary-saturation:83.85%;--primary-lightness:35.08%',
      darkScale: '--primary-hue:173.41deg;--primary-saturation:80.39%;--primary-lightness:44.44%',
      lightPin: '#0d9488',
      darkPin: '#14b8a6',
      ...overrides,
    }
    return `:root{--lm-theme-light-background:${values.lightBackground};--lm-theme-light-primary:${values.lightPrimary};`
      + `--lm-theme-dark-background:${values.darkBackground};--lm-theme-dark-primary:${values.darkPrimary};--lm-theme-dark-opencode-inner:${values.darkOpencode};`
      + `--lm-theme-background:var(--lm-theme-light-background);--lm-theme-primary:var(--lm-theme-light-primary);`
      + `${values.lightScale};--hx-color-primary-600:${values.lightPin}}`
      + `.dark{--lm-theme-background:var(--lm-theme-dark-background);--lm-theme-primary:var(--lm-theme-dark-primary);`
      + `${values.darkScale};--hx-color-primary-600:${values.darkPin}}`
  }
  function withStylesheet(css, name = 'main.min.0123abcd.css') {
    const publicDir = scratch.create('theme-colors')
    writeFiles(publicDir, { [`css/compiled/${name}`]: css })
    return publicDir
  }
  const verify = (overrides, theme = THEME) => verifyThemeColors(withStylesheet(HEXTRA + tokens(overrides)), theme)
  const FILE = 'css/compiled/main.min.0123abcd.css'

  it('accepts the stylesheet that states every plain color and a primary scale around the primary color', () => {
    expect(verify()).toEqual([])
  })

  it('accepts a color that the minifier shortened, and a color in capitals', () => {
    const theme = {
      light: { ...THEME.light, '--background': 'rgb(255 255 255)' },
      dark: THEME.dark,
    }
    expect(verify({ lightBackground: '#fff' }, theme)).toEqual([])
    expect(verify({ lightBackground: '#FFFFFF' }, theme)).toEqual([])
  })

  it('accepts the development build, which keeps the plain name of the stylesheet', () => {
    expect(verifyThemeColors(withStylesheet(HEXTRA + tokens(), 'main.css'), THEME)).toEqual([])
  })

  it('reports a color that differs from the contract', () => {
    expect(verify({ lightPrimary: '#0f766e', lightPin: '#0f766e' })).toEqual([
      `${FILE}: --lm-theme-light-primary is ["#0f766e"], expected ["#0d9488"] from contracts/theme-default.json`,
    ])
    expect(verify({ darkBackground: '#000000' })).toEqual([
      `${FILE}: --lm-theme-dark-background is ["#000000"], expected ["#1a1917"] from contracts/theme-default.json`,
    ])
  })

  it('reports a color that the stylesheet does not state, and one that it states twice', () => {
    const css = HEXTRA + tokens()
    expect(verifyThemeColors(withStylesheet(css.replace('--lm-theme-dark-opencode-inner:#4b4646;', '')), THEME)).toEqual([
      `${FILE}: --lm-theme-dark-opencode-inner is [], expected ["#4b4646"] from contracts/theme-default.json`,
    ])
    expect(verifyThemeColors(withStylesheet(`${css}:root{--lm-theme-light-primary:#123456}`), THEME)).toEqual([
      `${FILE}: --lm-theme-light-primary is ["#0d9488","#123456"], expected ["#0d9488"] from contracts/theme-default.json`,
    ])
  })

  it('does not take the variable of the active mode for the variable of one mode', () => {
    // `--lm-theme-primary` and `--lm-theme-light-primary-foreground` both hold the name of another variable.
    const theme = {
      light: { ...THEME.light, '--primary-foreground': 'rgb(255 255 255)' },
      dark: THEME.dark,
    }
    expect(verify({}, theme)).toEqual([
      `${FILE}: --lm-theme-light-primary-foreground is [], expected ["#ffffff"] from contracts/theme-default.json`,
    ])
  })

  it('reports a step 600 that is not pinned to the primary color of each mode', () => {
    expect(verify({ darkPin: '#2dd4bf' })).toEqual([
      `${FILE}: --hx-color-primary-600 is pinned to ["#0d9488","#2dd4bf"], expected ["#0d9488","#14b8a6"]`,
    ])
    expect(verifyThemeColors(withStylesheet((HEXTRA + tokens()).replace(';--hx-color-primary-600:#14b8a6', '')), THEME)).toEqual([
      `${FILE}: --hx-color-primary-600 is pinned to ["#0d9488"], expected ["#0d9488","#14b8a6"]`,
    ])
  })

  it('reports scale inputs that do not give the primary color at step 600', () => {
    // The values that the site stated by hand before it read the contract.
    expect(verify({ lightScale: '--primary-hue:174deg;--primary-saturation:76%;--primary-lightness:38%' })).toEqual([
      `${FILE}: the light primary scale gives rgb(21 153 140) at step 600, expected #0d9488`,
    ])
    expect(verify({ darkScale: '--primary-hue:172deg;--primary-saturation:68%;--primary-lightness:52%' })).toEqual([
      `${FILE}: the dark primary scale gives rgb(38 200 179) at step 600, expected #14b8a6`,
    ])
  })

  it('tolerates the rounding of the scale inputs by one unit of a channel', () => {
    expect(verify({ lightScale: '--primary-hue:174.7deg;--primary-saturation:83.9%;--primary-lightness:35.1%' })).toEqual([])
  })

  it('reports scale inputs that are no numbers', () => {
    expect(verify({ darkScale: '--primary-hue:var(--x);--primary-saturation:80.39%;--primary-lightness:44.44%' })).toEqual([
      `${FILE}: the dark inputs of the primary scale are not numbers`,
    ])
  })

  it('reports a palette without a plain primary color', () => {
    const theme = {
      light: { '--background': 'rgb(255 254 252)', '--primary': 'var(--other)' },
      dark: THEME.dark,
    }
    expect(verify({}, theme)).toContain(`${FILE}: the light palette of contracts/theme-default.json has no plain --primary color`)
  })

  it('reports a build without exactly one main stylesheet', () => {
    expect(verifyThemeColors(scratch.create('theme-colors-empty'), THEME)).toEqual([
      'css/compiled: found 0 main stylesheets, expected 1',
    ])
    const publicDir = withStylesheet(HEXTRA + tokens())
    writeFiles(publicDir, { 'css/compiled/main.min.ffff0000.css': HEXTRA + tokens() })
    expect(verifyThemeColors(publicDir, THEME)).toEqual([
      'css/compiled: found 2 main stylesheets, expected 1',
    ])
  })

  it('accepts the real contract shape: every plain color of both palettes', () => {
    const theme = JSON.parse(readFileSync(resolve(import.meta.dirname, '../contracts/theme-default.json'), 'utf8'))
    const light = themeColors(theme.light)
    const dark = themeColors(theme.dark)
    // The contract must keep a plain primary color, or the site has no accent.
    expect(light.primary).toMatch(/^#[0-9a-f]{6}$/)
    expect(dark.primary).toMatch(/^#[0-9a-f]{6}$/)
    expect(Object.keys(light).length).toBeGreaterThan(20)
    expect(Object.keys(dark).length).toBeGreaterThan(20)
  })
})

describe('findOrphanH2Headings', () => {
  it('flags an H2 heading followed directly by another H2 heading or EOF', () => {
    const md = [
      '# Title',
      '',
      '## Empty section',
      '',
      '## Populated section',
      '',
      'Some text.',
      '',
      '## Trailing empty',
    ].join('\n')

    expect(findOrphanH2Headings(md)).toEqual([
      { line: 3, heading: '## Empty section' },
      { line: 9, heading: '## Trailing empty' },
    ])
  })

  it('allows an H2 heading followed by an H3 subsection and ignores headings inside fenced code blocks', () => {
    const md = [
      '## Run your first parallel session',
      '',
      '### Launch LeapMux in solo mode',
      '',
      '```bash',
      '## comment line one',
      '## comment line two',
      '```',
    ].join('\n')

    expect(findOrphanH2Headings(md)).toEqual([])
  })
})

describe('verifyBuiltSiteArtifacts', () => {
  function createMockConfigReference() {
    const metrics = Array.from({ length: 21 }, (_, index) => ({
      name: `leapmux_metric_${index + 1}`,
      type: 'Counter',
      labels: [],
      meaning: `Metric ${index + 1}.`,
      group: 'HTTP and RPC metrics',
    }))
    return {
      schema_version: 1,
      source: '/docs/admin/configuration-reference/',
      sections: [
        {
          id: 'hub-configuration',
          title: 'Hub configuration',
          groups: [
            {
              id: 'server-options',
              title: 'Server options',
              columns: ['config_key'],
              entries: [
                { config_key: 'listen' },
              ],
            },
          ],
        },
        {
          id: 'worker-configuration',
          title: 'Worker configuration',
          groups: [
            {
              id: 'worker-options',
              title: 'Worker options',
              columns: ['config_key'],
              entries: [
                { config_key: 'name' },
              ],
            },
          ],
        },
        {
          id: 'storage-backends',
          title: 'Storage backends',
          groups: [
            {
              id: 'sqlite-default',
              title: 'SQLite (default)',
              columns: ['config_key'],
              entries: [
                { config_key: 'storage.sqlite.path' },
              ],
            },
          ],
        },
        {
          id: 'prometheus-metrics',
          title: 'Prometheus metrics',
          groups: [
            {
              id: 'http-and-rpc-metrics',
              title: 'HTTP and RPC metrics',
              columns: ['metric'],
              entries: [
                { metric: 'leapmux_metric_1' },
              ],
            },
          ],
        },
      ],
      metrics,
    }
  }

  function createMockPublicDir() {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-site-artifacts-'))
    const dirs = [
      'docs/getting-started/quick-start',
      'docs/getting-started/concepts',
      'docs/admin/configuration',
      'docs/admin/encryption-and-data',
      'docs/admin/recover',
      'docs/admin/reverse-proxy',
      'docs/admin/starting-and-stopping',
      'docs/recipes/parallel-agents',
      'docs/reference/faq',
      'docs/reference/supported-agents',
      'docs/reference/commands',
      'download',
      'changelog',
      'pagefind',
      'vendor/asciinema-player',
    ]
    for (const relDir of dirs)
      mkdirSync(join(dir, relDir), { recursive: true })

    writeFileSync(join(dir, 'docs/getting-started/quick-start/index.md'), [
      '# Quick Start',
      '',
      '## Run your first parallel session',
      '',
      '### Launch LeapMux in solo mode',
      '### Create a workspace and start your first agent',
      '### Open a second agent and a shell terminal side by side',
      '### Send prompts, tune settings, and inspect diffs',
      '',
      'Done.',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/admin/encryption-and-data/index.md'), [
      '# Encryption & Data',
      '',
      '### Generate a new active key version',
      '### Restart the Hub',
      '### Re-encrypt existing persistent rows',
      '### Remove the retired key version (optional)',
      '### Stop the Hub and affected Workers',
      '### Restore the database and matching `encryption.key`',
      '### Start the Hub and verify Workers',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/admin/reverse-proxy/index.md'), [
      '# Reverse Proxy',
      '',
      '### Bind the Hub to loopback',
      '### Set the public URL, secure cookies, and trusted proxies',
      '### Register Workers against the external HTTPS URL',
      '### Verify HTTPS, HTTP/2, and `/metrics` protection',
      '### Register and start a Worker through the proxy',
      '',
      '```nginx',
      'proxy_set_header Upgrade $http_upgrade;',
      'proxy_set_header Host $host;',
      'return 301 https://$host$request_uri;',
      'proxy_set_header X-Forwarded-Proto $scheme;',
      '```',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/admin/recover/index.md'), [
      '# Recovery',
      '',
      '> **Warning:** First paragraph.',
      '>',
      '> Passing the top-level directory creates an orphan database.',
    ].join('\n'))
    writeFileSync(join(dir, 'download/index.md'), '# Download LeapMux\n\nClean markdown.\n')
    writeFileSync(join(dir, 'changelog/index.md'), '# Changelog\n\n## 2026-11-01 — Release\n\n- A highlight.\n')
    writeFileSync(join(dir, 'docs/admin/starting-and-stopping/index.md'), [
      '# Starting and Stopping',
      '',
      '### Stop and disable the old service',
      '### Move or restore the directory',
      '### Start the instance at the new path',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/reference/faq/index.md'), '# FAQ\n\nSupported: Pi\n')
    writeFileSync(join(dir, 'docs/reference/supported-agents/index.md'), '# Supported Agents\n\n### Coding agent feature matrix\n')
    writeFileSync(join(dir, 'docs/reference/commands/index.md'), '# Commands\n\nUse <workspace>.\n')
    writeFileSync(join(dir, 'llms.txt'), '# LeapMux\n- [Command Reference](https://leapmux.dev/docs/reference/commands/index.md)\n- [Changelog (Overview)](https://leapmux.dev/changelog/index.md)\n')
    writeFileSync(join(dir, 'llms-small.txt'), '# LeapMux (Core Index)\n- [Concepts & Topologies](https://leapmux.dev/docs/getting-started/concepts/index.md)\n')
    writeFileSync(join(dir, 'llms-full.txt'), [
      '# LeapMux — Full Documentation Guides',
      '# Quick Start',
      '# Configuration Guide',
      '# Configuration Reference',
      '# Security & Authentication',
      '# Troubleshooting',
      'proxy_set_header Upgrade $http_upgrade;',
    ].join('\n\n'))
    writeFileSync(join(dir, 'config-reference.json'), JSON.stringify(createMockConfigReference()))
    writeFileSync(join(dir, 'index.html'), [
      '<meta property="og:image:alt" content="LeapMux">',
      '<meta property="og:locale" content="en_US">',
      '<link rel="stylesheet" href="/css/compiled/main.css">',
      '<style>.lm-cli-cast-mount .ap-player.asciinema-player-theme-leapmux{--term-color-foreground:rgb(34 32 30);--term-color-15:#b8bdbe;}</style>',
      '<video muted loop playsinline preload="none"></video>',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/admin/index.html'), '<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"CollectionPage"},{"@type":"BreadcrumbList"}]}</script>')
    writeFileSync(join(dir, 'docs/getting-started/concepts/index.html'), '<script src="https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js" integrity="sha384-test" crossorigin="anonymous"></script>')
    writeFileSync(join(dir, '_headers'), '/*.txt\n  Content-Type: text/plain; charset=utf-8\n\n/*.md\n  Content-Type: text/markdown; charset=utf-8\n')
    writeFileSync(join(dir, 'docs/admin/configuration/index.html'), '<meta property="article:section" content="Administration">')
    writeFileSync(join(dir, 'docs/recipes/parallel-agents/index.html'), '<meta property="article:section" content="Workflow Recipes">')
    writeFileSync(join(dir, 'pagefind/pagefind.js'), '// pagefind')
    writeFileSync(join(dir, 'vendor/asciinema-player/asciinema-player.min.js'), '// asciinema')
    writeFileSync(join(dir, 'vendor/asciinema-player/asciinema-player.css'), '/* asciinema */')
    return dir
  }

  it('accepts clean Markdown companions, llms.txt, llms-full.txt, config-reference.json, OG metadata, and pruned Pagefind output', () => {
    const dir = createMockPublicDir()
    try {
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toEqual([])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects unexpanded shortcodes, leaked comments, escaped entities, duplicate OG alt, and FlexSearch JSON', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'docs/reference/commands/index.md'), '<!-- The command tree generates -->\n{{< card >}} &lt;id&gt;\n')
      writeFileSync(join(dir, 'index.html'), '<meta property="og:image:alt" content="LeapMux — LeapMux">')
      writeFileSync(join(dir, 'en.search-data.json'), '{}')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('docs/reference/commands/index.md: contains unexpanded Hugo shortcode')
      expect(errors).toContain('docs/reference/commands/index.md: leaks internal generated-file HTML comment')
      expect(errors).toContain('docs/reference/commands/index.md: contains unescaped HTML angle-bracket entities')
      expect(errors).toContain('index.html: og:image:alt duplicates site title')
      expect(errors).toContain('site/public/en.search-data.json: monolithic FlexSearch JSON should not be emitted when Pagefind is enabled')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects erased step headings and orphan empty H2 headings', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'docs/getting-started/quick-start/index.md'), '# Quick Start\n\n## Run your first parallel session\n\n## Where to go next\n\nDone.\n')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('docs/getting-started/quick-start/index.md: orphan empty heading "## Run your first parallel session" at line 3')
      expect(errors).toContain('docs/getting-started/quick-start/index.md: missing expected step heading "### Launch LeapMux in solo mode"')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects invalid llms-full.txt, malformed config-reference.json, unpruned Pagefind UI assets, and wrong article:section metadata', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'llms-full.txt'), '# Quick Start\n{{% steps %}}\n')
      writeFileSync(join(dir, 'config-reference.json'), JSON.stringify({ schema_version: 1, sections: [], metrics: [] }))
      writeFileSync(join(dir, 'pagefind/pagefind-ui.js'), '// unused stock UI')
      writeFileSync(join(dir, 'docs/admin/configuration/index.html'), '<meta property="article:section" content="Documentation">')
      writeFileSync(join(dir, 'docs/recipes/parallel-agents/index.html'), '<meta property="article:section" content="Documentation">')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('llms-full.txt: contains unexpanded Hugo shortcode')
      expect(errors).toContain('llms-full.txt: missing core guide heading "# Troubleshooting"')
      expect(errors).toContain('config-reference.json: missing populated section "hub-configuration"')
      expect(errors).toContain('config-reference.json: found 0 unique leapmux_ metrics (0 total), expected 21')
      expect(errors).toContain('site/public/pagefind/pagefind-ui.js: unused Pagefind stock UI asset should be pruned')
      expect(errors).toContain('docs/admin/configuration/index.html: article:section is "Documentation", expected "Administration"')
      expect(errors).toContain('docs/recipes/parallel-agents/index.html: article:section is "Documentation", expected "Workflow Recipes"')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects mangled nginx variables, broken callouts, raw HTML in Markdown, escaped entities in llms.txt, overlapping _headers, missing SRI, autoplay video, and wrong section JSON-LD', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'docs/admin/reverse-proxy/index.md'), '# Reverse Proxy\n\n### Bind the Hub to loopback\n### Set the public URL, secure cookies, and trusted proxies\n### Register Workers against the external HTTPS URL\n### Verify HTTPS, HTTP/2, and `/metrics` protection\n### Register and start a Worker through the proxy\n\nproxy_set_header Upgrade ;\n')
      writeFileSync(join(dir, 'docs/admin/recover/index.md'), '# Recovery\n\n> **Warning:** First paragraph.\n\nPassing the top-level directory.\n')
      writeFileSync(join(dir, 'download/index.md'), '# Download\n<div class="hero"><script>alert(1)</script></div>\n')
      writeFileSync(join(dir, 'llms.txt'), '# LeapMux\n- [Concepts &amp; Topologies](https://leapmux.dev/docs/reference/commands/index.md)\n')
      writeFileSync(join(dir, 'llms-small.txt'), '# Core\n- [It&#39;s escaped](https://leapmux.dev/)\n')
      writeFileSync(join(dir, 'llms-full.txt'), '# Quick Start\n# Control Command Reference\n')
      writeFileSync(join(dir, 'index.html'), [
        '<meta property="og:image:alt" content="LeapMux">',
        '<meta property="og:locale" content="en">',
        '<link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css">',
        '<video autoplay muted loop playsinline></video>',
      ].join('\n'))
      writeFileSync(join(dir, 'docs/admin/index.html'), '<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"TechArticle"},{"@type":"BreadcrumbList"}]}</script>')
      mkdirSync(join(dir, 'docs/admin/security'), { recursive: true })
      writeFileSync(join(dir, 'docs/admin/security/index.html'), '<meta http-equiv="refresh" content="0; url=https://leapmux.dev/docs/admin/security-and-auth/">')
      writeFileSync(join(dir, 'docs/getting-started/concepts/index.html'), '<script src="https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js"></script>')
      writeFileSync(join(dir, '_headers'), '/*.md\n  Content-Type: text/markdown\n  Vary: Accept\n\n/skills/*\n  Content-Type: text/markdown\n')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('docs/admin/reverse-proxy/index.md: missing nginx variable $http_upgrade')
      expect(errors).toContain('docs/admin/recover/index.md: multi-paragraph callout lost blockquote prefix on continuation paragraph')
      expect(errors).toContain('download/index.md: leaks raw <script> tag')
      expect(errors).toContain('download/index.md: leaks raw <div> tag')
      expect(errors).toContain('llms.txt: missing /changelog/index.md entry')
      expect(errors).toContain('llms.txt: contains HTML-escaped entities')
      expect(errors).toContain('llms-small.txt: contains HTML-escaped entities')
      expect(errors).toContain('llms-full.txt: must exclude Control Command Reference (llms_full: false)')
      expect(errors).toContain('index.html: og:locale is "en", expected "en_US"')
      expect(errors).toContain('index.html: contains <video autoplay> attribute; video playback must be gated by JS')
      expect(errors).toContain('index.html: missing generated asciinema-player terminal theme from contracts/theme-default.json')
      expect(errors).toContain('index.html: external CDN asset https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css lacks sha384 integrity')
      expect(errors).toContain('index.html: loads the stylesheet https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css from another host, which blocks the first paint')
      expect(errors).toContain('docs/admin/index.html: JSON-LD @type is "TechArticle", expected "CollectionPage"')
      expect(errors).toContain('docs/admin/security/index.html: contains meta-refresh redirect (Hugo alias); the pre-release site must not keep old URLs working')
      expect(errors).toContain('docs/getting-started/concepts/index.html: external CDN asset https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js lacks sha384 integrity')
      expect(errors).toContain('_headers: must define disjoint /*.txt and /*.md rules')
      expect(errors).toContain('_headers: contains overlapping /skills/* or /agent-guide.md rule that duplicates Content-Type on Cloudflare')
      expect(errors).toContain('_headers: must not emit Vary: Accept for static assets without content negotiation')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects duplicate H1 in download/index.md and broken backticks in download, reverse-proxy, and glossary HTML', () => {
    const dir = createMockPublicDir()
    try {
      mkdirSync(join(dir, 'docs/reference/glossary'), { recursive: true })
      writeFileSync(join(dir, 'download/index.md'), '# Download LeapMux\n\n# Download LeapMux\n')
      writeFileSync(join(dir, 'download/index.html'), '<p class="lm-download-intro">Run it.</p><p class="lm-platform-note">macOS (`.dmg`)</p>')
      writeFileSync(join(dir, 'docs/admin/reverse-proxy/index.html'), '<td><code>!Path(\\</code>/metrics`)</td>')
      writeFileSync(join(dir, 'docs/reference/glossary/index.html'), '<p><code>Ctrl+\\`` (or </code>Ctrl)</p>')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('download/index.md: duplicates top-level H1 "Download LeapMux" at line 3')
      expect(errors).toContain('download/index.html: a text of the page contains unrendered Markdown backticks')
      expect(errors).toContain('docs/admin/reverse-proxy/index.html: broken backslash-escaped backtick code span in Traefik row')
      expect(errors).toContain('docs/reference/glossary/index.html: broken backslash-escaped backtick code span in Quake-mode terminal')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('keeps the terminal colors out of every stylesheet, because contracts/theme-default.json supplies them', () => {
    const cssDir = resolve(import.meta.dirname, '../site/assets/css')
    const stylesheets = readdirSync(cssDir).filter(name => name.endsWith('.css'))
    expect(stylesheets).toContain('custom.css')
    expect(stylesheets).toContain('cli-cast.css')
    for (const name of stylesheets)
      expect(readFileSync(join(cssDir, name), 'utf8'), name).not.toContain('--term-color-')
  })

  it('checks the Markdown companions of every section, and finds a redirect page outside the docs', () => {
    const dir = createMockPublicDir()
    try {
      mkdirSync(join(dir, 'agents/pi'), { recursive: true })
      mkdirSync(join(dir, 'compare/page/1'), { recursive: true })
      writeFileSync(join(dir, 'agents/pi/index.md'), '# Pi in LeapMux\n\n{{< agent-cards >}}\n\n## What works\n\n## Next steps\n\nDone.\n')
      writeFileSync(join(dir, 'compare/page/1/index.html'), '<meta http-equiv="refresh" content="0; url=https://leapmux.dev/compare/">')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('agents/pi/index.md: contains unexpanded Hugo shortcode')
      expect(errors).toContain('agents/pi/index.md: orphan empty heading "## What works" at line 5')
      expect(errors).toContain('compare/page/1/index.html: contains meta-refresh redirect (Hugo alias); the pre-release site must not keep old URLs working')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('requires the headers file to serve the installer as plain text', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'install.sh'), '#!/bin/sh\n')
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toEqual(['_headers: must serve /install.sh as text/plain'])
      writeFileSync(join(dir, '_headers'), '/*.txt\n  Content-Type: text/plain; charset=utf-8\n\n/*.md\n  Content-Type: text/markdown; charset=utf-8\n\n/install.sh\n  Content-Type: text/plain; charset=utf-8\n')
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toEqual([])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects weak SRI hashes, missing crossorigin, malformed JSON-LD, missing nginx vars in llms-full.txt, and missing asciinema vendor assets', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'index.html'), [
        '<meta property="og:image:alt" content="LeapMux">',
        '<meta property="og:locale" content="en_US">',
        '<link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css" integrity="sha256-weak">',
        '<style>.lm-cli-cast-mount .ap-player.asciinema-player-theme-leapmux{--term-color-15:#b8bdbe;}</style>',
      ].join('\n'))
      writeFileSync(join(dir, 'docs/admin/index.html'), '<script type="application/ld+json">{broken json</script>')
      writeFileSync(join(dir, 'llms-full.txt'), '# Quick Start\n# Configuration Guide\n# Configuration Reference\n# Security & Authentication\n# Troubleshooting\n')
      rmSync(join(dir, 'vendor/asciinema-player/asciinema-player.min.js'))
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('index.html: external CDN asset https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css lacks sha384 integrity')
      expect(errors).toContain('index.html: external CDN asset https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css lacks crossorigin="anonymous"')
      expect(errors).toContain('docs/admin/index.html: JSON-LD @type is null, expected "CollectionPage"')
      expect(errors).toContain('llms-full.txt: missing nginx variable $http_upgrade')
      expect(errors).toContain('site/public/vendor/asciinema-player/asciinema-player.min.js: missing locked asciinema-player bundle asset')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})

describe('table-filter.js behavior', () => {
  const tableFilterSource = readFileSync(resolve(import.meta.dirname, '../site/assets/js/table-filter.js'), 'utf8')

  function mountTableFilter(bodyHtml, url = 'https://leapmux.dev/docs/test/') {
    const dom = new JSDOM(`<!doctype html><html><body>${bodyHtml}</body></html>`, {
      url,
      runScripts: 'dangerously',
    })
    dom.window.history.replaceState({ kept: 42 }, '', url)
    dom.window.eval(tableFilterSource)
    return dom
  }

  function widgetMarkup(attrs = '') {
    return `<div class="lm-table-filter" data-table-filter ${attrs}>
      <div class="lm-table-filter-bar">
        <input class="lm-table-filter-input" type="search">
        <button class="lm-table-filter-clear" type="button" hidden>Clear</button>
        <span class="lm-table-filter-count"></span>
      </div>
      <div class="lm-table-filter-pills"></div>
      <div class="lm-table-filter-empty" hidden>No matches</div>
    </div>`
  }

  it('filters rows, toggles category pills, preserves sibling prose wrappers, and keeps history.state on reset', () => {
    const dom = mountTableFilter(`
      <main class="content">
        ${widgetMarkup()}
        <h2>Hub</h2>
        <div class="prose-and-table">
          <p class="keep-prose">Important note beside table.</p>
          <table><tbody>
            <tr><td>listen</td><td>127.0.0.1:4327</td></tr>
            <tr><td>storage</td><td>sqlite</td></tr>
          </tbody></table>
        </div>
        <h2>Worker</h2>
        <div class="table-only">
          <table><tbody>
            <tr><td>hub_url</td><td>https://hub.example</td></tr>
          </tbody></table>
        </div>
      </main>
    `)
    try {
      const { document, Event, window } = dom.window
      const input = document.querySelector('.lm-table-filter-input')
      const clearBtn = document.querySelector('.lm-table-filter-clear')
      const countEl = document.querySelector('.lm-table-filter-count')
      const emptyEl = document.querySelector('.lm-table-filter-empty')
      const pills = Array.from(document.querySelectorAll('.lm-table-filter-pill'))

      expect(countEl.textContent).toBe('Showing 3 of 3 entries')
      expect(pills.map(p => p.textContent)).toEqual(['All', 'Hub', 'Worker'])

      // Filter to a row in Worker: Hub's wrapper with sibling prose must not be hidden.
      input.value = 'hub_url'
      input.dispatchEvent(new Event('input'))
      expect(countEl.textContent).toBe('Showing 1 of 3 entries')
      expect(emptyEl.hidden).toBe(true)
      expect(document.querySelector('.prose-and-table').hidden).toBe(false)

      // Zero matches shows the empty state.
      input.value = 'nonexistent-key'
      input.dispatchEvent(new Event('input'))
      expect(countEl.textContent).toBe('Showing 0 of 3 entries')
      expect(emptyEl.hidden).toBe(false)

      // Clear resets rows immediately and preserves history.state.
      clearBtn.click()
      expect(countEl.textContent).toBe('Showing 3 of 3 entries')
      expect(window.history.state).toEqual({ kept: 42 })

      // Clicking a category pill filters to that section and toggles aria-pressed.
      pills[1].click()
      expect(pills[1].getAttribute('aria-pressed')).toBe('true')
      expect(countEl.textContent).toBe('Showing 2 of 3 entries')
    }
    finally {
      dom.window.close()
    }
  })

  it('hides widgets with an invalid scope selector without breaking sibling widgets and isolates URL params', () => {
    const dom = mountTableFilter(`
      <main class="content">
        ${widgetMarkup('data-table-filter-scope="[invalid"')}
        ${widgetMarkup('id="w2"')}
        <table><tbody><tr><td>alpha</td></tr><tr><td>beta</td></tr></tbody></table>
      </main>
    `, 'https://leapmux.dev/docs/test/?q2=alpha')
    try {
      const { document } = dom.window
      const [badWidget, goodWidget] = document.querySelectorAll('[data-table-filter]')
      expect(badWidget.hidden).toBe(true)
      expect(goodWidget.hidden).toBe(false)
      expect(goodWidget.querySelector('.lm-table-filter-input').value).toBe('alpha')
      expect(goodWidget.querySelector('.lm-table-filter-count').textContent).toBe('Showing 1 of 2 entries')
    }
    finally {
      dom.window.close()
    }
  })
})

describe('docs content regression guards', () => {
  it('detects duplicate top-level H1 headings outside code fences', () => {
    expect(findDuplicateTopH1('# Download LeapMux\n\n# Download LeapMux\n')).toEqual([
      { line: 3, heading: 'Download LeapMux' },
    ])
    expect(findDuplicateTopH1('# Title\n\n```md\n# Title\n```\n\n~~~md\n# Title\n~~~\n')).toEqual([])
  })

  it('verifies shipped reverse-proxy sample configs strip Forwarded and decode HAProxy /metrics', () => {
    const dir = resolve(import.meta.dirname, '../site/content/docs/admin/reverse-proxy')
    expect(verifyReverseProxySamples(dir)).toEqual([])
  })

  it('rejects reverse-proxy configs that omit Forwarded stripping, append X-Forwarded-For, or skip HAProxy url_dec', () => {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-proxy-test-'))
    try {
      writeFileSync(join(dir, 'nginx.conf'), 'proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n')
      writeFileSync(join(dir, 'haproxy.cfg'), 'option forwardfor\nhttp-request deny deny_status 404 if { path /metrics }\n')
      writeFileSync(join(dir, 'apache.conf'), 'RequestHeader set X-Forwarded-Proto "https"\n')
      writeFileSync(join(dir, 'Caddyfile'), 'reverse_proxy 127.0.0.1:4327\n')
      writeFileSync(join(dir, 'traefik-dynamic.yml'), 'http:\n  routers:\n    leapmux:\n      service: leapmux\n')
      const errors = verifyReverseProxySamples(dir)
      expect(errors).toContain('reverse-proxy/nginx.conf: must strip client-supplied Forwarded header')
      expect(errors).toContain('reverse-proxy/nginx.conf: must set X-Forwarded-For from $remote_addr instead of $proxy_add_x_forwarded_for')
      expect(errors).toContain('reverse-proxy/haproxy.cfg: must strip client-supplied Forwarded header')
      expect(errors).toContain('reverse-proxy/haproxy.cfg: must set X-Forwarded-For from %[src] instead of appending with option forwardfor')
      expect(errors).toContain('reverse-proxy/haproxy.cfg: must decode percent-encoded paths (path,url_dec /metrics) before denying /metrics')
      expect(errors).toContain('reverse-proxy/apache.conf: must unset client-supplied Forwarded header')
      expect(errors).toContain('reverse-proxy/apache.conf: must unset client-supplied X-Forwarded-For header')
      expect(errors).toContain('reverse-proxy/Caddyfile: must strip client-supplied Forwarded header with header_up -Forwarded')
      expect(errors).toContain('reverse-proxy/traefik-dynamic.yml: must attach a strip-forwarded middleware clearing Forwarded')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects broken internal #anchor links and accepts valid ones', () => {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-anchors-test-'))
    try {
      mkdirSync(join(dir, 'docs/a'), { recursive: true })
      mkdirSync(join(dir, 'docs/b'), { recursive: true })
      writeFileSync(
        join(dir, 'docs/a/index.html'),
        [
          '<h2 id=ok-anchor>OK</h2>',
          '<a href="/docs/b/#good">ok</a>',
          '<a href="/docs/b/#missing">bad</a>',
          '<a href="/docs/gone/#sec">missing page</a>',
          '<a href="#ok-anchor">self</a>',
          '<a href="#">empty fragment</a>',
          '<a href="https://example.com/#external">external</a>',
        ].join(''),
      )
      writeFileSync(join(dir, 'docs/b/index.html'), '<h2 id="good">Good</h2>')
      expect(verifyInternalAnchors(dir)).toEqual([
        '/docs/a/: broken internal anchor link "/docs/b/#missing" (missing #missing on /docs/b/)',
        '/docs/a/: broken internal anchor link "/docs/gone/#sec" (target page /docs/gone/ not found)',
      ])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
