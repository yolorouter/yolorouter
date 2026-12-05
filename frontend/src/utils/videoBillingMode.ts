// frontend/src/utils/videoBillingMode.ts
//
// Video billing facts the candidate editor needs about an upstream: which
// providers may sell per-million-token video billing at all, and which mode
// a video model's new mapping should start from when a provider is picked.
// The host rules mirror the gateway's own dialect detectors so the editor's
// offer never promises something the save would refuse.

import type { BillingMode } from '../api/models'

// The closed resolution vocabulary a named video tier may spell. The generic
// tier is the empty string, a different thing from these names.
export const VIDEO_TIER_NAMES = ['480P', '720P', '1080P', '4K'] as const

// isArkBaseUrl reports whether a provider base URL points at Volcengine
// Ark: its hostname ends with .volces.com. Ark is the only upstream whose
// task query reports token usage, so it is the only one the per-million-
// tokens video mode may be configured on — the same rule the save path
// enforces server-side.
export function isArkBaseUrl(baseURL: string): boolean {
  try {
    return new URL(baseURL).hostname.endsWith('.volces.com')
  } catch {
    return false
  }
}

// isPerSecondVideoUpstream reports whether the provider is one of the video
// vendors whose delivered seconds the gateway observes (DashScope, Kling,
// MiniMax) — the mappings a video model starts on per-second billing.
function isPerSecondVideoUpstream(baseURL: string): boolean {
  let host: string
  try {
    host = new URL(baseURL).hostname
  } catch {
    return false
  }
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
// per-million tokens on Ark (the one upstream that can settle it),
// per second on the seconds-settled video vendors, plain token anywhere
// else. A preselected mode is only a default — the admin can change it.
export function suggestedVideoBillingMode(baseURL: string, outputsVideo: boolean): BillingMode {
  if (!outputsVideo) return 'token'
  if (isArkBaseUrl(baseURL)) return 'video_token'
  if (isPerSecondVideoUpstream(baseURL)) return 'video'
  return 'token'
}

// isStandardVideoTierName reports whether a stored tier resolution is one
// the vocabulary defines, compared the way the backend compares them:
// surrounding whitespace trimmed, case folded. A name outside the
// vocabulary cannot be saved, so the editor shows such a row only to
// delete it.
export function isStandardVideoTierName(name: string): boolean {
  const folded = name.trim().toUpperCase()
  return (VIDEO_TIER_NAMES as readonly string[]).includes(folded)
}
