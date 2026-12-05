import { describe, expect, it } from 'vitest'
import { formatFailReason } from './failReason'

// The identity t makes the exact i18n keys visible, so a code that silently
// stopped naming itself is a failed assertion rather than an empty string
// nobody notices.
const t = (key: string) => key

describe('formatFailReason', () => {
  it('maps the local video refusal to its own copy', () => {
    expect(formatFailReason('no_route_supports_request', t)).toBe('failReason.noRouteSupportsRequest')
  })

  it('keeps passing unknown codes through unchanged', () => {
    expect(formatFailReason('some_upstream_words', t)).toBe('some_upstream_words')
  })
})
