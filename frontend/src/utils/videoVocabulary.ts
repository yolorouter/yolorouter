// The playground's local mirror of the backend's video vocabulary, in
// one place.
//
// A video run's two axes are judged by the videos protocol before the
// stream starts: an out-of-range duration or an unparsable size is a
// 400 for the whole run, not a silently different clip. The playground
// page judges the same values up front so the console never posts a run
// the endpoint would refuse after the click:
//
//   - seconds: a whole number from 1 to 30 (any whole second in the
//     range — the vocabulary is a range, not a preset list). Mirrors the
//     gateway's video request rule, "seconds must be an integer from 1
//     to 30", in internal/gateway/modality_video.go.
//   - size: WIDTHxHEIGHT with a lowercase x joining two decimal integers
//     of up to five digits each, no leading zeros, no sign, no
//     whitespace. One spelling, no repair guessed at. Mirrors the
//     sizePattern regular expression in
//     internal/protocols/videos/videos.go — the backend's pattern has
//     two extra capture groups for reading the two sides back out; this
//     one drops them.
//
// videoVocabulary.test.ts pins both edges.

export const VIDEO_SIZE_PATTERN = /^[1-9][0-9]{0,4}x[1-9][0-9]{0,4}$/

export function isValidVideoSize(value: string): boolean {
  return VIDEO_SIZE_PATTERN.test(value)
}

export function isValidVideoSeconds(value: number): boolean {
  return Number.isInteger(value) && value >= 1 && value <= 30
}
