import { fileURLToPath } from 'node:url'
import { vanillaExtractPlugin } from '@vanilla-extract/vite-plugin'
import { createServer } from 'vite'
import solid from 'vite-plugin-solid'

export interface StandalonePanelMediaOptions {
  /** Plugin name and error label, e.g. 'agents' or 'devtools'. */
  name: string
  /** Fixture module path relative to this script directory, e.g. './siteAgentsFixture.ts'. */
  fixtureFile: string
  /** Module aliases redirected to `fixtureFile`. */
  aliasedModules: readonly string[]
  /** Browser entry script relative to `frontend/`, e.g. 'scripts/siteAgentsPanels.tsx'. */
  entryScript: string
  /** Request path prefix served with the bootstrap HTML, e.g. '/agents-view'. */
  routePath: string
}

/**
 * Serve a standalone Preferences panel with read-only fixture data on a local
 * ephemeral Vite port so Playwright can capture deterministic light/dark shots.
 */
export async function startStandalonePanelMedia(opts: StandalonePanelMediaOptions) {
  const fixture = fileURLToPath(new URL(opts.fixtureFile, import.meta.url))
  const alias: Record<string, string> = {}
  for (const mod of opts.aliasedModules)
    alias[mod] = fixture

  const server = await createServer({
    configFile: false,
    // Vite cannot discover the script in the dynamically served HTML before the first request.
    optimizeDeps: {
      entries: [opts.entryScript],
    },
    root: fileURLToPath(new URL('..', import.meta.url)),
    resolve: {
      tsconfigPaths: true,
      alias,
    },
    plugins: [
      vanillaExtractPlugin(),
      solid({ hot: false }),
      {
        name: `${opts.name}-media`,
        configureServer(vite) {
          vite.middlewares.use((req, res, next) => {
            if (!req.url?.startsWith(`${opts.routePath}?`))
              return next()
            res.setHeader('Content-Type', 'text/html')
            res.end(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head><body><script type="module" src="/${opts.entryScript}"></script></body></html>`)
          })
        },
      },
    ],
    server: { host: '127.0.0.1', port: 0, hmr: false },
  })
  await server.listen()
  const address = server.httpServer?.address()
  if (!address || typeof address === 'string') {
    await server.close()
    throw new Error(`The ${opts.name} preview server has no listening port.`)
  }
  return {
    url: `http://127.0.0.1:${address.port}${opts.routePath}`,
    close: () => server.close(),
  }
}
