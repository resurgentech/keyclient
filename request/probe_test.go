package request_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/resurgentech/keyclient/request"
)

func TestProbeBearer(t *testing.T) {
	const token = "super-secret-token-zz"
	var followed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
		case "/forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "/no":
			w.WriteHeader(http.StatusUnauthorized)
		case "/busy":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/go":
			http.Redirect(w, r, "/next", http.StatusFound)
		case "/next":
			followed.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	ctx := context.Background()
	hc := &http.Client{}
	cases := []struct {
		path    string
		wantErr bool
		reject  bool
	}{
		{"/ok", false, false},
		{"/forbidden", false, false},
		{"/no", true, true},
		{"/busy", true, false},
		{"/go", true, false},
	}
	for _, c := range cases {
		err := request.ProbeBearer(ctx, hc, srv.URL+c.path, token)
		if c.wantErr != (err != nil) {
			t.Errorf("%s: err = %v", c.path, err)
		}
		if errors.Is(err, request.ErrRejected) != c.reject {
			t.Errorf("%s: ErrRejected = %v, want %v (%v)", c.path, errors.Is(err, request.ErrRejected), c.reject, err)
		}
		if err != nil && strings.Contains(err.Error(), token) {
			t.Errorf("%s: error contains the token: %v", c.path, err)
		}
	}
	if followed.Load() != 0 {
		t.Errorf("redirect was followed %d times", followed.Load())
	}
	if hc.CheckRedirect != nil {
		t.Error("ProbeBearer changed the caller's CheckRedirect")
	}

	tctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := request.ProbeBearer(tctx, nil, "http://127.0.0.1:1/v1/hosts", token)
	if err == nil || errors.Is(err, request.ErrRejected) || strings.Contains(err.Error(), token) {
		t.Fatalf("unreachable: %v", err)
	}
}
