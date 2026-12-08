import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import test from 'node:test'
import { createDevice } from './mls.mjs'

const bridge = process.env.E2EE_SWIFT_BRIDGE
const simulator = process.env.E2EE_IOS_SIMULATOR
const conversation = 'swift-bridge-c2c'
const policy = { transcriptHash: 'a'.repeat(64), policyRevision: 1 }
const identity = 'native-test-device'

async function run(fixture) {
  const command = simulator ? ['xcrun', 'simctl', 'spawn', simulator, bridge] : [bridge]
  const child = spawn(command[0], command.slice(1), { stdio: ['pipe', 'pipe', 'pipe'] })
  let output = ''
  let error = ''
  child.stdout.setEncoding('utf8').on('data', chunk => { output += chunk })
  child.stderr.setEncoding('utf8').on('data', chunk => { error += chunk })
  const exited = once(child, 'close')
  child.stdin.end(JSON.stringify(fixture))
  const [code] = await exited
  assert.equal(code, 0, error)
  const response = JSON.parse(output)
  return { ...response, reply: response.reply ? JSON.parse(Buffer.from(response.reply, 'base64')) : null }
}

function call(state, command, device = identity) {
  return run({ identity: device, state, command: Buffer.from(JSON.stringify(command)).toString('base64') })
}

function binding(id) {
  return { conversation, message: id, transcript_hash: policy.transcriptHash, policy_revision: policy.policyRevision }
}

test('Swift bridge restores MLS state and exchanges authenticated messages with TypeScript', { skip: !bridge, timeout: 20_000 }, async () => {
  const ts = await createDevice('web-test-device')
  const pending = await run({ identity })
  assert.equal(pending.status, 0)
  await ts.start()
  const { welcome, groupId } = await ts.invite([pending.reply.key_package])
  const join = { action: 'join', conversation, welcome, group_id: groupId, peer_identity: 'web-test-device',
    transcript_hash: policy.transcriptHash, policy_revision: policy.policyRevision }
  const wrongAccount = await call(pending.state, join, 'another-test-device')
  assert.match(wrongAccount.reply.error, /device identity/)
  assert.equal(wrongAccount.state, '')
  const joined = await call(pending.state, join)
  assert.equal(joined.status, 0, joined.reply.error)
  const inbound = await ts.send(conversation, 'web-message', '来自 Web 的文字', policy)
  const receive = { action: 'receive', ...binding(inbound.messageId), sender: 'web-test-device', ciphertext: inbound.protocolMessage }
  const received = await call(joined.state, receive)
  assert.deepEqual(received.reply, { text: '来自 Web 的文字' })
  const replay = await call(received.state, receive)
  assert.equal(replay.status, 2)
  assert.equal(replay.state, '')
  const sent = await call(received.state, { action: 'send', ...binding('swift-message'), text: '来自 Swift 的回复' })
  assert.equal(sent.status, 0, sent.reply.error)
  const plaintext = await ts.receive(conversation, {
    businessKey: 'e2ee_message', version: 1, conversationId: conversation, messageId: 'swift-message',
    ...policy, protocolMessage: sent.reply.ciphertext,
  })
  assert.equal(plaintext, '来自 Swift 的回复')
})
