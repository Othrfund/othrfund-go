package othrfund

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// WebhookTolerance is how far webhook-timestamp may be from now.
const WebhookTolerance = 5 * time.Minute

// WebhookVerificationError is the error of VerifyWebhook for a delivery
// that must be rejected: a missing header, a timestamp too far from now, a
// bad secret, no matching signature or a body that is not an event.
type WebhookVerificationError struct {
	Reason string
}

func (e *WebhookVerificationError) Error() string {
	return "othrfund: webhook not verified: " + e.Reason
}

// VerifyWebhook checks a webhook delivery per Standard Webhooks and returns
// its event. payload is the raw request body as received, header the
// request's header (webhook-id, webhook-timestamp, webhook-signature) and
// secret the endpoint's whsec_… secret (the prefix is optional). The
// delivery verifies when one of its v1 signatures is an HMAC-SHA256 of
// "<id>.<timestamp>.<payload>" with the secret and the timestamp is within
// WebhookTolerance of now; other versions (v1a, v2) are ignored. Every
// failure is a *WebhookVerificationError. header must use canonical keys:
// the http.Header of a net/http request, or one filled with Set. A map
// literal with lowercase keys (http.Header{"webhook-id": …}) will not verify.
func VerifyWebhook(payload []byte, header http.Header, secret string) (*Event, error) {
	if err := verifyWebhookAt(payload, header, secret, time.Now()); err != nil {
		return nil, err
	}
	event := new(Event)
	if err := json.Unmarshal(payload, event); err != nil {
		return nil, &WebhookVerificationError{Reason: "the body is not an event: " + err.Error()}
	}
	return event, nil
}

func verifyWebhookAt(payload []byte, header http.Header, secret string, now time.Time) error {
	id := header.Get("webhook-id")
	timestamp := header.Get("webhook-timestamp")
	signatures := header.Get("webhook-signature")
	if id == "" || timestamp == "" || signatures == "" {
		return reject("missing webhook-id, webhook-timestamp or webhook-signature")
	}
	sec, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return reject("webhook-timestamp is not a number")
	}
	if d := now.Sub(time.Unix(sec, 0)); d > WebhookTolerance || d < -WebhookTolerance {
		return reject("webhook-timestamp is too far from now")
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil || len(key) == 0 {
		return reject("secret is not a whsec_ secret")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + timestamp + "."))
	mac.Write(payload)
	want := mac.Sum(nil)
	for _, entry := range strings.Fields(signatures) {
		version, sig, ok := strings.Cut(entry, ",")
		if !ok || version != "v1" {
			continue
		}
		got, err := base64.StdEncoding.DecodeString(sig)
		if err == nil && hmac.Equal(got, want) {
			return nil
		}
	}
	return reject("no matching v1 signature")
}

func reject(reason string) error {
	return &WebhookVerificationError{Reason: reason}
}
