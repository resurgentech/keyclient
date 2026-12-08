package request

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ProbeBearer asks rawURL whether it accepts token as a bearer.
//
// It sends GET rawURL with Authorization set to "Bearer" and the token, and
// does not follow redirects. A 401 returns [ErrRejected]. A 2xx or a 403
// returns nil: the bearer was recognized, and 403 means the wrong role. Any
// other status, or a failure to get a reply, is an error that does not wrap
// ErrRejected. The error text does not contain token.
//
// hc may be nil. A client that is passed is copied and its CheckRedirect is
// set so this call does not follow a redirect; the caller's client is left
// as it was. ctx bounds the call.
func ProbeBearer(ctx context.Context, hc *http.Client, rawURL, token string) error {
	var c http.Client
	if hc != nil {
		c = *hc
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return errors.New("key request: the probe URL is not a URL this call can send")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("key request: the service could not be reached: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrRejected
	case resp.StatusCode == http.StatusForbidden:
		return nil
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	default:
		return fmt.Errorf("key request: the service answered %d", resp.StatusCode)
	}
}
