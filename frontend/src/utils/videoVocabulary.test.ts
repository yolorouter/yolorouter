// Pins the playground's local mirror of the backend's video vocabulary
// (videoVocabulary.ts). The backend judges a video run's two axes before
// the stream starts — seconds must be a whole number from 1 to 30, and a
// size must be WIDTHxHEIGHT with a lowercase x joining two decimal
// integers of up to five digits each with no leading zero — and the
// page refuses an out-of-vocabulary ask up front so the console never
// posts a run the endpoint would reject after the click. These tables
// pin that mirror on both axes — the size pattern's spelling edges and
// the seconds range whole (every legal second, the refusals around it);
// loosening the pattern or the range here would let a doomed run leave
// the page.
import { describe, expect, it } from 'vitest'

import { VIDEO_SIZE_PATTERN, isValidVideoSeconds, isValidVideoSize } from './videoVocabulary'

describe('isValidVideoSize', () => {
  it.each([
    ['1280x720', true],
    ['1x1', true],
    ['99999x99999', true],
    ['1280X720', false], // a capital X is not the joiner the API defines
    ['0128x720', false], // a leading zero is not a dimension spelling
    ['0x720', false], // a zero dimension is not a size
    ['1280', false], // one half only
    ['1280*720', false], // the joiner must be a lowercase x
    [' 1280x720', false], // surrounding whitespace is not repaired here
    ['100000x720', false], // six digits exceed the five-digit side bound
    ['1280x720x', false], // a trailing x is trailing garbage; the pattern anchors at the end too
    ['', false], // empty is an unset field, never a valid size
  ])('judges %j as %j', (value, expected) => {
    expect(isValidVideoSize(value)).toBe(expected)
  })

  it('exports the exact anchored pattern the backend judges by', () => {
    // Pinning the source string keeps the mirror literal: any drift from
    // the backend's own pattern must pass through this line knowingly.
    expect(VIDEO_SIZE_PATTERN.source).toBe('^[1-9][0-9]{0,4}x[1-9][0-9]{0,4}$')
  })
})

describe('isValidVideoSeconds', () => {
  it.each([
    ...Array.from({ length: 30 }, (_, i) => [i + 1, true] as [number, boolean]), // every whole second in the range, not samples
    [0, false], // below the range
    [31, false], // above the range
    [-1, false], // negative
    [4.5, false], // a fraction is not a whole number of seconds
    [Number.NaN, false], // not a number at all
    [1e9, false], // far above the range
  ] as Array<[number, boolean]>)('judges %j as %j', (value, expected) => {
    expect(isValidVideoSeconds(value)).toBe(expected)
  })
})
