// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package acceptance

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/divbast/ci/harness"
)

// socketsCode is Python that prints, as JSON, the kernel's four socket
// tables for the container's network, the socket inodes the container's
// processes hold, and the processes whose descriptors it could not read,
// each with its name, uid and error. It reads /proc, or the directory
// sys.argv[1] names.
//
// A process whose descriptors are refused (PermissionError) is read again
// every 10 ms, for up to 2 s; any other error is reported at once. Each exec into the container, Docker's own health check
// among them, starts a helper of the engine's (runc init, or crun) in the
// container's /proc. For a few milliseconds, until it starts the program
// asked for, it is root's or not dumpable, and the kernel refuses the
// image's user its descriptors. It then becomes that program, or is gone.
// A process of the image still refused after 2 s is reported.
const socketsCode = `import json, os, sys, time
root = sys.argv[1] if len(sys.argv) > 1 else "/proc"

def descriptors(d):
    """The targets of d's descriptors, None once d is gone."""
    deadline = time.monotonic() + 2
    while True:
        try:
            fds = os.listdir(f"{root}/{d}/fd")
            return [os.readlink(f"{root}/{d}/fd/{fd}") for fd in fds]
        except FileNotFoundError:
            return None
        except PermissionError:
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.01)

def who(d, err):
    """d's name and real uid, as /proc gives them, and err's type."""
    try:
        with open(f"{root}/{d}/comm") as f:
            name = f.read().strip()
        with open(f"{root}/{d}/status") as f:
            uid = next(line.split()[1] for line in f if line.startswith("Uid:"))
    except (OSError, StopIteration) as e:
        return f"{d} (unknown: {e}): {type(err).__name__}"
    return f"{d} ({name}, uid {uid}): {type(err).__name__}"

held, unreadable = set(), []
for d in os.listdir(root):
    if not d.isdigit():
        continue
    try:
        targets = descriptors(d)
    except OSError as e:
        unreadable.append(who(d, e))
        continue
    if targets is not None:
        held.update(t[8:-1] for t in targets if t.startswith("socket:["))
unreadable.sort()
tables = {n: open(f"{root}/net/{n}").read() for n in ("tcp", "tcp6", "udp", "udp6")}
print(json.dumps({"tables": tables, "held": sorted(held), "unreadable": unreadable}))
`

// socket is one line of a socket table: its two ends, its TCP state in
// hex, 0A for a listener, and its inode.
type socket struct {
	local, remote netip.AddrPort
	state, inode  string
}

// parseTable reads the sockets of one table of /proc/net.
func parseTable(table string) ([]socket, error) {
	var out []socket
	for i, line := range strings.Split(strings.TrimSpace(table), "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) == 0 {
			continue // the header
		}
		if len(f) < 10 {
			return nil, fmt.Errorf("a socket table's line %q has no inode", line)
		}
		local, err := parseEnd(f[1])
		if err != nil {
			return nil, err
		}
		remote, err := parseEnd(f[2])
		if err != nil {
			return nil, err
		}
		out = append(out, socket{local: local, remote: remote, state: f[3], inode: f[9]})
	}
	return out, nil
}

// parseEnd reads one end of a socket as the kernel writes it: the address
// in hex, each 32-bit word in the host's byte order (the little-endian of
// amd64 and arm64), then a colon and the port in hex.
func parseEnd(s string) (netip.AddrPort, error) {
	h, p, ok := strings.Cut(s, ":")
	if !ok {
		return netip.AddrPort{}, fmt.Errorf("%q is no socket address", s)
	}
	b, err := hex.DecodeString(h)
	if err != nil || len(b)%4 != 0 {
		return netip.AddrPort{}, fmt.Errorf("%q is no socket address", s)
	}
	for i := 0; i < len(b); i += 4 {
		slices.Reverse(b[i : i+4])
	}
	a, ok := netip.AddrFromSlice(b)
	port, err := strconv.ParseUint(p, 16, 16)
	if !ok || err != nil {
		return netip.AddrPort{}, fmt.Errorf("%q is no socket address", s)
	}
	return netip.AddrPortFrom(a.Unmap(), uint16(port)), nil
}

// where is a listener as a check shows it: *:<port> on every address.
func where(ap netip.AddrPort) string {
	if ap.Addr().IsUnspecified() {
		return "*:" + strconv.Itoa(int(ap.Port()))
	}
	return ap.String()
}

// TestNoOtherListeners reads the kernel's socket tables in a serving
// container, for the sockets its processes hold: TCP 8080 and 8083 are
// listened on on every address, 18080 and 18083 on 127.0.0.1 alone, and
// nothing else; every other TCP socket is a connection to or from one of
// those four ports; and no UDP socket is open, since Bonjour is off. A
// socket no process in the container holds is the engine's, such as
// Docker's resolver for a network's names, at 127.0.0.11.
func TestNoOtherListeners(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	tb := redacting(t)
	sec := newSecrets(tb)
	s := (&launch{env: sec.env(), mounts: append(newStore(tb, e).mounts(), sec.mount()), passwords: sec.all()}).serve(tb, e, image)
	out, err := inPython(tb.Context(), s.C, socketsCode)
	if err != nil {
		tb.Fatal(err)
	}
	var got struct {
		Tables     map[string]string `json:"tables"`
		Held       []string          `json:"held"`
		Unreadable []string          `json:"unreadable"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		tb.Fatalf("reading the socket tables: %v", err)
	}
	ours := []uint16{appPort, webPort, serverLoopback, webLoopback}
	var listening, strays, udp, engine []string
	for _, name := range []string{"tcp", "tcp6", "udp", "udp6"} {
		sockets, err := parseTable(got.Tables[name])
		if err != nil {
			tb.Fatal(err)
		}
		for _, so := range sockets {
			switch {
			case !slices.Contains(got.Held, so.inode):
				engine = append(engine, name+" "+so.local.String())
			case strings.HasPrefix(name, "udp"):
				udp = append(udp, name+" "+so.local.String())
			case so.state == "0A":
				listening = append(listening, where(so.local))
			case !slices.Contains(ours, so.local.Port()) && !slices.Contains(ours, so.remote.Port()):
				strays = append(strays, name+" "+so.local.String()+" to "+so.remote.String())
			}
		}
	}
	tb.Logf("sockets in the tables that no process in the container holds: %s", none(engine))
	slices.Sort(listening)
	checks := harness.NewChecks(tb)
	harness.Equal(checks, "processes whose descriptors cannot be read", "none", none(got.Unreadable))
	harness.Equal(checks, "the TCP listeners", "*:8080, *:8083, 127.0.0.1:18080, 127.0.0.1:18083", none(listening))
	harness.Equal(checks, "TCP sockets that are no connection to or from those four ports", "none", none(strays))
	harness.Equal(checks, "UDP sockets", "none", none(udp))
}

// fakeProcCode is Python that builds a /proc under /tmp/proc, runs
// sys.argv[1], the scan, on it, and prints, as JSON, what the scan
// printed and the seconds it took. Process 10's descriptors are readable
// and hold socket 42. sys.argv[2] picks the others. For "refused": 11's
// hold socket 43 and are refused until 100 ms on, as an engine's exec
// helper's are until it starts the program asked for; 12's, a uid 0
// process named helper, are refused for good. For "broken": 13's fd is a
// file, not a directory, which is no refusal.
const fakeProcCode = `import contextlib, io, json, os, sys, threading, time
root = "/tmp/proc"
os.makedirs(root + "/net")
for n in ("tcp", "tcp6", "udp", "udp6"):
    with open(f"{root}/net/{n}", "w") as f:
        f.write("  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n")
others = {"refused": (("11", "starting", 65532), ("12", "helper", 0)), "broken": (("13", "broken", 65532),)}
for pid, comm, uid in (("10", "app", 65532),) + others[sys.argv[2]]:
    os.makedirs(f"{root}/{pid}")
    with open(f"{root}/{pid}/comm", "w") as f:
        f.write(comm + "\n")
    with open(f"{root}/{pid}/status", "w") as f:
        f.write(f"Name:\t{comm}\nUid:\t{uid}\t{uid}\t{uid}\t{uid}\n")
    if pid == "13":
        open(f"{root}/{pid}/fd", "w").close()
    else:
        os.makedirs(f"{root}/{pid}/fd")
os.symlink("socket:[42]", f"{root}/10/fd/3")
if sys.argv[2] == "refused":
    os.symlink("socket:[43]", f"{root}/11/fd/3")
    os.chmod(f"{root}/11/fd", 0)
    os.chmod(f"{root}/12/fd", 0)
    threading.Timer(0.1, os.chmod, (f"{root}/11/fd", 0o755)).start()
scan = sys.argv[1]
sys.argv = ["scan", root]
out = io.StringIO()
start = time.monotonic()
with contextlib.redirect_stdout(out):
    exec(compile(scan, "scan", "exec"))
print(json.dumps({"scan": json.loads(out.getvalue()), "seconds": time.monotonic() - start}))
`

// TestListenerScanRetries runs the listener scan of TestNoOtherListeners
// on a made-up /proc, as the image's user. A process whose descriptors
// are refused for a moment, as an engine's exec helper's are while it
// starts, is read again, and its socket counted, once it can be; one
// refused for good is reported, with its name, uid and error. Any other
// error is reported at once, with no wait.
func TestListenerScanRetries(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	for _, tc := range []struct {
		name, held, unreadable string
		within                 float64 // the most seconds the scan may take
	}{
		{"refused", "42, 43", "12 (helper, uid 0): PermissionError", 5},
		{"broken", "42", "13 (broken, uid 65532): NotADirectoryError", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := e.Run(t.Context(), t, &harness.RunSpec{
				Image:      image,
				Network:    "none",
				Confine:    harness.Contract(tmpfsSize),
				Entrypoint: []string{python},
				Args:       []string{"-I", "-c", fakeProcCode, socketsCode, tc.name},
			})
			if err != nil || res.Code != 0 {
				t.Fatalf("running the scan on a made-up /proc: %v, exit status %d: %s", err, res.Code, harness.Clip(string(res.Stderr)))
			}
			var got struct {
				Scan struct {
					Held       []string `json:"held"`
					Unreadable []string `json:"unreadable"`
				} `json:"scan"`
				Seconds float64 `json:"seconds"`
			}
			if err := json.Unmarshal(res.Stdout, &got); err != nil {
				t.Fatalf("reading the scan's output: %v", err)
			}
			checks := harness.NewChecks(t)
			harness.Equal(checks, "the socket inodes held", tc.held, none(got.Scan.Held))
			harness.Equal(checks, "processes whose descriptors cannot be read", tc.unreadable, none(got.Scan.Unreadable))
			checks.True(fmt.Sprintf("the scan takes at most %v s", tc.within), got.Seconds <= tc.within, fmt.Sprintf("%.2f s", got.Seconds))
		})
	}
}

// reconnectCode is Python that asks Calibre-Web's own /reconnect on its
// loopback port, as PID 1 does after a library change, and prints the
// status.
const reconnectCode = `import urllib.request
print(urllib.request.urlopen("http://127.0.0.1:18083/reconnect", timeout=10).status)
`

// TestReconnectNotPublic asks for Calibre-Web's /reconnect on 8083, which
// reloads its library unasked and needs no login: it answers 404, however
// the path is spelt. Calibre-Web serves it on its loopback port, where
// PID 1 uses it.
func TestReconnectNotPublic(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	tb := redacting(t)
	sec := newSecrets(tb)
	s := (&launch{env: sec.env(), mounts: append(newStore(tb, e).mounts(), sec.mount()), passwords: sec.all()}).serve(tb, e, image)
	for _, path := range []string{"/reconnect", "//reconnect", "/reconnect?x=1", "/%72econnect"} {
		harness.StatusIs(tb, s.Health(), "8083: GET "+path+" answers 404", http.StatusNotFound, path)
	}
	out, err := inPython(tb.Context(), s.C, reconnectCode)
	if err != nil {
		tb.Fatalf("asking Calibre-Web's own /reconnect: %v", err)
	}
	harness.Equal(harness.NewChecks(tb), "inside, Calibre-Web's own /reconnect answers 200 on 127.0.0.1:18083", "200", strings.TrimSpace(out))
}

// TestOPDSAndKosync checks the feeds and the sync service that devices
// use, through PID 1: /opds on both ports, and KOReader's sync service,
// /kosync, on 8080, each refuses a request with no login and answers one
// with the admin's.
func TestOPDSAndKosync(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	tb := redacting(t)
	ctx := tb.Context()
	sec := newSecrets(tb)
	s := (&launch{env: sec.env(), mounts: append(newStore(tb, e).mounts(), sec.mount()), passwords: sec.all()}).serve(tb, e, image)
	checks := harness.NewChecks(tb)
	feed := func(what string, resp harness.Response, err error) {
		harness.Answers(tb, what, http.StatusOK, resp, err)
		if err == nil {
			checks.True(what+" with an Atom feed", bytes.Contains(resp.Body, []byte("<feed")), harness.Clip(string(resp.Body)))
		}
	}

	resp, err := s.Get(ctx, "/opds", nil)
	harness.Answers(tb, "8080: /opds with no login answers 401", http.StatusUnauthorized, resp, err)
	resp, err = serverAdmin(ctx, s, sec.admin, "/opds")
	feed("8080: /opds with admin's digest login answers 200", resp, err)

	web := s.Health()
	resp, err = web.Get(ctx, "/opds", nil)
	harness.Answers(tb, "8083: /opds with no login answers 401", http.StatusUnauthorized, resp, err)
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(admin+":"+sec.web))
	resp, err = web.Get(ctx, "/opds", http.Header{"Authorization": {basic}})
	feed("8083: /opds with admin's basic login answers 200", resp, err)

	resp, err = s.Get(ctx, "/kosync/users/auth", nil)
	harness.Answers(tb, "8080: /kosync/users/auth with no login answers 401", http.StatusUnauthorized, resp, err)
	resp, err = s.Get(ctx, "/kosync/users/auth", http.Header{"X-Auth-User": {admin}, "X-Auth-Key": {md5Hex(sec.admin)}})
	harness.Answers(tb, "8080: /kosync/users/auth with admin's KOReader login answers 200", http.StatusOK, resp, err)
	if err == nil {
		var got struct {
			Authorized string `json:"authorized"`
		}
		uerr := json.Unmarshal(resp.Body, &got)
		checks.True("8080: KOReader's login is authorized", uerr == nil && got.Authorized == "OK", harness.Clip(string(resp.Body)))
	}
}
