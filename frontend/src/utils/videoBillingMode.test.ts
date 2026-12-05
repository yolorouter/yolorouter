import { describe, expect, it } from 'vitest'
import {
  isArkBaseUrl,
  isEditableVideoTierName,
  isStandardVideoTierName,
  suggestedVideoBillingMode,
} from './videoBillingMode'

// The upstream facts the candidate editor's billing-mode offer is built on:
// Ark detection by the .volces.com host suffix (the same rule the save path
// enforces), the per-second video vendors, and the suggested starting mode
// for a video model's new mapping. The host is read out of the URL exactly
// as the gateway's own parser reports it — case preserved, no surrounding
// whitespace tolerated — so a base the editor offers is a base the save
// accepts. Malformed URLs answer false: they prove nothing about the
// upstream.
describe('isArkBaseUrl', () => {
  it('accepts regional ark hosts by the .volces.com suffix', () => {
    expect(isArkBaseUrl('https://ark.cn-beijing.volces.com/api/v3')).toBe(true)
    expect(isArkBaseUrl('https://ark.cn-north-1.volces.com')).toBe(true)
    // Userinfo and a well-formed port are dropped before the suffix check,
    // as the gateway's parser drops them.
    expect(isArkBaseUrl('https://user@ark.cn-beijing.volces.com:8443/api/v3')).toBe(true)
  })

  it('reads the host the way the gateway does: case kept, whitespace never trimmed', () => {
    // The gateway's parser is case-sensitive on the host — an uppercased
    // ark spelling is NOT ark to the save path, so the editor must not
    // offer the mode for it either.
    expect(isArkBaseUrl('https://ARK.CN-BEIJING.VOLCES.COM/api/v3')).toBe(false)
    // A leading space is a parse failure there and here.
    expect(isArkBaseUrl(' https://ark.cn-beijing.volces.com/api/v3')).toBe(false)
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
    ['https://wanx.dashscope.aliyuncs.com/compatible-mode/v1', 'video'],
    ['https://x.dashscope-intl.aliyuncs.com/compatible-mode/v1', 'video'],
    ['https://foo.maas.aliyuncs.com', 'video'],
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

  it('rejects names outside the vocabulary; the empty string is not a named tier', () => {
    expect(isStandardVideoTierName('768P')).toBe(false)
    expect(isStandardVideoTierName('HD')).toBe(false)
    // The empty string is the generic tier — a legal row of its own, but
    // not one of the named tiers this predicate is about. Whether a row may
    // stay editable is isEditableVideoTierName's question, not this one.
    expect(isStandardVideoTierName('')).toBe(false)
  })
})

describe('isEditableVideoTierName', () => {
  it('keeps the generic tier and every named spelling editable', () => {
    expect(isEditableVideoTierName('')).toBe(true)
    expect(isEditableVideoTierName('480P')).toBe(true)
    expect(isEditableVideoTierName('720p')).toBe(true)
  })

  it('shows whitespace and unknown names the door', () => {
    // Whitespace is a typo of the generic tier the save path refuses.
    expect(isEditableVideoTierName(' ')).toBe(false)
    expect(isEditableVideoTierName('  ')).toBe(false)
    expect(isEditableVideoTierName('768P')).toBe(false)
  })
})
