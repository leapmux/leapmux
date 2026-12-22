import { readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { CELL_DETAIL, checklist, PROVIDER_DETAIL, SUPPORT_STATES } from './test-support/site-fixtures.mjs'
import { codingAgentMatrixDimensions, PROVIDER_COUNT_PAGES, verifyAgentIndex, verifyAgentPage, verifyAgentPages, verifyCodingAgentProviderCount, verifyCodingAgentSite, verifyHomePage } from './verify-site-matrix.mjs'

const html = `
<p>LeapMux supports <span data-agent-provider-count>1</span> providers.</p>
<div class="provider-logos"><a href="/agents/pi/">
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

describe('PROVIDER_COUNT_PAGES', () => {
  it('lists every page whose source uses the agent-provider-count shortcode', () => {
    const contentDir = resolve(import.meta.dirname, '../site/content')
    const pages = []
    const walk = (directory) => {
      for (const entry of readdirSync(directory, { withFileTypes: true })) {
        const path = join(directory, entry.name)
        if (entry.isDirectory())
          walk(path)
        else if (entry.name.endsWith('.md') && readFileSync(path, 'utf8').includes('agent-provider-count'))
          pages.push(path.slice(contentDir.length + 1).replace(/\\/g, '/').replace(/(?:\/_index)?\.md$/, ''))
      }
    }
    walk(contentDir)
    expect(pages.sort()).toEqual([...PROVIDER_COUNT_PAGES].sort())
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
const SITE_ATLAS_DETAIL = 'The stream protocol of Atlas has no question tool, as its protocol reference states.'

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
        id: 'atlas',
        label: 'Atlas',
        url: 'https://atlas.example/',
        icon: '/icons/agents/atlas.svg',
        userNote: '',
        detailNote: '',
      },
    ],
    [
      {
        id: 'nova',
        label: 'Nova',
        url: 'https://nova.example/',
        icon: '/icons/agents/nova.svg',
        userNote: '',
        detailNote: '',
      },
    ],
  ],
  cells: {
    'mcp-input-request': {
      pi: { support: 'agent-limit', userNote: 'Cell-specific **value**. See [the issue](https://pi.dev/issues/1).', detailNote: CELL_DETAIL },
      atlas: { support: 'supported', userNote: '', detailNote: '' },
      nova: { support: 'leapmux-limit', userNote: 'Planned.', detailNote: 'The Nova integration lacks the form renderer for this request.' },
    },
    'agent-questions': {
      pi: { support: 'supported', userNote: '', detailNote: '' },
      atlas: { support: 'agent-limit', userNote: 'Atlas asks no question.', detailNote: SITE_ATLAS_DETAIL },
      nova: { support: 'supported', userNote: '', detailNote: '' },
    },
    'basic-chat': {
      pi: { support: 'supported', userNote: '', detailNote: '' },
      atlas: { support: 'supported', userNote: '', detailNote: '' },
      nova: { support: 'supported', userNote: '', detailNote: '' },
    },
  },
}

const LEGEND_ENTRIES = '<li><span aria-hidden="true">✅</span> Supported</li><li><span aria-hidden="true">🚫</span> The agent does not offer it</li><li><span aria-hidden="true">🚧</span> LeapMux does not support it yet</li>'

const ATLAS_ICONS = alt => `<img class="lm-theme-light" src="/icons/agents/atlas.svg" alt="${alt}"><img class="lm-theme-dark" src="/icons/agents/dark/atlas.svg" alt="${alt}">`

const homeHtml = `
<h1>Run a fleet of coding agents on machines you own.</h1>
<p><span data-agent-named="pi">Pi</span>, <span data-agent-named="atlas">Atlas</span>, and <span data-agent-provider-more-count>1</span> more agents work side by side.</p>
<div class="lm-hero-agents">
  <ul class="lm-hero-agent-list" role="list">
    <li><a class="lm-hero-agent" href="/agents/pi/"><img src="/icons/agents/pi.svg" alt=""><span>Pi</span></a></li>
    <li><a class="lm-hero-agent" href="/agents/atlas/">${ATLAS_ICONS('')}<span>Atlas</span></a></li>
  </ul>
  <a class="lm-hero-agents-more" href="/agents/">+<span data-agent-provider-rest-count>1</span> more agents</a>
</div>
<h2><span data-agent-provider-count>3</span> agents, and every cell of the matrix is tested</h2>
<p>A matrix of <span data-agent-matrix-cell-count>6</span> cells.</p>
<figure class="lm-matrix-excerpt">
  <table><thead><tr><th scope="col">Feature</th>
    <th scope="col" data-provider="pi"><a class="provider-link" href="/agents/pi/"><img src="/icons/agents/pi.svg" alt="Pi"></a></th>
    <th scope="col" data-provider="atlas"><a class="provider-link" href="/agents/atlas/">${ATLAS_ICONS('Atlas')}</a></th>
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

  // The count of the other agents follows the names that the hero states, so a third name
  // changes the count that the page must state.
  it('counts the other agents without the agents that the hero names', () => {
    const threeNamed = homeHtml.replace('<span data-agent-named="atlas">Atlas</span>, and', '<span data-agent-named="atlas">Atlas</span>, <span data-agent-named="nova">Nova</span>, and')
    expect(verify(threeNamed)).toEqual(['count of the other providers 1 is "1", expected 0'])
    expect(verify(threeNamed.replace('data-agent-provider-more-count>1<', 'data-agent-provider-more-count>0<'))).toEqual([])
  })

  it('rejects a named agent that is no provider, that has another label, or that the hero names twice', () => {
    expect(verify(homeHtml.replace('data-agent-named="atlas">Atlas<', 'data-agent-named="cursor">Cursor<')))
      .toEqual(['the hero names the agent "cursor", which is no provider of the matrix'])
    expect(verify(homeHtml.replace('data-agent-named="atlas">Atlas<', 'data-agent-named="atlas">Atlas Code<')))
      .toEqual(['the hero names the agent "atlas" as "Atlas Code", not "Atlas"'])
    expect(verify(homeHtml.replace('data-agent-named="atlas">Atlas<', 'data-agent-named="pi">Pi<')))
      .toEqual(['the hero names the agent "pi" twice', 'count of the other providers 1 is "1", expected 2'])
  })

  // "Antigravity CLI" reads as "Antigravity" in the sentence of the hero. Its logo keeps the full label.
  it('requires the name of an agent in the hero without a final "CLI"', () => {
    const providerGroups = siteChecklist.providerGroups.map(group =>
      group.map(provider => ({
        ...provider,
        label: provider.id === 'atlas'
          ? 'Atlas CLI'
          : provider.label,
      })))
    const nameErrors = page => verifyHomePage(page, siteFeatures, { ...siteChecklist, providerGroups })
      .filter(error => error.startsWith('the hero names the agent'))
    expect(nameErrors(homeHtml)).toEqual([])
    expect(nameErrors(homeHtml.replace('data-agent-named="atlas">Atlas<', 'data-agent-named="atlas">Atlas CLI<')))
      .toEqual(['the hero names the agent "atlas" as "Atlas CLI", not "Atlas"'])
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
      .replace('<li><a class="lm-hero-agent" href="/agents/pi/"><img src="/icons/agents/pi.svg" alt=""><span>Pi</span></a></li>', '<li><a class="lm-hero-agent" href="/agents/nova/"><img src="/icons/agents/nova.svg" alt=""><span>Nova</span></a></li>')
    expect(verify(swapped)).toEqual([
      'hero agent 1 must link to /agents/nova/'.replace('nova', 'pi'),
      'hero agent 1 differs from pi',
    ])
    expect(verify(homeHtml.replace('<span>Pi</span>', '<span>Pie</span>'))).toEqual(['hero agent 1 differs from pi'])
    expect(verify(homeHtml.replace('/icons/agents/dark/atlas.svg" alt=""', '/icons/agents/dark/pi.svg" alt=""'))).toEqual(['hero agent 2 has a mismatched dark icon'])
  })

  it('rejects a hero without a logo, and a hero with more logos than providers', () => {
    expect(verify(homeHtml.replace(/<ul class="lm-hero-agent-list"[\s\S]*?<\/ul>/, ''))).toContain('the hero shows no agent logo')
    const extra = '<li><a class="lm-hero-agent" href="/agents/x/"><img src="/icons/agents/x.svg" alt=""><span>X</span></a></li>'
    const tooMany = homeHtml
      .replace('</ul>\n  <a class="lm-hero-agents-more"', `<li><a class="lm-hero-agent" href="/agents/nova/"><img src="/icons/agents/nova.svg" alt=""><span>Nova</span></a></li>${extra}</ul>\n  <a class="lm-hero-agents-more"`)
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
    const nova = '<li><a class="lm-hero-agent" href="/agents/nova/"><img src="/icons/agents/nova.svg" alt=""><span>Nova</span></a></li>'
    const more = '<a class="lm-hero-agents-more" href="/agents/">+<span data-agent-provider-rest-count>1</span> more agents</a>'
    const all = homeHtml.replace('</ul>\n  <a class="lm-hero-agents-more"', `${nova}</ul>\n  <a class="lm-hero-agents-more"`)
    expect(verify(all.replace(more, ''))).toEqual([])
    expect(verify(all.replace('data-agent-provider-rest-count>1<', 'data-agent-provider-rest-count>0<')))
      .toEqual(['the hero must not count more agents, because its logos show every agent'])
  })

  it('rejects a page without the matrix excerpt', () => {
    expect(verify(homeHtml.replace(/<figure class="lm-matrix-excerpt">[\s\S]*<\/figure>/, ''))).toEqual(['the page contains no matrix excerpt'])
  })

  it('rejects excerpt columns that are not the first providers of the matrix', () => {
    expect(verify(homeHtml.replace('data-provider="pi"', 'data-provider="nova"'))).toContain('matrix excerpt column 1 must be the provider pi')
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
      'the matrix excerpt has wrong support for atlas/agent-questions',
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
  <li><a class="lm-agent-card" href="/agents/atlas/" data-agent="atlas"><span class="lm-agent-card-icon">${ATLAS_ICONS('')}</span><span class="lm-agent-card-name">Atlas</span><span class="lm-agent-card-count">1 of 2 features</span></a></li>
  <li><a class="lm-agent-card" href="/agents/nova/" data-agent="nova"><span class="lm-agent-card-icon"><img src="/icons/agents/nova.svg" alt=""></span><span class="lm-agent-card-name">Nova</span><span class="lm-agent-card-count">1 of 2 features</span></a></li>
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
    none.cells['mcp-input-request'].atlas.support = 'leapmux-limit'
    expect(verifyAgentIndex(agentIndexHtml, siteFeatures, none)).toEqual(['agent card 2 must read "0 of 2 features"'])
  })

  it('rejects a missing card, a card out of order, and a card that leads elsewhere', () => {
    expect(verify(agentIndexHtml.replace(/<li><a class="lm-agent-card" href="\/agents\/nova\/"[\s\S]*?<\/li>/, '')))
      .toEqual(['expected 3 agent cards, found 2'])
    expect(verify(agentIndexHtml.replace('href="/agents/pi/" data-agent="pi"', 'href="https://pi.dev/" data-agent="pi"')))
      .toEqual(['agent card 1 must be pi and link to /agents/pi/'])
    expect(verify(agentIndexHtml.replace('<span class="lm-agent-card-name">Pi</span>', '<span class="lm-agent-card-name">Nova</span>')))
      .toEqual(['agent card 1 differs from pi'])
    expect(verify(agentIndexHtml.replace('<img src="/icons/agents/nova.svg" alt="">', '<img src="/icons/agents/pi.svg" alt="">')))
      .toEqual(['agent card 3 differs from nova'])
  })

  it('rejects a page without cards, and a page with a wrong provider count', () => {
    expect(verify('<p><span data-agent-provider-count>3</span></p>')).toEqual(['expected 3 agent cards, found 0'])
    expect(verify(agentIndexHtml.replace('data-agent-provider-count>3<', 'data-agent-provider-count>2<')))
      .toEqual(['provider count 1 is "2", expected 3'])
  })
})

/** The page of one agent, as layouts/agents/page.html and _partials/agent-page-body.html render it. */
const featureLink = (id, label) => `<a href="/docs/reference/agent-feature-matrix/#feature-${id}">${label}</a>`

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
    <h2>Good to know<span id="good-to-know"></span><a href="#good-to-know" class="subheading-anchor" aria-label="Permalink for this section"></a></h2>
    <p>Provider note with a <a href="https://pi.dev/packages">link</a>.</p>
    <h2>Next steps</h2>
  </div>
</main>
`

const atlasPageHtml = `
<main id="content" class="lm-agent-page">
  <header class="lm-agent-header"><h1>Atlas in LeapMux</h1></header>
  <div class="content">
    <ul><li><strong>Tested features that work:</strong> 1 of 2</li></ul>
    <table><tbody><tr><td>${featureLink('agent-questions', 'Agent questions')}</td><td>🚫 The agent does not offer it</td><td>Atlas asks no question.</td></tr></tbody></table>
    <table><tbody><tr><td>${featureLink('mcp-input-request', 'MCP input request')}</td><td>✅ Supported</td><td></td></tr></tbody></table>
    <h2>Next steps</h2>
  </div>
</main>
`

describe('verifyAgentPage', () => {
  const [pi, atlas] = siteChecklist.providerGroups[0]
  const verifyPi = page => verifyAgentPage(page, pi, siteFeatures, siteChecklist)
  const verifyAtlas = page => verifyAgentPage(page, atlas, siteFeatures, siteChecklist)

  it('accepts the rows, the notes, and the count of an agent, with and without a provider note', () => {
    expect(verifyPi(piPageHtml)).toEqual([])
    expect(verifyAtlas(atlasPageHtml)).toEqual([])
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
    const listOrder = atlasPageHtml
      .replace(`<tr><td>${featureLink('agent-questions', 'Agent questions')}</td><td>🚫 The agent does not offer it</td><td>Atlas asks no question.</td></tr>`, '@@first@@')
      .replace(`<tr><td>${featureLink('mcp-input-request', 'MCP input request')}</td><td>✅ Supported</td><td></td></tr>`, `<tr><td>${featureLink('agent-questions', 'Agent questions')}</td><td>🚫 The agent does not offer it</td><td>Atlas asks no question.</td></tr>`)
      .replace('@@first@@', `<tr><td>${featureLink('mcp-input-request', 'MCP input request')}</td><td>✅ Supported</td><td></td></tr>`)
    expect(verifyAtlas(listOrder)).toEqual([
      'feature row 1 must be agent-questions',
      'wrong support for agent-questions',
      'the note of agent-questions differs from source',
      'feature row 2 must be mcp-input-request',
      'wrong support for mcp-input-request',
      'the note of mcp-input-request differs from source',
    ])
  })

  it('rejects a missing row and a row that links no definition', () => {
    expect(verifyAtlas(atlasPageHtml.replace(/<table><tbody><tr><td><a href="\/docs\/reference\/agent-feature-matrix\/#feature-mcp-input-request">[\s\S]*?<\/table>/, '')))
      .toEqual(['expected 2 feature rows, found 1'])
    expect(verifyAtlas(atlasPageHtml.replace(featureLink('mcp-input-request', 'MCP input request'), 'MCP input request')))
      .toEqual(['feature row 2 must be mcp-input-request'])
  })

  it('rejects a support state that differs from the source cell', () => {
    expect(verifyAtlas(atlasPageHtml.replace('<td>✅ Supported</td>', '<td>🚧 LeapMux does not support it yet</td>'))).toEqual(['wrong support for mcp-input-request'])
    expect(verifyAtlas(atlasPageHtml.replace('<td>✅ Supported</td>', '<td>✅</td>'))).toEqual(['wrong support for mcp-input-request'])
  })

  it('rejects a note that differs from the user note, a changed link, and a note on a cell that has none', () => {
    expect(verifyAtlas(atlasPageHtml.replace('Atlas asks no question.', 'Atlas asks questions.'))).toEqual(['the note of agent-questions differs from source'])
    expect(verifyAtlas(atlasPageHtml.replace('<td>Atlas asks no question.</td>', '<td></td>'))).toEqual(['the note of agent-questions differs from source'])
    expect(verifyAtlas(atlasPageHtml.replace('<td>✅ Supported</td><td></td>', '<td>✅ Supported</td><td>Works well.</td>'))).toEqual(['the note of mcp-input-request differs from source'])
    expect(verifyPi(piPageHtml.replace('https://pi.dev/issues/1', 'https://pi.dev/issues/2'))).toEqual(['the note of mcp-input-request differs from source'])
  })

  it('rejects a missing or changed provider note, and a provider note that the provider does not have', () => {
    expect(verifyPi(piPageHtml.replace('<p>Provider note with a <a href="https://pi.dev/packages">link</a>.</p>', '<p>Another note.</p>')))
      .toEqual(['the provider note differs from source'])
    expect(verifyPi(piPageHtml.replace(/<h2>Good to know[\s\S]*?<\/p>/, ''))).toEqual(['the provider note differs from source'])
    expect(verifyAtlas(atlasPageHtml.replace('<h2>Next steps</h2>', '<h2>Good to know</h2><p>A note.</p><h2>Next steps</h2>')))
      .toEqual(['the page shows a provider note, but the provider has no user note'])
  })

  it('accepts the list of agent_notes.yaml after the provider note, and alone', () => {
    const list = '<ul><li><strong>Effort:</strong> The agent chooses it.</li></ul>'
    expect(verifyPi(piPageHtml.replace('<h2>Next steps</h2>', `${list}<h2>Next steps</h2>`))).toEqual([])
    expect(verifyAtlas(atlasPageHtml.replace('<h2>Next steps</h2>', `<h2>Good to know</h2>${list}<h2>Next steps</h2>`))).toEqual([])
  })

  it('finds a detail note on the page, also the note of another agent', () => {
    expect(verifyPi(piPageHtml.replace('<h2>Next steps</h2>', `<p>${CELL_DETAIL}</p><h2>Next steps</h2>`)))
      .toEqual(['detail note of pi/mcp-input-request appears on the website'])
    expect(verifyPi(piPageHtml.replace('<h2>Next steps</h2>', `<p>${SITE_ATLAS_DETAIL}</p><h2>Next steps</h2>`)))
      .toEqual(['detail note of atlas/agent-questions appears on the website'])
    expect(verifyPi(piPageHtml.replace('<h2>Next steps</h2>', `<p>${PROVIDER_DETAIL}</p><h2>Next steps</h2>`)))
      .toEqual(['detail note of provider pi appears on the website'])
  })
})

describe('verifyAgentPages', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const novaPageHtml = atlasPageHtml
    .replace('Atlas in LeapMux', 'Nova in LeapMux')
    .replace('<td>🚫 The agent does not offer it</td><td>Atlas asks no question.</td>', '<td>✅ Supported</td><td></td>')
    .replace(`${featureLink('mcp-input-request', 'MCP input request')}</td><td>✅ Supported</td><td></td>`, `${featureLink('mcp-input-request', 'MCP input request')}</td><td>🚧 LeapMux does not support it yet</td><td>Planned.</td>`)

  function builtAgentPages() {
    const publicDir = scratch.create('agent-pages')
    writeFiles(publicDir, {
      'agents/index.html': agentIndexHtml,
      'agents/pi/index.html': piPageHtml,
      'agents/pi/index.md': '# Pi in LeapMux\n',
      'agents/atlas/index.html': atlasPageHtml,
      'agents/atlas/index.md': '# Atlas in LeapMux\n',
      'agents/nova/index.html': novaPageHtml,
      'agents/nova/index.md': '# Nova in LeapMux\n',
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
    rmSync(join(publicDir, 'agents/nova/index.html'))
    rmSync(join(publicDir, 'agents/atlas/index.md'))
    writeFileSync(join(publicDir, 'agents/pi/index.html'), piPageHtml.replace('1 of 2</li>', '2 of 2</li>'))
    writeFileSync(join(publicDir, 'agents/index.html'), agentIndexHtml.replace('data-agent-provider-count>3<', 'data-agent-provider-count>4<'))
    expect(verifyAgentPages(publicDir, siteFeatures, siteChecklist)).toEqual([
      'agents/index.html: provider count 1 is "4", expected 3',
      'agents/pi/index.html: the page must state "Tested features that work: 1 of 2"',
      'agents/atlas/index.md: missing generated Markdown companion',
      'agents/nova/index.html: missing built HTML page',
    ])
  })
})
