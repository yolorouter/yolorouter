// @vitest-environment happy-dom
//
// The console's error-code dictionary for 12114: the video enable rule's
// refusal must surface as the explanation sentence in BOTH locales, never as
// the dictionary-miss fallback "error 12114" — the console reads the numeric
// code off the envelope and never the response message. The zh copy is
// asserted through codepoint escapes so this file stays free of CJK literals.
import { afterEach, describe, expect, it } from 'vitest'

import { errcodeMessage, setLocale } from './i18n'

const ZH_12114 =
  '\u53ea\u4ea7\u89c6\u9891\u7684\u6a21\u578b\u4e0a\uff0c\u542f\u7528\u7684\u6620\u5c04\u5fc5\u987b\u6309\u79d2\uff08\u89c6\u9891\uff09\u6216\u6309 token\uff08\u89c6\u9891\uff09\u8ba1\u8d39\u5e76\u5e26\u4ef7\u683c\u8868\u2014\u2014\u8bf7\u5148\u6539\u597d\u8be5\u6620\u5c04\u7684\u8ba1\u8d39\u65b9\u5f0f\uff0c\u6216\u628a\u5b83\u505c\u7528'

const EN_12114 =
  "On a model that only outputs video, an enabled mapping must bill per second (video) or per million tokens (video) with a price table — fix that mapping's billing mode or disable it first"

afterEach(() => {
  setLocale('zh-CN')
})

describe('errcodeMessage dictionary covers the video enable rule (12114)', () => {
  it('zh-CN reads the explanation sentence, not the bare code fallback', () => {
    setLocale('zh-CN')
    expect(errcodeMessage(12114)).toBe(ZH_12114)
    expect(errcodeMessage(12114)).not.toBe('error 12114')
  })

  it('en reads the explanation sentence, not the bare code fallback', () => {
    setLocale('en')
    expect(errcodeMessage(12114)).toBe(EN_12114)
    expect(errcodeMessage(12114)).not.toBe('error 12114')
  })
})
