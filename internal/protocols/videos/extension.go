package videos

// The extension half of the video dialect: continuing one completed job's
// film with a new segment, submitted through the same task endpoints the
// create call uses. The source rides as the dialect's own extension input
// — the wan3.0 reference rows take it as a reference_video media entry
// with the aspect pinned to adaptive, the wan2.7 image-to-video row as a
// first_clip (its continuation input, whose duration the vendor states is
// the OUTPUT total, billed as such), the Seedance 2.5 series as a
// reference_video under its explicit extend task type, and the Seedance
// 2.0 rows as the same reference_video without guide parameters — their
// page's extension being an intent the prompt itself states. The duration
// every family submits is the total: the source's observed length plus
// the segment, capped at the row's longest documented clip.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"strconv"
	"strings"
)

// ExtensionRequest is the routing-relevant view of an extension call: the
// prompt that continues the film, and the segment's seconds. There is no
// size field — an extension's aspect follows its source (the vendors all
// spell adaptive/follow-source for it) — and a body that sends one, or
// any other field this request does not model, is the unknown-field
// silence the create call's parser already answers with.
type ExtensionRequest struct {
	Prompt  string `json:"prompt"`
	Seconds int    `json:"seconds"`
}

// ParseExtensionRequest decodes an extension call's body from either
// shape the create call accepts: JSON (what a curl caller sends) or
// multipart/form-data (what an SDK-style form encoder sends, the two
// fields as text parts). Modelled fields carry the wrong type are an
// error, for the same reason as every other dialect; unknown fields — a
// size among them — are ignored by design.
func ParseExtensionRequest(contentType string, body []byte) (*ExtensionRequest, error) {
	if strings.HasPrefix(contentType, "multipart/") {
		return parseMultipartExtension(contentType, body)
	}
	var req ExtensionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	return &req, nil
}

// parseMultipartExtension reads the two fields an extension carries and
// discards everything else — file parts (an extension uploads nothing:
// its source is the finished film's own result URL) and unknown text
// fields alike. The prompt reads whole, as the create call's does; a
// repeated seconds field follows the create call's last-wins precedent.
func parseMultipartExtension(contentType string, body []byte) (*ExtensionRequest, error) {
	b, err := boundary(contentType)
	if err != nil {
		return nil, err
	}
	out := &ExtensionRequest{}
	reader := multipart.NewReader(bytes.NewReader(body), b)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read multipart part: %w", err)
		}
		name := part.FormName()
		if part.FileName() != "" {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			continue
		}
		if name == "prompt" {
			data, rerr := io.ReadAll(part)
			_ = part.Close()
			if rerr != nil {
				return nil, fmt.Errorf("read form field %q: %w", name, rerr)
			}
			out.Prompt = strings.TrimSpace(string(data))
			continue
		}
		if name == "seconds" {
			data, rerr := io.ReadAll(io.LimitReader(part, formFieldCap+1))
			_ = part.Close()
			if rerr != nil {
				return nil, fmt.Errorf("read form field %q: %w", name, rerr)
			}
			if len(data) > formFieldCap {
				return nil, fmt.Errorf("form field %q exceeds %d bytes", name, formFieldCap)
			}
			val := strings.TrimSpace(string(data))
			if val == "" {
				continue
			}
			v, perr := strconv.Atoi(val)
			if perr != nil {
				return nil, fmt.Errorf("field %q is not an integer: %w", name, perr)
			}
			out.Seconds = v
			continue
		}
		_, _ = io.Copy(io.Discard, part)
		_ = part.Close()
	}
	return out, nil
}

// DashScopeExtensionRequest is one extension submit for a wan family,
// already resolved: the source film's result URL rides as the row's own
// extension input, and the duration is the total output seconds — the
// source's observed length plus the segment, capped at the row's longest
// documented clip (the wan2.7 continuation page states the total-length
// billing outright; the wan3.0 extension form reads duration the same
// way). Resolution is the source's own tier word, the continuation's
// faithful figure.
type DashScopeExtensionRequest struct {
	Model      string
	Prompt     string
	Resolution string
	SourceURL  string
	Duration   int
}

// EncodeDashScopeExtension builds the native submit body for an extension
// on one of the two wan rows that document the channel. The wan3.0
// reference rows take the source as a reference_video media entry and
// pin the ratio to adaptive — the row's own rule for a referenced submit,
// made explicit because the extension's aspect must follow the source;
// the wan2.7-i2v row takes it as a first_clip and states no aspect at
// all. The gateway's standing choices ride as they do on a create:
// prompt expansion on, watermark off.
func EncodeDashScopeExtension(req DashScopeExtensionRequest) ([]byte, error) {
	if req.SourceURL == "" {
		return nil, fmt.Errorf("a dashscope extension submit needs the source film's URL")
	}
	var input map[string]any
	var params map[string]any
	switch dashScopeRowShapeOf(req.Model) {
	case dashScopeShapeReference:
		input = map[string]any{
			"prompt": req.Prompt,
			"media":  []any{map[string]any{"type": "reference_video", "url": req.SourceURL}},
		}
		params = map[string]any{
			"resolution": req.Resolution, "duration": req.Duration,
			"ratio": "adaptive", "prompt_extend": true, "watermark": false,
		}
	case dashScopeShapeDriving:
		input = map[string]any{
			"prompt": req.Prompt,
			"media":  []any{map[string]any{"type": "first_clip", "url": req.SourceURL}},
		}
		params = map[string]any{
			"resolution": req.Resolution, "duration": req.Duration,
			"prompt_extend": true, "watermark": false,
		}
	default:
		return nil, fmt.Errorf("model %q does not document a dashscope extension shape", req.Model)
	}
	return json.Marshal(map[string]any{"model": req.Model, "input": input, "parameters": params})
}

// ArkExtensionRequest is one extension submit for a Seedance row, already
// resolved — the same fields the dashscope half resolves, under Ark's
// content[] wire.
type ArkExtensionRequest struct {
	Model      string
	Prompt     string
	Resolution string
	SourceURL  string
	Duration   int
}

// EncodeArkExtension builds the native submit body for an extension on a
// Seedance row: the prompt as text, the source film as a reference_video
// content item, and the standing watermark-off choice. The 2.5 series'
// page documents the extension's guide parameters — the extend task type
// and the adaptive ratio, hard requirements of that task type — and they
// ride on that series' submits; the 2.0 rows carry no guide parameters,
// their page's extension being an intent the prompt itself states.
func EncodeArkExtension(req ArkExtensionRequest) ([]byte, error) {
	if req.SourceURL == "" {
		return nil, fmt.Errorf("an ark extension submit needs the source film's URL")
	}
	row, listed := ArkModelCapability(req.Model)
	if !listed || row.Extend == nil {
		return nil, fmt.Errorf("model %q does not document an ark extension shape", req.Model)
	}
	content := []any{
		map[string]any{"type": "text", "text": req.Prompt},
		map[string]any{
			"type": "video_url", "video_url": map[string]any{"url": req.SourceURL},
			"role": "reference_video",
		},
	}
	body := map[string]any{
		"model": req.Model, "content": content,
		"resolution": req.Resolution, "duration": req.Duration,
		"watermark": false,
	}
	if strings.HasPrefix(strings.ToLower(req.Model), "doubao-seedance-2-5") {
		body["omni_reference_task_type"] = "extend"
		body["ratio"] = "adaptive"
	}
	return json.Marshal(body)
}
