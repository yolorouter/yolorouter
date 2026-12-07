// Package requestlog composes the request-log list + detail views.
// Strict 3-layer: handler → service → repository. The service
// owns the business-DTO shape (RequestLogListItem / RequestLogDetail), the
// provider_name / username JOIN post-fetch, the attempts_detail JSON
// parse, the status-class derivation at the row level, and the CSV stream
// assembly. The repository owns the SQL filter / pagination / aggregate
// helpers (request_log_query.go).
package requestlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/agentturns"
	"github.com/yolorouter/yolorouter/internal/gateway"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/repository"
	"github.com/yolorouter/yolorouter/pkg/csvutil"
	"github.com/yolorouter/yolorouter/pkg/errcode"
	"github.com/yolorouter/yolorouter/pkg/logger"
)

// RequestLogService is the composition layer over request_log_query.go.
// Stateless mappings only — the replay transcript reads the persisted turn
// store page by page, so there is no assembly state left to hold. No
// masking or permission post-processing — those concerns will hang off this
// struct in later milestones (per-role masking is a likely add).
type RequestLogService struct {
	db *gorm.DB
	// bodiesDir is the absolute data/bodies/ directory the gateway's stream
	// capture writes sent-SSE files under; GetRequestLogDetail resolves a
	// body row's stream_body_path against it to inline stream_body. An empty
	// bodiesDir disables that inlining (stream_body always "") — the list /
	// agent-session paths and any caller that never reads captures.
	bodiesDir string
}

// NewRequestLogService returns a RequestLogService bound to db and bodiesDir.
// db is captured by reference; callers must not close it before this service
// stops being used (same lifecycle convention as every other service in
// internal/).
func NewRequestLogService(db *gorm.DB, bodiesDir string) *RequestLogService {
	return &RequestLogService{db: db, bodiesDir: bodiesDir}
}

// RequestLogListItem is the list-row DTO. It carries no
// plaintext key material (only id/prefix are stored anyway) and no
// attempts_detail blob — only the attempt count, with full attempts reserved
// for the detail endpoint. Username and ProviderName are JOIN'd from
// api_keys / providers at this layer. StatusClass mirrors the list-filter
// buckets so a row and its filter use one definition of "success".
type RequestLogListItem struct {
	RequestID string `json:"request_id"`
	APIKeyID  *uint  `json:"api_key_id"`
	// Username of the account that owns the request's key (request_logs.
	// user_id), batch-resolved post-fetch. Empty for auth-rejected
	// rows with no attributed key.
	Username  string `json:"username"`
	ModelName string `json:"model_name"`
	// RequestPath is the endpoint the caller hit (e.g. /v1/chat/completions);
	// empty for rows rejected before relay and for rows predating the field.
	RequestPath string `json:"request_path"`
	// Source is "" for a caller request, "vision_fallback" for a describe
	// sub-call working for ParentRequestID, "playground" for a console
	// Playground run.
	Source           string `json:"source"`
	ParentRequestID  string `json:"parent_request_id"`
	ProviderID       *uint  `json:"provider_id"`
	ProviderName     string `json:"provider_name"`
	IsStream         bool   `json:"is_stream"`
	StatusCode       int    `json:"status_code"`
	StatusClass      string `json:"status_class"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	// ImageCount / ImageUnitPrice are the per-image settlement digest,
	// parsed from the row's image pricing snapshot: how many images were
	// actually delivered and what one image cost. A zero count means the
	// row settled in tokens (or never priced) and the usage figures are the
	// token counts — the usage column then renders the token figures, so
	// one row always reads in a single billing unit.
	ImageCount     int      `json:"image_count"`
	ImageUnitPrice *float64 `json:"image_unit_price"`
	CostMicros     int64    `json:"cost_micros"`
	CostKnown      bool     `json:"cost_known"`
	// UsageSeconds is the video settlement digest's usage half — the
	// whole-second projection of the duration the upstream reported a
	// completed video job by (see the model column).
	// 0 on every non-video row and on video rows billed per million
	// tokens, which carry no duration.
	UsageSeconds int `json:"usage_seconds"`
	// UsageMS is the millisecond-precision form of that same observation —
	// the exact duration a per-second row's money was computed from (see
	// the model column). NULL on rows that never observed a duration:
	// per-million-tokens rows, jobs whose upstream stayed silent, and
	// pre-column rows.
	UsageMS *int64 `json:"usage_ms"`
	// VideoPricingSnapshot is what a video settlement priced by — the
	// billing mode, the resolution tier, and the unit price — as the
	// stored JSON, empty on every row not billed as a video or settled
	// before the snapshot existed. Passed through raw: the frontend
	// renders it parsed, and the empty spelling renders as no snapshot.
	VideoPricingSnapshot string `json:"video_pricing_snapshot"`
	// UsageCharacters is the speech settlement's usage half — the counted
	// characters of a speech request in the settling candidate's own
	// billing meter. 0 on every non-audio row.
	UsageCharacters int     `json:"usage_characters"`
	FailReason      *string `json:"fail_reason"`
	Attempts        int     `json:"attempts"`
	// KeySwitches / Failovers split the row's retries into their two kinds —
	// rotating keys within one provider versus moving to another provider —
	// derived from the per-attempt detail with the same walk the provider
	// report uses (attempts that never reached a provider are skipped).
	KeySwitches int `json:"key_switches"`
	Failovers   int `json:"failovers"`
	// FinalProviderModel is the provider-side model name of the attempt that
	// produced this row's outcome; empty when no attempt reached a provider.
	FinalProviderModel string    `json:"final_provider_model"`
	DurationMs         int64     `json:"duration_ms"`
	CreatedAt          time.Time `json:"created_at"`
}

// RequestLogDetail is the single-row detail DTO. AttemptsDetail is parsed
// from the stored JSON string into []gateway.AttemptRecord so the frontend
// can render failover order directly without re-parsing. The body fields are
// sourced from the 1:1 request_log_bodies row via
// repository.GetRequestLogBodyByRequestID — when that row is absent
// (pre-migration rows or capture failure) they degrade to zero values and
// the detail page shows "not recorded" rather than erroring. stream_body is
// the one body field sourced from disk instead: the capture file that row's
// stream_body_path names, read under the bodies dir (readStreamBodyInline).
type RequestLogDetail struct {
	RequestID string `json:"request_id"`
	// W3CTraceID is the trace-id half of the caller's W3C traceparent
	// header, flattened from the nullable column to "" when the caller was
	// not tracing — the same flattening ParentRequestID uses, so the detail
	// page can hide the row with a simple v-if. Detail-only on purpose: the
	// list rows have no trace column to render, so they stay without the
	// field.
	W3CTraceID string `json:"w3c_trace_id"`
	// AgentClient is the normalized name of the coding-agent tool that made
	// the request, flattened from the nullable column to "" when no tool
	// identified itself — the same flattening W3CTraceID uses, so the
	// detail page hides the rows with a simple v-if. Detail-only on
	// purpose: the list rows have no agent columns to render.
	AgentClient string `json:"agent_client"`
	// AgentSessionID is the calling tool's own session identifier, flattened
	// the same way. "" whenever AgentClient is "" — the recognizer never
	// yields a session without a client.
	AgentSessionID string `json:"agent_session_id"`
	APIKeyID       *uint  `json:"api_key_id"`
	// Username of the owning account — same resolution as the list rows.
	Username         string `json:"username"`
	ModelName        string `json:"model_name"`
	RequestPath      string `json:"request_path"`
	Source           string `json:"source"`
	ParentRequestID  string `json:"parent_request_id"`
	UpstreamURL      string `json:"upstream_url"`
	ProviderID       *uint  `json:"provider_id"`
	ProviderName     string `json:"provider_name"`
	IsStream         bool   `json:"is_stream"`
	StatusCode       int    `json:"status_code"`
	StatusClass      string `json:"status_class"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CostMicros       int64  `json:"cost_micros"`
	CostKnown        bool   `json:"cost_known"`
	// UsageSeconds — same digest as the list rows (the whole-second
	// projection of the duration the upstream reported a completed video
	// job by), with its millisecond-precision form and the pricing
	// snapshot the settlement billed by alongside it.
	UsageSeconds         int    `json:"usage_seconds"`
	UsageMS              *int64 `json:"usage_ms"`
	VideoPricingSnapshot string `json:"video_pricing_snapshot"`
	// UsageCharacters — same digest as the list rows (speech counted
	// characters), with the meter the count was taken in.
	UsageCharacters int    `json:"usage_characters"`
	UsageMeter      string `json:"usage_meter"`
	// Price snapshot passthrough: the four unit prices the row was billed
	// with, or all nil for rows that predate the snapshot or could not be
	// priced — the detail page renders that absence as "no snapshot".
	SettledInputPrice      *float64 `json:"settled_input_price"`
	SettledOutputPrice     *float64 `json:"settled_output_price"`
	SettledCacheWritePrice *float64 `json:"settled_cache_write_price"`
	SettledCacheReadPrice  *float64 `json:"settled_cache_read_price"`
	FailReason             *string  `json:"fail_reason"`
	// ImagePricingSnapshot is the per-image settlement's own account of
	// itself (mode, request axes, requested vs delivered count, unit price)
	// as JSON, empty on every row not billed per image. Rendered parsed, not
	// raw: it is an explanation, not a payload.
	ImagePricingSnapshot string `json:"image_pricing_snapshot"`
	Attempts             int    `json:"attempts"`
	// Same split the list rows carry — the detail must not narrow the type
	// contract the shared frontend row shape promises.
	KeySwitches          int                     `json:"key_switches"`
	Failovers            int                     `json:"failovers"`
	FinalProviderModel   string                  `json:"final_provider_model"`
	AttemptsDetail       []gateway.AttemptRecord `json:"attempts_detail"`
	DurationMs           int64                   `json:"duration_ms"`
	CreatedAt            time.Time               `json:"created_at"`
	RequestHeaders       string                  `json:"request_headers"`
	RequestBody          string                  `json:"request_body"`
	UpstreamRequestBody  string                  `json:"upstream_request_body"`
	ResponseBody         string                  `json:"response_body"`
	UpstreamResponseBody string                  `json:"upstream_response_body"`
	StreamBodyPath       string                  `json:"stream_body_path"`
	StreamBodyTruncated  bool                    `json:"stream_body_truncated"`
	HasStreamBody        bool                    `json:"has_stream_body"`
	// StreamBody is the sent-SSE capture file's content, inlined so the
	// detail view can render the streamed reply without a second request —
	// under the same 1 MiB truncation guard as the other inline bodies.
	// "" when no capture exists (non-streaming request, capture failure, or
	// the file is gone from disk). The uncapped raw bytes stay on the
	// dedicated /body/stream endpoint; this field is the capped inline copy.
	StreamBody string `json:"stream_body"`
	// Input-compression audit fields. TokensSaved/CostSavedMicros are the
	// estimated reduction (zero when compression was off or the request was
	// rejected pre-relay). SkipReason is '' when compression ran; otherwise a
	// short code. CompressorsApplied is a comma-joined list. CompressedBody is
	// the post-compression request body (same truncation guard as request_body).
	CompressEstimatedTokensSaved int    `json:"compress_estimated_tokens_saved"`
	CompressEstimatedCostMicros  int64  `json:"compress_estimated_cost_saved_micros"`
	CompressSkipReason           string `json:"compress_skip_reason"`
	CompressorsApplied           string `json:"compressors_applied"`
	CompressedRequestBody        string `json:"compressed_request_body"`
}

// maxInlineBodyBytes caps each request/response body embedded inline in the
// detail DTO. 1 MiB is far more than any real request/response needs to be
// auditable, while keeping a pathological body from being shipped whole and
// rendered into the admin's DOM. Larger bodies are truncated with a visible
// marker — never silently, matching the stream body's truncation-flag
// convention. The stream capture file's inline copy (stream_body) runs under
// the same cap; its raw uncapped bytes stay on the ranged /body/stream
// endpoint, which the four DB-backed bodies do not have. The constant is
// owned by internal/agentturns (the write-time turn derivation applies the
// same cap as its parse-degradation threshold) and aliased here so the
// read-side truncation and the write-side degradation can never drift.
const maxInlineBodyBytes = agentturns.MaxInlineBodyBytes

// inlineTruncationMarker is the human-readable suffix appended whenever an
// inline body is cut, stating how much of the original is shown. Shared by
// the DB-backed body columns and the on-disk stream body so both truncations
// read identically.
const inlineTruncationMarker = "\n\n… [truncated: showing first %d of %d bytes]"

// truncateInlineBody returns s unchanged when it fits under maxInlineBodyBytes,
// otherwise the first maxInlineBodyBytes (trimmed to a UTF-8 rune boundary)
// plus a human-readable truncation marker stating the original size.
func truncateInlineBody(s string) string {
	if len(s) <= maxInlineBodyBytes {
		return s
	}
	return truncateInlinePrefix(s, maxInlineBodyBytes, len(s))
}

// truncateInlinePrefix cuts s to at most maxBytes (backing off any partial
// UTF-8 rune at the cut, via truncateBodyRuneSafe) and appends the shared
// truncation marker, reporting totalSize as the original length. Split out of
// truncateInlineBody so the stream reader — which only reads the file's first
// maxInlineBodyBytes+1 bytes — can supply the on-disk size as totalSize
// instead of the partial length it actually read.
func truncateInlinePrefix(s string, maxBytes, totalSize int) string {
	cut := truncateBodyRuneSafe(s, maxBytes)
	return cut + fmt.Sprintf(inlineTruncationMarker, len(cut), totalSize)
}

// readStreamBodyInline reads the sent-SSE capture file a body row's
// stream_body_path names (a bare filename resolved under bodiesDir) and
// returns its content under the same inline truncation guard as the DB-backed
// body columns. A capture can grow to the gateway's 1GiB disk backstop, so
// the file is never loaded whole: at most maxInlineBodyBytes+1 bytes are read
// — the extra byte only decides "over the cap" — and the truncation marker
// reports the on-disk size from Stat. Any miss (no bodiesDir wired, no path
// recorded, no such file under bodiesDir, unreadable bytes) returns "": the
// detail then shows the stream as not captured, the same degradation a
// missing body row gets, rather than failing the whole request.
//
// filepath.Base strips every directory component off the stored path before
// joining it under bodiesDir — the column is meant to hold a bare filename
// (e.g. "req_x.stream"), but treating it as untrusted input keeps a corrupted
// or malicious row from escaping bodiesDir via "../" traversal or an absolute
// path (the same convention GetRequestLogBodyStream applies when serving the
// raw file).
func readStreamBodyInline(bodiesDir, streamBodyPath string) string {
	s, _ := readStreamBodyInlineCapped(bodiesDir, streamBodyPath)
	return s
}

// readStreamBodyInlineCapped is the flag-returning core of
// readStreamBodyInline: the inline copy plus whether the inline READ was
// capped (the file exceeded maxInlineBodyBytes), so the replay transcript can
// raise its truncation marker next to the text without re-deriving it from
// the marker suffix. The write-side backstop flag (the body row's
// stream_body_truncated column) is a separate cut the caller ORs in — either
// one alone means the text shown is not the full original.
func readStreamBodyInlineCapped(bodiesDir, streamBodyPath string) (string, bool) {
	if bodiesDir == "" || streamBodyPath == "" {
		return "", false
	}
	f, err := os.Open(filepath.Join(bodiesDir, filepath.Base(streamBodyPath)))
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxInlineBodyBytes+1))
	if err != nil {
		return "", false
	}
	if len(data) <= maxInlineBodyBytes {
		return string(data), false
	}
	total := len(data)
	if info, statErr := f.Stat(); statErr == nil && info.Size() > int64(total) {
		total = int(info.Size())
	}
	return truncateInlinePrefix(string(data), maxInlineBodyBytes, total), true
}

// truncateBodyRuneSafe returns s truncated to at most maxBytes bytes, backing
// off any partial UTF-8 rune left at the cut so the result never ends in a
// broken multi-byte sequence.
func truncateBodyRuneSafe(s string, maxBytes int) string {
	if len(s) > maxBytes {
		s = s[:maxBytes]
	}
	for len(s) > 0 {
		if r, size := utf8.DecodeLastRuneInString(s); r != utf8.RuneError || size > 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

// ListRequestLogs returns one page of rows (newest first) plus the total
// count for pagination. It filters via repository.RequestLogFilter — the
// ONE shared query shape for the dashboard, analytics, and request-log
// list, filled from query params by the handler and passed straight
// through. Each row is enriched with its owning account username and
// providers.name via a post-fetch batch lookup (one SELECT per related
// table) rather than a SQL JOIN, so the shared repository.ListRequestLogs
// stays the single source of truth for filtering and pagination.
func (s *RequestLogService) ListRequestLogs(filter *repository.RequestLogFilter) ([]RequestLogListItem, int64, error) {
	rows, total, err := repository.ListRequestLogs(s.db, filter)
	if err != nil {
		return nil, 0, err
	}
	items, err := s.toListItems(rows)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// toListItems converts raw request_log rows into the wire DTO, batch-loading
// provider_name / username and deriving status_class. Shared by the
// paginated list endpoint and the keyset-based CSV export so both render
// identical rows.
func (s *RequestLogService) toListItems(rows []model.RequestLog) ([]RequestLogListItem, error) {
	if len(rows) == 0 {
		return []RequestLogListItem{}, nil
	}
	providerNames, userNames, err := s.fetchRelatedNames(rows)
	if err != nil {
		return nil, err
	}
	items := make([]RequestLogListItem, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		keySwitches, failovers, finalModel := deriveAttemptBreakdown(r.AttemptsDetail, r.ProviderID)
		imageCount, imageUnitPrice := imageUsageDigest(r.ImagePricingSnapshot)
		items = append(items, RequestLogListItem{
			RequestID:            r.RequestID,
			APIKeyID:             r.APIKeyID,
			Username:             ownerUsernameFor(r.APIKeyID, r.UserID, userNames),
			ModelName:            r.ModelName,
			RequestPath:          r.RequestPath,
			Source:               r.Source,
			ParentRequestID:      r.ParentRequestID,
			ProviderID:           r.ProviderID,
			ProviderName:         lookupName(r.ProviderID, providerNames),
			IsStream:             r.IsStream,
			StatusCode:           r.StatusCode,
			StatusClass:          DeriveStatusClass(r.StatusCode, r.FailReason),
			InputTokens:          r.InputTokens,
			OutputTokens:         r.OutputTokens,
			CacheWriteTokens:     r.CacheWriteTokens,
			CacheReadTokens:      r.CacheReadTokens,
			ImageCount:           imageCount,
			ImageUnitPrice:       imageUnitPrice,
			UsageSeconds:         r.UsageSeconds,
			UsageMS:              r.UsageMS,
			VideoPricingSnapshot: r.VideoPricingSnapshot,
			UsageCharacters:      r.UsageCharacters,
			CostMicros:           r.CostMicros,
			CostKnown:            r.CostKnown,
			FailReason:           r.FailReason,
			Attempts:             r.Attempts,
			KeySwitches:          keySwitches,
			Failovers:            failovers,
			FinalProviderModel:   finalModel,
			DurationMs:           r.DurationMs,
			CreatedAt:            r.CreatedAt,
		})
	}
	return items, nil
}

// deriveAttemptBreakdown splits a row's retries into key switches (same
// provider, different key) and failovers (a different provider), and names
// the provider-side model the row's final provider answered with. Derived per page from the
// stored per-attempt JSON rather than persisted: the walk is cheap at page
// size, and a stored copy would be one more thing the write path can get
// out of sync. Attempts that never reached a provider are skipped, matching
// the provider report's failover accounting; a row whose detail this build
// cannot parse reports zeros here, and the detail page degrades that row
// to an empty attempts list.
func deriveAttemptBreakdown(detail *string, finalProviderID *uint) (keySwitches, failovers int, finalProviderModel string) {
	if detail == nil || *detail == "" {
		return 0, 0, ""
	}
	var attempts []gateway.AttemptRecord
	if err := json.Unmarshal([]byte(*detail), &attempts); err != nil {
		return 0, 0, ""
	}
	return breakdownFromAttempts(attempts, finalProviderID)
}

// breakdownFromAttempts is the walk itself, shared by the list (which parses
// the stored JSON first) and the detail (which already holds the parsed
// slice).
func breakdownFromAttempts(attempts []gateway.AttemptRecord, finalProviderID *uint) (keySwitches, failovers int, finalProviderModel string) {
	var last *gateway.AttemptRecord
	for i := range attempts {
		a := &attempts[i]
		if a.ProviderID == 0 {
			continue
		}
		if last != nil {
			if a.ProviderID != last.ProviderID {
				failovers++
			} else if a.KeyID != last.KeyID {
				keySwitches++
			}
		}
		last = a
		// "Served by" means the provider actually answered, and the model
		// shown must belong to the SAME provider the row is attributed to:
		// records that never got a response carry status 0, and an earlier
		// provider's answer must not be displayed under a later provider's
		// name. A row without a provider (nothing was ever attributed) falls
		// back to the last answer from anyone.
		if a.StatusCode != 0 && (finalProviderID == nil || a.ProviderID == *finalProviderID) {
			finalProviderModel = a.ProviderModelName
		}
	}
	return keySwitches, failovers, finalProviderModel
}

// GetRequestLogDetail returns the single row for requestID
// (locate a single request precisely by its request identifier), with attempts_detail parsed into
// []gateway.AttemptRecord. Returns errcode.ErrRequestLogNotFound when the
// row is absent; the handler maps that to a 404 envelope.
func (s *RequestLogService) GetRequestLogDetail(requestID string) (*RequestLogDetail, error) {
	row, err := repository.GetRequestLogByRequestID(s.db, requestID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errcode.ErrRequestLogNotFound
		}
		return nil, err
	}
	providerNames, userNames, err := s.fetchRelatedNames([]model.RequestLog{*row})
	if err != nil {
		return nil, err
	}
	// Always return a non-nil slice (never null) so the frontend's
	// attempts-detail renderer doesn't need a separate nil-check — empty
	// array reads as "no attempts recorded" (e.g. pre-check failure before
	// any candidate was tried, see gateway/log.go). A row whose stored
	// detail does not parse degrades to the same empty array instead of
	// failing the whole detail request — the rest of the row is still
	// worth showing, matching how a missing body row is handled below.
	attempts := []gateway.AttemptRecord{}
	if row.AttemptsDetail != nil && *row.AttemptsDetail != "" {
		if err := json.Unmarshal([]byte(*row.AttemptsDetail), &attempts); err != nil {
			attempts = []gateway.AttemptRecord{}
		}
	}

	// bodyRow == nil (not-found, or a lookup error we choose to swallow)
	// leaves every body field at its zero value — the detail page renders
	// that as "not recorded" rather than failing the whole request.
	bodyRow, bErr := repository.GetRequestLogBodyByRequestID(s.db, requestID)
	if bErr != nil {
		logger.Warn("request log detail: fetch body failed",
			zap.String("request_id", requestID), zap.Error(bErr))
	}

	keySwitches, failovers, finalModel := breakdownFromAttempts(attempts, row.ProviderID)
	detail := &RequestLogDetail{
		RequestID:              row.RequestID,
		W3CTraceID:             derefString(row.W3CTraceID),
		AgentClient:            derefString(row.AgentClient),
		AgentSessionID:         derefString(row.AgentSessionID),
		APIKeyID:               row.APIKeyID,
		Username:               ownerUsernameFor(row.APIKeyID, row.UserID, userNames),
		ModelName:              row.ModelName,
		RequestPath:            row.RequestPath,
		Source:                 row.Source,
		ParentRequestID:        row.ParentRequestID,
		UpstreamURL:            row.UpstreamURL,
		ProviderID:             row.ProviderID,
		ProviderName:           lookupName(row.ProviderID, providerNames),
		IsStream:               row.IsStream,
		StatusCode:             row.StatusCode,
		StatusClass:            DeriveStatusClass(row.StatusCode, row.FailReason),
		InputTokens:            row.InputTokens,
		OutputTokens:           row.OutputTokens,
		CacheWriteTokens:       row.CacheWriteTokens,
		CacheReadTokens:        row.CacheReadTokens,
		CostMicros:             row.CostMicros,
		CostKnown:              row.CostKnown,
		UsageSeconds:           row.UsageSeconds,
		UsageMS:                row.UsageMS,
		VideoPricingSnapshot:   row.VideoPricingSnapshot,
		UsageCharacters:        row.UsageCharacters,
		UsageMeter:             audioUsageMeter(row.AudioPricingSnapshot),
		SettledInputPrice:      row.SettledInputPrice,
		SettledOutputPrice:     row.SettledOutputPrice,
		SettledCacheWritePrice: row.SettledCacheWritePrice,
		SettledCacheReadPrice:  row.SettledCacheReadPrice,
		ImagePricingSnapshot:   row.ImagePricingSnapshot,
		FailReason:             row.FailReason,
		Attempts:               row.Attempts,
		KeySwitches:            keySwitches,
		Failovers:              failovers,
		FinalProviderModel:     finalModel,
		AttemptsDetail:         attempts,
		DurationMs:             row.DurationMs,
		CreatedAt:              row.CreatedAt,
		// Compress audit fields from the request_logs row.
		CompressEstimatedTokensSaved: row.CompressEstimatedTokensSaved,
		CompressEstimatedCostMicros:  row.CompressEstimatedCostSavedMicros,
		CompressSkipReason:           row.CompressSkipReason,
		CompressorsApplied:           row.CompressorsApplied,
	}
	if bodyRow != nil {
		detail.RequestHeaders = bodyRow.RequestHeaders // small (masked headers), never capped
		// The four bodies are returned INLINE in this JSON response and
		// rendered whole by BodyViewer (no ranged endpoint like the stream
		// body has), so a pathological multi-MiB body — e.g. a 20 MiB non-JSON
		// request body captured before the parse — would otherwise be shipped
		// in full and frozen into the admin's DOM. Cap each with a visible
		// marker.
		detail.RequestBody = truncateInlineBody(bodyRow.RequestBody)
		detail.UpstreamRequestBody = truncateInlineBody(bodyRow.UpstreamRequestBody)
		detail.ResponseBody = truncateInlineBody(bodyRow.ResponseBody)
		detail.UpstreamResponseBody = truncateInlineBody(bodyRow.UpstreamResponseBody)
		detail.StreamBodyPath = bodyRow.StreamBodyPath
		detail.StreamBodyTruncated = bodyRow.StreamBodyTruncated
		detail.HasStreamBody = bodyRow.StreamBodyPath != ""
		// Inline the capture file's content under the same cap as the other
		// bodies (see readStreamBodyInline for the containment and
		// missing-file degradation).
		detail.StreamBody = readStreamBodyInline(s.bodiesDir, bodyRow.StreamBodyPath)
		// Compressed body uses the SAME truncation guard as request_body so a
		// pathological compressed body can't freeze the admin's tab.
		detail.CompressedRequestBody = truncateInlineBody(bodyRow.CompressedRequestBody)
	}
	return detail, nil
}

// GetStreamBodyPath returns the stream_body_path stored on the
// request_log_bodies row for requestID (relative to the bodies dir, e.g.
// "req_x.stream"), or "" when there is no body row or no stream file was
// recorded for it (a non-streaming request, or one that failed before any
// SSE chunk was sent). The handler (GetRequestLogBodyStream) treats both a
// lookup error and an empty path as "no file to serve" — a 404, not a 500 —
// since a missing stream body is an expected shape for most rows, not a
// server fault.
func (s *RequestLogService) GetStreamBodyPath(requestID string) (string, error) {
	return repository.GetStreamBodyPathByRequestID(s.db, requestID)
}

// BuildExportRows pulls every row matching filter (keyset pagination so
// concurrent inserts can't drift the result set) and converts it to the wire
// DTO. Split from WriteCSVRows so the handler can fail BEFORE committing the
// HTTP 200 / CSV headers — a mid-pull DB error returns a JSON envelope, not a
// truncated CSV reported as success. (The UTF-8 BOM and the CJK rationale
// for it are WriteCSVRows's concern and documented there.)
//
// Page-walking — instead of a single un-paginated SELECT — keeps the
// service's read path on the shared repository helpers, the same code the
// list endpoint uses. v0.1 admin exports are time-windowed and small enough
// that the per-page overhead is negligible; a streaming cursor can replace
// this later if export volumes ever justify it.
func (s *RequestLogService) BuildExportRows(filter *repository.RequestLogFilter) ([]RequestLogListItem, error) {
	const pageSize = 200
	var cursor *repository.RequestLogCursor
	items := make([]RequestLogListItem, 0)
	for {
		rows, err := repository.ListRequestLogsKeyset(s.db, filter, cursor, pageSize)
		if err != nil {
			return nil, err
		}
		page, err := s.toListItems(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, page...)
		if len(rows) < pageSize {
			return items, nil // last page
		}
		last := rows[len(rows)-1]
		cursor = &repository.RequestLogCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
}

// WriteCSVRows writes the UTF-8 BOM + header + rows to w. Call BuildExportRows
// first and only call this after it succeeds, so a build failure never
// produces a partial CSV on the wire. A failure HERE is a write-time error
// (client disconnect, broken pipe) and is unavoidable once headers are sent.
func (s *RequestLogService) WriteCSVRows(items []RequestLogListItem, w io.Writer) error {
	return csvutil.WriteCSV(w, csvHeaderRow(), buildCSVRecords(items))
}

// buildCSVRecords renders each list-row DTO as a sanitized CSV record. Split
// from WriteCSVRows so the row-building work can happen BEFORE the HTTP
// response is committed (see BuildExportRows).
func buildCSVRecords(items []RequestLogListItem) [][]string {
	records := make([][]string, len(items))
	for i := range items {
		records[i] = csvRowFromItem(items[i])
	}
	return records
}

// imageUsageDigest extracts the list-row digest from a stored image pricing
// snapshot: the delivered count and the per-image price. A snapshot is only
// written when a price resolved, so anything else — token-settled rows, image
// rows that could not be priced — returns a zero count and the caller renders
// the token figures. A snapshot that does not parse degrades the same way
// rather than failing the page: it is a display digest, not the bill.
func imageUsageDigest(snapshot string) (int, *float64) {
	if snapshot == "" {
		return 0, nil
	}
	var parsed struct {
		ActualN   int     `json:"actual_n"`
		UnitPrice float64 `json:"unit_price"`
	}
	if err := json.Unmarshal([]byte(snapshot), &parsed); err != nil || parsed.ActualN <= 0 {
		return 0, nil
	}
	return parsed.ActualN, &parsed.UnitPrice
}

// audioUsageMeter extracts the counting-rule label a character settlement
// stored, so the detail view can say "counted how, per whom" beside the
// count itself. Empty when the row has no audio snapshot.
func audioUsageMeter(snapshot string) string {
	var parsed struct {
		Meter string `json:"meter"`
	}
	if snapshot == "" || json.Unmarshal([]byte(snapshot), &parsed) != nil {
		return ""
	}
	return parsed.Meter
}

// fetchRelatedNames batch-loads provider_name / username for every
// provider_id / user_id referenced in rows, via the shared namelookup
// helpers. Returns two lookup maps keyed by id; rows whose provider/user
// row is gone (or whose FK is NULL) surface as empty strings in the DTO
// via lookupName.
func (s *RequestLogService) fetchRelatedNames(rows []model.RequestLog) (providerNames, userNames map[uint]string, err error) {
	providerNames, err = repository.FindProviderNamesByIDs(s.db,
		repository.CollectPtrIDs(rows, func(r *model.RequestLog) *uint { return r.ProviderID }))
	if err != nil {
		return nil, nil, err
	}
	userNames, err = repository.FindUsernamesByIDs(s.db,
		repository.CollectPtrIDs(rows, func(r *model.RequestLog) *uint { return r.UserID }))
	if err != nil {
		return nil, nil, err
	}
	return providerNames, userNames, nil
}

// ownerUsernameFor resolves a row's display username only when the row has
// an attributed key. The multi-user backfill stamped user_id onto EVERY
// historical row — including auth-rejected ones that never resolved a key —
// so user_id alone cannot prove ownership; a NULL api_key_id means "nobody's
// traffic" regardless of what user_id says.
func ownerUsernameFor(apiKeyID, userID *uint, userNames map[uint]string) string {
	if apiKeyID == nil {
		return ""
	}
	return lookupName(userID, userNames)
}

// lookupName returns names[*id], or "" when id is nil or absent from the
// map (e.g. a missing users row, NULL provider_id on a pre-route reject).
// Centralizes the nil-check + map-lookup pair repeated for username and
// provider_name.
func lookupName(id *uint, names map[uint]string) string {
	if id == nil {
		return ""
	}
	return names[*id]
}

// derefString flattens a nullable column to "", the convention the wire DTOs
// use for "absent" so the frontend can branch on the empty string instead of
// distinguishing null from missing.
func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// csvUsageCells renders the usage columns of the CSV as one billing unit per
// row: a token row emits billing_unit=token with empty digest columns; a
// per-image row emits billing_unit=image, its delivered count, and the price
// one image cost (the price guard is belt and braces for hand-edited data —
// the DTO guarantees count>0 implies price); a per-second-settled video row
// emits billing_unit=video with its usage seconds in usage_seconds, and
// a video row billed per million tokens — no duration to write — reads in
// the token branch, its count riding the output_tokens column. The image
// arm leads in both renderers — a row settles in one unit, so the order is
// unobservable today and stays aligned between here and the UI cell.
func csvUsageCells(it RequestLogListItem) []string {
	if it.ImageCount > 0 {
		price := ""
		if it.ImageUnitPrice != nil {
			price = strconv.FormatFloat(*it.ImageUnitPrice, 'f', -1, 64)
		}
		return []string{"image", strconv.Itoa(it.ImageCount), price, ""}
	}
	if it.UsageSeconds > 0 {
		return []string{"video", "", "", strconv.Itoa(it.UsageSeconds)}
	}
	if it.UsageCharacters > 0 {
		return []string{"character", strconv.Itoa(it.UsageCharacters), "", ""}
	}
	return []string{"token", "", "", ""}
}

// DeriveStatusClass mirrors repository.applyStatusClass's SQL WHERE
// buckets at the row level: the same status_code + fail_reason inputs
// select the same bucket in both the list filter's WHERE clause and the
// row's status_class output. Exported so handler tests + future masking
// layers can call it without re-deriving. Keep these two in sync — if
// applyStatusClass changes, update DeriveStatusClass too.
func DeriveStatusClass(statusCode int, failReason *string) string {
	hasFail := failReason != nil && *failReason != ""
	switch {
	case statusCode >= 200 && statusCode < 300:
		if hasFail {
			return repository.StatusPartial
		}
		return repository.StatusSuccess
	case statusCode == 499:
		return repository.StatusCancelled
	case statusCode == 401, statusCode == 403, statusCode == 429:
		return repository.StatusRejected
	case statusCode >= 400:
		return repository.StatusFailed
	}
	// 1xx / 3xx / unknown — the gateway writes 2xx/4xx/5xx only, so this
	// branch is unreachable in practice; report "failed" rather than ""
	// so a future status_code source can't silently produce an empty
	// status_class.
	return repository.StatusFailed
}

// csvHeaderRow is the column order for the CSV export: a curated subset of
// the list-row DTO in that DTO's field order (request_path, source and
// parent_request_id stay out — the export targets spreadsheet analysis of
// traffic and cost, and rows are filterable by those dimensions before
// exporting).
func csvHeaderRow() []string {
	return []string{
		"request_id", "created_at", "status_class", "status_code",
		"username", "model_name", "provider_name",
		"is_stream", "key_switches", "failovers", "final_provider_model", "duration_ms",
		"input_tokens", "output_tokens",
		"cache_write_tokens", "cache_read_tokens",
		"billing_unit", "image_count", "image_unit_price", "usage_seconds",
		"cost_micros", "cost_known", "fail_reason",
	}
}

// csvRowFromItem renders one list-row DTO as a CSV record. time.Time uses
// RFC3339 for round-trippability. cost_known=false is rendered as the
// literal "false" rather than being conflated with cost_micros=0 so a
// spreadsheet doesn't silently display a price-unknown row as "free".
func csvRowFromItem(it RequestLogListItem) []string {
	failReason := ""
	if it.FailReason != nil {
		failReason = *it.FailReason
	}
	record := []string{
		it.RequestID,
		it.CreatedAt.Format(time.RFC3339),
		it.StatusClass,
		strconv.Itoa(it.StatusCode),
		it.Username,
		it.ModelName,
		it.ProviderName,
		strconv.FormatBool(it.IsStream),
		strconv.Itoa(it.KeySwitches),
		strconv.Itoa(it.Failovers),
		it.FinalProviderModel,
		strconv.FormatInt(it.DurationMs, 10),
		strconv.Itoa(it.InputTokens),
		strconv.Itoa(it.OutputTokens),
		strconv.Itoa(it.CacheWriteTokens),
		strconv.Itoa(it.CacheReadTokens),
	}
	record = append(record, csvUsageCells(it)...)
	return append(record,
		strconv.FormatInt(it.CostMicros, 10),
		strconv.FormatBool(it.CostKnown),
		failReason,
	)
}
