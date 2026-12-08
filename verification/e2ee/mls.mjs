import {
  createApplicationMessage,
  createCommit,
  createGroup,
  decodeMlsMessage,
  defaultCapabilities,
  defaultLifetime,
  emptyPskIndex,
  encodeMlsMessage,
  generateKeyPackage,
  getCiphersuiteFromName,
  getCiphersuiteImpl,
  joinGroup,
  processPrivateMessage,
  zeroOutUint8Array,
} from 'ts-mls'
import { decodeKeyPackage, encodeKeyPackage } from 'ts-mls/keyPackage.js'

const suite = await getCiphersuiteImpl(getCiphersuiteFromName('MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519'))
const utf8 = new TextEncoder()
const decoder = new TextDecoder('utf-8', { fatal: true })

function wire(message) {
  const bytes = encodeMlsMessage({ version: 'mls10', ...message })
  return encodeBase64(bytes)
}

function encodeBase64(bytes) {
  return btoa(Array.from(bytes, byte => String.fromCharCode(byte)).join(''))
}

function decode(encoded, format) {
  const bytes = Uint8Array.from(atob(encoded), char => char.charCodeAt(0))
  const decoded = decodeMlsMessage(bytes, 0)
  if (!decoded || decoded[1] !== bytes.length || decoded[0].wireformat !== format) {
    throw new Error(`Invalid MLS ${format}`)
  }
  return decoded[0]
}

function messageBinding(conversationId, messageId, transcriptHash, policyRevision) {
  return utf8.encode(JSON.stringify([conversationId, messageId, transcriptHash, policyRevision]))
}

// A local device model for the protocol spike. Each instance owns independent
// session state. The caller gets only public KeyPackages and encoded MLS messages.
export async function createDevice(deviceId) {
  const keys = await generateKeyPackage(
    { credentialType: 'basic', identity: utf8.encode(deviceId) },
    defaultCapabilities(), defaultLifetime, [], suite,
  )
  let state

  function apply(result) {
    state = result.newState
    result.consumed.forEach(zeroOutUint8Array)
  }

  async function commit(proposals) {
    const result = await createCommit({ state, cipherSuite: suite }, {
      extraProposals: proposals,
      ratchetTreeExtension: true,
    })
    apply(result)
    return {
      commit: wire(result.commit),
      groupId: encodeBase64(state.groupContext.groupId),
      welcome: result.welcome && wire({ wireformat: 'mls_welcome', welcome: result.welcome }),
    }
  }

  return {
    keyPackage: encodeBase64(encodeKeyPackage(keys.publicPackage)),
    async start() {
      state = await createGroup(crypto.getRandomValues(new Uint8Array(16)), keys.publicPackage, keys.privatePackage, [], suite)
    },
    invite(keyPackages) {
      return commit(keyPackages.map(encoded => {
        const bytes = Uint8Array.from(atob(encoded), char => char.charCodeAt(0))
        const decoded = decodeKeyPackage(bytes, 0)
        if (!decoded || decoded[1] !== bytes.length) throw new Error('Invalid MLS KeyPackage')
        return { proposalType: 'add', add: { keyPackage: decoded[0] } }
      }))
    },
    async join(welcome) {
      const decoded = decode(welcome, 'mls_welcome')
      state = await joinGroup(decoded.welcome, keys.publicPackage, keys.privatePackage, emptyPskIndex, suite)
    },
    remove(leafIndex) {
      return commit([{ proposalType: 'remove', remove: { removed: leafIndex } }])
    },
    async receiveCommit(encoded) {
      const { privateMessage } = decode(encoded, 'mls_private_message')
      const result = await processPrivateMessage(state, privateMessage, emptyPskIndex, suite)
      if (result.kind !== 'newState') throw new Error('Expected MLS commit')
      apply(result)
      return state.groupActiveState.kind
    },
    async send(conversationId, messageId, text, policy) {
      if (!policy?.transcriptHash || !Number.isInteger(policy.policyRevision) || policy.policyRevision < 1) {
        throw new Error('An active signed conversation policy is required')
      }
      const result = await createApplicationMessage(state, utf8.encode(text), suite,
        messageBinding(conversationId, messageId, policy.transcriptHash, policy.policyRevision))
      apply(result)
      return {
        businessKey: 'e2ee_message', version: 1, conversationId, messageId,
        transcriptHash: policy.transcriptHash, policyRevision: policy.policyRevision,
        protocolMessage: wire({ wireformat: 'mls_private_message', privateMessage: result.privateMessage }),
      }
    },
    async receive(conversationId, envelope) {
      const { privateMessage } = decode(envelope.protocolMessage, 'mls_private_message')
      const binding = messageBinding(conversationId, envelope.messageId, envelope.transcriptHash, envelope.policyRevision)
      const aad = privateMessage.authenticatedData
      if (envelope.businessKey !== 'e2ee_message' || envelope.version !== 1 || envelope.conversationId !== conversationId ||
          !envelope.transcriptHash || !Number.isInteger(envelope.policyRevision) || envelope.policyRevision < 1 ||
          aad.length !== binding.length || !aad.every((byte, index) => byte === binding[index])) {
        throw new Error('Invalid conversation or message binding')
      }
      const result = await processPrivateMessage(state, privateMessage, emptyPskIndex, suite)
      if (result.kind !== 'applicationMessage') throw new Error('Expected MLS application message')
      apply(result)
      return decoder.decode(result.message)
    },
  }
}
