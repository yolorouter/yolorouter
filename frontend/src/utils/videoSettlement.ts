// frontend/src/utils/videoSettlement.ts
//
// Reading helpers for the video settlement digest a request-log row
// carries: the millisecond-precision duration (usage_ms, with the rounded
// whole-second usage_seconds beside it) and the pricing snapshot JSON
// ({billing_mode, resolution, unit_price}) the settlement billed by. The
// list page's usage column and the detail page's usage section both read
// through these helpers, so the two surfaces cannot drift apart on what a
// video row's usage or unit price says — and neither ever re-derives the
// unit price from cost ÷ seconds, which the rounded second count would
// misstate for every job that did not land on a whole second.

import { formatYuan } from './format'

// The billing modes a video settlement can price by, mirroring the
// snapshot the backend writes at task submission (pricingSnapshot in
// internal/service/videotask/service.go): per delivered second, or per
// million delivered tokens.
export type VideoSnapshotBillingMode = 'video' | 'video_token'

export interface VideoPricingSnapshot {
  billing_mode: VideoSnapshotBillingMode
  resolution: string
  unit_price: number
}

// parseVideoPricingSnapshot reads the raw snapshot JSON a video settlement
// wrote. Anything that is not a well-formed snapshot — empty string (rows
// not billed as video, or settled before the snapshot existed), broken
// JSON, a missing billing mode or unit price, an unknown billing mode, or
// a unit price that is not a finite non-negative number — reads as "no
// snapshot" (null). Null, never a fabricated zero: the same honesty rule
// the settled_* price display follows, because an absent price must not
// render as "0 CNY". The resolution tier is display metadata the UI never
// reads, so it is not required: a snapshot without it (or with a
// non-string value) still prices the row and carries resolution "".
export function parseVideoPricingSnapshot(raw: string): VideoPricingSnapshot | null {
  if (!raw) return null
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return null
  }
  if (typeof parsed !== 'object' || parsed === null) return null
  const record = parsed as Record<string, unknown>
  const billingMode = record.billing_mode
  if (billingMode !== 'video' && billingMode !== 'video_token') return null
  const unitPrice = record.unit_price
  if (typeof unitPrice !== 'number' || !Number.isFinite(unitPrice) || unitPrice < 0) return null
  return {
    billing_mode: billingMode,
    resolution: typeof record.resolution === 'string' ? record.resolution : '',
    unit_price: unitPrice,
  }
}

// formatVideoSeconds renders a video row's delivered duration for display:
// the millisecond observation when present (whole seconds read as an
// integer — 12000 reads "12"; everything else keeps exactly one decimal,
// 999 rounding up to "1.0", 5500 reading "5.5"), falling back to the
// rounded whole-second column otherwise. Null counts as "not observed"
// (rows that predate the millisecond field), and so does zero: a 0 ms
// reading is an unmeasured write, not a zero-second delivery — the same
// reading the pages' display conditions apply ((usage_ms ?? 0) > 0) — so
// both fall back to the whole-second column instead of rendering "0" over
// observed seconds. The one-decimal rounding goes through integer tenths
// (Math.round(usageMs / 100)) so an exact half-tenth (x.x5 s) always
// rounds up: 1550 and 2550 sit on opposite sides of the binary
// representation boundary, and a float toFixed would read them "1.6" and
// "2.5" — the integer path reads both "…6". The list usage cell and the
// detail duration field share this one function, so a row never reads
// "5.5" on one surface and "6" (the rounded value) on the other.
export function formatVideoSeconds(usageMs: number | null, usageSeconds: number): string {
  if (usageMs == null || usageMs === 0) return String(usageSeconds)
  if (usageMs % 1000 === 0) return String(usageMs / 1000)
  const tenths = Math.round(usageMs / 100)
  return `${Math.floor(tenths / 10)}.${tenths % 10}`
}

// videoUnitPriceLine renders the snapshot's unit price in the row's own
// billing unit ("1.2 CNY/s", "70 CNY/M tokens"), or the em-dash
// no-snapshot mark when the row carries no readable snapshot. t is
// injected (same shape as formatFailReason) so both pages share one
// wording source per locale.
export function videoUnitPriceLine(
  snapshot: VideoPricingSnapshot | null,
  t: (key: string, args?: Record<string, unknown>) => string,
): string {
  if (!snapshot) return '—'
  const key =
    snapshot.billing_mode === 'video_token'
      ? 'requestLogs.usageVideoTokenUnitPrice'
      : 'requestLogs.usageVideoSecondsUnitPrice'
  return t(key, { price: formatYuan(snapshot.unit_price) })
}
