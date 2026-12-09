package videos

// The callback endpoint half of the dialect: the callback_url a create
// call may carry, judged at the door and stored on the task row. The
// notification itself — the signed POST, the terminal trigger, the
// delivery's one-attempt contract — is the task domain's; this file is
// only the URL's own vocabulary, so the door's verdict and every later
// reader of the stored value spell the bounds once.

import (
	"fmt"
	"net/url"
)

// CallbackURLMaxLength is the longest callback_url a submit accepts —
// the bound the API states on the field, enforced before anything is
// routed so an overlong value is the caller's 400 and never a stored
// URL the notifier cannot mean to POST to.
const CallbackURLMaxLength = 2048

// ValidateCallbackURL judges the callback endpoint a submit carried: a
// URL this gateway can POST to when the task lands terminal. The bounds
// are the scheme (http or https — the notify is an ordinary outbound
// POST; no other scheme means anything), a resolvable shape (a URL with
// no host targets nothing), and the length bound. A nil judgment means
// the value rides to the row verbatim.
func ValidateCallbackURL(raw string) error {
	if len(raw) > CallbackURLMaxLength {
		return fmt.Errorf("callback_url is longer than %d characters (limit %d)", len(raw), CallbackURLMaxLength)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("callback_url is not a valid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("callback_url must be an http or https URL")
	}
	if u.Host == "" {
		return fmt.Errorf("callback_url must name a host")
	}
	return nil
}
