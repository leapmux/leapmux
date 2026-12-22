// The checks of the coding agent feature matrix on the built site: the matrix page, the home page, and the agent pages.

import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { normalizeText, renderedText, sameText, withDocument } from './built-site.mjs'
import { markdownBlockTexts, markdownLinks, markdownText } from './matrix-markdown.mjs'

function noteMatches(node, source, removeLabel = false) {
  if (!node)
    return false
  const copy = node.cloneNode(true)
  if (removeLabel)
    copy.querySelector('strong')?.remove()
  const actualLinks = Array.from(copy.querySelectorAll('a'), link => link.getAttribute('href'))
  return sameText(renderedText(copy), markdownText(source))
    && JSON.stringify(actualLinks) === JSON.stringify(markdownLinks(source))
}

/** The features that the matrix of the website shows, in the order of the matrix. */
function publishedFeatures(features) {
  return features.features.filter(feature => feature.showInMatrix === true)
}

/** Count only the feature rows that the website publishes. */
export function codingAgentMatrixDimensions(features, checklist) {
  const featureCount = publishedFeatures(features).length
  return { features: featureCount, cells: featureCount * checklist.providerGroups.flat().length }
}

/** Check every element that carries one generated count against the number that the matrix gives. */
function generatedCountErrors(document, attribute, name, expected) {
  return Array.from(document.querySelectorAll(`[${attribute}]`)).flatMap((element, index) => {
    const actual = element.textContent.trim()
    return actual === expected
      ? []
      : [`${name} ${index + 1} is ${JSON.stringify(actual)}, expected ${expected}`]
  })
}

/** Check each published count against the complete source roster. */
function providerCountErrors(document, checklist) {
  const expected = String(checklist.providerGroups.flat().length)
  const errors = generatedCountErrors(document, 'data-agent-provider-count', 'provider count', expected)
  if (!document.querySelector('[data-agent-provider-count]'))
    errors.unshift('the page contains no generated provider count')
  return errors
}

/** Check a page that publishes the provider roster without the matrix. */
export function verifyCodingAgentProviderCount(html, checklist) {
  return withDocument(html, (document) => {
    return providerCountErrors(document, checklist)
  })
}

/** The published features in the order of the feature groups, which is the row order of an agent page. */
function featuresByGroup(features) {
  const published = publishedFeatures(features)
  return (features.groups ?? []).flatMap(group => published.filter(feature => feature.group === group.id))
}

/** The number of published features that work with one provider. */
function supportedFeatureCount(features, checklist, providerId) {
  return publishedFeatures(features)
    .filter(feature => checklist.cells[feature.id][providerId].support === 'supported')
    .length
}

/** Check that a rendered cell shows the state of its source cell, and the symbol of no other state. */
function showsSupportState(rendered, support, states) {
  const state = states.find(candidate => candidate.id === support)
  const image = rendered?.querySelector('[role="img"]')
  const otherSymbol = states.some(other => other !== state && rendered?.textContent?.includes(other.symbol))
  return Boolean(state) && image?.getAttribute('aria-label') === state.label && image.textContent?.trim() === state.symbol && !otherSymbol
}

/**
 * Check the agents that the hero states by name (`data-agent-named`, the `{named_agents}` placeholder of
 * data/home.yaml): each one is a provider of the matrix, under its own label without a final " CLI", and states no
 * name twice. Returns the errors and the number of named agents, which the count of the other agents leaves out.
 */
function namedAgentErrors(document, providers) {
  const errors = []
  const seen = new Set()
  const names = Array.from(document.querySelectorAll('[data-agent-named]'))
  for (const name of names) {
    const id = name.getAttribute('data-agent-named')
    const provider = providers.find(candidate => candidate.id === id)
    const expected = provider?.label.replace(/ CLI$/, '')
    if (!provider)
      errors.push(`the hero names the agent "${id}", which is no provider of the matrix`)
    else if (!sameText(name.textContent ?? '', expected))
      errors.push(`the hero names the agent "${id}" as "${normalizeText(name.textContent ?? '')}", not "${expected}"`)
    if (seen.has(id))
      errors.push(`the hero names the agent "${id}" twice`)
    seen.add(id)
  }
  return { errors, named: seen.size }
}

/**
 * Check the agent logos of the hero: the first providers of the matrix, in its order. Each logo
 * leads to the page of its agent on this site. A logo beside the headline that leads to the site
 * of another product sends a new visitor away before the first scroll.
 */
function heroAgentErrors(document, providers) {
  const links = Array.from(document.querySelectorAll('.lm-hero-agent-list a.lm-hero-agent'))
  if (links.length === 0)
    return ['the hero shows no agent logo']
  const errors = []
  if (links.length > providers.length)
    errors.push(`the hero shows ${links.length} agent logos, but the matrix has ${providers.length} providers`)
  for (const [index, link] of links.entries()) {
    const provider = providers[index]
    if (!provider)
      continue
    const label = `hero agent ${index + 1}`
    if (link.getAttribute('href') !== `/agents/${provider.id}/`)
      errors.push(`${label} must link to /agents/${provider.id}/`)
    if (link.querySelector('img:not(.lm-theme-dark)')?.getAttribute('src') !== provider.icon || !sameText(link.textContent ?? '', provider.label))
      errors.push(`${label} differs from ${provider.id}`)
    const darkIcon = link.querySelector('img.lm-theme-dark')
    if (darkIcon && darkIcon.getAttribute('src') !== `/icons/agents/dark/${provider.id}.svg`)
      errors.push(`${label} has a mismatched dark icon`)
  }
  // The hero states how many agents its logos leave out, unless the logos show every agent.
  const rest = Array.from(document.querySelectorAll('[data-agent-provider-rest-count]'))
  const expectedRest = Math.max(providers.length - links.length, 0)
  if (expectedRest === 0) {
    if (rest.length > 0)
      errors.push('the hero must not count more agents, because its logos show every agent')
  }
  else if (rest.length !== 1 || rest[0].textContent.trim() !== String(expectedRest)) {
    errors.push(`the hero must state once that ${expectedRest} more agents exist`)
  }
  else if (rest[0].closest('a')?.getAttribute('href') !== '/agents/') {
    errors.push('the count of the other agents must link to /agents/')
  }
  return errors
}

/**
 * Check the matrix excerpt of the landing page: its columns are the first providers of the matrix,
 * its rows are published features, and each cell shows the state of its source cell.
 */
function matrixExcerptErrors(document, features, checklist) {
  const excerpt = document.querySelector('.lm-matrix-excerpt')
  if (!excerpt)
    return ['the page contains no matrix excerpt']
  const providers = checklist.providerGroups.flat()
  const states = checklist.supportStates
  const published = new Map(publishedFeatures(features).map(feature => [feature.id, feature]))
  const errors = legendErrors(excerpt, states, '.lm-matrix-excerpt-legend').map(error => `matrix excerpt: ${error}`)

  const headers = Array.from(excerpt.querySelectorAll('thead th[data-provider]'))
  if (headers.length === 0)
    errors.push('the matrix excerpt has no provider column')
  for (const [index, header] of headers.entries()) {
    const provider = providers[index]
    const label = `matrix excerpt column ${index + 1}`
    if (!provider || header.getAttribute('data-provider') !== provider.id) {
      errors.push(`${label} must be the provider ${provider?.id ?? 'of no source row'}`)
      continue
    }
    const image = header.querySelector('img:not(.lm-theme-dark)')
    if (image?.getAttribute('alt') !== provider.label || image?.getAttribute('src') !== provider.icon)
      errors.push(`${label} has the wrong logo`)
    if (image?.closest('a')?.getAttribute('href') !== `/agents/${provider.id}/`)
      errors.push(`${label} must link to /agents/${provider.id}/`)
  }

  const rows = Array.from(excerpt.querySelectorAll('tbody tr[data-feature]'))
  if (rows.length === 0)
    errors.push('the matrix excerpt has no feature row')
  for (const row of rows) {
    const featureId = row.getAttribute('data-feature')
    const feature = published.get(featureId)
    if (!feature) {
      errors.push(`the matrix excerpt shows ${featureId}, which the matrix does not publish`)
      continue
    }
    const cells = Array.from(row.children)
    if (cells[0]?.tagName !== 'TH' || cells[0].getAttribute('scope') !== 'row' || !sameText(cells[0].textContent ?? '', feature.label))
      errors.push(`matrix excerpt row ${featureId} has a wrong row header`)
    if (cells.length - 1 !== headers.length)
      errors.push(`matrix excerpt row ${featureId} has ${cells.length - 1} cells, expected ${headers.length}`)
    for (const [index, header] of headers.entries()) {
      const providerId = header.getAttribute('data-provider')
      const cell = checklist.cells[featureId][providerId]
      // A column of an unknown provider has its own error above.
      if (cell && !showsSupportState(cells[index + 1], cell.support, states))
        errors.push(`the matrix excerpt has wrong support for ${providerId}/${featureId}`)
    }
  }
  return errors
}

/**
 * Check the landing page against the matrix: every count, the agent logos of the hero, and the matrix excerpt. A
 * caller that checks several pages builds `detailNotes` once and passes it to each check.
 */
export function verifyHomePage(html, features, checklist, detailNotes = detailNoteIndex(features, checklist)) {
  return withDocument(html, (document) => {
    const providers = checklist.providerGroups.flat()
    const { cells } = codingAgentMatrixDimensions(features, checklist)
    const named = namedAgentErrors(document, providers)
    return [
      ...providerCountErrors(document, checklist),
      ...named.errors,
      ...generatedCountErrors(document, 'data-agent-provider-more-count', 'count of the other providers', String(providers.length - named.named)),
      ...generatedCountErrors(document, 'data-agent-matrix-cell-count', 'matrix cell count', cells.toLocaleString('en-US')),
      ...heroAgentErrors(document, providers),
      ...matrixExcerptErrors(document, features, checklist),
      ...detailLeakErrors(document, detailNotes, '.lm-matrix-excerpt'),
    ]
  })
}

/** Check the index of the agent pages (/agents/): one card for each provider, with the number of features that work. */
export function verifyAgentIndex(html, features, checklist) {
  return withDocument(html, (document) => {
    const providers = checklist.providerGroups.flat()
    const total = codingAgentMatrixDimensions(features, checklist).features
    const errors = providerCountErrors(document, checklist)
    const cards = Array.from(document.querySelectorAll('.lm-agent-cards .lm-agent-card'))
    if (cards.length !== providers.length)
      errors.push(`expected ${providers.length} agent cards, found ${cards.length}`)
    for (const [index, provider] of providers.entries()) {
      const card = cards[index]
      if (!card)
        continue
      const label = `agent card ${index + 1}`
      if (card.getAttribute('data-agent') !== provider.id || card.getAttribute('href') !== `/agents/${provider.id}/`)
        errors.push(`${label} must be ${provider.id} and link to /agents/${provider.id}/`)
      if (!sameText(card.querySelector('.lm-agent-card-name')?.textContent ?? '', provider.label)
        || card.querySelector('img:not(.lm-theme-dark)')?.getAttribute('src') !== provider.icon) {
        errors.push(`${label} differs from ${provider.id}`)
      }
      const expected = `${supportedFeatureCount(features, checklist, provider.id)} of ${total} features`
      if (!sameText(card.querySelector('.lm-agent-card-count')?.textContent ?? '', expected))
        errors.push(`${label} must read ${JSON.stringify(expected)}`)
    }
    return errors
  })
}

/**
 * Check the page of one agent (/agents/<id>/) against the matrix: the number of features that
 * work, one row for each published feature with its state and its user note, the provider note,
 * and no detail note. `detailNotes` is the result of `detailNoteIndex`, which a caller that checks
 * many pages builds once.
 */
export function verifyAgentPage(html, provider, features, checklist, detailNotes = detailNoteIndex(features, checklist)) {
  return withDocument(html, (document) => {
    const content = document.querySelector('.lm-agent-page .content')
    if (!content)
      return ['the page has no agent content']
    const states = checklist.supportStates
    const rows = featuresByGroup(features)
    const errors = []
    if (!sameText(document.querySelector('.lm-agent-page h1')?.textContent ?? '', `${provider.label} in LeapMux`))
      errors.push(`the title must read ${JSON.stringify(`${provider.label} in LeapMux`)}`)
    const summary = `Tested features that work: ${supportedFeatureCount(features, checklist, provider.id)} of ${rows.length}`
    if (!normalizeText(content.textContent ?? '').includes(summary))
      errors.push(`the page must state ${JSON.stringify(summary)}`)

    const rendered = Array.from(content.querySelectorAll('table tbody tr'))
    if (rendered.length !== rows.length)
      errors.push(`expected ${rows.length} feature rows, found ${rendered.length}`)
    for (const [index, feature] of rows.entries()) {
      const cells = Array.from(rendered[index]?.children ?? [])
      if (cells.length === 0)
        continue
      const cell = checklist.cells[feature.id][provider.id]
      const state = states.find(candidate => candidate.id === cell.support)
      if (cells[0].querySelector('a')?.getAttribute('href') !== `/docs/reference/agent-feature-matrix/#feature-${feature.id}` || !sameText(cells[0].textContent ?? '', feature.label))
        errors.push(`feature row ${index + 1} must be ${feature.id}`)
      if (!state || !sameText(cells[1]?.textContent ?? '', `${state.symbol} ${state.label}`))
        errors.push(`wrong support for ${feature.id}`)
      const note = cell.userNote?.trim() ?? ''
      const noteIsRight = note
        ? noteMatches(cells[2], note)
        : normalizeText(cells[2]?.textContent ?? '') === ''
      if (!noteIsRight)
        errors.push(`the note of ${feature.id} differs from source`)
    }

    const providerNote = provider.userNote?.trim() ?? ''
    // The section starts with the user note of the matrix. The notes of site/data/agent_notes.yaml follow as a list.
    const notesHeading = Array.from(content.querySelectorAll('h2')).find(heading => sameText(heading.textContent ?? '', 'Good to know'))
    const firstBlock = notesHeading?.nextElementSibling
    if (providerNote && !noteMatches(firstBlock, providerNote))
      errors.push('the provider note differs from source')
    if (!providerNote && firstBlock?.tagName === 'P')
      errors.push('the page shows a provider note, but the provider has no user note')

    errors.push(...detailLeakErrors(document, detailNotes, '.lm-agent-page .content'))
    return errors
  })
}

/** Check the built agent pages: the index, and the HTML page and the Markdown export of each provider. */
export function verifyAgentPages(publicDir, features, checklist, detailNotes = detailNoteIndex(features, checklist)) {
  const indexPath = resolve(publicDir, 'agents/index.html')
  if (!existsSync(indexPath))
    return ['agents/index.html: missing built HTML page']
  const errors = verifyAgentIndex(readFileSync(indexPath, 'utf8'), features, checklist).map(error => `agents/index.html: ${error}`)
  for (const provider of checklist.providerGroups.flat()) {
    const rel = `agents/${provider.id}/index.html`
    const htmlPath = resolve(publicDir, rel)
    if (!existsSync(htmlPath)) {
      errors.push(`${rel}: missing built HTML page`)
      continue
    }
    errors.push(...verifyAgentPage(readFileSync(htmlPath, 'utf8'), provider, features, checklist, detailNotes).map(error => `${rel}: ${error}`))
    if (!existsSync(resolve(publicDir, `agents/${provider.id}/index.md`)))
      errors.push(`agents/${provider.id}/index.md: missing generated Markdown companion`)
  }
  return errors
}

/** Check the legend: one entry for each support state, with its symbol hidden from screen readers. */
function legendErrors(root, states, selector = '.feature-matrix-legend') {
  const legend = root.querySelector(selector)
  if (!legend)
    return ['the page contains no support legend']
  const entries = Array.from(legend.children)
  const errors = []
  // The legend sets list-style to none, and Safari then drops the implicit list role.
  if (legend.getAttribute('role') !== 'list')
    errors.push('the support legend must have the list role')
  if (entries.length !== states.length)
    errors.push(`expected ${states.length} legend entries, found ${entries.length}`)
  for (const [index, state] of states.entries()) {
    const entry = entries[index]
    if (!entry)
      continue
    const expected = `${state.symbol} ${state.label}`
    if (!sameText(entry.textContent ?? '', expected))
      errors.push(`legend entry ${index + 1} reads ${JSON.stringify(normalizeText(entry.textContent ?? ''))}, expected ${JSON.stringify(expected)}`)
    if (entry.querySelector('[aria-hidden="true"]')?.textContent?.trim() !== state.symbol)
      errors.push(`legend entry ${index + 1} must hide its symbol from assistive technology`)
  }
  return errors
}

/** A whole detail note shorter than this can occur on the page by chance. */
const MIN_NOTE_LENGTH = 15

/** A sentence or a paragraph of a detail note shorter than this can occur on the page by chance. */
const MIN_PIECE_LENGTH = 40

/** The elements that the `matrix` shortcode renders. The page prose around them belongs to the docs page. */
const MATRIX_ELEMENTS = '.feature-matrix-legend, .feature-matrix, .feature-matrix-definitions, .feature-matrix-notes'

/** The text of some nodes, read twice: with and without a space between inline elements. */
function textVariants(nodes) {
  return [
    normalizeText(nodes.map(node => node.textContent ?? '').join(' ')),
    normalizeText(nodes.map(renderedText).join(' ')),
  ]
}

/**
 * The pieces of a detail note that the matrix must not hold. The pieces are each paragraph and
 * each sentence of 40 characters or more, as the plain text of the Markdown, so that a page that
 * renders the note matches.
 */
function detailPieces(detail) {
  const paragraphs = markdownBlockTexts(detail).map(normalizeText).filter(Boolean)
  const sentences = paragraphs.flatMap(paragraph => paragraph.split(/(?<=[.!?])\s+/))
  return new Set([
    ...paragraphs,
    ...sentences,
  ].filter(text => text.length >= MIN_PIECE_LENGTH))
}

/**
 * The whole detail note, as the Markdown source (a page can print it unrendered) and as the plain
 * text of the Markdown. A whole note counts from 15 characters.
 */
function wholeDetailNotes(detail) {
  return new Set([
    normalizeText(detail),
    normalizeText(markdownText(detail)),
  ].filter(text => text.length >= MIN_NOTE_LENGTH))
}

/**
 * The detail notes of the matrix, prepared once for the leak check of every page: the whole notes
 * and the pieces of each note that no published text holds. Text that a published note or a
 * feature definition also holds does not count, because the page shows that text on purpose.
 */
export function detailNoteIndex(features, checklist) {
  const providers = checklist.providerGroups.flat()
  const userNotes = [
    ...providers.map(provider => provider.userNote),
    ...features.features.flatMap(feature => Object.values(checklist.cells[feature.id]).map(cell => cell.userNote)),
  ].filter(note => note?.trim())
  const publishedTexts = [
    ...userNotes.map(note => normalizeText(markdownText(note))),
    ...features.features.map(feature => normalizeText(feature.description)),
  ]
  const unpublished = texts => Array.from(texts).filter(text => !publishedTexts.some(published => published.includes(text)))
  const entry = (owner, detail) => typeof detail === 'string'
    ? [
        {
          owner,
          wholeNotes: unpublished(wholeDetailNotes(detail)),
          pieces: unpublished(detailPieces(detail)),
        },
      ]
    : []
  return [
    ...providers.flatMap(provider => entry(`provider ${provider.id}`, provider.detailNote)),
    ...features.features.flatMap(feature =>
      Object.entries(checklist.cells[feature.id]).flatMap(([providerId, cell]) => entry(`${providerId}/${feature.id}`, cell.detailNote))),
  ]
}

/**
 * Check that no detail note reaches the page. The website shows the user note only.
 *
 * - A whole note counts anywhere on the page.
 * - A paragraph or a sentence of 40 characters or more counts inside the elements that
 *   `generatedSelector` matches, so a copy that misses its last sentence is found. Those elements
 *   hold text that a template generates from the matrix. The prose around them is hand-written,
 *   and it can repeat a sentence of a detail note by design.
 *
 * The check reads each text with and without a space between inline elements, so markup cannot hide a leak.
 * `detailNotes` is the result of `detailNoteIndex`.
 */
function detailLeakErrors(document, detailNotes, generatedSelector) {
  const pageTexts = textVariants([document.body])
  const generatedTexts = textVariants(Array.from(document.querySelectorAll(generatedSelector)))
  const appearsIn = (texts, pieces) => pieces.some(piece => texts.some(text => text.includes(piece)))
  return detailNotes
    .filter(note => appearsIn(pageTexts, note.wholeNotes) || appearsIn(generatedTexts, note.pieces))
    .map(note => `detail note of ${note.owner} appears on the website`)
}

/**
 * Check the feature groups of one table: one body for each group, a row group header
 * with the group name, repeated logos on every group after the first, and each feature
 * row under its own group. The table head already shows the logos above the first group.
 */
function featureGroupErrors(table, tableNumber, providers, published, groups) {
  const expectedGroups = groups.filter(group => published.some(feature => feature.group === group.id))
  const bodies = Array.from(table.tBodies)
  if (bodies.length !== expectedGroups.length)
    return [`table ${tableNumber} has ${bodies.length} feature groups, expected ${expectedGroups.length}`]
  const errors = []
  for (const [index, group] of expectedGroups.entries()) {
    const label = `table ${tableNumber} group ${index + 1}`
    const body = bodies[index]
    const header = body.rows[0]
    if (!header?.classList.contains('feature-group-header')) {
      errors.push(`${label} has no group header`)
      continue
    }
    const nameCell = header.children[0]
    if (nameCell?.tagName !== 'TH' || nameCell.getAttribute('scope') !== 'rowgroup')
      errors.push(`${label} has no row group header`)
    const name = nameCell?.textContent ?? ''
    if (!sameText(name, group.label))
      errors.push(`${label} is named ${JSON.stringify(name.trim())}, expected ${JSON.stringify(group.label)}`)
    const logoCells = Array.from(header.children).slice(1)
    if (index === 0) {
      if (logoCells.length > 0)
        errors.push(`${label} header must not repeat the provider logos`)
      const span = Number(nameCell?.getAttribute('colspan') ?? 1)
      if (span !== providers.length + 1)
        errors.push(`${label} header spans ${span} columns, expected ${providers.length + 1}`)
    }
    else if (logoCells.length !== providers.length) {
      errors.push(`${label} header has ${logoCells.length} logos, expected ${providers.length}`)
    }
    else {
      for (const [providerIndex, provider] of providers.entries()) {
        const logo = `${label} header logo ${providerIndex + 1}`
        const cell = logoCells[providerIndex]
        const image = cell.querySelector('img')
        if (cell.getAttribute('aria-hidden') !== 'true')
          errors.push(`${logo} must be hidden from assistive technology`)
        if (cell.querySelector('a'))
          errors.push(`${logo} must not be a link`)
        if (image?.getAttribute('alt') !== '')
          errors.push(`${logo} must have an empty alt`)
        if (image?.getAttribute('src') !== provider.icon)
          errors.push(`${logo} has the wrong icon`)
        if (!sameText(cell.querySelector('.provider-hover-label')?.textContent ?? '', provider.label))
          errors.push(`${logo} has the wrong hover label`)
      }
    }
    const actual = Array.from(body.querySelectorAll('tr:not(.feature-group-header) > th[scope="row"] a'), link => link.getAttribute('href')?.replace(/^#feature-/, ''))
    const expected = published.filter(feature => feature.group === group.id).map(feature => feature.id)
    if (JSON.stringify(actual) !== JSON.stringify(expected))
      errors.push(`${label} holds rows [${actual.join(', ')}], expected [${expected.join(', ')}]`)
  }
  return errors
}

/** Check the final Hugo HTML against the two source JSON files. */
export function verifyCodingAgentSite(html, features, checklist, detailNotes = detailNoteIndex(features, checklist)) {
  return withDocument(html, (document) => {
    const errors = providerCountErrors(document, checklist)
    const groups = checklist.providerGroups
    const tables = Array.from(document.querySelectorAll('.feature-matrix table'))
    const providers = groups.flat()
    const published = publishedFeatures(features)
    const hiddenFeatures = features.features.filter(feature => feature.showInMatrix === false)
    const states = checklist.supportStates
    errors.push(...legendErrors(document, states))
    const tableNames = new Set()
    if (tables.length !== groups.length)
      errors.push(`expected ${groups.length} matrix tables, found ${tables.length}`)

    for (const [groupIndex, group] of groups.entries()) {
      const table = tables[groupIndex]
      if (!table)
        continue
      const labelledByIds = (table.getAttribute('aria-labelledby') ?? '').split(/\s+/)
      const labelledBy = labelledByIds.map(id => document.getElementById(id)?.textContent?.trim() ?? '').filter(Boolean).join(' ')
      const tableName = labelledBy || table.getAttribute('aria-label')?.trim() || table.querySelector('caption')?.textContent?.trim()
      if (!tableName)
        errors.push(`table ${groupIndex + 1} has no accessible name`)
      else if (tableNames.has(tableName))
        errors.push(`table ${groupIndex + 1} repeats accessible name ${tableName}`)
      else
        tableNames.add(tableName)
      // A group names a set of features on this page. The roster parts take another word.
      if (tableName && /\bgroup\b/i.test(tableName))
        errors.push(`table ${groupIndex + 1} names itself a group, but a group is a set of features`)
      const headers = Array.from(table.querySelectorAll('thead th')).slice(1)
      if (headers.length !== group.length)
        errors.push(`table ${groupIndex + 1} has ${headers.length} provider headers, expected ${group.length}`)
      for (const [providerIndex, provider] of group.entries()) {
        const image = headers[providerIndex]?.querySelector('img')
        if (image?.getAttribute('alt') !== provider.label || image?.getAttribute('src') !== provider.icon)
          errors.push(`table ${groupIndex + 1} has wrong header for ${provider.id}`)
        if (image?.closest('a')?.getAttribute('href') !== provider.url)
          errors.push(`table ${groupIndex + 1} has wrong provider URL for ${provider.id}`)
        if (!sameText(image?.closest('a')?.querySelector('.provider-hover-label')?.textContent ?? '', provider.label))
          errors.push(`table ${groupIndex + 1} has no hover label for ${provider.id}`)
        if (provider.userNote && !headers[providerIndex]?.querySelector(`a[href="#note-provider-${provider.id}"]`))
          errors.push(`table ${groupIndex + 1} omits the provider note for ${provider.id}`)
      }
      errors.push(...featureGroupErrors(table, groupIndex + 1, group, published, features.groups ?? []))
      const rows = Array.from(table.querySelectorAll('tbody tr:not(.feature-group-header)'))
      if (rows.length !== published.length)
        errors.push(`table ${groupIndex + 1} has ${rows.length} feature rows, expected ${published.length}`)
      for (const [featureIndex, feature] of published.entries()) {
        const cells = Array.from(rows[featureIndex]?.children ?? [])
        if (cells[0]?.tagName !== 'TH' || cells[0].getAttribute('scope') !== 'row')
          errors.push(`table ${groupIndex + 1} has no row header for ${feature.id}`)
        if (!sameText(cells[0]?.textContent ?? '', feature.label))
          errors.push(`table ${groupIndex + 1} has wrong label for ${feature.id}`)
        for (const [providerIndex, provider] of group.entries()) {
          const cell = checklist.cells[feature.id][provider.id]
          const rendered = cells[providerIndex + 1]
          const state = states.find(candidate => candidate.id === cell.support)
          if (!showsSupportState(rendered, cell.support, states))
            errors.push(`table ${groupIndex + 1} has wrong support for ${provider.id}/${feature.id}`)
          const noteLink = rendered?.querySelector(`a[href="#note-${provider.id}-${feature.id}"]`)
          if (cell.userNote?.trim()) {
            if (!noteLink)
              errors.push(`table ${groupIndex + 1} omits the cell note for ${provider.id}/${feature.id}`)
            const note = document.getElementById(`note-${provider.id}-${feature.id}`)
            if (!noteMatches(note, cell.userNote, true))
              errors.push(`cell note for ${provider.id}/${feature.id} differs from source`)
            // The label names the state in words elsewhere, so a screen reader must skip the emoji.
            if (note?.querySelector('strong > [aria-hidden="true"]')?.textContent?.trim() !== state?.symbol)
              errors.push(`note label of ${provider.id}/${feature.id} must hide the symbol of its state from assistive technology`)
          }
          else {
            if (noteLink)
              errors.push(`table ${groupIndex + 1} links a note for ${provider.id}/${feature.id} that has no user note`)
            if (document.getElementById(`note-${provider.id}-${feature.id}`))
              errors.push(`cell note for ${provider.id}/${feature.id} appears on the website, but the cell has no user note`)
          }
        }
      }
    }

    const logos = Array.from(document.querySelectorAll('.provider-logos img:not(.lm-theme-dark)'))
    if (logos.length !== providers.length)
      errors.push(`expected ${providers.length} provider logos, found ${logos.length}`)
    for (const [index, provider] of providers.entries()) {
      const logo = logos[index]
      if (logo?.getAttribute('alt') !== provider.label || logo?.getAttribute('src') !== provider.icon)
        errors.push(`provider logo ${index + 1} differs from ${provider.id}`)
      if (logo?.closest('a')?.getAttribute('href') !== `/agents/${provider.id}/`)
        errors.push(`provider logo ${index + 1} has the wrong URL`)
      if (!sameText(logo?.closest('a')?.querySelector('.provider-hover-label')?.textContent ?? '', provider.label))
        errors.push(`provider logo ${index + 1} has no hover label`)
    }

    const definitions = document.querySelectorAll('.feature-matrix-definitions dt')
    if (definitions.length !== published.length)
      errors.push(`expected ${published.length} feature definitions, found ${definitions.length}`)
    for (const feature of published) {
      const definition = document.getElementById(`feature-${feature.id}`)
      if (!definition || !sameText(definition.nextElementSibling?.textContent ?? '', feature.description))
        errors.push(`feature ${feature.id} lacks its exact description`)
    }
    for (const feature of hiddenFeatures) {
      if (document.getElementById(`feature-${feature.id}`))
        errors.push(`hidden feature ${feature.id} appears in feature definitions`)
      for (const provider of providers) {
        if (document.getElementById(`note-${provider.id}-${feature.id}`))
          errors.push(`hidden cell note for ${provider.id}/${feature.id} appears on the website`)
      }
    }
    for (const provider of providers) {
      if (!provider.userNote)
        continue
      const note = document.getElementById(`note-provider-${provider.id}`)
      if (!noteMatches(note, provider.userNote, true))
        errors.push(`provider note for ${provider.id} differs from source`)
    }
    errors.push(...detailLeakErrors(document, detailNotes, MATRIX_ELEMENTS))
    for (const link of document.querySelectorAll('.feature-matrix a[href^="#note-"]')) {
      const target = link.getAttribute('href')?.slice(1)
      if (!target || !document.getElementById(target))
        errors.push(`matrix note link has no target: ${target}`)
    }
    return errors
  })
}

/**
 * The built pages that must state the number of supported agents through the agent-provider-count shortcode. A page
 * that drops the shortcode for a written number fails, because only the shortcode follows the matrix. A test keeps
 * this list equal to the pages whose source uses the shortcode.
 */
export const PROVIDER_COUNT_PAGES = [
  'agents',
  'compare',
  'compare/cmux',
  'compare/herdr',
  'compare/orca',
  'compare/paseo',
  'compare/t3-code',
  'docs/agents',
  'docs/getting-started/introduction',
  'docs/getting-started/migrating',
  'docs/reference/faq',
  'docs/reference/glossary',
  'docs/reference/agent-feature-matrix',
  'download',
]
