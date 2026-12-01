package othrfund

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Backoff between attempts: 0.5 s doubling, at most 8 s, with jitter. A
// Retry-After the API sends wins, capped at maxRetryAfter. 409
// request_in_progress is retried at most maxInProgressRetries times, whatever
// MaxRetries says: a stuck key answers it for up to 24 h.
const (
	initialBackoff       = 500 * time.Millisecond
	maxBackoff           = 8 * time.Second
	maxRetryAfter        = 60 * time.Second
	maxInProgressRetries = 2
)

// request is one API call. body is encoded once, so every attempt sends the
// same bytes (the idempotency hash of the API covers them).
type request struct {
	method      string
	path        string
	query       url.Values
	body        []byte
	contentType string
	// idempotent: the operation takes an Idempotency-Key (every POST except
	// webhook endpoint create and roll_secret).
	idempotent bool
}

func (c *Client) jsonRequest(method, path string, body any) (*request, error) {
	r := &request{method: method, path: path, idempotent: method == http.MethodPost}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("othrfund: encode body: %w", err)
		}
		r.body, r.contentType = b, "application/json"
	}
	return r, nil
}

// call runs r and decodes a 2xx answer into out.
func (c *Client) call(ctx context.Context, r *request, out any, opts []RequestOption) error {
	var cfg requestConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	if c.apiKey == "" {
		return errors.New("othrfund: no API key (pass one to New or set OTHRFUND_API_KEY)")
	}
	key := ""
	if r.idempotent {
		key = cfg.idempotencyKey
		if key == "" {
			key = newIdempotencyKey()
		}
	}
	// A request the API cannot recognise when it comes again (no key) is
	// retried only when it surely did not run: on 429.
	safe := r.method != http.MethodPost || key != ""

	inProgress := 0
	for attempt := 0; ; attempt++ {
		res, body, err := c.send(ctx, r, key)
		if err != nil {
			if ctx.Err() != nil || !safe || attempt >= c.maxRetries {
				return err
			}
			if serr := c.sleep(ctx, backoff(attempt)); serr != nil {
				return fmt.Errorf("%w (after %w)", serr, err)
			}
			continue
		}
		if res.StatusCode < 300 {
			if out == nil {
				return nil
			}
			if len(body) == 0 || json.Unmarshal(body, out) != nil {
				return &Error{
					Status: res.StatusCode, Type: "api_error", Code: "unexpected_response",
					Message:   fmt.Sprintf("the %s %s answer is not the expected JSON", r.method, r.path),
					Issues:    []ErrorIssue{},
					RequestID: res.Header.Get("X-Request-Id"), Header: res.Header,
				}
			}
			return nil
		}
		apiErr := parseError(res, body)
		if apiErr.Code == "request_in_progress" {
			inProgress++
		}
		if attempt >= c.maxRetries || !retryable(apiErr, safe) || inProgress > maxInProgressRetries {
			return apiErr
		}
		// Cancelled while waiting: the error is both the context's and the
		// last answer's (errors.Is and errors.As both work).
		if err := c.sleep(ctx, wait(res.Header, attempt)); err != nil {
			return fmt.Errorf("%w (after %w)", err, apiErr)
		}
	}
}

func (c *Client) send(ctx context.Context, r *request, idempotencyKey string) (*http.Response, []byte, error) {
	u := strings.TrimRight(c.baseURL, "/") + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, u, body)
	if err != nil {
		return nil, nil, fmt.Errorf("othrfund: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Othrfund-Version", APIVersion)
	req.Header.Set("Othrfund-SDK", "go/"+Version)
	req.Header.Set("User-Agent", "othrfund-go/"+Version)
	req.Header.Set("Accept", "application/json")
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("othrfund: %s %s: %w", r.method, r.path, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("othrfund: read %s %s answer: %w", r.method, r.path, err)
	}
	return res, b, nil
}

// retryable: 429 always; 409 request_in_progress and 5xx only when the
// request may run again safely.
func retryable(e *Error, safe bool) bool {
	switch {
	case e.Status == http.StatusTooManyRequests:
		return true
	case e.Status == http.StatusConflict && e.Code == "request_in_progress":
		return safe
	case e.Status >= 500:
		return safe
	}
	return false
}

// wait is the API's Retry-After (seconds or an HTTP date, at most
// maxRetryAfter) when it sends one, else the backoff.
func wait(h http.Header, attempt int) time.Duration {
	v := h.Get("Retry-After")
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return min(time.Duration(s)*time.Second, maxRetryAfter)
	}
	if t, err := http.ParseTime(v); err == nil {
		return min(max(time.Until(t), 0), maxRetryAfter)
	}
	return backoff(attempt)
}

// backoff is equal jitter: d/2 + random(0, d/2), d = 0.5 s × 2^attempt,
// at most 8 s.
func backoff(attempt int) time.Duration {
	d := maxBackoff
	if attempt < 5 { // 0.5 s << 4 = 8 s; a larger shift only overflows
		d = min(initialBackoff<<max(attempt, 0), maxBackoff)
	}
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func newIdempotencyKey() string {
	b := make([]byte, 16)
	_, _ = crand.Read(b)
	return "go-" + hex.EncodeToString(b)
}

// pathf builds a path with escaped path parameters.
func pathf(format string, ids ...string) string {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = url.PathEscape(id)
	}
	return fmt.Sprintf(format, args...)
}
