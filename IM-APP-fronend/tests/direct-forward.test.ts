import { describe, expect, it, vi } from 'vitest'
import { createDirectForward } from '@/utils/directForward'

const target = (id: string) => ({ resolveConversation: async () => id })

describe('direct forwarding', () => {
  it('continues after an image fails and only retries unconfirmed deliveries', async () => {
    const error = new Error('图片发送失败')
    let shouldFail = true
    const send = vi.fn(async (id: string, image: string, _clientMsgID: string) => {
      if (id === 'first' && image === 'image-2' && shouldFail) {
        shouldFail = false
        throw error
      }
    })
    const run = createDirectForward(
      [target('first'), target('second'), target('second')],
      ['image-1', 'image-2', 'image-3'],
      send,
    )

    expect(await run()).toEqual({ sentCount: 5, failedCount: 1, firstError: error })
    for (const id of ['first', 'second']) {
      expect(send.mock.calls.filter(([peer]) => peer === id).map(([peer, image]) => [peer, image])).toEqual([
        [id, 'image-1'], [id, 'image-2'], [id, 'image-3'],
      ])
    }

    expect(await run()).toMatchObject({ sentCount: 6, failedCount: 0 })
    expect(send.mock.calls.slice(6)).toEqual([send.mock.calls.find(([id, image]) => id === 'first' && image === 'image-2')])
  })

  it('continues processing other recipients when a conversation cannot be resolved', async () => {
    const error = new Error('会话已失效')
    const resolveConversation = vi.fn().mockRejectedValueOnce(error).mockResolvedValue('first')
    const send = vi.fn(async (_id: string, _image: string, _clientMsgID: string) => {})
    const run = createDirectForward(
      [{ resolveConversation }, target('second'), target('third'), target('fourth'), target('fifth')],
      ['image-1', 'image-2'],
      send,
    )

    expect(await run()).toEqual({ sentCount: 8, failedCount: 2, firstError: error })
    expect(await run()).toMatchObject({ sentCount: 10, failedCount: 0 })
    expect(send.mock.calls.slice(8).map(([id, image]) => [id, image])).toEqual([
      ['first', 'image-1'], ['first', 'image-2'],
    ])
  })

  it('limits native forwarding to one target at a time when requested', async () => {
    let active = 0
    let maxActive = 0
    const send = vi.fn(async () => {
      active += 1
      maxActive = Math.max(maxActive, active)
      await new Promise((resolve) => setTimeout(resolve, 1))
      active -= 1
    })
    const run = createDirectForward(
      [target('first'), target('second'), target('third')],
      ['image'],
      send,
      1,
    )

    expect(await run()).toMatchObject({ sentCount: 3, failedCount: 0 })
    expect(maxActive).toBe(1)
  })

  it.each([
    { name: 'one image to ten recipients', imageCount: 1, recipientCount: 10 },
    { name: 'ten images to one recipient', imageCount: 10, recipientCount: 1 },
    { name: 'ten images to ten recipients', imageCount: 10, recipientCount: 10 },
  ])('delivers $name without dropping messages', async ({ imageCount, recipientCount }) => {
    const images = Array.from({ length: imageCount }, (_, index) => `image-${index + 1}`)
    const targets = Array.from({ length: recipientCount }, (_, index) => target(`recipient-${index + 1}`))
    const send = vi.fn(async () => {})
    const run = createDirectForward(targets, images, send)

    expect(await run()).toMatchObject({
      sentCount: imageCount * recipientCount,
      failedCount: 0,
    })
    expect(send).toHaveBeenCalledTimes(imageCount * recipientCount)
    for (const image of images) {
      expect(send.mock.calls.filter(([, sentImage]) => sentImage === image)).toHaveLength(recipientCount)
    }
  })

  it('delivers ten images to ten native recipients serially', async () => {
    let active = 0
    let maxActive = 0
    const targets = Array.from({ length: 10 }, (_, index) => target(`recipient-${index + 1}`))
    const images = Array.from({ length: 10 }, (_, index) => `image-${index + 1}`)
    const send = vi.fn(async () => {
      active += 1
      maxActive = Math.max(maxActive, active)
      await Promise.resolve()
      active -= 1
    })
    const run = createDirectForward(targets, images, send, 1)

    expect(await run()).toMatchObject({ sentCount: 100, failedCount: 0 })
    expect(send).toHaveBeenCalledTimes(100)
    expect(maxActive).toBe(1)
  })

  it('retries only the failed delivery in a ten-by-ten forward', async () => {
    const error = new Error('单条图片发送失败')
    let shouldFail = true
    const images = Array.from({ length: 10 }, (_, index) => `image-${index + 1}`)
    const targets = Array.from({ length: 10 }, (_, index) => target(`recipient-${index + 1}`))
    const send = vi.fn(async (id: string, image: string, _clientMsgID: string) => {
      if (id === 'recipient-5' && image === 'image-7' && shouldFail) {
        shouldFail = false
        throw error
      }
    })
    const run = createDirectForward(targets, images, send)

    expect(await run()).toEqual({ sentCount: 99, failedCount: 1, firstError: error })
    const failedDelivery = send.mock.calls.find(([id, image]) => id === 'recipient-5' && image === 'image-7')
    expect(await run()).toMatchObject({ sentCount: 100, failedCount: 0 })
    expect(send.mock.calls.at(-1)).toEqual(failedDelivery)
    expect(send.mock.calls).toHaveLength(101)
  })
})
