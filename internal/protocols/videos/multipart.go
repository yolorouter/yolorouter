package videos

// The multipart half of the create call. The official SDK always posts
// this shape — it forces the multipart content type before sending — so
// this reader is not a compatibility afterthought: it is the body most
// real callers arrive with. Field names match the SDK's form encoding:
// scalar knobs as text fields, the reference image either as a file part
// or as a JSON-serialized text field under the same name.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"strconv"
	"strings"
)

// boundary parses a multipart content type into its boundary, refusing
// what no reader could make sense of: a type that is not multipart, or
// one that carries no boundary.
func boundary(contentType string) (string, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", fmt.Errorf("invalid Content-Type: %w", err)
	}
	if !strings.HasPrefix(mediaType, "multipart/") {
		return "", fmt.Errorf("expected multipart/form-data, got %s", mediaType)
	}
	if params["boundary"] == "" {
		return "", fmt.Errorf("multipart Content-Type missing boundary")
	}
	return params["boundary"], nil
}

// formFieldCap bounds the scalar form fields the gateway acts on. They
// are enumerations, names, and short references; a field longer than
// this is not a value any candidate would accept, and truncating one
// would misroute. The prompt is exempt — it is forwarded whole or not at
// all, and the ingress body cap already bounds its size.
const formFieldCap = 1024

// parseMultipartCreate reads a multipart create body far enough to route
// it. It refuses what it cannot read — a content type that is not
// multipart, a missing boundary, a broken part, a scalar field that
// cannot be the shape its JSON counterpart would be — but does not judge
// presence or legality of values: that is the modality's door.
func parseMultipartCreate(contentType string, body []byte) (*CreateRequest, error) {
	b, err := boundary(contentType)
	if err != nil {
		return nil, err
	}

	out := &CreateRequest{}
	reader := multipart.NewReader(bytes.NewReader(body), b)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read multipart part: %w", err)
		}
		if part.FileName() == "" {
			err = readCreateField(part, out)
		} else {
			err = readCreateFile(part, out)
		}
		_ = part.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := reconcileCreate(out); err != nil {
		return nil, err
	}
	return out, nil
}

// readCreateField reads one scalar form field into the request. The
// object-shaped fields are the surprise: when input_reference or a named
// slot arrives as a field rather than a file part, it carries the JSON
// form, so the field's bytes are parsed as that object rather than kept
// as a string. An array slot may repeat under its name — each field then
// carries one element, the spelling the official SDK's form encoder uses —
// or arrive once as a whole JSON array; either way the elements land in
// the order the parts appeared.
func readCreateField(part *multipart.Part, out *CreateRequest) error {
	name := part.FormName()
	if name == "prompt" {
		data, err := io.ReadAll(part)
		if err != nil {
			return fmt.Errorf("read form field %q: %w", name, err)
		}
		out.Prompt = strings.TrimSpace(string(data))
		return nil
	}

	data, err := io.ReadAll(io.LimitReader(part, formFieldCap+1))
	if err != nil {
		return fmt.Errorf("read form field %q: %w", name, err)
	}
	if len(data) > formFieldCap {
		return fmt.Errorf("form field %q exceeds %d bytes", name, formFieldCap)
	}
	val := strings.TrimSpace(string(data))
	switch name {
	case "model":
		if out.Model != "" {
			return fmt.Errorf("duplicate model field not allowed")
		}
		out.Model = val
	case "seconds":
		if val == "" {
			return nil
		}
		v, perr := strconv.Atoi(val)
		if perr != nil {
			return fmt.Errorf("field %q is not an integer: %w", name, perr)
		}
		out.Seconds = v
	case "size":
		out.Size = val
	case "input_reference":
		var ref inputRefJSON
		if jerr := json.Unmarshal([]byte(val), &ref); jerr != nil {
			return fmt.Errorf("field %q is not a reference object: %w", name, jerr)
		}
		if out.InputReference == nil {
			out.InputReference = &InputRef{}
		}
		out.InputReference.ImageURL = ref.ImageURL
		out.InputReference.FileID = ref.FileID
	case "first_frame", "last_frame":
		var fr FrameRef
		if jerr := json.Unmarshal([]byte(val), &fr); jerr != nil {
			return fmt.Errorf("field %q is not a frame object: %w", name, jerr)
		}
		if name == "first_frame" {
			if out.FirstFrame == nil {
				out.FirstFrame = &FrameRef{}
			}
			out.FirstFrame.ImageURL = fr.ImageURL
		} else {
			if out.LastFrame == nil {
				out.LastFrame = &FrameRef{}
			}
			out.LastFrame.ImageURL = fr.ImageURL
		}
	case "middle_frames":
		elems, derr := decodeSlotElems[FrameRef](name, val)
		if derr != nil {
			return derr
		}
		out.MiddleFrames = append(out.MiddleFrames, elems...)
	case "reference_images":
		elems, derr := decodeSlotElems[ImageRef](name, val)
		if derr != nil {
			return derr
		}
		out.ReferenceImages = append(out.ReferenceImages, elems...)
	case "reference_videos":
		elems, derr := decodeSlotElems[VideoRef](name, val)
		if derr != nil {
			return derr
		}
		out.ReferenceVideos = append(out.ReferenceVideos, elems...)
	case "reference_audios":
		elems, derr := decodeSlotElems[AudioRef](name, val)
		if derr != nil {
			return derr
		}
		out.ReferenceAudios = append(out.ReferenceAudios, elems...)
	case "callback_url":
		v := val
		out.CallbackURL = &v
	case "negative_prompt":
		v := val
		out.NegativePrompt = &v
	case "watermark", "generate_audio", "hdr":
		b, perr := strconv.ParseBool(val)
		if perr != nil {
			return fmt.Errorf("field %q is not a boolean: %w", name, perr)
		}
		switch name {
		case "watermark":
			out.Watermark = &b
		case "generate_audio":
			out.GenerateAudio = &b
		case "hdr":
			out.HDR = &b
		}
	case "seed":
		v, perr := strconv.ParseInt(val, 10, 64)
		if perr != nil {
			return fmt.Errorf("field %q is not an integer: %w", name, perr)
		}
		// The vocabulary itself is judged once, by reconcileCreate, on
		// both body shapes' way out of the parser.
		out.Seed = &v
	}
	return nil
}

// decodeSlotElems reads one form field carrying an array slot's elements:
// a JSON array under the field's name, or a bare JSON object when the
// sender repeats the field per element. The caller appends the result, so
// both spellings keep the parts' order.
func decodeSlotElems[T any](name, val string) ([]T, error) {
	if strings.HasPrefix(val, "[") {
		var elems []T
		if err := json.Unmarshal([]byte(val), &elems); err != nil {
			return nil, fmt.Errorf("field %q is not a JSON array of slot objects: %w", name, err)
		}
		return elems, nil
	}
	var elem T
	if err := json.Unmarshal([]byte(val), &elem); err != nil {
		return nil, fmt.Errorf("field %q is not a JSON slot object: %w", name, err)
	}
	return []T{elem}, nil
}

// readCreateFile reads one file part into the request. The parts that
// carry attached bytes are the input_reference image — kept as the
// first_frame alias it always meant — and the six named slots: the two
// single frame slots once each, the four array slots repeatable under
// their own name, in part order. The bytes are already bounded by the
// ingress body cap, so a part cannot outgrow the memory its body already
// occupies. An upload under an unknown field name is not one the gateway
// acts on; it is ignored here and the door decides what to tell the
// caller, keeping the reader free of vocabulary it would only duplicate.
func readCreateFile(part *multipart.Part, out *CreateRequest) error {
	name := part.FormName()
	switch name {
	case "input_reference", "first_frame", "last_frame", "middle_frames",
		"reference_images", "reference_videos", "reference_audios":
	default:
		_, _ = io.Copy(io.Discard, part)
		return nil
	}
	data, err := io.ReadAll(part)
	if err != nil {
		return fmt.Errorf("read file field %q: %w", name, err)
	}
	f := &File{
		FieldName:   name,
		FileName:    part.FileName(),
		ContentType: part.Header.Get("Content-Type"),
		Data:        data,
	}
	switch name {
	case "input_reference":
		if out.InputReference == nil {
			out.InputReference = &InputRef{}
		}
		out.InputReference.File = f
	// A single-value slot repeated under its own name follows the
	// seconds and size precedent: the last part read wins, silently —
	// unlike model, whose repeat is refused outright. These name one
	// image, and the sender's last word is the one to keep.
	case "first_frame":
		if out.FirstFrame == nil {
			out.FirstFrame = &FrameRef{}
		}
		out.FirstFrame.File = f
	case "last_frame":
		if out.LastFrame == nil {
			out.LastFrame = &FrameRef{}
		}
		out.LastFrame.File = f
	case "middle_frames":
		out.MiddleFrames = append(out.MiddleFrames, FrameRef{File: f})
	case "reference_images":
		out.ReferenceImages = append(out.ReferenceImages, ImageRef{File: f})
	case "reference_videos":
		out.ReferenceVideos = append(out.ReferenceVideos, VideoRef{File: f})
	case "reference_audios":
		out.ReferenceAudios = append(out.ReferenceAudios, AudioRef{File: f})
	}
	return nil
}
