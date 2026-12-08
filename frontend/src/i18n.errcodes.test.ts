// @vitest-environment happy-dom
//
// The console's error-code dictionary for the video enable rule's two
// refusal codes: 12114 is the billing-mode mismatch, 12115 the video-billed
// mapping with no price table. Each code must surface as its own
// explanation sentence in BOTH locales, never as the dictionary-miss
// fallback "error <code>" — the console reads the numeric code off the
// envelope and never the response message, so the split stays visible to
// the admin picking the repair. The zh copy is asserted through codepoint
// escapes so this file stays free of CJK literals.
import { afterEach, describe, expect, it } from 'vitest'

import { errcodeMessage, setLocale } from './i18n'

const ZH_12114 =
  '\u53ea\u4ea7\u89c6\u9891\u7684\u6a21\u578b\u4e0a\uff0c\u542f\u7528\u7684\u6620\u5c04\u5fc5\u987b\u6309\u79d2\uff08\u89c6\u9891\uff09\u6216\u6309 token\uff08\u89c6\u9891\uff09\u8ba1\u8d39\u2014\u2014\u8bf7\u5148\u6539\u597d\u8be5\u6620\u5c04\u7684\u8ba1\u8d39\u65b9\u5f0f\uff0c\u6216\u628a\u5b83\u505c\u7528'

const EN_12114 =
  "On a model that only outputs video, an enabled mapping must bill per second (video) or per million tokens (video) — fix that mapping's billing mode or disable it first"

const ZH_12115 =
  '\u53ea\u4ea7\u89c6\u9891\u7684\u6a21\u578b\u4e0a\uff0c\u542f\u7528\u7684\u6620\u5c04\u6309\u89c6\u9891\u8ba1\u8d39\u4f46\u6ca1\u6709\u4ef7\u683c\u8868\u2014\u2014\u8bf7\u7ed9\u8be5\u6620\u5c04\u8865\u4e0a\u4ef7\u683c\u8868\uff0c\u6216\u628a\u5b83\u505c\u7528'

const EN_12115 =
  'On a model that only outputs video, an enabled mapping bills video but has no price table — add a price table to that mapping or disable it first'

afterEach(() => {
  setLocale('zh-CN')
})

describe('errcodeMessage dictionary covers the video enable rule (12114 + 12115)', () => {
  it('zh-CN reads the billing-mode explanation for 12114, not the bare code fallback', () => {
    setLocale('zh-CN')
    expect(errcodeMessage(12114)).toBe(ZH_12114)
    expect(errcodeMessage(12114)).not.toBe('error 12114')
    // The split: 12114 no longer carries the price-table half.
    expect(errcodeMessage(12114)).not.toBe(errcodeMessage(12115))
  })

  it('en reads the billing-mode explanation for 12114, not the bare code fallback', () => {
    setLocale('en')
    expect(errcodeMessage(12114)).toBe(EN_12114)
    expect(errcodeMessage(12114)).not.toBe('error 12114')
    // The split, asserted both ways in both locales.
    expect(errcodeMessage(12114)).not.toBe(errcodeMessage(12115))
  })

  it('zh-CN reads the price-table explanation for 12115, not the bare code fallback', () => {
    setLocale('zh-CN')
    expect(errcodeMessage(12115)).toBe(ZH_12115)
    expect(errcodeMessage(12115)).not.toBe('error 12115')
  })

  it('en reads the price-table explanation for 12115, not the bare code fallback', () => {
    setLocale('en')
    expect(errcodeMessage(12115)).toBe(EN_12115)
    expect(errcodeMessage(12115)).not.toBe('error 12115')
  })
})
