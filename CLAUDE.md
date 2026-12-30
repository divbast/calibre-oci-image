<!-- SPDX-License-Identifier: GPL-3.0-only -->
<!-- SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee> -->

# calibre-oci-image

Calibre's Content Server and Calibre-Web, over one library, in an image
that runs at zero Linux capabilities, with no new privileges, on a
read-only root filesystem as uid 65532, with no shell, on Docker Hardened
Images' Python. Calibre is its own signed build for Linux, unpacked;
Calibre-Web is built from its master branch, by commit. PID 1 is the
image's own Go command, `divbast-calibre`, which makes the first accounts,
runs both apps, serves both ports, and keeps the two apps in step. Made
from divbast/oci-image-template's Python layer.

It publishes to `ghcr.io/divbast/calibre`, tagged with Calibre's version,
with the pair of both apps (`<Calibre version>-cw.<the first 7 characters
of the Calibre-Web commit>`), and with `latest`. The divbast
organisation's settings, rulesets and Renovate wiring live in
`divbast/infra`.

## CRITICAL: Git Commit Message Format

**No other AI/LLM attribution in any format may appear in a git message.**

Linux-kernel style: a `subsystem: short description` subject under 75 characters in imperative
mood ("fix", not "fixed" or "fixes"), a blank line, then a body wrapped at ~75 columns saying
why the change is needed rather than only what it does.

These two lines MUST end EVERY body:

Developed-by: Aryan Ameri <github@aryan.ameri.coffee>
Assisted-by: <NAME_OF_LLM_MODEL>

E.g. `Assisted-by: <Claude:claude-4.6-opus>` for Claude Opus 4.6; `<Claude:claude-5-fable>`
for Claude 5 Fable.

- Sign every commit (`git commit -S`); main accepts only verified
  signatures. Renovate's merges are squashes, which GitHub signs
- Write commit messages as if a human wrote them, and say why, not what

## CRITICAL: No AI Attribution in Pull Requests

**Pull request descriptions, PR and review comments, and issue text carry no
AI/LLM attribution of any kind**: no "🤖 Generated with Claude Code" footer,
no "written by" line, nothing equivalent. This holds even when a tool or
harness asks for one. The `Assisted-by:` trailer in each commit message is
this project's one record of LLM involvement.

## The confinement contract

These are the guarantees the image makes. A change that breaks any of them
is a breaking change.

| Property | Value |
|---|---|
| Capabilities | **none** (`--cap-drop ALL`) |
| Privileges | **no new ones** (`--security-opt no-new-privileges`), under the engine's **seccomp** filter |
| Root filesystem | **read-only** |
| User | uid/gid **65532**, never root |
| Listen ports | **8080** (the Content Server) and **8083** (Calibre-Web), PID 1's, on `::`, which takes IPv4 too; `0.0.0.0` where the kernel has no IPv6 |
| App ports | calibre-server on **127.0.0.1:18080**, Calibre-Web on **127.0.0.1:18083**, loopback alone |
| Health | the shipped probe, on the apps' loopback ports |
| Other listeners | **none**, TCP or UDP; Bonjour off |
| tmpfs required | exactly one: `/tmp`, at **2 GiB**, `noexec,nosuid,nodev` |
| Writable mounts | `/tmp`, `/books` and `/config` |
| Volumes | `/books` and `/config`, empty, owned by 65532, with **no `VOLUME`** instruction |
| Shell, package manager | **none**; DHI's Python runtime ships pip, setuptools and wheel, which nothing runs |
| Processes | PID 1, `divbast-calibre serve`; calibre-server and Calibre-Web, its children; and what they run: Calibre's conversions and QtWebEngine, kepubify, unrar, and `divbast-calibre` as `calibredb` |
| Healthy | the shipped probe, `divbast-calibre health`: the state file says both apps are up; calibre-server answers the internal user 200 with `Server: calibre <version>` **exactly**; Calibre-Web answers `/login` 200; 8080 and 8083 are listened on, on **every address** |
| Engine healthcheck | Docker runs it automatically. **Podman does not**: pass `--health-cmd` yourself |

- **First start makes what is missing, once, and never writes it again.**
  `serve` reads `TRUSTED_PROXIES` first (a bad entry: one line, exit 1).
  It checks that `/config`, `/books` with its `metadata.db`, and each of
  `/config/calibre` and `/config/calibre-web` that is there, with the
  files the apps write in it, are writable. It reads and checks each admin
  password while its account is still to be made: a byte-order mark
  anywhere, or a carriage return left once one `\n` or `\r\n` is taken off
  a file's end, stops the start, before Calibre-Web's rules; nothing is
  taken off quietly. Only then does it make,
  in order: `/config/calibre` and `/config/calibre-web` (0700); an empty
  library, by `calibredb --with-library /books list`, when `/books` holds
  no `metadata.db`; `users.sqlite`, with `admin` and the read-only
  `calibre-web`, whose password, 43 random characters, is in
  `internal-password` (0600), by `calibre-debug -e calibre_users.py`; and
  `app.db`, with admin's password and seven settings, by
  `calibre_web_init.py init` in Calibre-Web's venv. Each helper writes to
  a new temporary path that `serve` renames into place, so a failure
  leaves nothing half-written, and the next start tries again. Never add
  a setting it writes at every start: each app's own pages own them
- **No password on a command line, in a log, or in a child's
  environment.** The helpers get the passwords on stdin. `serve` unsets
  `CALIBRE_ADMIN_PASSWORD`, `CALIBRE_WEB_ADMIN_PASSWORD` and their
  `_FILE`s before it starts any child, and every child's environment is
  built without them. Errors name the variable or the path, never the
  value. A test that checks an environment reports names, never values
- **The children's argv is the contract's**: `/opt/calibre/calibre-server
  --listen-on 127.0.0.1 --port 18080 --enable-auth --userdb
  /config/calibre/users.sqlite --disable-use-bonjour /books`, and
  `/app/venv/bin/python -OO /app/calibre-web/cps.py -p
  /config/calibre-web/app.db -g /config/calibre-web/gdrive.db -i 127.0.0.1
  -r -o /dev/stdout`. Never `--enable-local-write` or `--trusted-ips`: the
  Content Server sees every request come from 127.0.0.1. `-r` turns on
  Calibre-Web's `/reconnect`, which PID 1 alone calls, and to which 8083
  answers 404. calibre-server alone gets `CALIBRE_TEMP_DIR=
  /config/calibre/tmp`, in place of the image's `/tmp`: an add through
  8080 leaves two or three copies there, and one more for a few seconds
  (a 300 MiB book: 1.2 GiB, then 900 MiB), and they add up, add after
  add, until calibre-server ends. The README says so, and points a large
  import to Calibre-Web, or to a container restart after it. The
  supervisor's `Before` empties that folder in place before each
  calibre-server start, first, crash and planned alike, and never while it
  runs, then sets it 0700. It never removes or replaces the folder, which
  may be a volume. An entry it cannot remove stays, with one log line that
  names it and gives `Writable`'s chown hint, and calibre-server starts.
  It refuses a symbolic link there, unfollowed, and a file, with one line
  each try: emptying where a link points could empty more than temporary
  files. Everything else keeps `/tmp`
- **The supervisor's times are part of the contract**: a child that ends
  on its own starts again after 1 s, doubling to 60 s, back to 1 s after
  10 minutes up. A stop gives each child 8 s after SIGTERM, then SIGKILL
  to its process group, and exit 1. PID 1 also reaps every orphan
- **The two apps stay in step through PID 1.** It polls `metadata.db`, its
  `-journal` and its `-wal` every 1 s, and puts each change down to the app
  with a request that can change the library open, or ended at most 10 s
  before, unless the app itself answered it 400 or more:
  `internal/reload/routes.go` lists those routes for each app, and a route
  it does not know counts as one. A request the app refused or failed
  changed nothing, so a POST with no login to a page Calibre-Web does not
  have, answered 404, never restarts calibre-server for an 8080 edit that
  follows. One the app sent no answer to, as when its client left first,
  still counts: the proxy gives `done` `proxy.NoAnswer`, not its own 502,
  which is not the app's answer. A change Calibre-Web made restarts
  calibre-server; one calibre-server made reconnects Calibre-Web; the
  writer is never reloaded. A change during an app's own start or
  reload is that app's own; one nothing explains reloads both. A reload
  waits for 5 s of quiet; a restart also waits until no 8080 request is
  open and no tracked conversion runs; neither waits more than 10 minutes.
  While a restart waits, 8080 refuses the requests that can change the
  library, but `POST /conversion/status/<id>`, with 503, `Retry-After: 10`
  and one line; while it runs, 8080 refuses every request. A planned
  restart counts as healthy for under 2 minutes of downtime. Every number
  here is part of the contract: a new one goes to the user first. **A
  request to one app that can change the library never runs beside one
  to the other.** Each app renames a book's folder from where it last
  read it to be, and calibre-server reads that once, when it opens the
  library: an 8080 title edit that ran beside, or in the second after, a
  Calibre-Web one left the book on an empty folder and its file in one
  the library does not name (40 of 40 runs, with calibre-server's library
  open). So `Coordinator.Start` gates, counts and holds each request in
  one step, under one lock: a write to one app waits while the other app
  has one open, and the gate is asked before the first wait and once the
  wait is over, so an 8080 write that waited for a Calibre-Web change is
  refused as pending. A write that ended `NoAnswer` still counts as open
  until a change is seen after it ended, or `Window` (10 s) after it; one
  to Calibre-Web also calls for calibre-server's restart at once, so 8080
  refuses writes from then. After `HoldWrites`, **30 s**
  (`holdWritesFor`), a waiting write is refused instead: 503,
  `Retry-After: 10`, and `busyReasons`' line; zero `HoldWrites` refuses
  at once. Waiters are not served in order; each waits 30 s at most.
  Reads never wait, nor do 8080's conversion status polls, nor
  Calibre-Web's own calibredb, which only reads, so a write never waits
  for one that waits for it. Once a Calibre-Web write ends, but for an
  answer of 400 or more, its hooks look at metadata.db before the write
  stops counting, so the 8080 gate is up before a held 8080 write is let
  go, not at the next 1 s look. This covers requests alone: Calibre-Web's
  background writes, with no request open (its conversions, a Kobo's
  KEPUBs), are seen at the next 1 s look, and an 8080 write in that
  second still goes through. A conversion writes into the folder the book
  had when it was asked for (`cps/tasks/convert.py`): an 8080 rename
  while it runs fails it, as a failed task, and one between its file
  being written and Calibre-Web recording it leaves that format named
  for a file the folder does not hold. The probe
  can pass up to a second before 8080's gate opens after a restart: PID 1
  opens it at its next 1 s look at calibre-server's port, and the probe
  asks that port directly. That gap lasts no more than that second
- **Calibre-Web's own calibredb exports are held, not refused.** On
  8080, a request from a loopback peer, logged in by Digest as
  `calibre-web` (both signs, never one), is the wrapper's. When it is an
  export, `/cdb/cmd/export/{version}` by calibre's own parts (downloads
  and sends, and a KEPUB conversion's read, which PID 1 cannot tell from
  a download's), PID 1 looks at `metadata.db` at once, then holds it
  while a restart is to come or runs, and passes it on once the new
  calibre-server takes connections. A restart to come then skips its 5 s
  of quiet, but no sooner than `Options.Quiet` (5 s) after
  calibre-server's latest start, so bulk exports restart it at most once
  each 5 s; and it still waits until no other 8080 request is open.
  While a tracked conversion runs, the export is not held, and one held
  is let go when a conversion starts, so a held export never waits for a
  conversion. Without this a download right after a Calibre-Web edit
  answered 404 for 5.5 s, then came without its metadata, and a KEPUB
  conversion failed. In return for the wait, every download, send and
  KEPUB carries the book's current metadata. `show_metadata`, which
  Calibre's own conversions (not kepubify) read first, is not held while
  a restart is only to come, so such a conversion within about 5 s of an
  edit may use the old metadata
- **A wrapper request only breaks a tie with calibre-server's own
  start.** A change seen while one is open, or within 10 s after it,
  that no request of either app and no conversion can be the cause of,
  and that falls in calibre-server's own start, is Calibre-Web's, not
  the start's: Calibre-Web converts in the background, with no request
  of its own open, reading the book through `calibredb` first, and its
  write would otherwise fall in calibre-server's own start after the
  restart the read brought on, and be lost (a Kobo's first sync of 20
  EPUBs left the Content Server without the last KEPUBs). It counts for
  nothing else: a change during a mutating 8080 request, or within 10 s
  after one, is never Calibre-Web's for a wrapper request alone, so an
  8080 edit after a Calibre-Web download never restarts calibre-server.
  A first sync of 20 EPUBs takes 20 restarts, one each 5.1 s, 99 s in
  all, 0.21-0.31 s down each, and 86 of 471 reads through 8080 answered
  503 meanwhile
- **During a restart, any 8080 request from a loopback peer waits** for
  the new calibre-server, bounded by its own context, rather than getting
  503; `show_metadata` among them. `calibredb`'s first request of each
  call carries no login yet. A loopback peer is not only the image's own
  tools: in a Kubernetes pod, the pod's other containers and `kubectl
  port-forward` reach 127.0.0.1, and with host networking the host's
  programs do. Such a client waits out restarts too, and, sending Digest
  as `calibre-web` on an export, can bring forward a restart that is
  already due; it cannot call for one
- **8080 answers a body past calibre-server's own limit itself**: a
  `Content-Length` over 524,288,000 bytes, calibre-server's 500 MB
  default `--max-request-body-size`, which the image keeps, gets 413 with
  calibre-server's own words. calibre-server answers before it reads the
  body and closes, so through the proxy the client saw an empty 502 about
  one time in four. A chunked body goes on, for calibre-server to count
- **Forwarded headers come only from `TRUSTED_PROXIES`.** From a listed
  source PID 1 keeps `Forwarded`, `X-Forwarded-*`, `X-Real-IP`,
  `X-Scheme`, `X-Script-Name` and Calibre-Web's login header, in any
  spelling of the dashes, and appends the peer to `X-Forwarded-For`; from
  any other source it removes them and sets `X-Forwarded-For` to the peer.
  8080 removes the login header from everyone. Calibre-Web trusts
  127.0.0.1 for its header login by default, so the header's name is read
  again, by `calibre_web_init.py get-login-header`, after every request
  but GET and HEAD under `/admin/` on 8083, which is how Calibre-Web saves
  its settings (`POST /admin/ajaxconfig`). Unlisted sources wait
  meanwhile; a failed read gives them 503 until a read works, with at most
  one read a second, each capped at 10 s
- **The `calibredb` Calibre-Web runs is `divbast-calibre`**, through the
  `/opt/calibre-bin/calibredb` link. It takes Calibre-Web's three calls
  alone, in the exact form its code writes them (`--version`; `export …
  --with-library /books …`; `show_metadata --as-opf <id> --with-library
  /books`). It replaces the library with `http://127.0.0.1:8080/#books`,
  as user `calibre-web` with
  `--password '<f:/config/calibre/internal-password>'`, and execs
  Calibre's own `calibredb`. Any other call is refused, exit 2, in one
  line. Calibre lets one program open a library at a time, and
  calibre-server holds it
- **Health is each app's own answer, and where PID 1 listens.**
  calibre-server's login is Digest alone, and its version is in the
  `Server` header of an answer to a logged-in user, compared exactly with
  the three-part `CALIBRE_VERSION`. Calibre-Web names its version only
  behind a login, so only its status is read: the root is read-only, so
  the Calibre-Web that answers is the image's. Each app's check has 4 s,
  one after the other, inside the `HEALTHCHECK`'s 10 s timeout. Then 8080
  and 8083 must be in `/proc/net/tcp6` or `tcp` on every address. Each
  failure is one `state:`, `calibre-server:`, `calibre-web:` or `listen:`
  line: with no shell, the engine's health log is the only record of why
- **Podman never sees this image's `HEALTHCHECK`**, as for every divbast
  image published as an OCI index: users pass
  `--health-cmd '["/usr/local/bin/divbast-calibre","health"]'`, and the
  suite does the same under Podman
- **Nothing may add a shell or a package manager to the final image.**
  libc-bin, which ships `C.utf8`, adds `getconf`, `getent`, `iconv`,
  `ldd`, `locale`, `localedef`, `pldd`, `tzselect`, `zdump`, `iconvconfig`,
  `ldconfig` and `zic`: none is a shell, and `ldd` and `tzselect` are
  shell scripts that nothing can run
- **Zero egress the image adds.** Calibre-Web's updater is off at build,
  the Content Server's Bonjour is off, and Google Drive is not installed.
  What the apps reach beyond that is what a user sets up in them

### Measured facts

Each was measured on the built image, under the contract's confinement,
or read in upstream's source where the line says so:

- First start on empty volumes to healthy: 2.4 to 2.8 s on arm64, about
  5 s on amd64 under emulation; a later start 1.3 s on arm64. The
  `HEALTHCHECK`'s start period is 60 s. `docker stop` of an idle
  container: 0.4 to 1.4 s, exit 0. `divbast-calibre health` takes about
  8 ms
- calibre-server 9.19.0 loses a SIGTERM that comes while it starts,
  before its serving loop runs, and goes on running: 4 of 5 sent at its
  Fontconfig lines were lost. Its port takes connections before that loop
  runs (17 of 20 sent at the first connection were lost; 0 of 40 sent at
  the first answer), so a second after each SIGTERM to calibre-server,
  and then once a second, PID 1 asks its loopback port for any answer,
  and if one comes, sends one more SIGTERM. A calibre-server that acted on
  the first gets none: a second SIGTERM then can end it by the signal or
  print a traceback. It answered no request sent after a SIGTERM it acted
  on (50 of 50, idle and with the CPUs busy); the first look still waits
  that second, so that a SIGTERM that is slow to act is never taken for a
  lost one
- The image: 2.55 GB on disk on arm64, about 200 MB of it Mesa, LLVM and
  z3. Calibre's bundle is about 870 MiB of it
- `/tmp`, at 2 GiB: a 300 MiB add through 8080 grows
  it by under 16 MiB, its copies going to `/config/calibre/tmp`; a 300 MiB
  upload through 8083 holds 600 MiB of it, two copies, while Calibre-Web
  takes it, so 8083 takes about 1 GiB (1,100 MiB failed: "could not saved
  to temp dir"), and 8080 its own 500 MiB. A PDF cover takes about 25
  bytes of it a pixel, at 150 dpi: 1.2 GiB for a 3,500-point page; a
  3,900-point one fails to the generic cover. ImageMagick's own disk
  limit, from upstream's secure policy, is 2 GiB, as large as `/tmp`
- No `/config` mount: exit 1 at once, `Calibre and Calibre-Web cannot
  write /config: it is on a read-only file system: mount a writable volume
  or folder there, not a read-only one: open /config/.writable.…:
  read-only file system`; the same for `/books`, and for a `/books`
  mounted `:ro`. A `/books/metadata.db` owned by uid 1000: `… cannot write
  /books/metadata.db: give /books, and everything in it, to uid 65532 …`
- Calibre makes `CALIBRE_CONFIG_DIRECTORY` with mode 0755 when it is
  missing, so first start makes the two 0700 folders before any helper
  runs. `calibre-debug` writes `global.py.json` and `caches/` there; after
  a run it also holds `gui.json` and `plugins/`
- calibre-server stores its users' passwords in plain text, for Digest
  auth: `users.sqlite` and `internal-password` are 0600. `admin` may
  change its own password over HTTP; `calibre-web` may not (`403 The user
  calibre-web is not allowed to change passwords`), and a write as it
  gets `403 … does not have permission to make changes`
- `calibre-server --manage-users` without `--userdb` makes and changes
  `/config/calibre/server-users.sqlite`, which the server never reads. A
  user added with `--userdb /config/calibre/users.sqlite` logs in at once,
  with no restart. `add` reads the whole of stdin as the password, and
  Calibre refuses one that ends in a newline
- calibre-server's login is Digest only: Basic gets 400, and an anonymous
  request 401 with no `Server` header. The logged-in 200 says
  `Server: calibre 9.19.0`, while `calibredb --version` says `9.19`.
  Calibre-Web: `/login` 200, `/` 302, `/opds` 401, and no page without a
  login names a version
- Calibre-Web runs `calibredb` for three things alone: `export` (12
  arguments, for a download with metadata written in), `show_metadata`
  (5, before a conversion) and `--version`. It fails the export if
  `calibredb` writes anything to stderr; through the wrapper it writes
  nothing
- From upstream's source: calibre-server's routes that write the library
  are the 20 that Calibre flags `needs_db_write`.
  `/conversion/status/<id>` writes: the poll that first answers
  `running: false` adds the format. `/metadata-download/status` writes
  nothing. Calibre's page treats any status poll but a 200 as a failed
  conversion and stops polling, which is why the gate lets those polls
  through. calibre-server forgets a job 360 s after its last poll, opens
  the library at its first request, and has no background writer
- From upstream's source: on 8083, three GET routes write the library:
  Kobo sync and `/kobo_auth/generate_auth_token/<id>`, which convert
  EPUBs to KEPUB, and `/gdrive/watch/callback`. Calibre-Web's own Restart
  keeps its PID (`os.execv`); its Shutdown ends it, and the supervisor
  starts it again
- EPUB to PDF in the Content Server: 2.1 s on arm64 and 3.1 s on amd64
- Chromium needs the image's `QTWEBENGINE_CHROMIUM_FLAGS="--disable-gpu
  --disable-namespace-sandbox --disable-dev-shm-usage"`. Under rootless
  Podman, without the second, its namespace sandbox starts and then
  aborts on `sys_chroot("/proc/self/fdinfo/")`; without the third, it
  aborts on the read-only `/dev/shm` that `--read-only-tmpfs=false`
  leaves. Any value without the first aborts PDF output everywhere
  ("GLOzone not found for unknown"): Qt turns the GPU off itself only
  while the variable is unset. With all three, each page-drawing process
  logs "Activated seccomp-bpf sandbox for process type: renderer" on
  both engines. Never `QTWEBENGINE_DISABLE_SANDBOX`: it turns Chromium's
  whole sandbox off, the seccomp-bpf filter with it
- Without libc-bin's `C.utf8`, Qt warned of a `C` locale at every
  calibre-server start; with it, never. Calibre names its folders and
  files in ASCII, and Calibre-Web in Unicode, whatever the locale; each
  app reads the other's
- Wand needs `MAGICK_HOME`; no library path is needed. An ImageMagick
  built to run `gs` as a program runs it through `popen`, that is
  `/bin/sh`, which the image does not have: hence Ghostscript linked in,
  `--with-gslib`. The policy matches a format's name, not its coder: a
  thumbnail written as `cover.jpg` needs `JPG` beside `JPEG`, and covers
  need `BMP`; PNM, TIF, XC, MIFF and INFO are not needed
- Calibre-Web without PyDrive2 starts and serves; its database settings
  page shows no Google Drive part, and nothing logs an error. Gmail's
  library still imports: googleapiclient copes with oauth2client being
  absent
- fontconfig logs `No writable cache directories` three times at each
  start. Calibre-Web warns that it finds no time zone, and uses UTC (the
  image has the zone data, and `TZ` works), and that flask-limiter keeps
  its counts in memory
- 497 ELF files on arm64 find every library they need; the 17 named in
  `libcheck` are left out. 103 DHI packages are added on arm64, and 105
  on amd64, where Mesa also brings libdrm-intel1 and libpciaccess0;
  `status.d` holds 144 entries on arm64, 41 of them the base's, plus a
  `.md5sums` beside each of the 103 unpacked debs, and grype lists the
  entries as `pkg:deb` components. libXtst brings x11-common, and with
  it lsb-base and sysvinit-utils, whose `pidof`, `killall5` and
  `fstab-decode` are no shell

### The rules the build keeps

- **Every stage is a Docker Hardened Image, by digest**, verified by
  `divbast-verify-images` before anything builds, and every apt package a
  stage installs is DHI's: the toolchain stage deletes Debian's sources
  first, so apt fails on anything DHI does not build. The packages are
  `apt.toml`'s roots, `name=version`, per stage; divbast/ci's
  `divbast-apt-lock` resolves them for amd64 and arm64 into
  `apt.lock.json`, every dependency at its exact build and with its
  `.deb`'s sha256, and each stage installs or downloads exactly that list
  with ci's `apt-locked`, from the build context `divbast-ci`. A package
  a root needs at its exact build is a root beside it (libssl3t64 with
  libssl-dev, whose older build the `-dev` image has; libcurl4t64 with
  curl): apt keeps an installed build, and never goes back to an older
  one, to meet an exact dependency, and refuses the root instead. The
  runtimelibs stage is resolved against the runtime's packages, and the
  stage's own `apt-get check` allows no dependency unmet. Qt WebEngine
  links Mesa's libgbm, and libgbm, libEGL and libGLX depend on Mesa's
  drivers, so Mesa, LLVM and z3 ship, though Chromium draws with no GPU.
  `just lint` runs `divbast-apt-lock -check`
- **Calibre's bundle must be signed by `keys/calibre-release.asc`**, the
  release key, fingerprint `3CE1780F78DD88DF45194FD706BC317B515ACE7C`,
  which must be the one primary key in the file. The bundle is held to
  `CALIBRE_SHA512_X86_64` or `CALIBRE_SHA512_ARM64`, the sha512s
  Calibre publishes beside each bundle's signature, by curl and
  `sha512sum`: an `ADD` cannot choose its checksum by `TARGETARCH`, and
  `divbast-verify-images` refuses `FROM calibre-${TARGETARCH}`. Then
  `gpgv` must report `VALIDSIG` for that fingerprint. The tag
  `v<version>` must be signed by the same key (`git verify-tag`), and
  `bypy/sources.json` and `pyproject.toml` come from it, for the SBOM.
  **When Calibre changes its release key**, the build fails, naming it:
  check the new key from more than one source
  (`https://github.com/kovidgoyal.gpg`, calibre-ebook.com's signatures),
  export it into `keys/calibre-release.asc`, and change the fingerprint in
  the Containerfile, in one commit a person makes and signs
- **Calibre-Web is changed in two lines.** The `sed` of
  `UPDATER_AVAILABLE = True` must change exactly one line of
  `cps/constants.py`, and `NIGHTLY_VERSION[0]` must name
  `CALIBRE_WEB_COMMIT`. The `sed` of `cps/file_helper.py`'s
  `allowed_mimetypes.append(…)` must change exactly one line, so that a
  `.cbr` may also be `application/vnd.rar`: the type the image's libmagic
  gives a RAR archive, where Calibre-Web asks for `application/x-rar`
  alone and refused every genuine CBR. Its `test/` and `.github/` do not
  ship
- **The Python packages come from `uv.lock` alone**, as the template's
  Python layer's: uv, `COPY --from` its image by digest, exports the app's
  set and the build group with every sha256, offline, and pip fetches
  each file against them. The build group comes as wheels alone, into a
  build venv that never ships; the app's packages as pure wheels or
  source releases, never a binary wheel (`--platform any --implementation
  py --abi none`). pip reads a source release's metadata as it fetches it,
  running its build backend from the build venv, with the network on;
  `--no-build-isolation` keeps it from fetching any other. Then
  `--network=none`: cffi and greenlet are built first, from their source
  releases, into the build venv, since cryptography's and gevent's builds
  need them; then every source release builds with
  `--no-build-isolation --check-build-dependencies`; cryptography builds
  against DHI's OpenSSL (`OPENSSL_NO_VENDOR=1`). `pip check` must pass,
  but for a missing package `pyproject.toml` overrides (`drop`), the
  venv holds neither pip nor wheel, and `compileall` writes `-OO`
  bytecode with unchecked hashes
- **Every module the venv installs imports, in the image**:
  `test/acceptance/imports` reads each distribution's `RECORD` in
  `/app/venv`, imports every top-level module under `-I -OO`, as the app
  runs, with no network and the contract's confinement, and fails naming
  each module that does not, with its distribution. There is no exclusion
  list: a module that cannot import is the user's call. The user's one
  exception is `_yaml`, PyYAML's C-extension shim: PyYAML builds without
  libyaml, since DHI's libyaml 0.2.5-2+dhi3 declares
  `yaml_set_max_nest_level`, which PyYAML 6.0.4's C source also defines.
  The test requires `_yaml` to fail, so once it imports, the test fails
  until the exception is taken out
- **The runtime packages are unpacked, not installed.** Each `.deb` is
  `dpkg-deb -x`'d into the image, with its control file, from
  `dpkg-deb -f`, as `/var/lib/dpkg/status.d/<name>`, byte for byte DHI's
  own format, and its `md5sums`, from `dpkg-deb -e`, byte for byte beside
  it as `status.d/<name>.md5sums`; the build fails unless every package
  that has one ships it. syft reads which package owns a file from there
  alone: without it, a library whose ELF note names its source package
  (libsystemd0's and libudev1's name `systemd`) reads as a second package,
  `pkg:deb/Debian/systemd`, that grype does not drop. Whatever counts or
  reads the entries skips `*.md5sums`. A package the runtime already
  ships fails the build, and so does any unmet dependency that
  `apt-get check` finds. No maintainer script runs
- **`libcheck` proves the tree before it ships.** In a chroot of the
  final tree, the runtime's loader lists each ELF file's libraries, with
  `LD_TRACE_LOADED_OBJECTS` (and `LD_LIBRARY_PATH=/opt/calibre/lib` for
  the bundle's, as Calibre's launchers set), and any `not found` fails,
  but for the 17 named. Each of the 17 must be in the bundle, so a stale
  name fails too. No package file may replace a runtime file. Ghostscript
  must run, `magic` and `wand` must load, and `check_policy.py` proves the
  ImageMagick policy: a PDF's first page reads to a JPEG, and SVG, MSL,
  PS, EPS and writing a PDF raise `PolicyError`. Calibre itself cannot run
  there, since its launchers need `/proc`: the acceptance suite runs it
  first. The final stage takes the packages from this stage
- **Ghostscript and ImageMagick link to DHI's libraries**, and
  each must pass `check-elf`: PIE, `BIND_NOW`, `GNU_RELRO`, and no library
  that the runtime and the added packages do not ship. Ghostscript is
  built as a library (`make so`), with its own copies of DHI's libraries
  deleted, keeping its jbig2dec. ImageMagick has no modules, no programs
  and no OpenMP, and the build asserts `MAGICKCORE_GS_DELEGATE` and
  `MAGICKCORE_XML_DELEGATE`. kepubify is static Go, built offline, and
  must print its version
- **Each tool's source is checked**: ImageMagick and kepubify by commit,
  after which the tag must still name it; Ghostscript by the sha256 that
  its `ADD` holds. unrar is not built here: it is `COPY --from` the
  `ghcr.io/divbast/unrar` carrier of divbast/native-tools, by digest,
  which ci's `divbast-verify-images` checks and Renovate moves. Its
  binary stays at `/usr/local/bin/unrar` and its licence at
  `/usr/local/share/doc/unrar/license.txt`
- **The SBOMs are written from the same ARGs and the signed tag's
  lists**, by `sbom/sboms.py`, except unrar's component, which is the
  carrier's own, kept as it wrote it with only a `path` property added;
  the build fails unless the carrier's SBOM holds exactly one unrar
  component carrying a cpe or a purl. A library or Python package its tables do
  not name fails the build, saying what to add. Both SBOMs are in
  `io.github.divbast.scan.sboms`; the bundle's alone is in
  `io.github.divbast.scan.sboms.advisory`. grype matches a Go component
  only when it is named by its module path, so kepubify's is
- **Every ARG group stays adjacent and in order**: `CALIBRE_VERSION`,
  `CALIBRE_SHA512_X86_64`, `CALIBRE_SHA512_ARM64`; `CALIBRE_WEB_COMMIT`,
  `CALIBRE_WEB_SHA256`; `IMAGEMAGICK_VERSION`, `IMAGEMAGICK_COMMIT`;
  `GHOSTSCRIPT_VERSION`, `GHOSTSCRIPT_TAG`, `GHOSTSCRIPT_SHA256`;
  `KEPUBIFY_VERSION`, `KEPUBIFY_COMMIT`.
  Renovate's managers read them that way. `IMAGE_PAIR` is
  `divbast-pins`'s to write, and `-check` holds it to the two apps'
  versions
- **hadolint forgets a stage's `SHELL` when an `ARG` or `COPY` comes
  between it and the `RUN`**: each stage puts `SHELL` right before its
  first `RUN`
- **The licences label names everything the image ships beyond the
  base**: this repository's, Calibre's and its bundle's, Calibre-Web's and
  each Python package's, the four tools', and every licence in the
  copyright file of each DHI package added. It is `LICENSES`, which
  `divbast-pins` writes, and `libcheck`'s run of divbast/ci's
  `check-licences.py`, with `build/licences_local.py` beside it, which
  reads the two SBOMs, fails the build unless the tree and the two SBOMs
  declare exactly its terms. In those SBOMs, a component with a PyPI purl
  is a frozen Python package, whose licence the tool reads; every other
  one's goes to `other`. Each Python package's, the venv's and the frozen ones', is its
  `License-Expression`; `build/licences.json` reads only those that
  declare none, each held to the metadata it was read from, so new
  metadata fails until a person reads it again, and an entry the package
  no longer needs is taken out by the tool. The table also holds the
  repository's own terms, the Debian licence names as SPDX writes them,
  each copyright file that is not machine-readable by its sha256 (with
  `arch` for a package one architecture alone adds: libdrm-intel1 and
  libpciaccess0 on amd64, which libcheck passes the checker as `--arch`),
  and
  `other`, the terms of what the tool cannot read before the build: the
  DHI packages, the bundle's libraries and the tools; the build prints
  the list to set when it is not exactly those. The bundle's libraries'
  licences are a table in `sbom/sboms.py`, since `sources.json` carries
  none; the frozen packages' are `sbom/frozen.json`, which `divbast-pins`
  writes

## Python dependencies

- **The image's Python set is a uv project**: `pyproject.toml` and
  `uv.lock` at the root. **divbast/ci's `divbast-pins`**, run with
  `go run ./cmd/divbast-ci-checkout` and then
  `go -C .ci run ./cmd/divbast-pins -C ..`, writes `pyproject.toml` from
  `python/sources.toml` and the Containerfile's DHI Python, and has uv
  lock it, keeping each locked version that still fits: Calibre-Web's
  `requirements.txt` and `optional-requirements.txt` at
  `CALIBRE_WEB_COMMIT`, normalised, less `leave_out`'s packages, then
  `extra`'s, as the dependencies; the dependency group build, below;
  `requires-python` the DHI Python's minor; `[tool.uv]` with no `exclude-newer`,
  so uv takes the newest release; `environments` CPython on Linux alone; and
  `override-dependencies`, each of `drop`'s packages under the marker
  `sys_platform == 'never'`, so uv never resolves it. It fills in each
  checksum ARG that is empty (Calibre's two, from the sha512 files
  Calibre publishes, without downloading the bundles; Calibre-Web's and
  Ghostscript's, from the files themselves; `python/sources.toml`'s
  `[[checksum]]`), writes
  `IMAGE_PAIR` (its `[image_pair]`), and sets `ty.toml`'s
  `python-version`. With the venv's packages and those Calibre freezes,
  from the `pyproject.toml` at its tag, it reads each one's core metadata
  (a source release's `PKG-INFO` where the image builds it, else the
  wheel's, which PyPI serves beside it; the frozen ones from its
  `[licences] frozen`) and writes `LICENSES`,
  `build/licences.json` and `sbom/frozen.json`, as the build's rules
  above say. From the same metadata's Requires-Dist it writes
  `python/renovate-bounds.json`, which `renovate.json` extends: for each
  of `pyproject.toml`'s packages a locked package caps (`<`, `<=`, `!=`,
  `==` or `~=`, whose marker the image's Linux CPython meets), an
  `allowedVersions` rule, so Renovate's pep621 manager, which reads only
  `pyproject.toml`'s ranges, proposes no release uv cannot lock, as
  pycountry 26 beside comicapi's `<23.0.0`. Each run that moves the lock
  writes it again, so a cap lifts in the pull request that moves the
  package asking for it. A build backend's cap is not read. It writes every file or none: a download, a fetch or
  uv that fails leaves each as it was. `just lint` runs it with `-check`,
  which prints a diff of each stale file, and runs `uv lock --check
  --offline`. It needs the network, and uv and Python from `mise.toml`,
  whose `core:python` is the DHI Python's release
- **A set checksum is never rewritten.** Renovate's update empties it,
  and the tool fills it from what the source serves then; a set one that
  the source no longer matches fails every run, naming both checksums
- **`python/sources.toml`** is read strictly by divbast/ci's
  `divbast-pins`: an unknown key, a missing list, or an `extra`,
  `leave_out` or `drop` with no reason fails. `leave_out` names PyDrive2 and oauth2client, Google
  Drive's; one upstream's lists no longer name fails, so a stale one is
  caught. `drop` names a package another requires that nothing imports:
  nose, which goodreads lists and which cannot import since Python 3.12
  removed `imp`; neither goodreads nor Calibre-Web imports it. A drop
  the project's own dependencies name fails, and so does one no package
  requires any more: after locking, the tool has uv resolve the set
  without the overrides, and each drop must be in that resolve
- **The build group follows the source releases.** For each package
  `uv.lock` takes with no pure wheel, the tool reads the `pyproject.toml`
  of its source release, by the URL and sha256 the lock holds, and adds
  each `[build-system] requires` whose marker the image's Linux CPython
  meets, on x86_64 and aarch64, to the dependency group `build`: one
  range per backend, the tightest that meets every ask, so lxml's Cython
  below 3.3 comes from lxml's own sdist. Asks no release meets together
  fail, naming both packages. A backend the image builds from source
  itself (cffi) is left out, and the release `uv.lock` holds must meet
  the asks. It locks again until the group holds still, four times at
  most. `-check` reads the committed lock's source releases.
  `python/sources.toml`'s `build` holds only what no source release
  names, each with its reason: cmake and ninja, which the backends run as
  programs; pycparser, for cffi; vcs-versioning above its pre-release;
  and lower bounds on pkgconfig, pybind11 and wheel, which their packages
  name with no version, so Renovate's pep621 manager reads them
- **Every entry `python/sources.toml` adds has a version range**:
  Renovate's pep621 manager skips a dependency with none
  (`unspecified-version`), which then moves only by lock file
  maintenance. Upstream's own requirement lines stay as upstream wrote
  them
- **A set uv cannot resolve fails with uv's own message**, and nothing is
  written. A yanked release is uv's to refuse, unless a requirement pins it
- **A new minor of DHI's Python moves the project**, in the DHI Python
  PR, which runs divbast-pins as a post-upgrade task, and
  in which mise's `core:python` moves too: `requires-python`, `uv.lock`
  and `ty.toml`'s `python-version` all follow the Containerfile's Python

## Dependency updates

Renovate, through divbast/ci's `renovate.yml`, opens a PR for each new
input and adds it to main's merge queue once every check passes, while
`CALIBRE_AUTOMERGE` is `enabled`. The queue tests it on top of main and
merges it with a squash; Renovate rebases it only when it conflicts with
main, and a PR that fails in the queue is marked red until its next commit:

- Calibre's GitHub releases, `v<version>`; the update empties both
  checksums;
- Calibre-Web's master branch, through the git-refs datasource, each new
  commit as a new digest; the update empties `CALIBRE_WEB_SHA256`. Nothing
  signs the commits, so only the acceptance suite holds a broken commit
  back;
- ImageMagick's tags (`7.1.2-36`, read by a versioning of its own) and
  kepubify's (`v5.0.0`), each with its commit; kepubify through
  github-tags, since its releases give Renovate no commit;
- Ghostscript's releases, by their tag number, `gs10080`, from which the
  update writes `GHOSTSCRIPT_VERSION`, emptying the checksum;
- the unrar carrier's digest, by the dockerfile manager, in the
  Containerfile's `COPY --from` lines;
- the packages of `uv.lock`, by Renovate's pep621 manager, each within
  the range `pyproject.toml` gives it (`rangeStrategy: in-range-only`),
  and the whole lock by lock file maintenance, on the org preset's
  Monday-and-Tuesday schedule;
- uv, in `mise.toml` and the deps stage's image, in the group "uv", and
  `core:python` in the DHI Python group, both by the app preset;
- the DHI images, the Python runtime and `-dev` grouped by the app
  preset, and the roots of `apt.toml`'s toolchain and runtimelibs stages,
  grouped as `DHI build packages` by divbast/renovate-config's manager
  over `apt.toml`;
- DHI's index date in `apt.toml`, at most daily. Every change to
  `apt.toml`, this and the images' included, runs
  `go run ./cmd/divbast-ci-checkout` and
  `go -C .ci run ./cmd/divbast-apt-lock -C ..`, so `apt.lock.json` moves
  in the same PR. `cmd/divbast-ci-checkout/main.go` is a byte-for-byte
  copy of ci's, under its own BSD-2-Clause licence, which `go-lint`
  checks;
- divbast/ci's pins in the workflows. That PR runs divbast-pins too, so
  the generated files follow a new divbast-pins in the same PR, and
  `go mod tidy` and `go -C test mod tidy`, so the root module follows
  ci's `supervise` and the test module ci's harness;
- the root `go.mod`, today a new Go minor on its `go` line. That PR runs
  `go run ./cmd/divbast-ci-checkout`, then `go mod tidy`; a major runs
  neither, and a person makes it.

Renovate proposes no version past `pyproject.toml`'s ranges, which are
Calibre-Web's own. A PR that moves Calibre, Calibre-Web, Ghostscript,
the DHI Python or a package of `uv.lock`, lock file maintenance
included, runs `go run ./cmd/divbast-ci-checkout` and then
`go -C .ci run ./cmd/divbast-pins -C ..` as post-upgrade tasks,
with uv installed for it, which ci's `RENOVATE_ALLOWED_COMMANDS` allows,
so the project, the lock, the build group, the checksums,
`IMAGE_PAIR` and the licences move with it.
A new Calibre-Web whose requirements no versions meet fails that task,
with uv's message.

## Where the shared parts live

- **divbast/ci**, checked out by `just setup` into `.ci/` at the one commit
  every workflow pins: the reusable workflows, the recipes the justfile
  imports, the Go tools in `.ci/bin/` (`divbast-verify-images`,
  `divbast-scan`, `divbast-testcount` and the rest), the acceptance
  `harness` and the `contract` suite, `divbast-pins`, the licence check
  `share/pins/check-licences.py`, and `go/golangci.yml`. Its scan
  reads both SBOM labels, and lists the advisory SBOM's findings without
  blocking on them
- **divbast/renovate-config**, the presets `renovate.json` extends, beside
  this repository's own managers
- **divbast/infra**, the repository's settings, rulesets, `renovate`
  environment, `CALIBRE_AUTOMERGE`, and the DHI login

## Key commands

- `just setup`: divbast/ci into `.ci/`, then the toolchain from `mise.toml`
- `just build`: the image, `localhost/calibre:dev`. It does not verify the
  images it builds from; `just ci-tools && .ci/bin/divbast-verify-images`
  does, with `DHI_USERNAME` and `DHI_TOKEN` set
- `just acceptance`, `just test`: the suite, under `ENGINE`, through
  `divbast-testcount`
- `just lint`: every lint gate, with `python-lint`: ruff and ty over the
  Python in `firstrun/`, `sbom/`, `build/`, `imagemagick/` and the import
  test; `app-lint` runs `.ci/bin/divbast-pins -C . -check`.
  Needs Docker, logged in to dhi.io, for
  `docker build --check`, and the network
- `just archive`, `just scan`: the image as an OCI archive, then
  `divbast-scan` over it and the published `:latest`
- `go -C .ci run ./cmd/divbast-pins -C ..`: `pyproject.toml` and
  `uv.lock` from `python/sources.toml`, the empty checksums,
  `IMAGE_PAIR`, `LICENSES`, `build/licences.json` and `sbom/frozen.json`
- `go -C .ci run ./cmd/divbast-apt-lock -C ..`, with `DHI_USERNAME` and
  `DHI_TOKEN` set and Docker running: `apt.lock.json` from `apt.toml`
- `just ci`: every gate, locally. Run this before committing

## Code quality

- All linter gates are enforced as errors. Any suppression needs a
  justification beside it
- **Two Go modules.** The root module is the image's own code,
  `cmd/divbast-ci-checkout` and `python/pipcheck_test.go`. It imports
  **one package of divbast/ci's, `supervise`**, and replaces divbast/ci
  with `./.ci`; the Containerfile copies ci's `go.mod` and `supervise/`
  there, and nothing else of ci, so any other package of ci's fails the
  build. `cmd/divbast-ci-checkout` **never imports divbast/ci**: Renovate,
  whose clone has no `.ci`, runs it to get one. `test/go.mod` is the
  acceptance suite's: it replaces divbast/ci with `../.ci`. All other code
  that imports divbast/ci goes under `test/`. `renovate.json` lists
  `test/go.mod` in `ignorePaths` (the presets' list restated), and after
  each move of ci's pin runs `go run ./cmd/divbast-ci-checkout`, then
  `go mod tidy` and, last, `go -C test mod tidy`. ci's `go-lint`,
  `go-test` and `acceptance` cover both modules
- **The acceptance suite is Go, on divbast/ci's harness**: every
  container runs under the contract's confinement, with `/tmp` at 2 GiB,
  and with both passwords given as `_FILE`s, as test passwords that meet
  Calibre-Web's rules
- **Go is modern and idiomatic, on the standard library alone**, under
  ci's `go/golangci.yml`; the image's own command imports nothing but
  the standard library and ci's `supervise`, which itself imports nothing
  else. The two first-start
  helpers are Python, run by Calibre's and Calibre-Web's own
  interpreters, under ruff and ty, as are the build's: `sbom/sboms.py`,
  `build/licences_local.py`, `imagemagick/check_policy.py` and
  `python/pip_check.py`, which `python/pipcheck_test.go` tests
- A test that has never failed proves nothing: when adding one, break what
  it guards and watch it fail
- REUSE-compliant SPDX headers on every file. This repository is
  **GPL-3.0-only**; the image's licences label lists what it ships
