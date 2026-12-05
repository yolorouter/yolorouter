import { describe, expect, it } from 'vitest'
import { isVNode, type VNodeChild } from 'vue'
import type { BillingMode } from '../api/models'
import { candidatePriceLines, type PricedCandidate } from './candidatePriceLines'
import enProviders from '../locales/en/providers'
import zhProviders from '../locales/zh-CN/providers'

// The shared price renderer's five branches: an image-billed row reads its
// tier table (unpriced / range / single), a video-billed row reads one line
// per resolution tier (per-second prices, a generic tier getting its own
// wording), a token row reads its per-million prices with the cache pair as
// a quiet second line only when present. The translator stands in for
// vue-i18n by echoing key and named args, so the assertions pin WHICH
// string lands in the cell without duplicating locale copy.
const t = (key: string, named?: Record<string, unknown>) =>
  named ? `${key} ${JSON.stringify(named)}` : key

// A translator over the real providers locale strings, for the assertions
// that must pin the exact user-facing wording rather than just the key.
const localeT = (messages: Record<string, unknown>) => (key: string, named?: Record<string, unknown>) => {
  let text = String(messages[key.replace('providers.', '')] ?? key)
  for (const [name, value] of Object.entries(named ?? {})) text = text.replaceAll(`{${name}}`, String(value))
  return text
}

const imageRow = (tiers: PricedCandidate['image_pricing_tiers']): PricedCandidate => ({
  billing_mode: 'image' as BillingMode,
  image_pricing_tiers: tiers,
  video_pricing_tiers: null,
    audio_unit_price: null,
  input_price: 1,
  output_price: 2,
  cache_write_price: null,
  cache_read_price: null,
})

const videoRow = (tiers: PricedCandidate['video_pricing_tiers']): PricedCandidate => ({
  billing_mode: 'video' as BillingMode,
  image_pricing_tiers: null,
  video_pricing_tiers: tiers,
  audio_unit_price: null,
  input_price: 1,
  output_price: 2,
  cache_write_price: null,
  cache_read_price: null,
})

const tokenRow = (cacheWrite: number | null, cacheRead: number | null): PricedCandidate => ({
  billing_mode: 'token' as BillingMode,
  image_pricing_tiers: null,
  video_pricing_tiers: null,
    audio_unit_price: null,
  input_price: 1,
  output_price: 2,
  cache_write_price: cacheWrite,
  cache_read_price: cacheRead,
})

// Narrow one rendered line to its cell facts; a non-vnode here is a bug in
// the renderer under test, not a test-harness concern.
function cell(line: VNodeChild): { text: string; className: string; style: string } {
  if (!isVNode(line)) throw new Error('expected a vnode line')
  return {
    text: String(line.children),
    className: String(line.props?.class ?? ''),
    style: String(line.props?.style ?? ''),
  }
}

describe('audio row', () => {
  it('renders the single character price, or unpriced when unset', () => {
    const row = { billing_mode: 'audio' as BillingMode, image_pricing_tiers: null, video_pricing_tiers: null, audio_unit_price: 350, input_price: 0, output_price: 0, cache_write_price: null, cache_read_price: null }
    const lines = candidatePriceLines(row, (k, n) => (k === 'providers.candidateAudioPrice' ? `¥${n?.price} / M chars` : k))
    expect(lines).toHaveLength(1)
    expect(cell(lines[0]).text).toContain('350')
    const unpriced = candidatePriceLines({ ...row, audio_unit_price: null }, (k) => k)
    expect(cell(unpriced[0]).text).toContain('candidateAudioUnpriced')
  })

  it('shows a stored 0 as the muted unpriced note when undeclared, and as a plain 0 when declared free', () => {
    const row = { billing_mode: 'audio' as BillingMode, image_pricing_tiers: null, video_pricing_tiers: null, audio_unit_price: 0, input_price: 0, output_price: 0, cache_write_price: null, cache_read_price: null }
    // Undeclared: the 0 means "no character price was ever set", not free.
    const undeclared = candidatePriceLines({ ...row, prices_declared: false }, (k) => k)
    expect(cell(undeclared[0]).text).toContain('candidateAudioUnpriced')
    expect(cell(undeclared[0]).className).toBe('candidate-muted')
    // Declared: an explicit free claim keeps its honest 0.
    const declared = candidatePriceLines({ ...row, prices_declared: true }, (k, n) => (k === 'providers.candidateAudioPrice' ? `¥${n?.price} / M chars` : k))
    expect(cell(declared[0]).text).toContain('¥0 / M chars')
    expect(cell(declared[0]).className).not.toBe('candidate-muted')
  })
})

describe('candidatePriceLines', () => {
  it('renders an unpriced image row as a muted note', () => {
    const lines = candidatePriceLines(imageRow(null), t)
    expect(lines).toHaveLength(1)
    expect(cell(lines[0]!).text).toBe('providers.candidateImageUnpriced')
    expect(cell(lines[0]!).className).toBe('candidate-muted')
  })

  it('renders a tier range as min–max', () => {
    const tiers = { mode: 'per_image', tiers: [{ quality: '', size: '', price: 0.2 }, { quality: 'standard', size: '', price: 0.3 }] }
    const lines = candidatePriceLines(imageRow(tiers), t)
    expect(lines).toHaveLength(1)
    const range = cell(lines[0]!).text
    expect(range).toContain('providers.candidateImagePriceRange')
    expect(range).toContain('"min":"0.2"')
    expect(range).toContain('"max":"0.3"')
  })

  it('renders a single-tier table as one price', () => {
    const tiers = { mode: 'per_image', tiers: [{ quality: '', size: '', price: 0.25 }] }
    const lines = candidatePriceLines(imageRow(tiers), t)
    expect(lines).toHaveLength(1)
    expect(cell(lines[0]!).text).toBe('providers.candidateImagePrice {"price":"0.25"}')
  })

  it('renders one per-resolution line for a video table, generic tier apart', () => {
    const tiers = {
      tiers: [
        { resolution: '720P', purchase_price: 0.6, sell_price: 0.7 },
        { resolution: '1080P', purchase_price: 1, sell_price: 1.2 },
      ],
    }
    const lines = candidatePriceLines(videoRow(tiers), t)
    expect(lines).toHaveLength(2)
    expect(cell(lines[0]!).text).toBe('providers.candidateVideoPrice {"resolution":"720P","price":"0.7"}')
    expect(cell(lines[1]!).text).toBe('providers.candidateVideoPrice {"resolution":"1080P","price":"1.2"}')
  })

  it('renders the generic video tier with its own wording', () => {
    const tiers = { tiers: [{ resolution: '', purchase_price: 0.5, sell_price: 0.55 }] }
    const lines = candidatePriceLines(videoRow(tiers), t)
    expect(lines).toHaveLength(1)
    expect(cell(lines[0]!).text).toBe('providers.candidateVideoPriceGeneric {"price":"0.55"}')
  })

  it('renders an unpriced video row as a muted note', () => {
    const lines = candidatePriceLines(videoRow(null), t)
    expect(lines).toHaveLength(1)
    expect(cell(lines[0]!).text).toBe('providers.candidateVideoUnpriced')
    expect(cell(lines[0]!).className).toBe('candidate-muted')
  })

  it('renders per-million-token video lines with their own unit wording', () => {
    // The same tier table the per-second mode reads; the wording is what
    // states the unit, so a per-million row never reads as a per-second
    // price.
    const tiers = {
      tiers: [
        { resolution: '720P', purchase_price: 40, sell_price: 70 },
        { resolution: '', purchase_price: 0, sell_price: 30 },
      ],
    }
    const row = { ...videoRow(tiers), billing_mode: 'video_token' as BillingMode }
    const lines = candidatePriceLines(row, t)
    expect(lines).toHaveLength(2)
    expect(cell(lines[0]!).text).toBe('providers.candidateVideoTokenPrice {"resolution":"720P","price":"70"}')
    expect(cell(lines[1]!).text).toBe('providers.candidateVideoTokenPriceGeneric {"price":"30"}')
  })

  it('formats a per-million-token line the way the per-second lines beside it are written', () => {
    // Through the REAL locale strings this time, not the key echo: a
    // per-token line states its amount like every other money line in the
    // column — the spoken currency word, never a bare symbol — and the
    // generic tier goes by the same name in the list as in the editor.
    const tiers = {
      tiers: [
        { resolution: '720P', purchase_price: 40, sell_price: 70 },
        { resolution: '', purchase_price: 0, sell_price: 30 },
      ],
    }
    const row = { ...videoRow(tiers), billing_mode: 'video_token' as BillingMode }
    const en = candidatePriceLines(row, localeT(enProviders))
    expect(cell(en[0]!).text).toBe('720P 70 CNY/M tokens')
    expect(cell(en[1]!).text).toBe('generic 30 CNY/M tokens')
    const zh = candidatePriceLines(row, localeT(zhProviders))
    // Expected lines are built from the locale strings themselves, so this
    // file stays free of locale copy while still pinning the exact wording.
    expect(cell(zh[0]!).text).toBe(
      zhProviders.candidateVideoTokenPrice.replace('{resolution}', '720P').replace('{price}', '70'),
    )
    expect(cell(zh[1]!).text).toBe(zhProviders.candidateVideoTokenPriceGeneric.replace('{price}', '30'))
  })

  it('renders an unpriced per-million-token video row as its own muted note', () => {
    const row = { ...videoRow(null), billing_mode: 'video_token' as BillingMode }
    const lines = candidatePriceLines(row, t)
    expect(lines).toHaveLength(1)
    expect(cell(lines[0]!).text).toBe('providers.candidateVideoTokenUnpriced')
    expect(cell(lines[0]!).className).toBe('candidate-muted')
  })

  it('keeps every price line on one row, the unit attached to its amount', () => {
    // A wrapped price line reads as an amount plus a stray word, so each
    // line this renderer emits — priced, unpriced note, quiet cache second
    // line — carries the no-wrap rule inline, on every page that shares it.
    const lines = [
      ...candidatePriceLines(tokenRow(0.5, 0.1), t),
      ...candidatePriceLines(videoRow({ tiers: [{ resolution: '720P', purchase_price: 40, sell_price: 70 }] }), t),
      ...candidatePriceLines({ ...videoRow(null), billing_mode: 'video_token' as BillingMode }, t),
      ...candidatePriceLines(imageRow(null), t),
      ...candidatePriceLines({ ...tokenRow(null, null), audio_unit_price: 350, billing_mode: 'audio' as BillingMode }, t),
    ]
    expect(lines.length).toBeGreaterThan(4)
    for (const line of lines) expect(cell(line).style).toContain('white-space: nowrap')
  })

  it('renders token prices with the cache pair as a quiet second line only when present', () => {
    const withCache = candidatePriceLines(tokenRow(0.5, 0.1), t)
    expect(withCache).toHaveLength(2)
    expect(cell(withCache[0]!).text).toBe('1 / 2')
    expect(cell(withCache[1]!).text).toBe('providers.candidateCachePrice {"write":0.5,"read":0.1}')
    expect(cell(withCache[1]!).className).toBe('candidate-cache-price')

    const withoutCache = candidatePriceLines(tokenRow(null, null), t)
    expect(withoutCache).toHaveLength(1)
    expect(cell(withoutCache[0]!).text).toBe('1 / 2')
  })

  it('shows undeclared zero slots as the muted unpriced note, an explicit free row as plain 0 / 0', () => {
    // Undeclared: the stored zeros mean "no price was ever set" — the muted
    // note replaces them rather than parading them as a free-price claim.
    const undeclared = candidatePriceLines({ ...tokenRow(null, null), input_price: 0, output_price: 0, prices_declared: false }, t)
    expect(undeclared).toHaveLength(1)
    expect(cell(undeclared[0]!).text).toBe('providers.candidateUnpriced')
    expect(cell(undeclared[0]!).className).toBe('candidate-muted')

    // Declared: an explicitly free row keeps its honest 0 / 0.
    const declaredFree = candidatePriceLines({ ...tokenRow(null, null), input_price: 0, output_price: 0, prices_declared: true }, t)
    expect(declaredFree).toHaveLength(1)
    expect(cell(declaredFree[0]!).text).toBe('0 / 0')
    expect(cell(declaredFree[0]!).className).not.toBe('candidate-muted')

    // Servers without the declaration fact display exactly as before.
    const legacy = candidatePriceLines({ ...tokenRow(null, null), input_price: 0, output_price: 0 }, t)
    expect(cell(legacy[0]!).text).toBe('0 / 0')
  })
})
