// Package model defines Provider / ProviderKey / ProviderKeyFingerprint.
// Schema lives in migrations/{sqlite,postgres}/00004_create_providers.sql —
// goose owns DDL, GORM here is query-only (no AutoMigrate).
package model

import "time"

const (
	ProviderStatusEnabled  = 1
	ProviderStatusDisabled = 2
)

const (
	ProviderKeyStatusEnabled  = 1
	ProviderKeyStatusDisabled = 2
)

// VerificationStatus* answers "was this credential ever confirmed valid" —
// not "is the provider healthy right now".
const (
	VerificationStatusUntested = 0
	VerificationStatusPassed   = 1
	VerificationStatusFailed   = 2
)

// LastTestResult* mirror providerclient.TestOutcome's int values 1:1 for storage in
// provider_keys.last_test_result (SMALLINT NULL — nil means "never tested").
// Kept in this package (not the service layer) so the model layer does not
// import service; internal/service/provider_client.go's TestOutcome
// constants are numerically identical by construction (both start at 0 and
// list the same outcomes in the same order).
const (
	LastTestResultSuccess          = 0
	LastTestResultAuthFailed       = 1
	LastTestResultPermissionDenied = 2
	LastTestResultModelNotFound    = 3
	LastTestResultQuotaUnavailable = 4
	LastTestResultRateLimited      = 5
	LastTestResultUnreachable      = 6
	LastTestResultUpstreamError    = 7
	// LastTestResultVerificationUnsupported mirrors
	// providerclient.TestVerificationUnsupported: the destination's protocol
	// has no real success-body validator yet (no current protocol — kept for
	// ones added before their validator is written), so a 2xx response from
	// it cannot be certified as a genuine pass.
	LastTestResultVerificationUnsupported = 8
	// LastTestResultTimeout mirrors providerclient.TestTimeout: the destination
	// accepted the connection but did not answer within the test budget.
	// Stored apart from LastTestResultUnreachable because the two send an
	// operator to opposite places — a timed-out address is reachable and its
	// URL is fine.
	LastTestResultTimeout = 9
	// LastTestResultRequestRejected mirrors providerclient.TestRequestRejected:
	// the upstream refused the probe request's own shape (a 400/415, mapped
	// by the image-input chat probe alone). Nothing persists this value
	// today — the image-input probe reports to the admin console and writes
	// nothing — but the mirror stays complete so the two vocabularies
	// cannot drift apart unnoticed.
	LastTestResultRequestRejected = 10
)

// Provider is one upstream connection target. Deleting one is a hard
// cascade: its keys and model candidates go in the same transaction as
// the row itself, while request history stays behind keyed on the id
// (reports render it under an empty name). management_status only
// toggles routing off — it removes nothing.
type Provider struct {
	ID   uint   `gorm:"column:id;primaryKey" json:"id"`
	Name string `gorm:"column:name" json:"name"`
	// ProviderType is fixed to "openai" in v0.1 — kept as a
	// column (not a hardcoded constant) so a later version can add more
	// provider types without a schema migration.
	ProviderType string `gorm:"column:provider_type" json:"provider_type"`
	BaseURL      string `gorm:"column:base_url" json:"base_url"`
	// ProtocolEndpoints is a JSON object mapping extra supported protocols
	// (beyond ProviderType) to an optional per-protocol base URL; empty
	// string means no extra protocols.
	ProtocolEndpoints string `gorm:"column:protocol_endpoints" json:"protocol_endpoints"`
	// ProxyMode is this provider's outbound-proxy stance: '' inherits the
	// global setting (the column default — every provider row existing
	// before this column keeps exactly its old behaviour), 'off' forces
	// direct even when the global setting proxies, 'custom' proxies
	// through this row's ProxyURL. 'system' is deliberately not a provider
	// value: it is a statement about the process environment, not a
	// per-provider choice.
	ProxyMode string `gorm:"column:proxy_mode" json:"proxy_mode"`
	// ProxyURL carries the custom-mode proxy address; empty when unused.
	ProxyURL         string `gorm:"column:proxy_url" json:"proxy_url"`
	Note             string `gorm:"column:note" json:"note"`
	ManagementStatus int    `gorm:"column:management_status" json:"management_status"`
	// DestinationVersion is json:"-": it's an internal CAS/versioning
	// primitive, never something the frontend reads or
	// writes directly.
	DestinationVersion int       `gorm:"column:destination_version" json:"-"`
	CreatedAt          time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt          time.Time `gorm:"column:updated_at" json:"-"`
}

func (Provider) TableName() string { return "providers" }

// keySuffixExposed is how many trailing characters KeySuffixFor stores in
// the key_suffix column — display metadata (telling near-identical keys
// apart), not secret material: four trailing characters of a credential
// whose accept-time minimum is far longer reveals nothing an attacker can
// work with, the same reasoning that already exposes up to ten leading
// ones.
const keySuffixExposed = 4

// KeySuffixFor computes the key_suffix: the last keySuffixExposed
// characters of the plaintext, or nothing for a key so short that the
// suffix would span (nearly) all of it — a suffix must never become a
// second copy of the whole secret. Every writer of the column — the key
// insert path, the startup backfill pass that derives legacy rows'
// suffixes, the probe task rows that record which credential submitted —
// goes through this one rule, so a backfilled or recorded suffix can
// never disagree with a freshly written one.
func KeySuffixFor(plaintext string) string {
	// Rune-sliced for the same reason the key prefix derivation is: a
	// byte-sliced suffix could split a multi-byte character and
	// round-trip through JSON as U+FFFD.
	runes := []rune(plaintext)
	if len(runes) <= keySuffixExposed {
		return ""
	}
	return string(runes[len(runes)-keySuffixExposed:])
}

// ProviderKey is one upstream API key belonging to a Provider's key pool.
// EncryptedKey is never serialized; KeyPrefix and KeySuffix (first/last
// few characters of the plaintext) are the display-safe representations.
type ProviderKey struct {
	ID           uint   `gorm:"column:id;primaryKey" json:"id"`
	ProviderID   uint   `gorm:"column:provider_id" json:"provider_id"`
	Label        string `gorm:"column:label" json:"label"`
	EncryptedKey string `gorm:"column:encrypted_key" json:"-"`
	KeyPrefix    string `gorm:"column:key_prefix" json:"key_prefix"`
	// KeySuffix is the plaintext's last four characters. Rows written
	// before the column existed carry '' until the startup backfill pass
	// derives it — an empty suffix is "not yet derived", never "key has
	// none".
	KeySuffix string `gorm:"column:key_suffix" json:"key_suffix"`
	SortOrder int    `gorm:"column:sort_order" json:"sort_order"`
	// TestModel is the model name every test call for this key uses
	// (there is no real model mapping yet, so the admin
	// supplies a temporary test model per key).
	TestModel string `gorm:"column:test_model" json:"test_model"`

	ManagementStatus   int `gorm:"column:management_status" json:"management_status"`
	VerificationStatus int `gorm:"column:verification_status" json:"verification_status"`
	// AuthorizedDestinationVersion is json:"-": an internal CAS field the
	// frontend never reads directly — "needs re-entry" is derived from it
	// server-side and exposed as a separate boolean in API responses (see
	// handler DTOs), not this raw version number.
	AuthorizedDestinationVersion int `gorm:"column:authorized_destination_version" json:"-"`

	LastTestResult     *int       `gorm:"column:last_test_result" json:"last_test_result"`
	LastTestModel      string     `gorm:"column:last_test_model" json:"last_test_model"`
	LastTestDurationMs *int64     `gorm:"column:last_test_duration_ms" json:"last_test_duration_ms"`
	LastTestedAt       *time.Time `gorm:"column:last_tested_at" json:"last_tested_at"`
	// LastTestTargets is the per-protocol breakdown of the run the three
	// columns above summarize: a JSON array with one entry per destination
	// probed. Nil means no breakdown was recorded — never tested, or last
	// tested by a build that predates the column. It is json:"-" because the
	// raw column text is not the API shape: responses carry the decoded
	// array instead (see the provider service's key view).
	LastTestTargets *string `gorm:"column:last_test_targets" json:"-"`

	ConfigVersion  int `gorm:"column:config_version" json:"-"`
	TestGeneration int `gorm:"column:test_generation" json:"-"`

	CreatedAt time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at" json:"-"`
}

func (ProviderKey) TableName() string { return "provider_keys" }

// ProviderKeyFingerprint is the single-row table used to detect a
// master-key/database mismatch at startup.
type ProviderKeyFingerprint struct {
	ID             uint      `gorm:"column:id;primaryKey" json:"-"`
	EncryptedProbe string    `gorm:"column:encrypted_probe" json:"-"`
	CreatedAt      time.Time `gorm:"column:created_at" json:"-"`
}

func (ProviderKeyFingerprint) TableName() string { return "provider_key_fingerprint" }
