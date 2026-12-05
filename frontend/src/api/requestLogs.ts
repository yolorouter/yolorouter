// frontend/src/api/requestLogs.ts
//
// API client for request-log list + detail + CSV export.
// Mirrors the backend DTOs defined in
// internal/service/request_log_service.go (RequestLogListItem /
// RequestLogDetail) and the AttemptRecord shape in
// internal/gateway/types.go. Filter params match the query keys parsed by
// internal/handler/request_log_handler.go (request_id / api_key_id /
// model_name / provider_id / status / is_stream / w3c_trace_id / start /
// end). w3c_trace_id is matched exactly (no fuzzy semantics on the wire).
//
// CSV export bypasses apiFetch: the response is a UTF-8-BOM text/csv stream,
// not the JSON envelope, so the regular envelope parser would reject it.
// The handler also cannot swap to the JSON envelope mid-stream once the BOM
// is on the wire — see ExportRequestLogsCSV in request_log_handler.go.
import { apiFetch } from './client'
import type { BillingMode } from './models'

// Mirrors repository.StatusSuccess / StatusFailed / StatusPartial /
// StatusCancelled / StatusRejected. The empty-string "all" bucket is a
// UI-only state (no filter sent); the backend's `validStatusClasses` map
// accepts "" but we treat it as "absent" on the client for clarity.
export type StatusClass = 'success' | 'failed' | 'partial' | 'cancelled' | 'rejected'

// Mirrors service.RequestLogListItem. `attempts` is the total count of every
// candidate try; key_switches / failovers break it down by kind, and the
// full per-attempt sequence lives on the detail DTO's attempts_detail.
export interface RequestLogRow {
  request_id: string
  api_key_id: number | null
  /** Username of the account owning the request's key; '' for unattributed (auth-rejected) rows. */
  username: string
  model_name: string
  /** Endpoint the caller hit, e.g. /v1/chat/completions; '' for pre-relay rejects. */
  request_path: string
  /** "" for a caller request, "vision_fallback" for a describe sub-call working for parent_request_id. */
  source: string
  parent_request_id: string
  provider_id: number | null
  provider_name: string
  is_stream: boolean
  status_code: number
  status_class: StatusClass
  input_tokens: number
  output_tokens: number
  cache_write_tokens: number
  cache_read_tokens: number
  /** Delivered-image count from the per-image settlement snapshot; 0 = the row settled in tokens (or went unpriced). */
  image_count: number
  /** Delivered seconds of a settled video job; 0 on every non-video row (the usage column then reads tokens). */
  usage_seconds: number
  /** Millisecond-precision form of usage_seconds — the exact delivered
   *  duration a per-second video row's money was computed from. Null on
   *  rows that never observed a duration: token-billed video rows, jobs
   *  whose upstream stayed silent, and rows predating the column. */
  usage_ms: number | null
  /** What a video settlement priced by — billing mode, resolution tier,
   *  unit price — as the server's stored JSON string (see
   *  utils/videoSettlement.ts for the parsed shape). '' on every row not
   *  billed as a video, or settled before the snapshot existed. */
  video_pricing_snapshot: string
  /** Billable characters a speech request counted, in the settling provider's own meter. */
  usage_characters: number
  /** Price of one delivered image from the same snapshot; null when image_count is 0. */
  image_unit_price: number | null
  cost_micros: number
  cost_known: boolean
  fail_reason: string | null
  attempts: number
  /** Same-provider key rotations within this request's retries. */
  key_switches: number
  /** Provider-to-provider switches within this request's retries. */
  failovers: number
  /** Provider-side model name of the attempt that produced the outcome. */
  final_provider_model: string
  duration_ms: number
  created_at: string
}

export interface RequestLogPage {
  total: number
  page: number
  page_size: number
  list: RequestLogRow[]
}

// Mirrors gateway.AttemptRecord. `outcome` is one of the AttemptOutcome*
// constants in internal/gateway/types.go (success / auth_failed /
// rate_limited / conn_error / server_error / client_error / bad_status) —
// kept as a string here so the frontend's outcome label/colour map is the
// single source of truth for display.
export interface AttemptRecord {
  candidate_id: number
  provider_id: number
  provider_name: string
  provider_model_name: string
  key_id: number
  key_label: string
  status_code: number
  outcome: string
  fail_reason: string
  // Full URL this attempt dispatched to. Empty when the attempt failed before
  // any request was sent (provider missing, negotiate/build/decrypt failure).
  upstream_url: string
}

// Mirrors service.RequestLogDetail's body fields.
// The four *_body strings are the redacted, non-stream bodies embedded
// directly in the detail response; empty string means "not recorded" (early
// failure before body capture, or a stream request where the response body
// lives on disk instead — see has_stream_body / stream_body_path below).
/** The parsed form of a per-image settlement's snapshot: what priced the row. */
export interface ImagePricingSnapshot {
  billing_mode: BillingMode
  request_quality: string
  request_size: string
  request_n: number
  actual_n: number
  unit_price: number
  price_source: string
  unit: string
  prompt_tokens?: number
  output_tokens?: number
}

export interface RequestLogDetail extends RequestLogRow {
  /** W3C trace-id from the caller's traceparent header, flattened to "" when
   *  the request carried no tracing context (or predates the column). */
  w3c_trace_id: string
  /** Normalized calling-tool name (claude-code / codex / …), flattened to ""
   *  when the recognizer found no agent signature (or the row predates the
   *  column). See utils/agentClient.ts for the enum mirror. */
  agent_client: string
  /** The calling tool's own session identifier (NOT the admin login
   *  session), flattened the same way. "" whenever agent_client is "" —
   *  the recognizer never yields a session without a client. */
  agent_session_id: string
  /** The counting rule the characters were metered under ("" when the row carries no audio snapshot). */
  usage_meter: string
  attempts_detail: AttemptRecord[]
  // Price snapshot: the four unit prices (per million tokens) this row was
  // actually billed with, captured at settlement. All four are null together
  // on rows that predate the snapshot or whose cost could not be priced —
  // rendered as "no snapshot", never as zeros.
  settled_input_price: number | null
  settled_output_price: number | null
  settled_cache_write_price: number | null
  settled_cache_read_price: number | null
  /** What a per-image settlement priced by, as the server's JSON string.
   *  Empty on every row not billed per image. */
  image_pricing_snapshot: string
  // upstream_url is the full URL the gateway dispatched to for the final
  // attempt (e.g. https://api.openai.com/v1/chat/completions); '' when not
  // recorded (pre-migration row or a request rejected pre-relay).
  // request_path is inherited from the row shape.
  upstream_url: string
  // request_headers is the caller's headers as a JSON object string, with
  // sensitive headers masked server-side. Empty = not captured.
  request_headers: string
  request_body: string
  upstream_request_body: string
  response_body: string
  upstream_response_body: string
  stream_body_path: string
  stream_body_truncated: boolean
  has_stream_body: boolean
  /** The sent-SSE capture file's content, inlined by the backend under the
   *  same 1 MiB truncation guard as the other inline bodies (with the same
   *  readable truncation marker appended when cut). "" when no capture
   *  exists — non-streaming requests, capture failure, or the file being
   *  gone from disk. The uncapped raw bytes stay on the dedicated
   *  /body/stream endpoint; this field is the capped inline copy. */
  stream_body: string
  // Input-compression audit fields. compressors_applied != '' OR
  // compress_skip_reason != '' means compression was relevant for this request.
  compress_estimated_tokens_saved: number
  compress_estimated_cost_saved_micros: number
  compress_skip_reason: string
  compressors_applied: string
  compressed_request_body: string
}

export interface RequestLogListParams {
  request_id?: string
  api_key_id?: number
  /** Narrow to rows owned by one account (key owner). */
  user_id?: number
  model_name?: string
  provider_id?: number
  status?: StatusClass
  key_prefix?: string
  /** W3C trace-id exact-match filter; absent = filter off (the backend
   *  distinguishes "param absent" from "param empty" — an empty value is a
   *  real constraint matching zero rows — but buildQuery strips empty
   *  strings, so this page only ever sends non-empty values). */
  w3c_trace_id?: string
  /** Caller-side request path, matched exactly; a trailing "/" selects the whole subtree. */
  request_path?: string
  /** "" = all rows, "vision_fallback" = describe sub-calls, "caller" = normal requests. */
  source?: string
  /** Normalized calling-tool name (claude-code / codex / …), matched exactly.
   *  The value set is the gateway recognizer's client enum — see
   *  utils/agentClient.ts, the frontend mirror of that enum. */
  agent_client?: string
  is_stream?: boolean
  cost_known?: boolean
  start?: string
  end?: string
  page: number
  page_size: number
}

// buildQuery turns a sparse param object into URLSearchParams, skipping
// undefined / null / empty-string values so absent filters don't end up as
// `?key=` on the wire (the backend's apply*QueryParam helpers treat "" as
// "param absent" anyway, but staying explicit here keeps the request URL
// readable and means a future backend that rejects empty values doesn't
// break the page).
function buildQuery(params: Record<string, string | number | boolean | undefined | null>): URLSearchParams {
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '') continue
    sp.set(k, String(v))
  }
  return sp
}

export function listRequestLogs(filter: RequestLogListParams): Promise<RequestLogPage> {
  const sp = buildQuery({
    page: filter.page,
    page_size: filter.page_size,
    request_id: filter.request_id,
    api_key_id: filter.api_key_id,
    user_id: filter.user_id,
    model_name: filter.model_name,
    provider_id: filter.provider_id,
    status: filter.status,
    key_prefix: filter.key_prefix,
    request_path: filter.request_path,
    source: filter.source,
    agent_client: filter.agent_client,
    is_stream: filter.is_stream,
    cost_known: filter.cost_known,
    w3c_trace_id: filter.w3c_trace_id,
    start: filter.start,
    end: filter.end,
  })
  return apiFetch(`/api/admin/request-logs?${sp.toString()}`)
}

export function getRequestLogDetail(requestId: string): Promise<RequestLogDetail> {
  return apiFetch(`/api/admin/request-logs/${encodeURIComponent(requestId)}`)
}

// STREAM_BODY_PREVIEW_CAP bounds how much of a captured stream body this
// page loads into a JS string / the DOM. The backend allows a capture up to
// 1GiB (gateway/stream.go's maxStreamBodyFileBytes) before it even starts
// truncating — buffering that much into one JS string and handing it to
// NCode for syntax highlighting can hang or crash the admin's browser tab.
// handler.GetRequestLogBodyStream serves the file via
// http.ServeContent, which already supports Range requests, so a Range
// header caps what we actually transfer and hold in memory.
export const STREAM_BODY_PREVIEW_CAP = 2 * 1024 * 1024 // 2 MiB

export interface StreamBodyPreview {
  text: string
  truncated: boolean
  rawUrl: string
}

// streamRequestLogBody fetches up to STREAM_BODY_PREVIEW_CAP bytes of the raw
// sent-SSE capture for a streaming request (handler.GetRequestLogBodyStream),
// via a Range request so neither the network transfer nor the in-memory
// string ever exceeds the cap regardless of how large the actual capture is.
// `truncated` is true when the file is larger than what was fetched — the
// caller can offer `rawUrl` as a "view full file" escape hatch that lets the
// browser handle the full download/render itself, entirely outside this
// page's own JS string/DOM. Deliberately bypasses apiFetch: the response is
// raw text, not the JSON envelope — same reasoning as exportRequestLogsCSV
// above. A missing/failed body degrades to an empty, non-truncated result
// rather than throwing, since the detail page already knows from
// has_stream_body whether a body should exist and just shows "not recorded".
export async function streamRequestLogBody(
  requestId: string,
  timeoutMs = 30_000,
): Promise<StreamBodyPreview> {
  const rawUrl = `/api/admin/request-logs/${encodeURIComponent(requestId)}/body/stream`
  // This bypasses apiFetch (raw text, not the JSON envelope), so it must arm
  // its own abort timeout — otherwise a stalled on-disk file serve (slow disk,
  // near-1GiB file, wedged connection) leaves `await res.text()` hanging
  // forever, spinning the detail page's "stream chunks" loader with no way to
  // recover. The signal covers the body read too, not
  // just the initial response.
  const controller = new AbortController()
  const timeout = setTimeout(() => controller.abort(), timeoutMs)
  try {
    const res = await fetch(rawUrl, {
      method: 'GET',
      credentials: 'include',
      headers: { Range: `bytes=0-${STREAM_BODY_PREVIEW_CAP - 1}` },
      signal: controller.signal,
    })
    if (!res.ok) return { text: '', truncated: false, rawUrl }
    const text = await res.text()
    // http.ServeContent replies 206 with Content-Range "bytes 0-N/total" when
    // it honored the Range header and more bytes remain; a 200 (Range ignored
    // or the whole file already fit under the cap) means we got everything.
    let truncated = res.status === 206
    const contentRange = res.headers.get('Content-Range')
    if (truncated && contentRange) {
      const total = Number(contentRange.split('/')[1])
      if (Number.isFinite(total) && total <= STREAM_BODY_PREVIEW_CAP) truncated = false
    }
    return { text, truncated, rawUrl }
  } catch {
    // Timeout (abort), network failure, or a read stall — degrade to an empty,
    // non-truncated result, same as a missing/failed body, so the caller's
    // finally always runs and the loader never hangs.
    return { text: '', truncated: false, rawUrl }
  } finally {
    clearTimeout(timeout)
  }
}

// exportRequestLogsCSV streams the current filter as a CSV download. Uses a
// transient <a download> element to trigger the browser's "Save As" flow
// rather than window.location.href = url, which would navigate the SPA away
// and lose filter state if the user comes back. RevokeObjectURL cleans up
// the blob URL after the click — without it, every export leaks a Blob in
// memory until the next full page reload.
export async function exportRequestLogsCSV(filter: Omit<RequestLogListParams, 'page' | 'page_size'>): Promise<void> {
  const sp = buildQuery({
    request_id: filter.request_id,
    api_key_id: filter.api_key_id,
    user_id: filter.user_id,
    model_name: filter.model_name,
    provider_id: filter.provider_id,
    status: filter.status,
    key_prefix: filter.key_prefix,
    request_path: filter.request_path,
    source: filter.source,
    agent_client: filter.agent_client,
    is_stream: filter.is_stream,
    cost_known: filter.cost_known,
    w3c_trace_id: filter.w3c_trace_id,
    start: filter.start,
    end: filter.end,
  })
  const url = `/api/admin/request-logs/export?${sp.toString()}`
  let res: Response
  try {
    res = await fetch(url, { credentials: 'include' })
  } catch {
    throw new Error('network error during CSV export')
  }
  if (!res.ok) {
    throw new Error(`CSV export failed: HTTP ${res.status}`)
  }
  const blob = await res.blob()
  // Prefer the server's timestamped filename; fall back to an ISO timestamp
  // so repeated exports in the same second don't silently overwrite each
  // other in the browser's downloads folder.
  const disposition = res.headers.get('Content-Disposition') ?? ''
  const match = /filename="?([^"]+)"?/.exec(disposition)
  const fallback = `request-logs-${new Date().toISOString().replace(/[:.]/g, '-')}.csv`
  const filename = match?.[1] ?? fallback
  const objectUrl = URL.createObjectURL(blob)
  try {
    const a = document.createElement('a')
    a.href = objectUrl
    a.download = filename
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
  } finally {
    URL.revokeObjectURL(objectUrl)
  }
}
