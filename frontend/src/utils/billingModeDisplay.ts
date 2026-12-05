// frontend/src/utils/billingModeDisplay.ts
//
// The billing-mode tag the mapping tables render (label key + tag color),
// keyed to the same billing-mode vocabulary everywhere: one table instead of
// two parallel ternary cascades drifting apart. Image and both video modes
// carry their own tier tables; token reads the per-million slots — colors
// keep the families distinct at a glance. Lives in utils/ so both the shared
// candidate table's component and the pricing page's pure layer can use it
// (components never import from views).

import type { BillingMode } from '../api/models'

export function billingModeDisplay(mode: BillingMode): { labelKey: string; tagType: 'info' | 'success' | 'default' } {
  if (mode === 'image') return { labelKey: 'models.billingPerImage', tagType: 'info' }
  if (mode === 'video') return { labelKey: 'models.billingPerVideo', tagType: 'success' }
  if (mode === 'video_token') return { labelKey: 'models.billingModeVideoToken', tagType: 'success' }
  if (mode === 'audio') return { labelKey: 'models.billingModeAudio', tagType: 'info' }
  return { labelKey: 'models.billingPerToken', tagType: 'default' }
}
