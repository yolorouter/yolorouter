// frontend/src/utils/videoBillingMode.ts
//
// Video billing facts the candidate editor needs about an upstream: which
// providers may sell per-million-token video billing at all, and which mode
// a video model's new mapping should start from when a provider is picked.
// The host rules mirror the gateway's own dialect detectors on every base
// URL the provider form can save, so the editor's offer never promises
// something the save would refuse. The module also renders the
// billing-mode dropdown's greyed-out entry as a two-line label
// (renderBillingModeLabel): the selected value shows the mode name alone,
// a menu row adds the refusal reason under it.

import { h, type VNodeChild } from 'vue'
import type { BillingMode } from '../api/models'

// The closed resolution vocabulary a named video tier may spell. The generic
// tier is the empty string, a different thing from these names.
export const VIDEO_TIER_NAMES = ['480P', '720P', '1080P', '4K'] as const

// validOptionalPort mirrors the gateway's URL parser: a port is well-formed
// when it is empty or a colon followed by digits only — anything else after
// the last colon stays part of the host.
function validOptionalPort(port: string): boolean {
  if (port === '') return true
  if (port[0] !== ':') return false
  for (let i = 1; i < port.length; i++) {
    const ch = port[i]
    if (ch < '0' || ch > '9') return false
  }
  return true
}

// splitHostPort strips a well-formed port and unwraps a bracketed IPv6
// host, the way the gateway's parser does. A malformed port is where the
// two differ in mechanism — the gateway refuses the whole URL, this keeps
// the tail inside the host — but the verdict agrees: neither matches a
// vendor suffix.
function splitHostPort(hostPort: string): string {
  const colon = hostPort.lastIndexOf(':')
  if (colon !== -1 && validOptionalPort(hostPort.slice(colon))) {
    const bracket = hostPort.lastIndexOf(']')
    if (bracket < colon) hostPort = hostPort.slice(0, colon)
  }
  if (hostPort.startsWith('[')) return hostPort.slice(1, -1)
  return hostPort
}

// hostnameOf reads the authority host out of a base URL the way the
// gateway's Go URL parser reports it, on every base URL the provider form
// can save: the scheme must start at the first character (a leading space
// is a parse failure — never trimmed), userinfo and a well-formed trailing
// port are dropped, and the host's case is preserved — no lowercasing. A
// scheme without an authority parses with an empty host. Returns null when
// the string does not parse at all.
function hostnameOf(baseURL: string): string | null {
  const scheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:/.exec(baseURL)
  if (!scheme) return null
  const rest = baseURL.slice(scheme[0].length)
  if (!rest.startsWith('//')) {
    // No authority component: an empty host, as the gateway reports too.
    return ''
  }
  let authority = rest.slice(2)
  const authorityEnd = authority.search(/[/?#]/)
  if (authorityEnd !== -1) authority = authority.slice(0, authorityEnd)
  const at = authority.lastIndexOf('@')
  if (at !== -1) authority = authority.slice(at + 1)
  return splitHostPort(authority)
}

// isArkBaseUrl reports whether a provider base URL points at Volcengine
// Ark: its host ends with .volces.com. Ark is the only upstream whose task
// query reports token usage, so it is the only one the per-million-tokens
// video mode may be configured on — the same rule the save path enforces
// server-side, judged on the same host spelling.
export function isArkBaseUrl(baseURL: string): boolean {
  const host = hostnameOf(baseURL)
  return host !== null && host.endsWith('.volces.com')
}

// isPerSecondVideoUpstream reports whether the provider is one of the video
// vendors whose delivered seconds the gateway observes (DashScope, Kling,
// MiniMax) — the mappings a video model starts on per-second billing. The
// host shapes mirror the gateway's own detectors: bare or subdomain hosts
// for the DashScope families, any subdomain for Kling, the one exact host
// for MiniMax.
function isPerSecondVideoUpstream(baseURL: string): boolean {
  const host = hostnameOf(baseURL)
  if (host === null) return false
  return (
    host === 'dashscope.aliyuncs.com' ||
    host === 'dashscope-intl.aliyuncs.com' ||
    host.endsWith('.dashscope.aliyuncs.com') ||
    host.endsWith('.dashscope-intl.aliyuncs.com') ||
    host.endsWith('.maas.aliyuncs.com') ||
    host.endsWith('.klingai.com') ||
    host === 'api.minimax.cn'
  )
}

// suggestedVideoBillingMode is the billing mode a NEW mapping for a model
// that outputs video should start from when this provider is selected:
// per-million tokens on Ark (the one upstream that can settle it), per
// second on the seconds-settled video vendors, plain token anywhere else. A
// preselected mode is only a default — the admin can change it.
export function suggestedVideoBillingMode(baseURL: string, outputsVideo: boolean): BillingMode {
  if (!outputsVideo) return 'token'
  if (isArkBaseUrl(baseURL)) return 'video_token'
  if (isPerSecondVideoUpstream(baseURL)) return 'video'
  return 'token'
}

// The candidate editor's billing-mode dropdown renders through this helper
// (as NSelect's render-label): the menu shows the per-million-tokens entry's
// refusal reason as a second, small, wrapping line under the mode name — one
// long string as the label would be truncated in the menu — while the
// selected value shows only the mode name. Styles are inline because the
// dropdown menu teleports outside any component's scoped stylesheet.
export function renderBillingModeLabel(option: { label?: unknown; reason?: unknown }, selected: boolean): VNodeChild {
  const label = String(option.label ?? '')
  const reason = selected || typeof option.reason !== 'string' || option.reason === '' ? null : option.reason
  if (!reason) return label
  return h('div', [
    h('div', label),
    h('div', { style: 'font-size: 12px; opacity: 0.7; line-height: 1.45; white-space: normal; word-break: break-word; max-width: 100%; padding-right: 12px;' }, reason),
  ])
}

// isStandardVideoTierName reports whether a tier resolution names one of the
// vocabulary's NAMED tiers, compared the way the backend compares them:
// surrounding whitespace trimmed, case folded. Not a test for whether a row
// may stay in the editor — the empty string (the generic tier) is a legal
// row that never passes this; see isEditableVideoTierName.
export function isStandardVideoTierName(name: string): boolean {
  const folded = name.trim().toUpperCase()
  return (VIDEO_TIER_NAMES as readonly string[]).includes(folded)
}

// isEditableVideoTierName reports whether a stored tier resolution may stay
// in the editor as an editable row: the named vocabulary, or exactly the
// empty string — the generic tier, a legal row of its own that the save
// path accepts. Whitespace is neither: a typo of the generic tier that the
// save path refuses, so the editor offers such a row for deletion only.
export function isEditableVideoTierName(name: string): boolean {
  return name === '' || isStandardVideoTierName(name)
}
