package othrfund

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The published Standard Webhooks test vector and the reference library's
// TestWebhook cases: github.com/standard-webhooks/standard-webhooks,
// libraries/go/webhook_test.go (the engine's whsig tests use the same).
const (
	vectorSecret    = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	vectorID        = "msg_p5jXN8AQM9LWM0D4loKWxJek"
	vectorTimestamp = 1614265330
	vectorPayload   = `{"test": 2432232314}`
	vectorSignature = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
	wrongSignature  = "v1,Ceo5qEr07ixe2NLpvHk3FH9bwy/WavXrAFQ/9tdO6mc="
)

var vectorTime = time.Unix(vectorTimestamp, 0)

func vectorHeader(signature string) http.Header {
	h := http.Header{}
	h.Set("webhook-id", vectorID)
	h.Set("webhook-timestamp", strconv.Itoa(vectorTimestamp))
	if signature != "" {
		h.Set("webhook-signature", signature)
	}
	return h
}

func TestVerifyWebhookStandardVectors(t *testing.T) {
	cases := []struct {
		name      string
		signature string
		payload   string
		secret    string
		now       time.Time
		ok        bool
	}{
		{"valid signature is valid", vectorSignature, vectorPayload, vectorSecret, vectorTime, true},
		{"secret without whsec_ prefix", vectorSignature, vectorPayload, strings.TrimPrefix(vectorSecret, "whsec_"), vectorTime, true},
		{"missing signature", "", vectorPayload, vectorSecret, vectorTime, false},
		{"invalid signature is invalid", wrongSignature, vectorPayload, vectorSecret, vectorTime, false},
		{"partial signature is invalid", "v1,", vectorPayload, vectorSecret, vectorTime, false},
		{"old timestamp fails", vectorSignature, vectorPayload, vectorSecret, vectorTime.Add(WebhookTolerance + time.Second), false},
		{"new timestamp fails", vectorSignature, vectorPayload, vectorSecret, vectorTime.Add(-WebhookTolerance - time.Second), false},
		{"valid multi sig is valid", strings.Join([]string{wrongSignature,
			"v2," + strings.TrimPrefix(vectorSignature, "v1,"), vectorSignature, wrongSignature}, " "), vectorPayload, vectorSecret, vectorTime, true},
		{"only a v2 signature is invalid", "v2," + strings.TrimPrefix(vectorSignature, "v1,"), vectorPayload, vectorSecret, vectorTime, false},
		{"changed body is invalid", vectorSignature, vectorPayload + " ", vectorSecret, vectorTime, false},
		{"other secret is invalid", vectorSignature, vectorPayload, "whsec_" + base64.StdEncoding.EncodeToString([]byte("another secret")), vectorTime, false},
		{"empty secret", vectorSignature, vectorPayload, "", vectorTime, false},
		{"empty whsec_ secret", vectorSignature, vectorPayload, "whsec_", vectorTime, false},
		{"secret that is not base64", vectorSignature, vectorPayload, "whsec_not base64!", vectorTime, false},
	}
	for _, c := range cases {
		err := verifyWebhookAt([]byte(c.payload), vectorHeader(c.signature), c.secret, c.now)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v", c.name, err)
		}
		var verr *WebhookVerificationError
		if err != nil && !errors.As(err, &verr) {
			t.Errorf("%s: %T is not a *WebhookVerificationError", c.name, err)
		}
	}
}

func TestVerifyWebhookRejectsBadTimestamp(t *testing.T) {
	h := vectorHeader(vectorSignature)
	h.Set("webhook-timestamp", "soon")
	if err := verifyWebhookAt([]byte(vectorPayload), h, vectorSecret, vectorTime); err == nil {
		t.Fatal("a timestamp that is not a number verified")
	}
}

func TestVerifyWebhookNow(t *testing.T) {
	// A delivery signed now passes the public function.
	key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(vectorSecret, "whsec_"))
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	body := `{"id":"evt_1","object":"event","type":"referral.created"}`
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("evt_1." + ts + "." + body))
	h := http.Header{}
	h.Set("Webhook-Id", "evt_1")
	h.Set("Webhook-Timestamp", ts)
	h.Set("Webhook-Signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	event, err := VerifyWebhook([]byte(body), h, vectorSecret)
	if err != nil || event.ID != "evt_1" || event.Type != "referral.created" {
		t.Fatalf("%+v %v", event, err)
	}
	if _, err := VerifyWebhook([]byte(body+" "), h, vectorSecret); err == nil {
		t.Fatal("changed body verified")
	}
}
