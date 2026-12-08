package request_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/resurgentech/keyclient/keyclienttest"
	"github.com/resurgentech/keyclient/request"
)

func writeToken(t *testing.T, e *env, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.token), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.token, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func tokenStill(t *testing.T, path, body string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != body {
		t.Fatalf("token file = %q (%v), want %q", b, err, body)
	}
	if _, err := os.Lstat(request.RefusedPath(path)); err == nil {
		t.Fatal("rejected token was moved aside")
	}
}

// T-31: Accept returns nil. The token is returned, Replaced is false, and
// Ensure takes no lock, makes no request and writes nothing.
func TestT31_AcceptedTokenTouchesNothing(t *testing.T) {
	e := newEnv(t)
	const body = "on-disk-token-0123456789\n"
	writeToken(t, e, body)
	writePending(t, e, 0o600, pendingJSON(e, time.Now().Add(time.Hour), e.p.URL()+"/v1/requests/old/poll"))
	var calls atomic.Int32
	e.opts.Accept = func(_ context.Context, tok string) error {
		calls.Add(1)
		if tok != "on-disk-token-0123456789" {
			t.Errorf("Accept got %q", tok)
		}
		return nil
	}
	e.opts.ServiceURL = "http://provider.example"
	for _, wait := range []bool{true, false} {
		e.opts.Wait = wait
		res, err := ensure(t, context.Background(), e.opts)
		if err != nil || res != (request.Result{Token: "on-disk-token-0123456789"}) {
			t.Fatalf("Wait=%v: res=%+v err=%v", wait, res, err)
		}
	}
	if calls.Load() != 2 {
		t.Errorf("Accept calls = %d, want 2", calls.Load())
	}
	if !e.pendingExists() {
		t.Error("pending file was removed")
	}
	if _, err := os.Lstat(e.token + ".lock"); err == nil {
		t.Error("lock file was made")
	}
	if len(e.p.Filed()) != 0 || len(e.p.Polls()) != 0 {
		t.Error("the provider was contacted")
	}
}

// T-32: a rejected token is moved aside and a new key is stored. Replaced is
// set. A file already at the .refused path is removed first. The bytes moved
// are the file's bytes, including the whitespace readToken trims.
func TestT32_RejectedTokenIsReplaced(t *testing.T) {
	e := newEnv(t)
	const body = "  rejected-token-0123456789 \n"
	writeToken(t, e, body)
	if err := os.WriteFile(request.RefusedPath(e.token), []byte("previous\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.p.Script(keyclienttest.Approved())
	e.opts.Accept = func(context.Context, string) error { return request.ErrRejected }
	res, err := ensure(t, context.Background(), e.opts)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Replaced || res.Token != e.p.Key() {
		t.Fatalf("res=%+v", res)
	}
	if b, err := os.ReadFile(request.RefusedPath(e.token)); err != nil || string(b) != body {
		t.Fatalf("refused copy = %q (%v)", b, err)
	}
	if len(e.p.Filed()) != 1 {
		t.Fatalf("filed = %d", len(e.p.Filed()))
	}
}

// T-32: with Wait false the rejected token is already aside when ErrPending
// is returned, and Replaced is not set on that error.
func TestT32_RejectedTokenAsideBeforePending(t *testing.T) {
	e := newEnv(t)
	const body = "rejected-token-0123456789\n"
	writeToken(t, e, body)
	e.opts.Accept = func(context.Context, string) error { return request.ErrRejected }
	e.opts.Wait = false
	ctx, cancel := context.WithCancel(context.Background())
	_, err := ensure(t, ctx, e.opts)
	var ep *request.ErrPending
	if !errors.As(err, &ep) || ep.Ready() {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Lstat(e.token); err == nil {
		t.Fatal("rejected token is still at the token path")
	}
	if b, err := os.ReadFile(request.RefusedPath(e.token)); err != nil || string(b) != body {
		t.Fatalf("refused copy = %q (%v)", b, err)
	}
	if !e.pendingExists() {
		t.Fatal("no pending file")
	}
	cancel()
	waitDone(t, ep)
}

// T-32: no provider, a refused URL, and a discovery failure leave the token
// where it is.
func TestT32_CannotFileLeavesTheRejectedToken(t *testing.T) {
	const body = "rejected-token-0123456789\n"
	reject := func(context.Context, string) error { return request.ErrRejected }

	e := newEnv(t)
	writeToken(t, e, body)
	e.p.SetDiscovery(false)
	e.opts.Accept = reject
	if _, err := ensure(t, context.Background(), e.opts); !errors.Is(err, request.ErrNoProvider) {
		t.Fatalf("discovery 404: %v", err)
	}
	tokenStill(t, e.token, body)
	if len(e.p.Filed()) != 0 {
		t.Fatal("filed without a provider")
	}

	e.opts.ServiceURL = ""
	if _, err := ensure(t, context.Background(), e.opts); !errors.Is(err, request.ErrNoProvider) {
		t.Fatalf("no URL: %v", err)
	}
	tokenStill(t, e.token, body)

	e.opts.ServiceURL = "http://provider.example"
	if _, err := ensure(t, context.Background(), e.opts); err == nil || errors.Is(err, request.ErrRejected) {
		t.Fatalf("plain http: %v", err)
	}
	tokenStill(t, e.token, body)
}

// T-32: an unusable pending file blocks the replacement. Both files stay.
func TestT32_UnusablePendingLeavesTheRejectedToken(t *testing.T) {
	e := newEnv(t)
	const body = "rejected-token-0123456789\n"
	writeToken(t, e, body)
	writePending(t, e, 0o644, pendingJSON(e, time.Now().Add(time.Hour), e.p.URL()+"/v1/requests/old/poll"))
	e.opts.Accept = func(context.Context, string) error { return request.ErrRejected }
	_, err := ensure(t, context.Background(), e.opts)
	if !errors.Is(err, request.ErrPendingUnusable) {
		t.Fatalf("err = %v", err)
	}
	tokenStill(t, e.token, body)
	if !e.pendingExists() {
		t.Fatal("pending file was removed")
	}
	if len(e.p.Filed()) != 0 {
		t.Fatal("filed despite an unusable pending file")
	}
}

// T-33: an error that is not ErrRejected leaves the file and files nothing.
func TestT33_OtherAcceptErrorLeavesTheToken(t *testing.T) {
	e := newEnv(t)
	const body = "maybe-good-token-0123456789\n"
	writeToken(t, e, body)
	down := errors.New("down")
	e.opts.Accept = func(context.Context, string) error { return down }
	e.opts.ServiceURL = "http://127.0.0.1:1"
	_, err := ensure(t, context.Background(), e.opts)
	if !errors.Is(err, down) || errors.Is(err, request.ErrRejected) {
		t.Fatalf("err = %v", err)
	}
	tokenStill(t, e.token, body)
	if _, err := os.Lstat(e.token + ".lock"); err == nil {
		t.Error("lock file was made")
	}
	if len(e.p.Filed()) != 0 {
		t.Fatal("filed")
	}
}

// ProbeBearer is a valid Accept: 401 replaces, and the refusal line a tool
// prints comes from Accept, before the notice.
func TestT32_ProbeBearerRejectsThenFiles(t *testing.T) {
	e := newEnv(t)
	const body = "rejected-token-0123456789\n"
	writeToken(t, e, body)
	var saw string
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		saw = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(probe.Close)
	e.p.Script(keyclienttest.Approved())
	e.opts.Accept = func(ctx context.Context, tok string) error {
		return request.ProbeBearer(ctx, nil, probe.URL+"/v1/hosts", tok)
	}
	res, err := ensure(t, context.Background(), e.opts)
	if err != nil || !res.Replaced || res.Token != e.p.Key() {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if saw != "Bearer rejected-token-0123456789" {
		t.Fatalf("Authorization = %q", saw)
	}
}
