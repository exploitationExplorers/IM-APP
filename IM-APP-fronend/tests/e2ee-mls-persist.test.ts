import { webcrypto } from 'node:crypto'
import { describe, expect, it } from 'vitest'
import {
  createApplicationMessage,
  createGroup,
  decodeGroupState,
  defaultCapabilities,
  defaultLifetime,
  generateKeyPackage,
  getCiphersuiteFromName,
  getCiphersuiteImpl,
  encodeGroupState,
} from 'ts-mls'
import { restoreMlsClientState } from '@/utils/e2ee'

if (!globalThis.crypto) {
  Object.defineProperty(globalThis, 'crypto', { value: webcrypto })
}

const SUITE_NAME = 'MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519'

async function freshGroupState() {
  const cs = await getCiphersuiteImpl(getCiphersuiteFromName(SUITE_NAME))
  const identity = new TextEncoder().encode('user:device')
  const mls = await generateKeyPackage(
    { credentialType: 'basic', identity },
    defaultCapabilities(),
    defaultLifetime,
    [],
    cs,
  )
  const group = await createGroup(crypto.getRandomValues(new Uint8Array(16)), mls.publicPackage, mls.privatePackage, [], cs)
  return { cs, group }
}

describe('E2EE MLS persist roundtrip', () => {
  it('encodeGroupState 丢掉 clientConfig，直接回放后加密会 TypeError', async () => {
    const { cs, group } = await freshGroupState()
    const encoded = encodeGroupState(group)
    const decoded = decodeGroupState(encoded, 0)
    expect(decoded).toBeTruthy()
    expect(decoded![0].clientConfig).toBeUndefined()
    await expect(
      createApplicationMessage(decoded![0], new TextEncoder().encode('加密测试'), cs),
    ).rejects.toThrow(/paddingConfig/)
  })

  it('readSession 恢复 clientConfig 后可以加密', async () => {
    const { cs, group } = await freshGroupState()
    const restored = restoreMlsClientState(encodeGroupState(group))
    expect(restored?.clientConfig.paddingConfig).toBeTruthy()
    const result = await createApplicationMessage(restored!, new TextEncoder().encode('加密测试'), cs)
    expect(result.privateMessage).toBeTruthy()
  })
})
