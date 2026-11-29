'use strict'
const path = require('node:path')
const { execFileSync } = require('node:child_process')

const binaries = Object.freeze({
  'openim-rpc-auth': './cmd/openim-rpc/openim-rpc-auth',
  'openim-msggateway': './cmd/openim-msggateway',
})

function apply(checkout, version) {
  if (!['v3.8.3-patch.15', 'v3.8.3-patch.16'].includes(version)) {
    throw new Error(`Unsupported OpenIM mobile-session baseline: ${version}`)
  }
  for (const name of ['openim-v3.8.3-patch.15.patch', 'mobile-seat-canary.patch']) {
    const patch = path.join(__dirname, name)
    execFileSync('git', ['apply', '--check', patch], { cwd: checkout, stdio: 'inherit' })
    execFileSync('git', ['apply', patch], { cwd: checkout, stdio: 'inherit' })
  }
}

module.exports = { apply, binaries }
