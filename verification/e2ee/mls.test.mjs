import assert from 'node:assert/strict'
import test from 'node:test'
import { createDevice } from './mls.mjs'

const conversation = 'test-conversation'
const policy = { transcriptHash: '1'.repeat(64), policyRevision: 1 }

async function startConversation(...recipients) {
  const sender = await createDevice('sender-phone')
  await sender.start()
  const { welcome } = await sender.invite(recipients.map(device => device.keyPackage))
  for (const recipient of recipients) await recipient.join(welcome)
  return sender
}

test('two devices exchange text through a queue that holds only the serialized envelope', async () => {
  const recipient = await createDevice('recipient-phone')
  const sender = await startConversation(recipient)
  const text = '隔离验证：接收设备离线时发送'
  const queue = JSON.stringify(await sender.send(conversation, 'message-1', text, policy))
  assert.ok(!queue.includes(text))
  assert.equal(Buffer.from(JSON.parse(queue).protocolMessage, 'base64').includes(Buffer.from(text)), false)
  assert.equal(await recipient.receive(conversation, JSON.parse(queue)), text)
  await assert.rejects(recipient.receive(conversation, JSON.parse(queue)))
  const reply = await recipient.send(conversation, 'message-2', '收到', policy)
  assert.equal(await sender.receive(conversation, reply), '收到')
})

test('changed message IDs, cross-conversation delivery and altered ciphertext are rejected', async () => {
  const recipient = await createDevice('recipient-phone')
  const sender = await startConversation(recipient)
  const envelope = await sender.send(conversation, 'message-1', '完整性验证', policy)
  await assert.rejects(recipient.receive(conversation, { ...envelope, messageId: 'another-id' }), /binding/)
  await assert.rejects(recipient.receive('different-conversation', envelope), /binding/)
  const tampered = Buffer.from(envelope.protocolMessage, 'base64')
  tampered[tampered.length - 1] ^= 1
  await assert.rejects(recipient.receive(conversation, { ...envelope, protocolMessage: tampered.toString('base64') }))
  assert.equal(await recipient.receive(conversation, envelope), '完整性验证')
})

test('remaining device reads the next epoch after removal, while removed device cannot', async () => {
  const removed = await createDevice('recipient-old-phone')
  const remaining = await createDevice('recipient-current-phone')
  const sender = await startConversation(removed, remaining)
  const before = await sender.send(conversation, 'before-removal', '调整前可读', policy)
  assert.equal(await removed.receive(conversation, before), '调整前可读')
  assert.equal(await remaining.receive(conversation, before), '调整前可读')
  // The initial creator occupies leaf 0. The first invited device occupies leaf 1.
  const { commit } = await sender.remove(1)
  await remaining.receiveCommit(commit)
  assert.equal(await removed.receiveCommit(commit), 'removedFromGroup')
  const after = await sender.send(conversation, 'after-removal', '只对当前设备可见', policy)
  assert.equal(await remaining.receive(conversation, after), '只对当前设备可见')
  await assert.rejects(removed.receive(conversation, after))
})
