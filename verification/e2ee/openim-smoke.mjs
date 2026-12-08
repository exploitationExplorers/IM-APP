import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { createDevice } from './mls.mjs'

if (!process.env.E2EE_OPENIM_TEST_SECRET) {
  throw new Error('Set E2EE_OPENIM_TEST_SECRET for your disposable local OpenIM')
}

const sender = randomBytes(16).toString('hex')
const recipient = randomBytes(16).toString('hex')
const conversationId = `si_${[sender, recipient].sort().join('_')}`
const messageId = randomBytes(16).toString('hex')
const policy = { transcriptHash: '3'.repeat(64), policyRevision: 1 }
const text = 'MLS 历史读取测试'
const alice = await createDevice(sender)
const bob = await createDevice(recipient)
await alice.start()
const { welcome } = await alice.invite([bob.keyPackage])
await bob.join(welcome)
const envelope = await alice.send(conversationId, messageId, text, policy)

const result = spawnSync('go', ['run', './cmd/verify-e2ee-transport'], {
  cwd: new URL('../../IM-APP-server/', import.meta.url),
  input: JSON.stringify({ sender, recipient, envelope }),
  encoding: 'utf-8',
  timeout: 120_000,
})
if (result.error) throw result.error
if (result.status !== 0) throw new Error(result.stderr.trim() || `OpenIM probe exited with status ${result.status}`)

const history = JSON.parse(result.stdout)
const encryptedMessage = history.find(message => message.clientMsgId === messageId)
const ordinaryMessage = history.find(message => message.clientMsgId === 'e2ee-smoke-text')
assert.equal(encryptedMessage?.contentType, 110)
assert.equal(encryptedMessage.serialized.includes(text), false)
const persistedData = JSON.parse(encryptedMessage.serialized).customElem.data
assert.equal(persistedData, JSON.stringify(envelope))
assert.equal(await bob.receive(conversationId, JSON.parse(persistedData)), text)
assert.equal(ordinaryMessage?.contentType, 101)
assert.equal(ordinaryMessage.preview, '普通文字兼容测试')
console.log('OpenIM recipient history preserved the MLS ciphertext and the ordinary message')
