// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package proxy

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var trustedNet = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}

const (
	untrustedPeer = "192.0.2.7:5000"
	trustedPeer   = "10.1.2.3:5000"
)

// backend is an upstream that keeps what it received.
type backend struct {
	srv  *httptest.Server
	mu   sync.Mutex
	last http.Header
	hits atomic.Int32
}

func newBackend(t *testing.T) *backend {
	t.Helper()
	b := &backend{}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.hits.Add(1)
		b.mu.Lock()
		b.last = r.Header.Clone()
		b.mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, "upstream")
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *backend) target() *url.URL {
	u, err := url.Parse(b.srv.URL)
	if err != nil {
		panic(err)
	}
	return u
}

// got returns the headers of the last request upstream saw.
func (b *backend) got() http.Header {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.last
}

// Port 1 is never handed out as a free port, so a connection to it is refused.
var refusing = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}

// do sends one request straight to the handler, as if from peer.
func do(h http.Handler, peer, method, target string, hdr http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), method, target, http.NoBody)
	r.RemoteAddr = peer
	maps.Copy(r.Header, hdr)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHeadersUntrusted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	h := New(&Config{Target: b.target(), Trusted: trustedNet})
	forged := http.Header{
		"X-Forwarded-For":   {"203.0.113.9"},
		"X-Forwarded-Proto": {"https"},
		"X-Forwarded-Host":  {"evil.example"},
		"X-Forwarded-Port":  {"443"},
		"X_Forwarded_For":   {"203.0.113.9"},
		"X-Scheme":          {"https"},
		"X-Script-Name":     {"/evil"},
		"X_Script_Name":     {"/evil"},
		"X-Real-IP":         {"203.0.113.9"},
		"Forwarded":         {"for=203.0.113.9"},
		"X-Keep":            {"yes"},
	}
	if w := do(h, untrustedPeer, "GET", "http://calibre.test/x", forged); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	got := b.got()
	if v := got.Values("X-Forwarded-For"); len(v) != 1 || v[0] != "192.0.2.7" {
		t.Errorf("X-Forwarded-For = %q, want only the peer", v)
	}
	for k := range got {
		n := strings.ToUpper(strings.ReplaceAll(k, "-", "_"))
		if n != "X_FORWARDED_FOR" && isProxyHeader(k) {
			t.Errorf("forged header %s reached upstream: %q", k, got[k])
		}
		if k == "X_Forwarded_For" {
			t.Errorf("underscore spelling of X-Forwarded-For reached upstream")
		}
	}
	if got.Get("X-Keep") != "yes" {
		t.Error("an ordinary header was dropped")
	}
}

func TestLoginHeaderUntrusted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	lh, _ := loaded(t, "X-User")
	h := New(&Config{Target: b.target(), Trusted: trustedNet, Login: lh})
	hdr := http.Header{"X-User": {"admin"}, "X_User": {"admin"}, "X-Other": {"1"}}
	do(h, untrustedPeer, "GET", "http://calibre.test/", hdr)
	got := b.got()
	for k := range got {
		if strings.EqualFold(strings.ReplaceAll(k, "_", "-"), "X-User") {
			t.Errorf("login header %s reached upstream", k)
		}
	}
	if got.Get("X-Other") != "1" {
		t.Error("an ordinary header was dropped")
	}
}

func TestHeadersTrusted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	lh, _ := loaded(t, "X-User")
	h := New(&Config{Target: b.target(), Trusted: trustedNet, Login: lh})
	hdr := http.Header{
		"X-Forwarded-For":   {"203.0.113.5"},
		"X-Forwarded-Proto": {"https"},
		"X-Forwarded-Host":  {"books.example"},
		"Forwarded":         {"for=203.0.113.5"},
		"X-Scheme":          {"https"},
		"X-Script-Name":     {"/x"},
		"X-Real-IP":         {"203.0.113.5"},
		"X-User":            {"admin"},
	}
	for _, peer := range []string{trustedPeer, "[::ffff:10.1.2.3]:5000"} {
		do(h, peer, "GET", "http://calibre.test/", hdr)
		got := b.got()
		if got.Get("X-Forwarded-For") != "203.0.113.5, 10.1.2.3" {
			t.Errorf("%s: X-Forwarded-For = %q", peer, got.Get("X-Forwarded-For"))
		}
		if got.Get("X-Forwarded-Proto") != "https" || got.Get("X-Forwarded-Host") != "books.example" ||
			got.Get("Forwarded") != "for=203.0.113.5" {
			t.Errorf("%s: forwarded headers changed: %v", peer, got)
		}
		if got.Get("X-Scheme") != "https" || got.Get("X-Script-Name") != "/x" || got.Get("X-Real-IP") != "203.0.113.5" {
			t.Errorf("%s: X-Scheme, X-Script-Name or X-Real-IP changed: %v", peer, got)
		}
		if got.Get("X-User") != "admin" {
			t.Errorf("%s: the login header was removed", peer)
		}
	}
	do(h, trustedPeer, "GET", "http://calibre.test/", nil)
	if got := b.got().Get("X-Forwarded-For"); got != "10.1.2.3" {
		t.Errorf("without a header, X-Forwarded-For = %q", got)
	}
}

func TestLoginHeaderAlwaysStripped(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	lh, _ := loaded(t, "X-User")
	h := New(&Config{Target: b.target(), Trusted: trustedNet, Login: lh, StripLoginAlways: true})
	hdr := http.Header{"X-User": {"admin"}, "X-Forwarded-Proto": {"https"}, "X-Forwarded-For": {"203.0.113.5"}}
	do(h, trustedPeer, "GET", "http://calibre.test/", hdr)
	got := b.got()
	if v := got.Get("X-User"); v != "" {
		t.Errorf("a trusted peer's login header reached upstream: %q", v)
	}
	if got.Get("X-Forwarded-Proto") != "https" || got.Get("X-Forwarded-For") != "203.0.113.5, 10.1.2.3" {
		t.Errorf("a trusted peer's X-Forwarded headers were not kept: %v", got)
	}
	do(h, untrustedPeer, "GET", "http://calibre.test/", hdr)
	if v := b.got().Get("X-User"); v != "" {
		t.Errorf("an unlisted peer's login header reached upstream: %q", v)
	}
}

func TestHostIsKept(t *testing.T) {
	t.Parallel()
	var host string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { host = r.Host }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	do(New(&Config{Target: u}), untrustedPeer, "GET", "http://books.example/x", nil)
	if host != "books.example" {
		t.Fatalf("upstream saw Host %q", host)
	}
}

func TestReconnectBlocked(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	blocked := New(&Config{Target: b.target(), BlockReconnect: true})
	for _, target := range []string{"/reconnect", "/reconnect?x=1", "/reconnect?"} {
		for _, m := range []string{"GET", "POST"} {
			if w := do(blocked, untrustedPeer, m, "http://calibre.test"+target, nil); w.Code != 404 {
				t.Errorf("%s %s = %d, want 404", m, target, w.Code)
			}
		}
	}
	if n := b.hits.Load(); n != 0 {
		t.Fatalf("%d blocked requests reached upstream", n)
	}
	for _, target := range []string{"/reconnect/x", "/reconnected", "/a/reconnect"} {
		if w := do(blocked, untrustedPeer, "GET", "http://calibre.test"+target, nil); w.Code != 200 {
			t.Errorf("GET %s = %d, want 200", target, w.Code)
		}
	}
	open := New(&Config{Target: b.target()})
	if w := do(open, untrustedPeer, "GET", "http://calibre.test/reconnect", nil); w.Code != 200 {
		t.Errorf("without BlockReconnect, /reconnect = %d", w.Code)
	}
}

// TestStart: a request Start refuses gets the proxy's own 503, with
// Start's Retry-After and reason, and never reaches the app; one Start
// fails, as it does when the client has gone, gets nothing and never
// reaches the app either; one Start lets go on reaches the app, and its
// done function is called.
func TestStart(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	var done atomic.Int32
	var refused, failed atomic.Bool
	refused.Store(true)
	h := New(&Config{Target: b.target(), Hooks: Hooks{
		Start: func(*http.Request) (func(int), *Refusal, error) {
			switch {
			case refused.Load():
				return nil, &Refusal{RetryAfter: 10 * time.Second, Reason: "a reload is pending"}, nil
			case failed.Load():
				return nil, nil, context.Canceled
			}
			return func(int) { done.Add(1) }, nil, nil
		},
	}})
	w := do(h, untrustedPeer, "POST", "http://calibre.test/x", nil)
	if w.Code != 503 || w.Header().Get("Retry-After") != "10" ||
		!strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") ||
		w.Body.String() != "a reload is pending\n" {
		t.Fatalf("refused: %d %v %q", w.Code, w.Header(), w.Body.String())
	}
	refused.Store(false)
	failed.Store(true)
	if w := do(h, untrustedPeer, "POST", "http://calibre.test/x", nil); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatalf("failed: the client got %d %q, want nothing written", w.Code, w.Body.String())
	}
	if b.hits.Load() != 0 {
		t.Fatalf("a refused or failed request reached upstream (%d)", b.hits.Load())
	}
	failed.Store(false)
	if w := do(h, untrustedPeer, "POST", "http://calibre.test/x", nil); w.Code != 200 || b.hits.Load() != 1 || done.Load() != 1 {
		t.Fatalf("let go on: %d, upstream got %d, done called %d", w.Code, b.hits.Load(), done.Load())
	}
}

// TestHoldBeforeStart: a held request is not counted as started until
// Hold returns, and then goes through Start. PID 1's restart of
// calibre-server waits until no request to it is open, and a held request
// waits for that restart: counted while held, it would wait for itself. A
// Hold that fails does not call Start, and nothing reaches upstream.
func TestHoldBeforeStart(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	var mu sync.Mutex
	var calls []string
	call := func(name string) {
		mu.Lock()
		calls = append(calls, name)
		mu.Unlock()
	}
	seen := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
	entered, release := make(chan struct{}), make(chan error)
	h := New(&Config{Target: b.target(), Hooks: Hooks{
		Hold: func(*http.Request) error {
			call("Hold")
			entered <- struct{}{}
			return <-release
		},
		Start: func(*http.Request) (func(int), *Refusal, error) {
			call("Start")
			return func(int) { call("done") }, nil, nil
		},
	}})
	for _, fails := range []bool{false, true} {
		mu.Lock()
		calls = nil
		mu.Unlock()
		hits := b.hits.Load()
		answered := make(chan *httptest.ResponseRecorder, 1)
		go func() { answered <- do(h, untrustedPeer, "POST", "http://calibre.test/x", nil) }()
		<-entered // every hook before Hold has run
		if got := seen(); !slices.Equal(got, []string{"Hold"}) {
			t.Errorf("Hold fails %t: while held, the hooks called were %v, want Hold alone", fails, got)
		}
		var err error
		if fails {
			err = context.Canceled
		}
		release <- err
		<-answered
		want, reached := []string{"Hold", "Start", "done"}, int32(1)
		if fails {
			want, reached = []string{"Hold"}, 0
		}
		if got := seen(); !slices.Equal(got, want) {
			t.Errorf("Hold fails %t: the hooks called were %v, want %v", fails, got, want)
		}
		if got := b.hits.Load() - hits; got != reached {
			t.Errorf("Hold fails %t: upstream got %d requests, want %d", fails, got, reached)
		}
	}
}

func TestRefusalRoundsRetryAfterUp(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	h := New(&Config{Target: b.target(), Hooks: Hooks{
		Start: func(*http.Request) (func(int), *Refusal, error) {
			return nil, &Refusal{RetryAfter: 1500 * time.Millisecond, Reason: "wait"}, nil
		},
	}})
	if got := do(h, untrustedPeer, "GET", "http://calibre.test/", nil).Header().Get("Retry-After"); got != "2" {
		t.Fatalf("Retry-After = %q, want 2", got)
	}
}

func TestStartDone(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "short and stout")
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	var statuses []int
	var calls int
	hooks := Hooks{Start: func(*http.Request) (func(int), *Refusal, error) {
		calls++
		return func(s int) { statuses = append(statuses, s) }, nil, nil
	}}
	h := New(&Config{Target: u, Hooks: hooks})
	w := do(h, untrustedPeer, "GET", "http://calibre.test/", nil)
	if w.Body.String() != "short and stout" || len(statuses) != 1 || statuses[0] != http.StatusTeapot {
		t.Fatalf("body %q, done calls %v", w.Body.String(), statuses)
	}
	h = New(&Config{Target: refusing, Hooks: hooks}) // now upstream refuses connections
	w = do(h, untrustedPeer, "GET", "http://calibre.test/", nil)
	if w.Code != 502 || len(statuses) != 2 || statuses[1] != NoAnswer || calls != 2 {
		t.Fatalf("down upstream: %d, done calls %v", w.Code, statuses)
	}
}

// doneStatus is Hooks whose Start's function sends the status it is
// given on the channel.
func doneStatus() (hooks Hooks, statuses <-chan int) {
	ch := make(chan int, 1)
	return Hooks{Start: func(*http.Request) (func(int), *Refusal, error) {
		return func(s int) { ch <- s }, nil, nil
	}}, ch
}

// gotStatus returns the status Start's function was given, waiting for
// it in real time.
func gotStatus(t *testing.T, statuses <-chan int) int {
	t.Helper()
	select {
	case s := <-statuses:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("Start's function was not called")
		return 0
	}
}

// TestStartNoAnswer is a request the app sent no answer to, or no whole
// one: the client left before the app answered, the app could not be
// reached, or its answer broke off. Start's function is given NoAnswer,
// not the proxy's own 502, since the app may have done what it was asked
// all the same. An app that answers 502 itself has answered, and the
// function is given its 502. The client that is still there gets 502 for
// an app that could not be reached, as before.
func TestStartNoAnswer(t *testing.T) {
	t.Parallel()
	t.Run("the client leaves before the app answers", func(t *testing.T) {
		t.Parallel()
		arrived := make(chan struct{})
		u := target(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			close(arrived)
			<-r.Context().Done() // the app goes on with the request, but no one gets its answer
		}))
		hooks, statuses := doneStatus()
		front := httptest.NewServer(New(&Config{Target: u, Hooks: hooks}))
		t.Cleanup(front.Close)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			select {
			case <-arrived:
				cancel()
			case <-ctx.Done():
			}
		}()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, front.URL+"/admin/book/12", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
			t.Fatal("the request was answered")
		}
		if got := gotStatus(t, statuses); got != NoAnswer {
			t.Errorf("Start's function was given %d, want NoAnswer (%d)", got, NoAnswer)
		}
	})
	t.Run("the app cannot be reached", func(t *testing.T) {
		t.Parallel()
		hooks, statuses := doneStatus()
		w := do(New(&Config{Target: refusing, Hooks: hooks}), untrustedPeer, http.MethodPost, "http://calibre.test/admin/book/12", nil)
		if got := gotStatus(t, statuses); w.Code != http.StatusBadGateway || got != NoAnswer {
			t.Errorf("the client got %d, and Start's function %d; want 502 and NoAnswer (%d)", w.Code, got, NoAnswer)
		}
	})
	t.Run("the app's answer breaks off", func(t *testing.T) {
		t.Parallel()
		hooks, statuses := doneStatus()
		do(New(&Config{Target: brokenOff(t), Hooks: hooks}), untrustedPeer, http.MethodPost, "http://calibre.test/admin/book/12", nil)
		if got := gotStatus(t, statuses); got != NoAnswer {
			t.Errorf("Start's function was given %d, want NoAnswer (%d)", got, NoAnswer)
		}
	})
	t.Run("the app answers 502 itself", func(t *testing.T) {
		t.Parallel()
		u := target(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "the app's own 502")
		}))
		hooks, statuses := doneStatus()
		w := do(New(&Config{Target: u, Hooks: hooks}), untrustedPeer, http.MethodPost, "http://calibre.test/admin/book/12", nil)
		if got := gotStatus(t, statuses); w.Code != http.StatusBadGateway || w.Body.String() != "the app's own 502" || got != http.StatusBadGateway {
			t.Errorf("the client got %d %q, and Start's function %d; want the app's 502, and 502", w.Code, w.Body.String(), got)
		}
	})
}

// heapWatch records the highest heap in use while it runs.
func heapWatch(stop <-chan struct{}, peak *uint64) {
	var m runtime.MemStats
	for {
		runtime.ReadMemStats(&m)
		if m.HeapAlloc > *peak {
			*peak = m.HeapAlloc
		}
		select {
		case <-stop:
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// zeros yields n zero bytes without holding them.
type zeros struct{ n int64 }

func (z *zeros) Read(p []byte) (int, error) {
	if z.n <= 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), z.n)
	clear(p[:n])
	z.n -= n
	return int(n), nil
}

//nolint:paralleltest // it measures the heap of the whole process, so nothing else may run
func TestStreams(t *testing.T) {
	const size = 300 << 20
	const limit = 64 << 20
	var received atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			n, _ := io.Copy(io.Discard, r.Body)
			received.Store(n)
			return
		}
		_, _ = io.Copy(w, &zeros{size})
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	front := httptest.NewServer(New(&Config{Target: u}))
	defer front.Close()

	measure := func(t *testing.T, run func() int64) {
		t.Helper()
		runtime.GC()
		var base runtime.MemStats
		runtime.ReadMemStats(&base)
		peak := base.HeapAlloc
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() { heapWatch(stop, &peak); close(done) }()
		n := run()
		close(stop)
		<-done
		if n != size {
			t.Fatalf("%d bytes passed, want %d", n, size)
		}
		var growth uint64
		if peak > base.HeapAlloc {
			growth = peak - base.HeapAlloc
		}
		t.Logf("heap grew by %d MiB while %d MiB passed", growth>>20, n>>20)
		if growth > limit {
			t.Fatalf("heap grew by %d MiB, over %d MiB", growth>>20, uint64(limit)>>20)
		}
	}
	t.Run("upload", func(t *testing.T) {
		measure(t, func() int64 {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, front.URL, &zeros{size})
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			return received.Load()
		})
	})
	t.Run("download", func(t *testing.T) {
		measure(t, func() int64 {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, front.URL, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			n, _ := io.Copy(io.Discard, resp.Body)
			return n
		})
	})
}

func TestRoutedPath(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	var seenHold, seenStart []string
	h := New(&Config{Target: b.target(), Trusted: trustedNet, BlockReconnect: true, Hooks: Hooks{
		Hold: func(r *http.Request) error {
			seenHold = append(seenHold, r.URL.Path)
			return nil
		},
		Start: func(r *http.Request) (func(int), *Refusal, error) {
			seenStart = append(seenStart, r.URL.Path)
			return nil, nil, nil
		},
	}})
	prefix := http.Header{"X-Script-Name": {"/x"}}
	if w := do(h, trustedPeer, "GET", "http://calibre.test/x/reconnect", prefix); w.Code != 404 {
		t.Errorf("/x/reconnect behind X-Script-Name /x = %d, want 404", w.Code)
	}
	if w := do(h, trustedPeer, "GET", "http://calibre.test/reconnect", prefix); w.Code != 404 {
		t.Errorf("/reconnect behind X-Script-Name /x = %d, want 404: the prefix is removed only when present", w.Code)
	}
	// An unlisted source's X-Script-Name is removed, so its path is not shortened.
	if w := do(h, untrustedPeer, "GET", "http://calibre.test/x/reconnect", prefix); w.Code != 200 {
		t.Errorf("unlisted /x/reconnect = %d, want 200", w.Code)
	}
	seenHold, seenStart = nil, nil
	do(h, trustedPeer, "GET", "http://calibre.test/x/books?a=1", prefix)
	if len(seenHold) != 1 || seenHold[0] != "/books" || len(seenStart) != 1 || seenStart[0] != "/books" {
		t.Errorf("hooks saw %v and %v, want /books", seenHold, seenStart)
	}
	if b.got().Get("X-Script-Name") != "/x" {
		t.Error("the app did not get X-Script-Name")
	}
}

func TestRoutedPathLikeCalibreWeb(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	h := New(&Config{Target: b.target(), Trusted: trustedNet, BlockReconnect: true})
	tests := []struct {
		name    string
		peer    string
		script  string
		target  string
		blocked bool
	}{
		{"double slash", untrustedPeer, "", "//reconnect", true},
		{"triple slash", untrustedPeer, "", "///reconnect", true},
		{"encoded slash", untrustedPeer, "", "/%2Freconnect", true},
		{"prefix glued on", trustedPeer, "/x", "/xreconnect", true},
		{"prefix with slash", trustedPeer, "/x", "/x//reconnect", true},
		{"root prefix", trustedPeer, "/", "/reconnect", true},
		{"dot segment", untrustedPeer, "", "/./reconnect", false},
		{"parent segment", untrustedPeer, "", "/a/../reconnect", false},
		{"trailing slash", untrustedPeer, "", "/reconnect/", false},
		{"semicolon", untrustedPeer, "", "/reconnect;x", false},
		{"capital", untrustedPeer, "", "/Reconnect", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			hdr := http.Header{}
			if tt.script != "" {
				hdr["X-Script-Name"] = []string{tt.script}
			}
			got := do(h, tt.peer, "GET", "http://calibre.test"+tt.target, hdr).Code == 404
			if got != tt.blocked {
				t.Fatalf("%s blocked = %v, want %v", tt.target, got, tt.blocked)
			}
		})
	}
}

// TestMaxBody: a request whose Content-Length is past MaxBody gets 413
// from the proxy, with calibre-server's own words, and reaches neither the
// app nor Start; one at MaxBody, and a chunked one of any size, go on.
func TestMaxBody(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	var started atomic.Int32
	const limit = 1000
	h := New(&Config{Target: b.target(), MaxBody: limit, Hooks: Hooks{
		Start: func(*http.Request) (func(int), *Refusal, error) { started.Add(1); return func(int) {}, nil, nil },
	}})
	send := func(size int64, chunked bool) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(context.Background(), "POST", "http://calibre.test/cdb/add-book/1/y/a.pdf/books", &zeros{n: size})
		r.RemoteAddr = untrustedPeer
		r.ContentLength = size
		if chunked {
			r.ContentLength = -1
			r.TransferEncoding = []string{"chunked"}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := send(limit+1, false)
	want := "The entity sent with the request exceeds the maximum allowed bytes (1000)."
	if w.Code != http.StatusRequestEntityTooLarge || w.Body.String() != want || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("past the limit: %d %v %q, want 413 and %q", w.Code, w.Header(), w.Body.String(), want)
	}
	if b.hits.Load() != 0 || started.Load() != 0 {
		t.Fatalf("a request past the limit reached the app (%d) or called Start (%d)", b.hits.Load(), started.Load())
	}
	if w := send(limit, false); w.Code != http.StatusOK || b.hits.Load() != 1 {
		t.Fatalf("at the limit: %d, %d requests reached the app, want 200 and 1", w.Code, b.hits.Load())
	}
	if w := send(limit+1, true); w.Code != http.StatusOK || b.hits.Load() != 2 {
		t.Fatalf("chunked, past the limit: %d, %d requests reached the app, want 200 and 2", w.Code, b.hits.Load())
	}
}
