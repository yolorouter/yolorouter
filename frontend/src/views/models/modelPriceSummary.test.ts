//
// modelPriceSummary — the models list' flat per-model pricing view, called
// directly (no Vue, no fetch). This suite pins the cheapest-row rule of the
// expanded comparison surface: the tag names the first row of the pricing
// page's row sort only when that row is a PRICED token/audio row — a
// video_token row (a tier-billed row, priced or not) must never lead the
// comparison as "cheapest", since it has no comparable single price.
import { describe, expect, it } from 'vitest'
import type { Model, ModelCandidate } from '../../api/models'
import { cheapestComparisonRow, comparisonRows } from './modelPriceSummary'

// A minimal model fixture (the comparison reads id / name / candidates) —
// the same shape the pricing groups suite builds.
function modelFixture(id: number, name: string, candidates: ModelCandidate[]): Model {
  return {
    id,
    name,
    management_status: 1,
    running_status: 'available',
    scheduling_mode: 'failover',
    supports_image_input: null,
    output_modalities: ['text'],
    context_length: null,
    input_modalities: null,
    supports_tools: null,
    supports_reasoning: null,
    temperature: null,
    candidates,
    created_at: '2026-09-01T00:00:00Z',
  }
}

// A candidate with prices_declared deliberately ABSENT (the legacy-server
// shape — the field is optional), so pricing is judged by the zero-value
// heuristic alone.
function legacyCandidate(overrides: Partial<ModelCandidate> = {}): ModelCandidate {
  return {
    id: 1,
    provider_id: 10,
    provider_name: 'alpha',
    provider_model_name: 'alpha-up',
    input_price: 1.5,
    output_price: 2.5,
    cache_write_price: null,
    cache_read_price: null,
    max_output: 4096,
    billing_mode: 'token',
    image_pricing_tiers: null,
    video_pricing_tiers: null,
    audio_unit_price: null,
    supports_streaming: null,
    supports_function_calling: null,
    management_status: 1,
    sort_order: 1,
    verification_status: 1,
    routable: true,
    blocked_by: '',
    last_test_result: 0,
    last_test_duration_ms: null,
    last_tested_at: null,
    binding_count: 0,
    ...overrides,
  }
}

describe('cheapestComparisonRow', () => {
  it('a model whose only row is video_token has no cheapest row', () => {
    // Priced or not, a per-million-tokens video row is a tier-billed row
    // with no comparable single price: it sorts into the tier bucket, and
    // the cheapest tag never names it — the priced token row control beside
    // it pins what the tag does name.
    const videoTokenOnly = modelFixture(1, 'video-token-only', [
      legacyCandidate({ id: 1, provider_model_name: 'vt-only', billing_mode: 'video_token', input_price: 9, output_price: 12 }),
    ])
    expect(cheapestComparisonRow(comparisonRows(videoTokenOnly))).toBeNull()

    const withTokenRow = modelFixture(2, 'token-and-video-token', [
      legacyCandidate({ id: 2, provider_model_name: 'vt-higher', billing_mode: 'video_token', input_price: 9, output_price: 12 }),
      legacyCandidate({ id: 3, provider_name: 'beta', provider_model_name: 'token-row', input_price: 4, output_price: 5 }),
    ])
    expect(cheapestComparisonRow(comparisonRows(withTokenRow))?.candidate.provider_model_name).toBe('token-row')
  })
})
