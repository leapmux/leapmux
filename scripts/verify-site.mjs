// Verifies the built site in site/public against its sources. `task site` runs it after the build. Each concern
// lives in its own module beside this one (see site/README.md, "Verification"), and this entry runs them all and
// prints each error.

import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import process from 'node:process'
import { createSiteRouteIndex, ROOT, splitSiteHref } from './built-site.mjs'
import { collectSiteTips, SITE_BASE_URL } from './generate-tips.mjs'
import { readCodingAgentMatrix } from './validate-coding-agent-matrix.mjs'
import { verifySiteMermaidDiagrams } from './verify-site-diagrams.mjs'
import { faviconLinkErrors, verifySiteFavicons } from './verify-site-favicons.mjs'
import { codingAgentMatrixDimensions, detailNoteIndex, PROVIDER_COUNT_PAGES, verifyAgentPages, verifyCodingAgentProviderCount, verifyCodingAgentSite, verifyHomePage } from './verify-site-matrix.mjs'
import { posterPreloadErrors, verifyBuiltSiteArtifacts, verifyChangelogCommitRanges, verifyInternalAnchors, verifyReverseProxySamples } from './verify-site-pages.mjs'
import { readReleaseManifest, verifyReleaseLinks } from './verify-site-releases.mjs'
import { verifySecurityTxt } from './verify-site-security.mjs'
import { providerIconThemeErrors, tabStyleErrors, verifyCalloutClasses, verifyDarkGrayRamp, verifyDesignTokens, verifyDiagramPalette, verifySiteGrays, verifyThemeColors } from './verify-site-theme.mjs'

if (import.meta.main) {
  const { features, checklist } = readCodingAgentMatrix()
  const publicDir = resolve(ROOT, 'site/public')
  const html = readFileSync(resolve(publicDir, 'docs/reference/agent-feature-matrix/index.html'), 'utf8')
  // The leak check of three page kinds reads one index: building it scans every detail note against every published text.
  const detailNotes = detailNoteIndex(features, checklist)
  const errors = verifyCodingAgentSite(html, features, checklist, detailNotes)
  errors.push(...providerIconThemeErrors(html, publicDir))
  const tabsPage = 'docs/getting-started/installation'
  errors.push(...tabStyleErrors(readFileSync(resolve(publicDir, tabsPage, 'index.html'), 'utf8'), publicDir).map(error => `${tabsPage}: ${error}`))
  for (const page of PROVIDER_COUNT_PAGES) {
    const pageHTML = readFileSync(resolve(publicDir, `${page}/index.html`), 'utf8')
    errors.push(...verifyCodingAgentProviderCount(pageHTML, checklist).map(error => `${page}: ${error}`))
  }
  const homeHTML = readFileSync(resolve(publicDir, 'index.html'), 'utf8')
  errors.push(...verifyHomePage(homeHTML, features, checklist, detailNotes).map(error => `home: ${error}`))
  errors.push(...posterPreloadErrors(homeHTML).map(error => `home: ${error}`))
  if (existsSync(resolve(publicDir, 'favicon.ico')))
    errors.push(...faviconLinkErrors(homeHTML, readFileSync(resolve(publicDir, 'favicon.ico'))))
  errors.push(...verifyAgentPages(publicDir, features, checklist, detailNotes))
  errors.push(...verifyReleaseLinks(publicDir, readReleaseManifest(ROOT)))
  errors.push(...verifySecurityTxt(publicDir))
  const theme = JSON.parse(readFileSync(resolve(ROOT, 'contracts/theme-default.json'), 'utf8'))
  const designTokens = JSON.parse(readFileSync(resolve(ROOT, 'contracts/design-tokens.json'), 'utf8'))
  errors.push(...verifySiteFavicons(publicDir, theme))
  errors.push(...verifyThemeColors(publicDir, theme))
  errors.push(...verifySiteGrays(publicDir, theme))
  errors.push(...verifyDesignTokens(publicDir, designTokens))
  errors.push(...verifyDiagramPalette(publicDir, theme, designTokens))
  errors.push(...verifyDarkGrayRamp(publicDir, theme))
  errors.push(...verifyCalloutClasses(publicDir))
  errors.push(...verifyBuiltSiteArtifacts(publicDir, checklist))
  errors.push(...verifyChangelogCommitRanges(publicDir, resolve(ROOT, 'site/data/changelog.yaml')))
  errors.push(...verifyReverseProxySamples(resolve(ROOT, 'site/content/docs/self-hosting/reverse-proxy')))
  const siteIndex = createSiteRouteIndex(publicDir)
  errors.push(...verifyInternalAnchors(publicDir, { siteIndex }))
  for (const tip of collectSiteTips()) {
    if (!tip.url.startsWith(`${SITE_BASE_URL}/`)) {
      errors.push(`${tip.source}: tip URL ${tip.url} does not start with ${SITE_BASE_URL}/`)
      continue
    }
    const { rawPath, fragment } = splitSiteHref(tip.url.slice(SITE_BASE_URL.length))
    const ids = siteIndex.getPageDomIds(rawPath)
    if (!ids) {
      errors.push(`${tip.source}: tip target route ${rawPath} does not exist in built site`)
      continue
    }
    if (fragment && !ids.has(fragment))
      errors.push(`${tip.source}: tip target anchor #${fragment} not found on ${rawPath}`)
  }
  const diagramMetadataPath = resolve(ROOT, 'site/data/generated/mermaid_diagrams.json')
  let diagramMetadata = { registeredTypes: [], dimensions: undefined }
  if (!existsSync(diagramMetadataPath))
    errors.push('site/data/generated/mermaid_diagrams.json: missing generated Mermaid diagram metadata')
  else
    diagramMetadata = JSON.parse(readFileSync(diagramMetadataPath, 'utf8'))
  errors.push(...await verifySiteMermaidDiagrams(publicDir, { ...diagramMetadata, siteIndex }))
  for (const error of errors)
    console.error(error)
  if (errors.length) {
    process.exitCode = 1
  }
  else {
    const dimensions = codingAgentMatrixDimensions(features, checklist)
    console.log(`Verified ${dimensions.features} rendered features, ${dimensions.cells} matrix cells, ${checklist.providerGroups.flat().length} agent pages, release links, theme colors, themed provider icons, the favicon set, Markdown endpoints, and Pagefind index.`)
  }
}
