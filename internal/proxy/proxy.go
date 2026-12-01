// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// loginRefusal is what an unlisted source reads while Calibre-Web's login
// header name is unknown.
const loginRefusal = "Calibre-Web's login settings could not be read; try again in 10 seconds."

// loginRetryAfter is how many seconds such a source is told to wait.
const loginRetryAfter = 10 * time.Second

// Hooks lets the caller take part in each request. Every hook gets the
// request with its path as the app will route it: when the request
// carries an X-Script-Name that the proxy keeps (it came from a listed
// source) and the path starts with it, the hooks see the path without that
// prefix. The request the app receives is not changed. The hooks must not
// rely on r.URL.RawPath.
type Hooks struct {
	// Hold, when set, runs before Start, and may keep the request
	// waiting: the request goes on, to Start, once Hold returns nil. When
	// it returns an error, which it does once the client has gone, the
	// request goes no further, and does not call Start.
	Hold func(*http.Request) error

	// Start runs before a request goes on, and may keep it waiting. When
	// it returns a Refusal, the client gets a 503 with a Retry-After of
	// its RetryAfter, in whole seconds, and its Reason as the one line of
	// text. When it returns an error, which it does once the client has
	// gone, the request goes no further. Otherwise the request goes on,
	// and the function Start returned, when it is not nil, is called
	// once, when the response has been fully copied to the client or the
	// request failed: with the status the app sent, or with NoAnswer when
	// the proxy has no whole answer from the app (see NoAnswer).
	Start func(*http.Request) (done func(status int), refused *Refusal, err error)

	// Observe, when it is set, runs when a request goes on, after Start.
	// When it returns a function, the proxy keeps a copy of the first
	// ObserveLimit bytes of the app's response body as they stream to the
	// client, and calls that function once, when the response is over: with
	// the status the app gave, or 502 when it gave none, the app's response
	// header, the copy, and whether the copy holds the whole body. The
	// client's copy is never held back for it.
	Observe func(*http.Request) (seen func(status int, header http.Header, body []byte, whole bool))

	// Failed runs once for a request the app did not answer, or whose
	// answer broke off, with the error. It does not run when the client
	// went away first.
	Failed func(*http.Request, error)
}

// Refusal is a 503 that the proxy sends in the app's place.
type Refusal struct {
	RetryAfter time.Duration // sent as Retry-After, in whole seconds, rounded up
	Reason     string        // the one line of text
}

// NoAnswer is the status Hooks.Start's function is given when the proxy
// has no whole answer from the app: it could not reach the app, the client
// left before the app answered, the app's answer broke off, or the app
// switched protocols, which the proxy does not see the status of. The 502
// that a client still there then gets is the proxy's own, not the app's,
// and the app may have done what it was asked all the same.
const NoAnswer = 0

// ObserveLimit is how much of a response body the proxy keeps for
// Hooks.Observe.
const ObserveLimit = 64 << 10

// Config says how one public port proxies to its app.
type Config struct {
	// Target is the app's address.
	Target *url.URL
	// Trusted lists the sources whose X-Forwarded-* headers and login
	// header are kept.
	Trusted []netip.Prefix
	// Login is the login header's name, for Calibre-Web. Nil when there is
	// no login header to manage.
	Login *LoginHeader
	// StripLoginAlways removes the login header from every source, listed
	// or not. It is for Calibre's Content Server, which has no use for it.
	StripLoginAlways bool
	// BlockReconnect answers 404 for /reconnect.
	BlockReconnect bool
	// MaxBody, when above 0, is the longest request body the app takes:
	// a request whose Content-Length is longer gets 413 from the proxy,
	// which sends none of it on. A chunked body, of no stated length, goes
	// on, for the app to count.
	MaxBody int64
	Hooks   Hooks
}

// TooLarge is what a request whose body is past Config.MaxBody reads: the
// words calibre-server answers it with itself.
func TooLarge(limit int64) string {
	return fmt.Sprintf("The entity sent with the request exceeds the maximum allowed bytes (%d).", limit)
}

type handler struct {
	c  Config
	rp *httputil.ReverseProxy
}

// New returns the handler of one public port, as c says.
func New(c *Config) http.Handler {
	h := &handler{c: *c}
	h.rp = &httputil.ReverseProxy{
		Rewrite:        h.rewrite,
		ModifyResponse: watchBody,
		FlushInterval:  -1, // bodies stream through, in both directions
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			exchangeOf(r).fail(err)
			w.WriteHeader(http.StatusBadGateway)
		},
		// Hooks.Failed reports the one error the proxy would log, a body
		// that broke off, with the request it belongs to
		ErrorLog: log.New(io.Discard, "", 0),
	}
	return h
}

// exchange is what the proxy learns of the app's answer to one request.
// Only the goroutine serving the request touches it.
type exchange struct {
	keep   bool        // keep a copy of the body, for Observe
	header http.Header // the app's response header
	body   []byte      // the copy
	over   bool        // the body was longer than the copy
	eof    bool        // the body was read to its end
	err    error       // why the app's answer failed
}

type exchangeKey struct{}

// exchangeOf returns the exchange of the request r is, or was cloned
// from, or nil.
func exchangeOf(r *http.Request) *exchange {
	x, _ := r.Context().Value(exchangeKey{}).(*exchange)
	return x
}

func (x *exchange) fail(err error) {
	if x != nil && x.err == nil {
		x.err = err
	}
}

// answer returns what Hooks.Start's function is given: status, the
// status the client was sent, when the exchange did not fail, and NoAnswer
// when it did, since a 502 the client then got is the proxy's own.
func (x *exchange) answer(status int) int {
	if x.err != nil {
		return NoAnswer
	}
	return status // 0, which is NoAnswer, when no status was written
}

// watchBody has the proxy read the app's response body through a
// bodyWatch, except for a protocol switch, whose body is the connection.
func watchBody(res *http.Response) error {
	x := exchangeOf(res.Request)
	if x == nil || res.StatusCode == http.StatusSwitchingProtocols {
		return nil
	}
	x.header = res.Header
	res.Body = &bodyWatch{ReadCloser: res.Body, x: x}
	return nil
}

// bodyWatch notes how reading a response body went, and keeps a copy of
// its start when asked to, after the proxy has read each part and before
// it writes it to the client.
type bodyWatch struct {
	io.ReadCloser
	x *exchange
}

func (b *bodyWatch) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if x := b.x; x.keep && n > 0 {
		room := ObserveLimit - len(x.body)
		x.body = append(x.body, p[:min(n, room)]...)
		x.over = x.over || n > room
	}
	switch {
	case errors.Is(err, io.EOF):
		b.x.eof = true
	case err != nil:
		b.x.fail(err)
	}
	return n, err
}

// managed reports whether this port waits for the login header's name: it
// has one, and keeps it from unlisted sources instead of from everyone.
func (h *handler) managed() bool {
	return h.c.Login != nil && !h.c.StripLoginAlways
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trusted := isTrusted(h.c.Trusted, r.RemoteAddr)
	routed := routedPath(r, trusted)
	seen := r // what the hooks see
	if routed != r.URL.Path {
		seen = r.Clone(r.Context())
		seen.URL.Path, seen.URL.RawPath = routed, ""
	}
	if h.c.BlockReconnect && routed == "/reconnect" {
		http.NotFound(w, r)
		return
	}
	if h.c.MaxBody > 0 && r.ContentLength > h.c.MaxBody {
		w.Header().Set("Content-Type", "text/plain; charset=UTF-8")
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(TooLarge(h.c.MaxBody)))
		return
	}
	if h.managed() && !trusted && !h.c.Login.admit(r.Context()) {
		refuse(w, loginRetryAfter, loginRefusal)
		return
	}
	if hold := h.c.Hooks.Hold; hold != nil {
		if err := hold(seen); err != nil {
			return
		}
	}
	var done func(status int)
	if start := h.c.Hooks.Start; start != nil {
		var refused *Refusal
		var err error
		if done, refused, err = start(seen); err != nil {
			return
		}
		if refused != nil {
			refuse(w, refused.RetryAfter, refused.Reason)
			return
		}
	}
	if h.managed() && changesSettings(r.Method, routed) {
		h.c.Login.begin()
		defer h.c.Login.end()
	}
	sw := &statusWriter{ResponseWriter: w}
	x := &exchange{}
	var observed func(int, http.Header, []byte, bool)
	if observe := h.c.Hooks.Observe; observe != nil {
		observed = observe(seen)
		x.keep = observed != nil
	}
	// Deferred, so it runs too when the proxy aborts a response that broke off
	defer func() {
		status := sw.status
		if status == 0 {
			status = http.StatusBadGateway
		}
		if observed != nil {
			observed(status, x.header, x.body, x.eof && !x.over && x.err == nil)
		}
		if done != nil {
			done(x.answer(sw.status))
		}
		if failed := h.c.Hooks.Failed; failed != nil && x.err != nil && r.Context().Err() == nil {
			failed(seen, x.err)
		}
	}()
	h.rp.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), exchangeKey{}, x)))
}

// routedPath returns the path Calibre-Web routes. It starts from the decoded
// path, removes the X-Script-Name prefix when the path starts with it, as
// Calibre-Web does, and then replaces any leading slashes by one, as the
// web framework does before it matches a route. A source that is not listed
// has X-Script-Name removed, so its path keeps its prefix.
func routedPath(r *http.Request, trusted bool) string {
	path := r.URL.Path
	if trusted {
		if script := strings.Join(r.Header.Values("X-Script-Name"), ", "); script != "" {
			path = strings.TrimPrefix(path, script)
		}
	}
	return "/" + strings.TrimLeft(path, "/")
}

// changesSettings reports whether a request can change Calibre-Web's
// settings: any method but GET and HEAD on a path under /admin/.
func changesSettings(method, routed string) bool {
	return method != http.MethodGet && method != http.MethodHead && strings.HasPrefix(routed, "/admin/")
}

// refuse answers 503 with the reason as one line of text.
func refuse(w http.ResponseWriter, retryAfter time.Duration, reason string) {
	secs := int(math.Ceil(retryAfter.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(strings.Join(strings.Fields(reason), " ") + "\n"))
}

// rewrite builds the request to the app. The proxy removes the forwarding
// headers from it before this runs, and rewrite puts them back, or not.
func (h *handler) rewrite(pr *httputil.ProxyRequest) {
	pr.SetURL(h.c.Target)
	pr.Out.Host = pr.In.Host // the app builds its links from the host the client used

	out := pr.Out.Header
	for k := range out {
		if isProxyHeader(k) {
			delete(out, k)
		}
	}
	peer := pr.In.RemoteAddr
	if ip, ok := peerIP(peer); ok {
		peer = ip.String()
	}
	trusted := isTrusted(h.c.Trusted, pr.In.RemoteAddr)
	if trusted {
		for k, v := range pr.In.Header {
			// An underscore spelling would reach the app as the same header
			if isProxyHeader(k) && !strings.Contains(k, "_") && !strings.EqualFold(k, "X-Forwarded-For") {
				out[k] = slices.Clone(v)
			}
		}
		out["X-Forwarded-For"] = []string{strings.Join(slices.Concat(pr.In.Header.Values("X-Forwarded-For"), []string{peer}), ", ")}
	} else {
		out["X-Forwarded-For"] = []string{peer}
	}

	if h.c.Login != nil && (h.c.StripLoginAlways || !trusted) {
		if name := h.c.Login.Name(); name != "" {
			for k := range out {
				if sameHeader(k, name) {
					delete(out, k)
				}
			}
		}
	}
}

// sameHeader reports whether two header names are the same to an app behind
// WSGI, which writes both the dash and the underscore as an underscore.
func sameHeader(a, b string) bool {
	return strings.EqualFold(strings.ReplaceAll(a, "-", "_"), strings.ReplaceAll(b, "-", "_"))
}

// isProxyHeader reports whether name is one of the headers that say how a
// request came through a proxy, in any spelling of the dashes: Forwarded,
// X-Forwarded-*, X-Scheme, X-Script-Name and X-Real-IP.
func isProxyHeader(name string) bool {
	n := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	return n == "FORWARDED" || strings.HasPrefix(n, "X_FORWARDED_") ||
		n == "X_SCHEME" || n == "X_SCRIPT_NAME" || n == "X_REAL_IP"
}

// statusWriter keeps the status the app gave.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 && (code >= 200 || code == http.StatusSwitchingProtocols) {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer to flush it.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
