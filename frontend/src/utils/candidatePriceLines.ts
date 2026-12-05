// frontend/src/utils/candidatePriceLines.ts
//
// The price lines a candidate's cell renders, shared by the provider detail
// page's price column and the model detail page's billing/price column: the
// billing mode decides which slot means anything — an image-billed mapping
// prices per delivered image out of its tier table, a video-billed one per
// delivered unit per resolution tier (the unit follows the mode: a second,
// or a million delivered tokens), and a token-billed one reads its
// per-million prices with the cache pair as a quiet second line (the other
// modes' token slots are inert). The mode tag itself stays per page: only
// the provider page omits it.
//
// Every line stays on one row: the unit trailing the amount is part of the
// price, and a wrapped line reads as an amount plus a stray word. Muted
// second lines use the global .candidate-muted / .candidate-cache-price
// helpers, so the two pages (and anything later) grey out identically.

import { h, type VNodeChild } from 'vue'
import type { BillingMode, ImagePricingTiers, VideoPricingTiers } from '../api/models'
import { formatImagePrice, imagePriceSummary } from './imagePriceSummary'
import { formatVideoPrice, videoPriceLines, videoTierIsGeneric } from './videoPriceSummary'

type Translator = (key: string, named?: Record<string, unknown>) => string

// The fields both price columns read. Satisfied by ModelCandidate and
// ProviderCandidate alike. prices_declared is the server's "primary price
// slots were filled at write time" fact — absent on servers predating it,
// in which case the display keeps the raw stored numbers.
export type PricedCandidate = {
  billing_mode: BillingMode
  image_pricing_tiers: ImagePricingTiers | null
  video_pricing_tiers: VideoPricingTiers | null
  audio_unit_price: number | null
  input_price: number
  output_price: number
  cache_write_price: number | null
  cache_read_price: number | null
  prices_declared?: boolean
}

// One single-row line; the style rides inline so the page helpers a line may
// also carry (the muted grey, the quiet cache tone) stay untouched.
function priceLine(extra: { class?: string }, text: string): VNodeChild {
  return h('div', { ...extra, style: 'white-space: nowrap' }, text)
}

export function candidatePriceLines(row: PricedCandidate, t: Translator): VNodeChild[] {
  if (row.billing_mode === 'image') {
    const summary = imagePriceSummary(row.image_pricing_tiers)
    if (!summary) {
      return [priceLine({ class: 'candidate-muted' }, t('providers.candidateImageUnpriced'))]
    }
    if (summary.range) {
      return [priceLine({}, t('providers.candidateImagePriceRange', { min: formatImagePrice(summary.min), max: formatImagePrice(summary.max) }))]
    }
    return [priceLine({}, t('providers.candidateImagePrice', { price: formatImagePrice(summary.min) }))]
  }
  if (row.billing_mode === 'audio') {
    // One price is the whole declaration; its absence is unpriced, the
    // image table's own muted treatment. A stored 0 the server flagged
    // undeclared means the same thing — "no character price was ever set",
    // not "free" — so it gets the same muted note; an explicitly free row
    // (declared) keeps its 0 on display.
    if (row.audio_unit_price === null || (row.prices_declared === false && row.audio_unit_price === 0)) {
      return [priceLine({ class: 'candidate-muted' }, t('providers.candidateAudioUnpriced'))]
    }
    return [priceLine({}, t('providers.candidateAudioPrice', { price: row.audio_unit_price }))]
  }
  if (row.billing_mode === 'video' || row.billing_mode === 'video_token') {
    // Both video billing modes read the one tier table; the wording carries
    // the unit — per delivered second, or per million delivered tokens — so
    // a per-million row never reads as a per-second price.
    const perToken = row.billing_mode === 'video_token'
    const lines = videoPriceLines(row.video_pricing_tiers)
    if (lines.length === 0) {
      return [
        priceLine(
          { class: 'candidate-muted' },
          t(perToken ? 'providers.candidateVideoTokenUnpriced' : 'providers.candidateVideoUnpriced'),
        ),
      ]
    }
    const named = perToken ? 'providers.candidateVideoTokenPrice' : 'providers.candidateVideoPrice'
    const generic = perToken ? 'providers.candidateVideoTokenPriceGeneric' : 'providers.candidateVideoPriceGeneric'
    return lines.map((line) =>
      priceLine(
        {},
        videoTierIsGeneric(line)
          ? t(generic, { price: formatVideoPrice(line.price) })
          : t(named, { resolution: line.resolution, price: formatVideoPrice(line.price) }),
      ),
    )
  }
  // Stored zeros the server flagged undeclared mean "no price was ever set",
  // not "free" — the muted unpriced note takes the slots' place. An
  // explicitly free row (declared) keeps its plain 0 / 0, and rows from
  // servers without the declaration fact display exactly as before.
  const lines: VNodeChild[] = []
  if (row.prices_declared === false && !row.input_price && !row.output_price) {
    lines.push(priceLine({ class: 'candidate-muted' }, t('providers.candidateUnpriced')))
  } else {
    lines.push(priceLine({}, `${row.input_price} / ${row.output_price}`))
  }
  if (row.cache_write_price !== null || row.cache_read_price !== null) {
    lines.push(
      priceLine({ class: 'candidate-cache-price' }, t('providers.candidateCachePrice', { write: row.cache_write_price ?? '-', read: row.cache_read_price ?? '-' })),
    )
  }
  return lines
}
