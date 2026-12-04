import { fileURLToPath } from 'node:url'
import { vanillaExtractPlugin } from '@vanilla-extract/vite-plugin'
import { createServer } from 'vite'
import solid from 'vite-plugin-solid'

/** Serve the setup flow with read-only sample data. The product controller owns navigation and focus. */
export async function startDeveloperToolsMedia() {
  const fixture = fileURLToPath(new URL('./siteDeveloperToolsFixture.ts', import.meta.url))
  const server = await createServer({
    configFile: false,
    root: fileURLToPath(new URL('..', import.meta.url)),
    resolve: {
      tsconfigPaths: true,
      alias: {
        '~/api/developerTools': fixture,
        '~/context/AuthContext': fixture,
        '~/lib/developerToolsReceipts': fixture,
      },
    },
    plugins: [
      vanillaExtractPlugin(),
      solid({ hot: false }),
      {
        name: 'developer-tools-media',
        configureServer(vite) {
          vite.middlewares.use((req, res, next) => {
            if (!req.url?.startsWith('/setup-view?'))
              return next()
            res.setHeader('Content-Type', 'text/html')
            res.end('<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head><body><script type="module" src="/scripts/siteDeveloperToolsPanels.tsx"></script></body></html>')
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
