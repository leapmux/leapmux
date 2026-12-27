import { fileURLToPath } from 'node:url'
import { vanillaExtractPlugin } from '@vanilla-extract/vite-plugin'
import { createServer } from 'vite'
import solid from 'vite-plugin-solid'

/** Serve the Agents diagnostics panel with read-only sample data. */
export async function startAgentsMedia() {
  const fixture = fileURLToPath(new URL('./siteAgentsFixture.ts', import.meta.url))
  const server = await createServer({
    configFile: false,
    optimizeDeps: {
      entries: ['scripts/siteAgentsPanels.tsx'],
    },
    root: fileURLToPath(new URL('..', import.meta.url)),
    resolve: {
      tsconfigPaths: true,
      alias: {
        '~/api/workerRpc': fixture,
        '~/components/shell/UserMenuState': fixture,
        '~/context/AuthContext': fixture,
        '~/lib/listAllWorkers': fixture,
        '~/stores/workerInfo.store': fixture,
      },
    },
    plugins: [
      vanillaExtractPlugin(),
      solid({ hot: false }),
      {
        name: 'agents-media',
        configureServer(vite) {
          vite.middlewares.use((req, res, next) => {
            if (!req.url?.startsWith('/agents-view?'))
              return next()
            res.setHeader('Content-Type', 'text/html')
            res.end('<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"></head><body><script type="module" src="/scripts/siteAgentsPanels.tsx"></script></body></html>')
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
    throw new Error('The agents preview server has no listening port.')
  }
  return {
    url: `http://127.0.0.1:${address.port}/agents-view`,
    close: () => server.close(),
  }
}
