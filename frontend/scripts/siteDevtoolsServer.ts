import { fileURLToPath } from 'node:url'
import { vanillaExtractPlugin } from '@vanilla-extract/vite-plugin'
import { createServer } from 'vite'
import solid from 'vite-plugin-solid'

/** Serve the setup flow with read-only sample data. The product controller owns navigation and focus. */
export async function startDevtoolsMedia() {
  const fixture = fileURLToPath(new URL('./siteDevtoolsFixture.ts', import.meta.url))
  const server = await createServer({
    configFile: false,
    // Vite cannot discover the script in the dynamically served HTML before the first request.
    optimizeDeps: {
      entries: ['scripts/siteDevtoolsPanels.tsx'],
    },
    root: fileURLToPath(new URL('..', import.meta.url)),
    resolve: {
      tsconfigPaths: true,
      alias: {
        '~/api/devtools': fixture,
        '~/context/AuthContext': fixture,
        '~/stores/workerInfo.store': fixture,
      },
    },
    plugins: [
      vanillaExtractPlugin(),
      solid({ hot: false }),
      {
        name: 'devtools-media',
        configureServer(vite) {
          vite.middlewares.use((req, res, next) => {
            if (!req.url?.startsWith('/setup-view?'))
              return next()
            res.setHeader('Content-Type', 'text/html')
            res.end('<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head><body><script type="module" src="/scripts/siteDevtoolsPanels.tsx"></script></body></html>')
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
    throw new Error('The developer tools preview server has no listening port.')
  }
  return {
    url: `http://127.0.0.1:${address.port}/setup-view`,
    close: () => server.close(),
  }
}
