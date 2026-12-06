import { describe, expect, it } from 'vitest'
import {
  formatVideoSeconds,
  parseVideoPricingSnapshot,
  videoUnitPriceLine,
} from './videoSettlement'
import enRequestLogs from '../locales/en/requestLogs'
import zhRequestLogs from '../locales/zh-CN/requestLogs'

// Reading helpers for the video settlement digest a request-log row
// carries. The snapshot parser's refusal list (empty string, broken JSON,
// a missing billing mode or unit price, an unknown billing mode, a
// non-finite or negative unit price) pins "no snapshot" as the honest
// rendering of an unusable value — a missing resolution tier is priced,
// not refused, because the display never reads it; the second formatter
// pins the millisecond-vs-rounded-second contract the list usage cell and
// the detail duration field share.
//
// The translator mirrors what the pages inject (the vue-i18n global t):
// a lookup over the real locale strings with named-arg interpolation, so
// these assertions pin the key names and the {price} interpolation per
// locale; the literal wording itself is pinned by the escaped-literal
// cases in the request-logs page tests.

type MessageTable = Record<string, string>

const localeT = (messages: MessageTable) => (key: string, named?: Record<string, unknown>) => {
  let text = String(messages[key.replace('requestLogs.', '')] ?? key)
  for (const [name, value] of Object.entries(named ?? {})) text = text.replaceAll(`{${name}}`, String(value))
  return text
}

const tZh = localeT(zhRequestLogs as unknown as MessageTable)
const tEn = localeT(enRequestLogs as unknown as MessageTable)

// Unit-price expectations composed from the locale module values: these
// pin the key names and the {price} assembly; the literal wording is
// pinned by the escaped-literal cases in the request-logs page tests.
const perSecondPriceZh = zhRequestLogs.usageVideoSecondsUnitPrice.replaceAll('{price}', '1.2')
const perSecondPriceEn = enRequestLogs.usageVideoSecondsUnitPrice.replaceAll('{price}', '1.2')
const perMillionPriceZh = zhRequestLogs.usageVideoTokenUnitPrice.replaceAll('{price}', '70')
const perMillionPriceEn = enRequestLogs.usageVideoTokenUnitPrice.replaceAll('{price}', '70')

const videoSnapshot = '{"billing_mode":"video","resolution":"720P","unit_price":1.2}'
const tokenSnapshot = '{"billing_mode":"video_token","resolution":"720P","unit_price":70}'

describe('parseVideoPricingSnapshot', () => {
  it('parses a per-second snapshot into mode, tier, and unit price', () => {
    expect(parseVideoPricingSnapshot(videoSnapshot)).toEqual({
      billing_mode: 'video',
      resolution: '720P',
      unit_price: 1.2,
    })
  })

  it('parses a per-million-tokens snapshot', () => {
    expect(parseVideoPricingSnapshot(tokenSnapshot)).toEqual({
      billing_mode: 'video_token',
      resolution: '720P',
      unit_price: 70,
    })
  })

  it('accepts a zero unit price (finite and non-negative)', () => {
    expect(parseVideoPricingSnapshot('{"billing_mode":"video","resolution":"","unit_price":0}')).toEqual({
      billing_mode: 'video',
      resolution: '',
      unit_price: 0,
    })
  })

  it('reads the empty string as no snapshot (non-video or pre-snapshot rows)', () => {
    expect(parseVideoPricingSnapshot('')).toBeNull()
  })

  it('reads broken JSON as no snapshot', () => {
    expect(parseVideoPricingSnapshot('{"billing_mode":"video"')).toBeNull()
    expect(parseVideoPricingSnapshot('not json at all')).toBeNull()
  })

  it('reads a non-object JSON body as no snapshot', () => {
    expect(parseVideoPricingSnapshot('42')).toBeNull()
    expect(parseVideoPricingSnapshot('"video"')).toBeNull()
    expect(parseVideoPricingSnapshot('null')).toBeNull()
  })

  it('reads a snapshot missing the unit price as no snapshot', () => {
    expect(parseVideoPricingSnapshot('{"billing_mode":"video","resolution":"720P"}')).toBeNull()
  })

  it('reads a snapshot missing the billing mode as no snapshot', () => {
    expect(parseVideoPricingSnapshot('{"resolution":"720P","unit_price":1.2}')).toBeNull()
  })

  it('reads an out-of-range unit price (parses to Infinity) as no snapshot', () => {
    expect(parseVideoPricingSnapshot('{"billing_mode":"video","unit_price":1e400}')).toBeNull()
  })

  it('reads an unknown billing mode as no snapshot (image and token are not video modes)', () => {
    expect(parseVideoPricingSnapshot('{"billing_mode":"image","resolution":"720P","unit_price":1.2}')).toBeNull()
    expect(parseVideoPricingSnapshot('{"billing_mode":"token","resolution":"720P","unit_price":1.2}')).toBeNull()
  })

  it('reads a non-finite or negative unit price as no snapshot', () => {
    expect(parseVideoPricingSnapshot('{"billing_mode":"video","resolution":"720P","unit_price":-1}')).toBeNull()
    expect(
      parseVideoPricingSnapshot('{"billing_mode":"video","resolution":"720P","unit_price":"1.2"}'),
    ).toBeNull()
    expect(parseVideoPricingSnapshot('{"billing_mode":"video","resolution":"720P","unit_price":true}')).toBeNull()
  })

  it('prices a snapshot without a resolution (the display never reads the tier)', () => {
    expect(parseVideoPricingSnapshot('{"billing_mode":"video","unit_price":1.2}')).toEqual({
      billing_mode: 'video',
      resolution: '',
      unit_price: 1.2,
    })
    expect(parseVideoPricingSnapshot('{"billing_mode":"video_token","unit_price":70}')).toEqual({
      billing_mode: 'video_token',
      resolution: '',
      unit_price: 70,
    })
  })

  it('prices a snapshot whose resolution is not a string', () => {
    expect(parseVideoPricingSnapshot('{"billing_mode":"video","resolution":720,"unit_price":1.2}')).toEqual({
      billing_mode: 'video',
      resolution: '',
      unit_price: 1.2,
    })
  })
})

describe('formatVideoSeconds', () => {
  it('shows one decimal when the millisecond observation is not whole seconds', () => {
    expect(formatVideoSeconds(5500, 6)).toBe('5.5')
    expect(formatVideoSeconds(500, 1)).toBe('0.5')
  })

  it('rounds an exact half-tenth upward in both directions of the binary drift', () => {
    // 1550 and 2550 are both exact half-tenths (x.x5 s); their binary
    // representations sit on opposite sides of the boundary, so a naive
    // float rounding reads one as 1.6 and the other as 2.5. Both must
    // round up the same way.
    expect(formatVideoSeconds(1550, 2)).toBe('1.6')
    expect(formatVideoSeconds(2550, 3)).toBe('2.6')
    expect(formatVideoSeconds(999, 1)).toBe('1.0')
    expect(formatVideoSeconds(49, 0)).toBe('0.0')
  })

  it('shows a whole number when the millisecond observation lands on a second', () => {
    expect(formatVideoSeconds(12000, 12)).toBe('12')
    expect(formatVideoSeconds(0, 0)).toBe('0')
  })

  it('falls back to the rounded whole-second column when no milliseconds were observed', () => {
    expect(formatVideoSeconds(null, 7)).toBe('7')
    expect(formatVideoSeconds(null, 0)).toBe('0')
  })

  it('reads a zero millisecond observation as unobserved, like null', () => {
    // Zero milliseconds is "nothing observed" — the same reading the
    // pages' display conditions apply ((usage_ms ?? 0) > 0) — not a
    // zero-second delivery, so the whole-second column is the fallback.
    expect(formatVideoSeconds(0, 5)).toBe('5')
    expect(formatVideoSeconds(0, 0)).toBe('0')
  })

  it('reads the millisecond column in preference to a stale whole-second value', () => {
    // What is pinned here is the precedence itself: whenever a
    // millisecond observation exists it is the precise reading and wins
    // over the rounded whole-second column beside it.
    expect(formatVideoSeconds(12000, 5)).toBe('12')
  })
})

describe('videoUnitPriceLine', () => {
  it('wording per second in zh-CN and en', () => {
    const snapshot = parseVideoPricingSnapshot(videoSnapshot)
    expect(videoUnitPriceLine(snapshot, tZh)).toBe(perSecondPriceZh)
    expect(videoUnitPriceLine(snapshot, tEn)).toBe(perSecondPriceEn)
  })

  it('wording per million tokens in zh-CN and en', () => {
    const snapshot = parseVideoPricingSnapshot(tokenSnapshot)
    expect(videoUnitPriceLine(snapshot, tZh)).toBe(perMillionPriceZh)
    expect(videoUnitPriceLine(snapshot, tEn)).toBe(perMillionPriceEn)
  })

  it('renders the em-dash no-snapshot mark when there is nothing to price from', () => {
    expect(videoUnitPriceLine(null, tZh)).toBe('—')
    expect(videoUnitPriceLine(null, tEn)).toBe('—')
  })

  it('formats the price through the console money format (four-decimal rounding)', () => {
    const snapshot = parseVideoPricingSnapshot('{"billing_mode":"video","resolution":"720P","unit_price":1.234567}')
    // The zh expectation is pinned as an escaped literal so the wording is
    // on record without locale copy in this source file.
    expect(videoUnitPriceLine(snapshot, tZh)).toBe('1.2346 \u5143/\u79d2')
    expect(videoUnitPriceLine(snapshot, tEn)).toBe('1.2346 CNY/s')
  })
})
