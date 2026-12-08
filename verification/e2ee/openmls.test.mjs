import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm, stat } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { createDevice } from './mls.mjs'

const defaultBinary = fileURLToPath(new URL('openmls/target/debug/im-e2ee-openmls-probe', import.meta.url))
const binary = process.env.E2EE_OPENMLS_PROBE || defaultBinary
const simulator = process.env.E2EE_IOS_SIMULATOR
const browserPath = process.env.E2EE_CHROME_PATH
const testOptions = { timeout: browserPath ? 25_000 : 10_000 }
const nativeIdentity = 'native-device'
const conversation = 'interop-c2c'
const policy = { transcriptHash: '2'.repeat(64), policyRevision: 1 }

async function runNativeDevice(context, args = []) {
  const command = simulator ? ['xcrun', 'simctl', 'spawn', simulator, binary] : [binary]
  const child = spawn(command[0], [...command.slice(1), nativeIdentity, ...args], { stdio: ['pipe', 'pipe', 'pipe'], signal: context.signal })
  let stderr = ''
  child.stdin.on('error', () => {})
  child.stderr.on('data', chunk => { stderr += chunk })
  const exited = once(child, 'close')
  // Install a rejection handler as soon as the process starts.
  exited.catch(() => {})
  const output = createInterface({ input: child.stdout })[Symbol.asyncIterator]()
  let stopped
  function stop() {
    return stopped ??= (async () => {
      child.stdin.end()
      const [code] = await exited
      assert.equal(code, 0, stderr)
    })()
  }
  context.after(stop)

  async function read() {
    const { value, done } = await output.next()
    assert.equal(done, false, `OpenMLS probe response missing. ${stderr}`)
    return JSON.parse(value)
  }

  const { key_package: keyPackage } = await read()
  const request = async command => {
    child.stdin.write(`${JSON.stringify(command)}\n`)
    return read()
  }
  return {
    keyPackage,
    stop,
    request,
    async call(command) {
      const response = await request(command)
      assert.equal(response.error, undefined)
      return response
    },
  }
}

async function createScriptDevice(context) {
  if (!browserPath) return createDevice('ts-device')
  const { startBrowser } = await import('./browser-device.mjs')
  const createBrowserDevice = await startBrowser(context, browserPath)
  return createBrowserDevice('ts-device')
}

function receiveCommand(envelope) {
  return {
    action: 'receive',
    conversation: envelope.conversationId,
    message: envelope.messageId,
    transcript_hash: envelope.transcriptHash,
    policy_revision: envelope.policyRevision,
    ciphertext: envelope.protocolMessage,
    sender: 'ts-device',
  }
}

function nativeEnvelope(message, ciphertext) {
  return {
    businessKey: 'e2ee_message', version: 1, conversationId: conversation, messageId: message,
    transcriptHash: policy.transcriptHash, policyRevision: policy.policyRevision,
    protocolMessage: ciphertext,
  }
}

test('TypeScript creates the group and OpenMLS reads and replies', testOptions, async context => {
  const native = await runNativeDevice(context)
  const ts = await createScriptDevice(context)
  await ts.start()
  const { welcome, groupId } = await ts.invite([native.keyPackage])
  const joinCommand = { action: 'join', conversation, welcome, group_id: groupId, peer_identity: 'ts-device', transcript_hash: policy.transcriptHash, policy_revision: policy.policyRevision }
  assert.match((await native.request({ ...joinCommand, group_id: 'AA==' })).error, /group ID/)
  assert.match((await native.request({ ...joinCommand, peer_identity: 'wrong-device' })).error, /sender identity/)
  await native.call(joinCommand)
  await native.call({ action: 'reload_group' })

  const envelope = await ts.send(conversation, 'ts-message-1', '从 TypeScript 发往 OpenMLS', policy)
  const inbound = receiveCommand(envelope)
  const invalidBinding = await native.request({ ...inbound, conversation: 'another-conversation' })
  assert.match(invalidBinding.error, /different policy/)
  assert.match((await native.request({ ...inbound, message: 'other-message' })).error, /binding/)
  assert.match((await native.request({ ...inbound, transcript_hash: 'b'.repeat(64), policy_revision: policy.policyRevision + 1 })).error, /different policy/)

  const tampered = Buffer.from(inbound.ciphertext, 'base64')
  tampered[tampered.length - 1] ^= 1
  const altered = await native.request({ ...inbound, ciphertext: tampered.toString('base64') })
  assert.equal(typeof altered.error, 'string')
  assert.match((await native.request({ ...inbound, sender: 'wrong-device' })).error, /MLS sender/)
  // A rejected tamper or routing mismatch does not consume the real message.
  const received = await native.call(inbound)
  assert.equal(received.text, '从 TypeScript 发往 OpenMLS')
  await native.call({ action: 'reload_group' })
  assert.equal(typeof (await native.request(inbound)).error, 'string')

  const { ciphertext } = await native.call({
    action: 'send', conversation, message: 'rust-reply', transcript_hash: policy.transcriptHash,
    policy_revision: policy.policyRevision, text: '原生回复成功',
  })
  assert.equal(await ts.receive(conversation, nativeEnvelope('rust-reply', ciphertext)), '原生回复成功')
})

test('OpenMLS creates the group and TypeScript reads and replies', testOptions, async context => {
  const native = await runNativeDevice(context)
  const ts = await createScriptDevice(context)
  const { welcome } = await native.call({ action: 'create', conversation, peer_identity: 'ts-device', key_package: ts.keyPackage,
    transcript_hash: policy.transcriptHash, policy_revision: policy.policyRevision })
  await ts.join(welcome)
  const oversized = await native.request({
    action: 'send', conversation, message: 'too-big', transcript_hash: policy.transcriptHash,
    policy_revision: policy.policyRevision, text: 'a'.repeat(24 * 1024),
  })
  assert.match(oversized.error, /message too large/)
  assert.match((await native.request({ action: 'send', conversation, message: 'wrong-policy', transcript_hash: 'b'.repeat(64), policy_revision: policy.policyRevision + 1, text: '不可用' })).error, /different policy/)
  const { ciphertext } = await native.call({
    action: 'send', conversation, message: 'rust-first', transcript_hash: policy.transcriptHash,
    policy_revision: policy.policyRevision, text: '从 OpenMLS 发往 TypeScript',
  })
  assert.equal(await ts.receive(conversation, nativeEnvelope('rust-first', ciphertext)), '从 OpenMLS 发往 TypeScript')
  await native.call({ action: 'reload_group' })
  const next = await native.call({
    action: 'send', conversation, message: 'rust-after-reload', transcript_hash: policy.transcriptHash,
    policy_revision: policy.policyRevision, text: '恢复后继续发送',
  })
  assert.equal(await ts.receive(conversation, nativeEnvelope('rust-after-reload', next.ciphertext)), '恢复后继续发送')
  const reply = await ts.send(conversation, 'ts-reply', 'TypeScript 回复成功', policy)
  assert.equal((await native.call(receiveCommand(reply))).text, 'TypeScript 回复成功')
})

test('OpenMLS restarts with the same KeyPackage and preserves replay protection', testOptions, async context => {
  const directory = await mkdtemp(join(tmpdir(), 'im-mls-restart-'))
  const snapshot = join(directory, 'device.json')
  const ts = await createScriptDevice(context)
  try {
    const initial = await runNativeDevice(context, ['--create-test-snapshot', snapshot])
    await initial.stop()
    assert.equal((await stat(snapshot)).mode & 0o777, 0o600)
    await ts.start()
    const { welcome, groupId } = await ts.invite([initial.keyPackage])
    const joined = await runNativeDevice(context, ['--resume-test-snapshot', snapshot])
    assert.equal(joined.keyPackage, initial.keyPackage)
    await joined.call({ action: 'join', conversation, welcome, group_id: groupId, peer_identity: 'ts-device',
      transcript_hash: policy.transcriptHash, policy_revision: policy.policyRevision })
    const beforeRestart = receiveCommand(await ts.send(conversation, 'before-restart', '重启前的消息', policy))
    assert.equal((await joined.call(beforeRestart)).text, '重启前的消息')
    await joined.stop()

    const restored = await runNativeDevice(context, ['--resume-test-snapshot', snapshot])
    assert.equal(typeof (await restored.request(beforeRestart)).error, 'string')
    const afterRestart = receiveCommand(await ts.send(conversation, 'after-restart', '重启后的消息', policy))
    assert.equal((await restored.call(afterRestart)).text, '重启后的消息')
    const reply = await restored.call({
      action: 'send', conversation, message: 'restart-reply', transcript_hash: policy.transcriptHash,
      policy_revision: policy.policyRevision, text: '重启后仍能回复',
    })
    assert.equal(await ts.receive(conversation, nativeEnvelope('restart-reply', reply.ciphertext)), '重启后仍能回复')
    await restored.stop()
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

test('One native device joins two conversations with separate KeyPackages', testOptions, async context => {
  const native = await runNativeDevice(context)
  const first = await createDevice('first-peer')
  const second = await createDevice('second-peer')
  await first.start()
  await second.start()
  const fresh = await native.call({ action: 'generate_key_package' })
  assert.notEqual(fresh.key_package, native.keyPackage)
  const firstInvite = await first.invite([native.keyPackage])
  const secondInvite = await second.invite([fresh.key_package])
  const joinFirst = {
    action: 'join', conversation, welcome: firstInvite.welcome,
    group_id: firstInvite.groupId, peer_identity: 'first-peer', transcript_hash: policy.transcriptHash, policy_revision: policy.policyRevision,
  }
  const secondConversation = 'another-private-chat'
  const joinSecond = {
    action: 'join', conversation: secondConversation, welcome: secondInvite.welcome,
    group_id: secondInvite.groupId, peer_identity: 'second-peer', transcript_hash: policy.transcriptHash, policy_revision: policy.policyRevision,
  }
  await native.call(joinSecond)
  await native.call({ action: 'reload_group' })
  await native.call(joinFirst)
  const retired = await createDevice('third-peer')
  await retired.start()
  const replayedPackage = await retired.invite([native.keyPackage])
  const rejected = await native.request({
    ...joinFirst, conversation: 'third-private-chat', welcome: replayedPackage.welcome,
    group_id: replayedPackage.groupId, peer_identity: 'third-peer',
  })
  assert.equal(typeof rejected.error, 'string')
  const firstMessage = receiveCommand(await first.send(conversation, 'first', '会话一', policy))
  const secondMessage = receiveCommand(await second.send(secondConversation, 'second', '会话二', policy))
  await native.call({ action: 'reload_group' })
  assert.match((await native.request({ ...firstMessage, conversation: secondConversation, sender: 'first-peer' })).error, /binding/)
  assert.equal((await native.call({ ...secondMessage, sender: 'second-peer' })).text, '会话二')
  assert.equal((await native.call({ ...firstMessage, sender: 'first-peer' })).text, '会话一')
})

test('A new MLS group for the same chat preserves the old group across a restart', testOptions, async context => {
  const directory = await mkdtemp(join(tmpdir(), 'im-mls-rotation-'))
  const snapshot = join(directory, 'device.json')
  try {
    const native = await runNativeDevice(context, ['--create-test-snapshot', snapshot])
    const oldPeer = await createDevice('previous-device')
    await oldPeer.start()
    const previous = await oldPeer.invite([native.keyPackage])
    await native.call({ action: 'join', conversation, welcome: previous.welcome,
      group_id: previous.groupId, peer_identity: 'previous-device', transcript_hash: policy.transcriptHash, policy_revision: policy.policyRevision })

    const newPeer = await createDevice('replacement-device')
    await newPeer.start()
    const replacement = await native.call({ action: 'create', conversation,
      key_package: newPeer.keyPackage, peer_identity: 'replacement-device', transcript_hash: '3'.repeat(64), policy_revision: 2 })
    await newPeer.join(replacement.welcome)
    await native.stop()

    const restored = await runNativeDevice(context, ['--resume-test-snapshot', snapshot])
    const newPolicy = { transcriptHash: '3'.repeat(64), policyRevision: 2 }
    const oldMessage = await oldPeer.send(conversation, 'old', '旧设备发来的历史消息', policy)
    const newMessage = await newPeer.send(conversation, 'new', '新设备发来的消息', newPolicy)
    const receiveOld = { ...receiveCommand(oldMessage), sender: 'previous-device' }
    const receiveNew = { ...receiveCommand(newMessage), sender: 'replacement-device' }
    assert.match((await restored.request({ ...receiveNew, conversation: 'different-chat', group_id: replacement.group_id })).error, /not bound/)
    assert.equal(typeof (await restored.request({ ...receiveOld, group_id: replacement.group_id })).error, 'string')
    assert.equal((await restored.call(receiveNew)).text, '新设备发来的消息')
    assert.equal((await restored.call(receiveOld)).text, '旧设备发来的历史消息')
    await restored.stop()
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})
