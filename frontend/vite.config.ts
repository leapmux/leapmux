import type { RolldownConfig } from 'nitro/types'
import { createRequire } from 'node:module'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { solidStart } from '@solidjs/start/config'
import { vanillaExtractPlugin } from '@vanilla-extract/vite-plugin'
import { nitro } from 'nitro/vite'
import { defineConfig } from 'vite'
import { pierreShikiStubPlugin } from './scripts/pierreShikiStub.ts'
import { noWorkerEntryBackImportPlugin } from './scripts/workerEntryBackImportGuard.ts'
import { VITE_SOURCE_DIRECTORIES } from './viteAssetAccess.ts'

const require = createRequire(import.meta.url)

// Force the DOM-free build of decode-named-character-reference (a micromark/
// remark-parse dependency used by the markdown pipeline). Its `browser` export
// condition resolves to index.dom.js, which calls `document.createElement` at
// module load -- fine on the main thread, but a `ReferenceError: document is not
// defined` inside the markdown render worker (markdownWorker.ts), which has no DOM.
// The default `index.js` is a lookup-table implementation that works in both, so
// alias the bare specifier to its resolved path (the package exposes no `./index.js`
// subpath to import directly).
const decodeNamedCharacterReferenceNodeBuild = require.resolve('decode-named-character-reference')

// `@pierre/diffs` dynamically imports Shiki (`shiki/*`) and upstream theme
// catalogs (`@pierre/theming/themes`, `@pierre/highlights/themes/loader`), plus
// the default `@pierre/highlights` entry (which embeds a 530 KB base64 WASM
// copy and all upstream themes). LeapMux pins `preferredHighlighter: 'highlights'`,
// registers every supported theme via `registerCustomTheme(..., 'zed')`, and
// initializes `@pierre/highlights/core` from the single shared `.wasm` asset.
// Replacing those specifiers keeps ~28 MB of dead non-map chunks (~58 MB with
// sourcemaps) out of `pierreDiffsWorker` and Go's embedded frontend assets.
const disabledShikiStub = fileURLToPath(new URL('./src/lib/disabledShikiStub.ts', import.meta.url))
const pierreShikiStub = () => pierreShikiStubPlugin(disabledShikiStub)
const highlightsCoreEntry = require.resolve('@pierre/highlights/core')

// CI, Docker and the release pipeline compress the assets. Every other build skips it.
const compressAssets = process.env.LEAPMUX_COMPRESS_ASSETS === 'true' || process.env.CI === 'true'

export default defineConfig({
  // The hooks that the E2E suite uses exist only in a build that asks for them, so an
  // app that a user builds from source has none. Rolldown drops the code behind a false
  // constant. `envPrefix` alone would supply the string 'false', which is a true
  // condition.
  define: {
    'import.meta.env.LEAPMUX_TEST_HOOKS': JSON.stringify(process.env.LEAPMUX_TEST_HOOKS === 'true'),
  },
  // 4096 kB: the (app) chunk (the whole one-route SPA) and lazy syntax/diff
  // chunks legitimately exceed the 500 kB default. The one-route SPA has no
  // route boundaries to split along, so the default limit only reports noise.
  build: {
    sourcemap: true,
    chunkSizeWarningLimit: 4096,
    rolldownOptions: {
      output: {
        codeSplitting: {
          // Every Lucide icon has a dynamic entry in the Worker picker. Combine
          // the icons the app also imports so startup never requests each one.
          groups: [{
            name: 'lucide-shared',
            test: /lucide-solid[\\/]dist[\\/][^\\/]+[\\/]icons[\\/]/,
            minShareCount: 2,
          }],
        },
      },
    },
  },
  // The preview Worker loads QuickJS only after Run, via a separate ESM chunk.
  // Reject any worker chunk that imports back from its own entry chunk
  // (WebKit Bug #324459 evaluates module worker entries twice in Safari / WKWebView).
  worker: {
    format: 'es',
    plugins: () => [
      pierreShikiStub(),
      noWorkerEntryBackImportPlugin(),
    ],
  },
  plugins: [
    pierreShikiStub(),
    vanillaExtractPlugin({ identifiers: 'debug' }),
    solidStart({ ssr: false }),
    nitro({
      // The hub embeds .output/public and serves it with spautil, so the
      // production build is static files and runs no server of its own.
      preset: 'static',
      prerender: {
        // The one-route SPA has one document. spautil answers every route
        // path with this index.html, and the client router takes over.
        routes: ['/'],
        // The static preset crawls by default. The shell links only to
        // files, so crawling finds nothing and only costs build time.
        crawlLinks: false,
        // Without this flag, a shell that throws while rendering still
        // builds green with no index.html, and the hub then has no page to
        // serve for any route.
        failOnError: true,
      },
      hooks: {
        // Nitro splits the packages of its prerender server with a chunk group
        // that has no `debugName`, and Rolldown prints a warning for it. An
        // option cannot set the name, because Nitro puts its own groups first.
        // `inlineDynamicImports` removes the group, but the prerender then fails
        // with status 503.
        'rollup:before': (_nitro, config: RolldownConfig) => {
          const splitting = config.output?.codeSplitting
          if (typeof splitting === 'object') {
            for (const group of splitting.groups ?? [])
              group.debugName ??= 'nitro-packages'
          }
        },
      },
      // spautil serves precompressed .br and .gz siblings when present and
      // falls back to uncompressed files otherwise. Skip expensive Brotli/gzip
      // precompression on local dev builds unless LEAPMUX_COMPRESS_ASSETS=true
      // (CI and Docker builds always enable it).
      compressPublicAssets: compressAssets
        ? { gzip: true, brotli: true }
        : false,
    }),
  ],
  envPrefix: ['VITE_', 'LEAPMUX_'],
  resolve: {
    // Maps tsconfig.json's `paths` for Vite, so a mapping is declared once
    // for tsc, Vite and vitest rather than three times over. SolidStart's
    // `solid-start:app-root-alias` plugin resolves `~` to `src` before Vite
    // reads this option, so today `~` resolves through SolidStart here and
    // through this option under vitest. A second entry in `paths` would need
    // this option in both.
    tsconfigPaths: true,
    alias: [
      // See decodeNamedCharacterReferenceNodeBuild above: keep the markdown
      // worker from importing the document-dependent browser build.
      { find: 'decode-named-character-reference', replacement: decodeNamedCharacterReferenceNodeBuild },
      // See highlightsCoreEntry above: keep the duplicate base64 WASM out of
      // both client and worker bundles.
      { find: /^@pierre\/highlights$/, replacement: highlightsCoreEntry },
    ],
  },
  optimizeDeps: {
    rolldownOptions: {
      plugins: [
        pierreShikiStub(),
      ],
    },
    include: [
      // Pierre syntax highlighting and diff rendering — deep sub-path imports
      // that the initial dep scan can miss because they live behind lazy routes.
      '@pierre/diffs',
      '@pierre/diffs/worker',
      '@pierre/highlights/core',
      '@pierre/highlights/themes/github-dark',
      '@pierre/highlights/themes/github-light',
      // Milkdown markdown editor
      '@milkdown/core',
      '@milkdown/ctx',
      '@milkdown/plugin-clipboard',
      '@milkdown/plugin-history',
      '@milkdown/plugin-listener',
      '@milkdown/preset-commonmark',
      '@milkdown/preset-gfm',
      '@milkdown/prose/commands',
      '@milkdown/prose/inputrules',
      '@milkdown/prose/model',
      '@milkdown/prose/schema-list',
      '@milkdown/prose/state',
      '@milkdown/prose/transform',
      '@milkdown/prose/view',
      '@milkdown/utils',
      // Remark / Rehype / Unified markdown pipeline
      'mdast-util-to-markdown',
      'mdast-util-to-markdown-cjk-friendly/phrasing',
      'micromark-extension-cjk-friendly',
      'micromark-extension-cjk-friendly-gfm-strikethrough',
      'parse5',
      'rehype-stringify',
      'remark-gfm',
      'remark-parse',
      'remark-rehype',
      'remark-stringify',
      'unified',
      'unist-util-visit',
      // Terminal
      '@xterm/xterm',
      '@xterm/addon-fit',
      '@xterm/addon-serialize',
      '@xterm/addon-webgl',
      // Protobuf / ConnectRPC
      '@bufbuild/protobuf',
      '@bufbuild/protobuf/codegenv2',
      '@bufbuild/protobuf/wire',
      '@bufbuild/protobuf/wkt',
      '@connectrpc/connect',
      '@connectrpc/connect-web',
      // Encryption
      '@noble/ciphers/chacha.js',
      '@noble/curves/ed25519.js',
      '@noble/hashes/blake2.js',
      '@noble/hashes/hmac.js',
      '@noble/hashes/legacy.js',
      '@noble/hashes/sha2.js',
      '@noble/hashes/utils.js',
      '@noble/post-quantum/ml-kem.js',
      '@noble/post-quantum/slh-dsa.js',
      // Charts — loaded behind a lazy dynamic import boundary; pre-bundle all
      // subpaths so Vite does not re-optimize mid-session and trigger a reload.
      '@tanstack/charts',
      '@tanstack/charts/adapter/renderer',
      '@tanstack/charts/crosshair',
      '@tanstack/charts/motion',
      '@tanstack/charts/polar',
      '@tanstack/charts/scales/band',
      '@tanstack/charts/scales/linear',
      '@tanstack/charts/scales/point',
      '@tanstack/charts/svg',
      '@tanstack/charts/svg/renderer',
      '@tanstack/charts/tooltip',
      '@tanstack/charts/tooltip/portal',
      'd3-shape',
      // Persistence (IndexedDB). Reached through lazily-imported render-cache
      // paths, so the initial dep scan can miss it and re-optimize
      // mid-session, which costs a full page reload. Its `exports` map also
      // carries development and production conditions; pre-bundling pins one.
      'dexie',
      // UI / misc
      '@cfworker/json-schema',
      '@knadh/oat/oat.min.js',
      '@panzoom/panzoom',
      '@simplewebauthn/browser',
      '@tauri-apps/api/core',
      '@tauri-apps/api/dpi',
      '@tauri-apps/api/event',
      '@tauri-apps/api/webviewWindow',
      '@tauri-apps/api/window',
      '@tauri-apps/plugin-clipboard-manager',
      '@tauri-apps/plugin-notification',
      '@tauri-apps/plugin-opener',
      'diff',
      'fracturedjsonjs',
      'fzstd',
      'nanoid',
      'source-map-js',
      'tinykeys',
    ],
  },
  server: {
    fs: { allow: VITE_SOURCE_DIRECTORIES },
    proxy: {
      '/leapmux.v1': {
        target: process.env.LEAPMUX_HUB_URL || 'http://localhost:4327',
        changeOrigin: true,
      },
    },
  },
})
