import { describe, expect, it } from 'vitest'
import { billingModeDisplay } from './billingModeDisplay'

// One vocabulary table for the billing-mode tags the mapping tables render:
// every mode names its own entry — the per-million-tokens video mode must
// not fall through to the generic token default, and the plain token row
// beside it pins that fall-through.
describe('billingModeDisplay', () => {
  it('names the per-million-token video mode its own tag instead of the token default', () => {
    expect(billingModeDisplay('video_token')).toEqual({ labelKey: 'models.billingModeVideoToken', tagType: 'success' })
    expect(billingModeDisplay('token')).toEqual({ labelKey: 'models.billingPerToken', tagType: 'default' })
    expect(billingModeDisplay('video')).toEqual({ labelKey: 'models.billingPerVideo', tagType: 'success' })
  })
})
