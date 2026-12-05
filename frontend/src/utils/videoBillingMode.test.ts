import { describe, expect, it } from 'vitest'
import {
  isArkBaseUrl,
  isStandardVideoTierName,
  suggestedVideoBillingMode,
} from './videoBillingMode'

// The upstream facts the candidate editor's billing-mode offer is built on:
// Ark detection by the .volces.com host suffix (the same rule the save path
// enforces), the per-second video vendors, and the suggested starting mode
// for a video model's new mapping. Malformed URLs answer false — a base the
// URL parser cannot read proves nothing about the upstream.
describe('isArkBaseUrl', () => {
  it('accepts regional ark hosts by the .volces.com suffix', () => {
    expect(isArkBaseUrl('https://ark.cn-beijing.volces.com/api/v3')).toBe(true)
    expect(isArkBaseUrl('https://ark.cn-north-1.volces.com')).toBe(true)
  })

  it('rejects look-alike hosts and non-ark vendors', () => {
    expect(isArkBaseUrl('https://notvolces.com/api/v3')).toBe(false)
    expect(isArkBaseUrl('https://volces.com.example.net/api/v3')).toBe(false)
    expect(isArkBaseUrl('https://evolces.com')).toBe(false)
    expect(isArkBaseUrl('https://dashscope.aliyuncs.com/compatible-mode/v1')).toBe(false)
  })

  it('answers false for a malformed base URL', () => {
    expect(isArkBaseUrl('not a url')).toBe(false)
    expect(isArkBaseUrl('')).toBe(false)
  })
})

describe('suggestedVideoBillingMode', () => {
  const cases: Array<[string, string]> = [
    ['https://ark.cn-beijing.volces.com/api/v3', 'video_token'],
    ['https://dashscope.aliyuncs.com/compatible-mode/v1', 'video'],
    ['https://dashscope-intl.aliyuncs.com/compatible-mode/v1', 'video'],
    ['https://api.klingai.com', 'video'],
    ['https://api.minimax.cn', 'video'],
    ['https://api.example.com/v1', 'token'],
  ]

  it.each(cases)('suggests %s for a video model starting on %s', (baseURL, want) => {
    expect(suggestedVideoBillingMode(baseURL, true)).toBe(want)
  })

  it('leaves a model without video output on plain token billing', () => {
    expect(suggestedVideoBillingMode('https://ark.cn-beijing.volces.com/api/v3', false)).toBe('token')
    expect(suggestedVideoBillingMode('', true)).toBe('token')
  })
})

describe('isStandardVideoTierName', () => {
  it('accepts the four tier names in any case and surrounding whitespace', () => {
    expect(isStandardVideoTierName('480P')).toBe(true)
    expect(isStandardVideoTierName('720p')).toBe(true)
    expect(isStandardVideoTierName(' 1080P ')).toBe(true)
    expect(isStandardVideoTierName('4k')).toBe(true)
  })

  it('rejects names outside the vocabulary but keeps the generic tier out of it', () => {
    expect(isStandardVideoTierName('768P')).toBe(false)
    expect(isStandardVideoTierName('HD')).toBe(false)
    // The empty string is the generic tier, judged by the caller — not a
    // named tier.
    expect(isStandardVideoTierName('')).toBe(false)
  })
})
