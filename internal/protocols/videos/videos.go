// Package videos owns the wire shapes of the OpenAI Videos API: how a
// caller submits a video generation job, and the job resource they poll
// for it. The official SDK always sends multipart/form-data for the
// create call (it forces the content type before posting), so the parser
// accepts both that and the plain JSON shape curl callers use; the job
// resource is rendered back in the exact four-value status vocabulary the
// SDK's strict typing accepts. Provider dialects that speak task-based
// native APIs of their own live beside this file, one per provider.
package videos

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// CreatePath is the ingress route of the create call, and what the
// resource routes hang off: GET /v1/videos/{id} and GET /v1/videos/{id}/content.
const CreatePath = "/v1/videos"

// The seconds vocabulary the API defines. DefaultSeconds is what an
// omitted field means; SmartSeconds is the sentinel a caller sends to let
// the upstream choose the clip length itself. The door, not the parser,
// judges values — a parse that silently rewrote a caller's ask into a
// legal value would hide the one fact the caller needs to learn.
const (
	DefaultSeconds = 4
	SmartSeconds   = -1
)

// ValidSeconds reports whether v is a duration the API defines: any whole
// second from one clip to thirty, or the smart-duration sentinel. Which of
// those a given model can actually generate — and whether it accepts the
// sentinel at all — is a per-model judgment the capability tables answer,
// not this one.
func ValidSeconds(v int) bool {
	return v == SmartSeconds || (v >= 1 && v <= 30)
}

// maxSeed is the inclusive top of the seed vocabulary. The vendors publish
// one fixed range for the create calls this gateway carries, not a
// per-model one, so the bound is a property of the vocabulary itself.
const maxSeed = int64(2147483647)

// ValidSeed reports whether v is a seed the API defines: the sentinel
// meaning "the upstream picks", or a whole number in [0, 2147483647].
// Unlike the duration axis the seed vocabulary has no per-model wobble,
// which is why an out-of-range seed is refused at parse time, like a
// mistyped field: a value the API does not define has no reading for any
// candidate, so routing it onward would only move the refusal somewhere
// it reads worse.
func ValidSeed(v int64) bool {
	return v == SmartSeconds || (v >= 0 && v <= maxSeed)
}

// The size vocabulary the API defines, as WIDTHxHEIGHT strings. DefaultSize
// is what an omitted field means; sizes are kept verbatim because they are
// the pricing axis of a video request, keyed by resolution tier.
const (
	DefaultSize = "720x1280"
)

// sizePattern is the one size spelling the API accepts: two decimal
// integers of up to five digits each, no leading zeros, joined by a
// lowercase x.
var sizePattern = regexp.MustCompile(`^([1-9][0-9]{0,4})x([1-9][0-9]{0,4})$`)

// ParseSize reads a WIDTHxHEIGHT spelling into its dimensions. Anything
// else — a capital X, a zero dimension, a leading zero, a missing half —
// is not a size this API defines, and no repair is guessed at.
func ParseSize(s string) (width, height int, ok bool) {
	m := sizePattern.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, false
	}
	// Both halves matched the digit-only pattern, so Atoi cannot fail.
	width, _ = strconv.Atoi(m[1])
	height, _ = strconv.Atoi(m[2])
	return width, height, true
}

// ValidSize reports whether s is a size the API defines. The empty string
// is not — an unset size is represented by the field being empty, not by
// this predicate bending to accept it.
func ValidSize(s string) bool {
	_, _, ok := ParseSize(s)
	return ok
}

// File is one uploaded file of a create call: the bytes a caller attaches
// straight to a slot — the input reference image, a first or last frame,
// an ordered middle frame, or a reference video or audio — instead of
// pointing at that slot by URL.
type File struct {
	FieldName   string
	FileName    string
	ContentType string
	Data        []byte
}

// InputRef is the reference image a caller may guide generation with, in
// the shapes the API allows: a URL or base64 data URL as image_url, a
// Files-API id as file_id, or — multipart only — the bytes themselves as
// File. The API says exactly one of image_url and file_id; judging which
// shapes this gateway can actually serve is the door's job, not the
// parser's.
type InputRef struct {
	ImageURL string `json:"image_url"`
	FileID   string `json:"file_id"`
	// File is set only by the multipart reader, when the input_reference
	// part carried a filename. A multipart part under the same name
	// without one is the JSON object form, Stainless-style, and lands in
	// the fields above.
	File *File
}

// inputRefJSON is the wire spelling of InputRef for the JSON body shape.
type inputRefJSON struct {
	ImageURL string `json:"image_url"`
	FileID   string `json:"file_id"`
}

// The wire spellings below are the JSON face of the named slots. Each
// carries exactly its slot's URL field: the attached bytes live only on
// the runtime types, set by the multipart reader, and no JSON key
// reaches them.

// frameRefJSON is the wire spelling of a frame slot for the JSON body
// shape.
type frameRefJSON struct {
	ImageURL string `json:"image_url"`
}

// imageRefJSON is the wire spelling of a reference image for the JSON
// body shape.
type imageRefJSON struct {
	ImageURL string `json:"image_url"`
}

// videoRefJSON is the wire spelling of a reference video for the JSON
// body shape.
type videoRefJSON struct {
	VideoURL string `json:"video_url"`
}

// audioRefJSON is the wire spelling of a reference audio for the JSON
// body shape.
type audioRefJSON struct {
	AudioURL string `json:"audio_url"`
}

// FrameRef is one frame image a caller pins onto the shot's timeline: the
// first frame, the last frame, or one of an ordered run of middle frames.
// The URL and the attached bytes are alternate spellings of the same
// image, exactly as for InputRef.
type FrameRef struct {
	ImageURL string `json:"image_url"`
	// File is set only by the multipart reader, when the slot's part
	// carried a filename. A multipart part under the same name without
	// one is the JSON object form, Stainless-style, and lands in
	// ImageURL.
	File *File
}

// UnmarshalJSON reads a frame slot through its wire spelling, so the
// attached bytes stay multipart-only: no JSON key reaches the runtime
// File field, and the value is replaced whole, never merged with
// whatever a previous decode left there.
func (r *FrameRef) UnmarshalJSON(b []byte) error {
	var wire frameRefJSON
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	*r = FrameRef{ImageURL: wire.ImageURL}
	return nil
}

// ImageRef is one reference image: content the model draws on rather than
// a frame it places, which is why it travels in its own slot even though
// its wire shape matches a frame's.
type ImageRef struct {
	ImageURL string `json:"image_url"`
	File     *File
}

// UnmarshalJSON reads a reference image through its wire spelling, so the
// attached bytes stay multipart-only: no JSON key reaches the runtime
// File field, and the value is replaced whole.
func (r *ImageRef) UnmarshalJSON(b []byte) error {
	var wire imageRefJSON
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	*r = ImageRef{ImageURL: wire.ImageURL}
	return nil
}

// VideoRef is one reference video of a create call, named by URL or
// attached whole under the same multipart rule as the frame slots.
type VideoRef struct {
	VideoURL string `json:"video_url"`
	File     *File
}

// UnmarshalJSON reads a reference video through its wire spelling, so the
// attached bytes stay multipart-only: no JSON key reaches the runtime
// File field, and the value is replaced whole.
func (r *VideoRef) UnmarshalJSON(b []byte) error {
	var wire videoRefJSON
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	*r = VideoRef{VideoURL: wire.VideoURL}
	return nil
}

// AudioRef is one reference audio of a create call, named by URL or
// attached whole under the same multipart rule as the frame slots.
type AudioRef struct {
	AudioURL string `json:"audio_url"`
	File     *File
}

// UnmarshalJSON reads a reference audio through its wire spelling, so the
// attached bytes stay multipart-only: no JSON key reaches the runtime
// File field, and the value is replaced whole.
func (r *AudioRef) UnmarshalJSON(b []byte) error {
	var wire audioRefJSON
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	*r = AudioRef{AudioURL: wire.AudioURL}
	return nil
}

// CreateRequest is the routing- and billing-relevant view of a create
// call. Seconds and Size travel as the caller wrote them — empty or zero
// meaning unset — so the door can refuse an illegal value instead of a
// rewrite making it disappear.
type CreateRequest struct {
	// Model is the name the caller used, before any candidate rewrites
	// it. The API lets callers omit it (the official service defaults to
	// its own model); this gateway routes by name, so the door requires
	// it rather than inventing a default the caller never chose.
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	// Seconds is the requested clip duration; 0 means the field was not
	// sent. Size is the requested resolution; "" means the same.
	Seconds int    `json:"seconds"`
	Size    string `json:"size"`
	// InputReference is the reference image when the caller sent one. It
	// is the compatible alias of FirstFrame: the parser rewrites it into
	// the canonical slot, so readers after the parser see one spelling.
	InputReference *InputRef `json:"input_reference"`

	// The named slots. FirstFrame and LastFrame hold one frame each;
	// MiddleFrames is ordered — the frames play in the order the caller
	// listed them. The three reference-media slices each hold elements
	// of their own kind, so a video cannot masquerade inside the image
	// slot's shape. A slice the caller sent empty stays distinguishable
	// from one never sent: nil means absent.
	FirstFrame      *FrameRef  `json:"first_frame"`
	LastFrame       *FrameRef  `json:"last_frame"`
	MiddleFrames    []FrameRef `json:"middle_frames"`
	ReferenceImages []ImageRef `json:"reference_images"`
	ReferenceVideos []VideoRef `json:"reference_videos"`
	ReferenceAudios []AudioRef `json:"reference_audios"`

	// The parameters travel as pointers so that "sent false" and "not
	// sent" stay distinguishable: a dialect forwards an explicit value
	// and keeps silent about an omitted one, and a parse that collapsed
	// the two would forge a choice the caller never made.
	Watermark      *bool   `json:"watermark"`
	GenerateAudio  *bool   `json:"generate_audio"`
	Seed           *int64  `json:"seed"`
	NegativePrompt *string `json:"negative_prompt"`
	HDR            *bool   `json:"hdr"`
	CallbackURL    *string `json:"callback_url"`
}

// UnmarshalJSON reads the create body with the vocabulary's own two
// spellings: seconds and seed carry the integer or its exact decimal
// string — the answer side spells seconds as a string, so callers
// copying the OpenAI examples send strings — while every other shape of
// the two stays the wrong-type refusal the plain decode always made.
// The remaining fields decode exactly as the struct declares them,
// unknown fields ignored as ever.
func (r *CreateRequest) UnmarshalJSON(b []byte) error {
	type plainRequest CreateRequest
	var wire struct {
		plainRequest
		Seconds json.RawMessage `json:"seconds"`
		Seed    json.RawMessage `json:"seed"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	*r = CreateRequest(wire.plainRequest)
	seconds, err := integerOrIntegerString(wire.Seconds)
	if err != nil {
		return fmt.Errorf("seconds: %w", err)
	}
	r.Seconds = int(seconds)
	if len(wire.Seed) > 0 && string(wire.Seed) != "null" {
		seed, err := integerOrIntegerString(wire.Seed)
		if err != nil {
			return fmt.Errorf("seed: %w", err)
		}
		r.Seed = &seed
	}
	return nil
}

// integerOrIntegerString decodes one number-shaped field the vocabulary
// admits: the integer or its exact decimal spelling, and nothing between
// — a fractional digit, a bare word, or a padded spelling like "+8" or
// "08" stays a refusal. An absent or null raw answers zero, the unset
// case the caller keeps apart for the seed.
func integerOrIntegerString(raw json.RawMessage) (int64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, nil
	}
	var lexeme string
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &lexeme); err != nil {
			return 0, err
		}
	} else {
		lexeme = string(raw)
	}
	digits := strings.TrimPrefix(lexeme, "-")
	if strings.HasPrefix(lexeme, "+") || len(digits) > 1 && digits[0] == '0' {
		return 0, fmt.Errorf("integer spelling %q is not the decimal one", lexeme)
	}
	return strconv.ParseInt(lexeme, 10, 64)
}

// reconcileCreate settles what unmarshalling alone cannot. A seed outside
// the vocabulary the API defines is refused here, before any candidate is
// asked to read it. And input_reference — the compatible alias of
// first_frame — is rewritten into the canonical slot, so every reader
// after the parser sees one first-frame spelling; the alias may not be
// double-written, because a body naming both is not one request but two
// answers to one question, and refusing it beats guessing which the
// caller meant.
func reconcileCreate(req *CreateRequest) error {
	if req.Seed != nil && !ValidSeed(*req.Seed) {
		return fmt.Errorf("field %q must be -1 or between 0 and %d", "seed", maxSeed)
	}
	if req.InputReference != nil && req.FirstFrame != nil {
		return fmt.Errorf("input_reference is an alias of first_frame; send one, not both")
	}
	if req.InputReference != nil {
		req.FirstFrame = &FrameRef{ImageURL: req.InputReference.ImageURL, File: req.InputReference.File}
	}
	return nil
}

// slotURL normalizes the frame slot's media under one of two spellings —
// the URL the caller named, or the attached bytes as a data URI, the
// content type sniffed when the part carried none — the first-frame
// slot's own upload precedent, now one judgment for every slot. Empty
// means the slot carried nothing, which is also how the gates' content
// census reads presence: what the gates count is exactly what a submit
// would carry.
func (r *FrameRef) slotURL() string {
	if r == nil {
		return ""
	}
	return slotMedia(r.ImageURL, r.File)
}

func (r ImageRef) slotURL() string { return slotMedia(r.ImageURL, r.File) }
func (r VideoRef) slotURL() string { return slotMedia(r.VideoURL, r.File) }
func (r AudioRef) slotURL() string { return slotMedia(r.AudioURL, r.File) }

// slotMedia is the shared body of the slot normalizers: a named URL
// rides verbatim (a data URI the caller sent is a URL spelling too);
// attached bytes become a data URI under the file's own content type.
func slotMedia(url string, file *File) string {
	if url != "" {
		return url
	}
	if file != nil && len(file.Data) > 0 {
		return dataURI(file.ContentType, file.Data)
	}
	return ""
}

// ParseCreateRequest decodes the routing-relevant fields of a create call
// from either body shape: multipart/form-data (what the official SDK
// always sends) or JSON (what thin clients send). Unknown fields are
// ignored by design — the video dialect is young enough that a future SDK
// adding a knob must not break older gateways, and no field this package
// models has a passthrough that unknown fields could corrupt. A body
// whose modelled fields carry the wrong types is an error, for the same
// reason as every other dialect: a request the gateway could not read
// honestly is not one it can route honestly.
func ParseCreateRequest(contentType string, body []byte) (*CreateRequest, error) {
	if strings.HasPrefix(contentType, "multipart/") {
		return parseMultipartCreate(contentType, body)
	}
	var req CreateRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	if err := reconcileCreate(&req); err != nil {
		return nil, err
	}
	return &req, nil
}
