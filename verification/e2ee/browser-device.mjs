import { once } from 'node:events'
import { createServer } from 'node:http'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright-core'

// Reuse the repository's esbuild. Serve only the prototype on a local secure context.
const frontend = createRequire(new URL('../../IM-APP-fronend/package.json', import.meta.url))
const entry = fileURLToPath(new URL('mls.mjs', import.meta.url))

export async function startBrowser(context, executablePath) {
  const { build } = frontend('esbuild')
  const { outputFiles: [bundle] } = await build({
    entryPoints: [entry], bundle: true, platform: 'browser', format: 'esm', target: 'es2022', write: false,
  })
  const server = createServer((request, response) => {
    if (request.url === '/mls.js') {
      response.writeHead(200, { 'Content-Type': 'text/javascript' }).end(bundle.contents)
    } else if (request.url === '/') {
      response.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end('<title>MLS interop probe</title>')
    } else {
      response.writeHead(404).end()
    }
  })
  context.after(() => new Promise(resolve => {
    server.close(resolve)
    server.closeAllConnections()
  }))
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')

  const browser = await chromium.launch({ executablePath })
  context.after(() => browser.close())
  const page = await browser.newPage()
  await page.goto(`http://127.0.0.1:${server.address().port}/`)

  return async identity => {
    const keyPackage = await page.evaluate(async id => {
      const { createDevice } = await import('/mls.js')
      window.mlsDevice = await createDevice(id)
      return window.mlsDevice.keyPackage
    }, identity)
    const call = (method, ...args) => page.evaluate(({ method, args }) => window.mlsDevice[method](...args), { method, args })
    return {
      keyPackage,
      start: () => call('start'),
      invite: keyPackages => call('invite', keyPackages),
      join: welcome => call('join', welcome),
      send: (conversation, message, text, policy) => call('send', conversation, message, text, policy),
      receive: (conversation, envelope) => call('receive', conversation, envelope),
    }
  }
}
