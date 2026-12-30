# SlipNet Desktop

A native Go desktop client for [SlipNet](https://github.com/anonvector/SlipNet), the
DNS-tunnel censorship-circumvention stack. It mirrors the Android app: profiles in the
`slipnet://` v30 wire format, a local SOCKS5 (and optional HTTP) proxy, a resolver scanner
with real end-to-end tests, and a live traffic view — all in one Fyne window, no Electron,
no sidecar processes.

```
   application ──▶ 127.0.0.1:10880 (SOCKS5)            ┌──────────────┐
                     │                                  │  DNS tunnel  │
   SlipNet Desktop ──┤  engine ── tunnel.Exit ──────────▶│  (DNS/UDP,   │──▶ slipgate
                     │  counters · reconnect · watchdog │  DoT · DoH)  │    server
                     └── local stub resolver (DNS-only) └──────────────┘
```

## Tunnel families

| Profile | Wire format | Status |
| --- | --- | --- |
| DNSTT, DNSTT + SSH | DNS/TXT (Noise_NK) | supported |
| NoizDNS, NoizDNS + SSH | DNS/TXT | supported |
| VayDNS, VayDNS + SSH | DNS/TXT | supported |
| SSH | SSH over plain / TLS / WebSocket / HTTP CONNECT | supported |
| SOCKS5 | SOCKS5 client | supported |
| DNS over HTTPS | DoH, stub resolver | supported (DNS only) |
| Slipstream, Slipstream + SSH, NaiveProxy (+SSH), Soar (+SSH) | — | parsed and stored, not implemented yet |
| VLESS | `vless://` | parsed into a profile, not implemented yet |

Importing a config that the desktop build cannot run yet still stores it, so a profile can
be carried between the Android app and the desktop unchanged.

## Build

Go 1.24+ and the usual Fyne native dependencies:

```sh
# Debian / Ubuntu
sudo apt install libgl1-mesa-dev xorg-dev libxkbcommon-dev
# Fedora
sudo dnf install golang pkgconf mesa-libGL-devel libX11-devel libXcursor-devel \
                 libXrandr-devel libXinerama-devel libXi-devel libXrender-devel \
                 libXext-devel libXfixes-devel libXxf86vm-devel libxcb-devel \
                 libXkbcommon-devel
# macOS
xcode-select --install
```

```sh
go mod tidy
go build ./cmd/slipnet-desktop          # ./slipnet-desktop
go run ./cmd/slipnet-desktop
go vet ./...
```

Cross-compiled Windows builds need `GOOS=windows CGO_ENABLED=0` (Fyne falls back to its
pure-Go DirectX driver) or a MinGW toolchain with cgo enabled.

## Use

### Headless mode

The same engine can run without a window, which is how the upstream Go CLI is
used on a server or over SSH:

```sh
slipnet-desktop -tunnel 'slipnet://AAAA…' --debug
# SOCKS5 state, proxy address and byte counters are printed as they change
```

Ctrl-C disconnects cleanly. `-config` chooses where profiles and settings live.

### Interface

1. **Profiles → Import** and paste one or more `slipnet://…` lines copied from the Android
   app (long-press a profile → share), or add one by hand.
2. Pick a profile and press **Connect**. The status bar shows the SOCKS5 address, which
   defaults to `127.0.0.1:10880`.
3. Point an application at it:

   ```sh
   curl --socks5-hostname 127.0.0.1:10880 https://ifconfig.me
   export HTTPS_PROXY=http://127.0.0.1:10881   # after enabling the HTTP proxy in Settings
   ```

   Use `--socks5-hostname` (not `--socks5`) so the domain name, not the resolved IP, is sent
   into the tunnel — that is the whole point of a DNS tunnel.
4. For a browser, either launch it with a proxy flag or set the variables in its environment:

   ```sh
   chrome.exe --proxy-server="socks5h://127.0.0.1:10880"   # Edge and Brave take the same flag
   # Firefox: Preferences ▸ Network settings ▸ Manual proxy ▸ SOCKS Host 127.0.0.1, Port 10880
   # and tick "Proxy DNS when using SOCKS v5" so names travel through the tunnel too
   ```

   The Home page prints these commands for the address in use, with a copy button, so you do
   not have to remember them.

### Quitting, and the system tray

Closing the window quits the application. Tick **Minimize to tray** in Settings if you want
the tunnel to keep running in the background instead: the window hides, a tray icon appears,
and **Quit** from either the tray or the menu stops the tunnel after asking for confirmation.
If the desktop environment gives the app no tray (some window managers do not), closing the
window always quits, so a session can never be left running where you cannot reach it.

### Scanner

**Scanner** finds which public resolvers can actually carry the tunnel. Each resolver is
scored out of 6:

| Check | Meaning |
| --- | --- |
| reachable | answers the A query at all |
| txt | TXT queries are not filtered |
| edns | honours EDNS(0) with a 1232-byte payload |
| clean | returns a real NXDOMAIN for random names (no DNS hijacking) — shown as `clean` in the results column, since a failed check is prefixed with `-` |
| large | does not truncate a large answer |
| fast | answers under the latency threshold (900 ms by default) |

Tick *end-to-end* to build a real tunnel per candidate and make one HTTPS request through
it — that is the only check that proves the path works. **Apply best** writes the top
scorers back into the selected profile.

#### DNS pool

Under the scan options, the **DNS pool** box holds the resolvers this machine has found
worth keeping. It lives in the settings file and is shared by every profile, so a pool you
have tuned once does not have to be pasted into each new server:

* **Save pool** stores the box; blank lines, comments and duplicates are dropped.
* **Best to pool** adds the resolvers that scored 5/6 or better in the last scan.
* **Use pool** appears beside the resolver list in the profile editor and merges the pool
  into that profile, keeping whatever the profile already listed first.

The pool takes the same `host[:port[:authoritative]]` lines as a profile, including IPv6,
written bare or bracketed: `[2001:4860:4860::8888]:53:1`.

### Engine

- Reconnects with exponential backoff (1 s → 30 s) and never leaves a stale listener behind.
- A watchdog pings the tunnel every 10 s; a dead tunnel is torn down and rebuilt.
- Counters are per session and per direction; the graph keeps the last 120 one-second
  samples.
- Local ports, host, UDP relay and the HTTP proxy are configurable in **Settings**; the
  profile's own `listen` fields override them when set.
- **Block suspend while connected** asks the platform to hold off sleep for the length of
  a session (`systemd-inhibit` on Linux, `caffeinate` on macOS; a no-op elsewhere).

## Layout

```
cmd/slipnet-desktop      entry point (flags: -config, -version)
internal/model           profile, the v30 URI codec, the JSON store
internal/logx            in-memory log bus (bounded history, fan-out)
internal/dnsx            DNS message codec + UDP/TCP/DoT/DoH client, local stub resolver
internal/transport       TCP → HTTP CONNECT → payload prefix → TLS/utls → WebSocket
internal/statconn        byte-counting conn wrapper
internal/proxy           SOCKS5 (TCP + UDP associate) and HTTP/CONNECT servers
internal/sshx            SSH sessions carried over an already-dialled stream
internal/tunnel          one Exit interface per family, built from a profile
internal/engine          connect/reconnect/watchdog, status fan-out, counters
internal/scanner         resolver scoring and end-to-end tunnel tests
internal/gui             Fyne UI: home, profiles, editor, scanner, logs, settings
```

## Prebuilt binaries

[Releases](../../releases) carry `linux-amd64`, `linux-arm64` and `windows-amd64`
builds, produced by `.github/workflows/release.yml` for every `v*` tag and once a week.
Each archive ships with a `checksums-*.txt` file.

Windows ships two archives:

- `slipnet-desktop-windows-amd64.zip` — the build to install. It carries the icon and
  an application manifest that declares the program as `asInvoker`, so it never asks
  for elevation.
- `slipnet-desktop-windows-amd64-no-manifest.zip` — the same program and the same
  icon with no manifest embedded. It exists as a diagnostic: if the first archive
  ever refuses to start again, whether this one opens tells you whether the manifest
  is still the cause. `slipnet-desktop.exe -version` prints which one you have.

Apple Silicon and Intel macOS binaries are built on a Mac (the OpenGL framework is part
of the system SDK, so no extra packages are needed):

```sh
git clone https://github.com/zodiacse7en/slipnet-desktop && cd slipnet-desktop
go build -o slipnet-desktop ./cmd/slipnet-desktop            # the host architecture
GOARCH=amd64 CC="clang -arch x86_64" go build -o slipnet-desktop-intel ./cmd/slipnet-desktop
```

On Windows the release build is cross-compiled with mingw-w64, the same way:

```sh
sudo apt install -y mingw-w64
GOOS=windows GOARCH=amd64 CGO_ENABLED=1 CC=x86_64-w64-mingw32-gcc \
  go build -ldflags "-H windowsgui" -o slipnet-desktop.exe ./cmd/slipnet-desktop
```

The release build embeds the icon and the manifest with
[rsrc](https://github.com/akavel/rsrc), and `tools/winres.py` then checks the result
against the documented manifest schema - a malformed manifest does not get ignored by
Windows, it stops the program from starting at all.

## Notes and limitations

- **DNS UDP relay** is available behind the SOCKS5 `UDP ASSOCIATE` command but is not carried
  through the DNS tunnel; it resolves directly from the machine. It is off by default.
- **Persian interface**: Fyne renders text left-to-right and does not shape Arabic-script
  joins, so the `fa` translation is best treated as a preview. English is the default.
- **Passwords and keys** are stored in plaintext JSON next to the profiles
  (`$XDG_CONFIG_HOME/SlipNet/` and friends), exactly as the Android app stores them in
  shared preferences. The config file is written atomically.
- `slipnet-enc://` (the encrypted export of the Android app) is detected and reported as
  needing the password; it is not decrypted here.
- The upstream `dnstt`, `noizdns` and `vaydns` cores are pulled in through module `replace`
  directives pointing at the anonvector forks, so the desktop build stays in step with the
  Android library.

## Credits

Tunnel codecs: [anonvector/dnstt](https://github.com/anonvector/dnstt),
[anonvector/noizdns](https://github.com/anonvector/noizdns),
[net2share/vaydns](https://github.com/net2share/vaydns). Server side:
[anonvector/slipgate](https://github.com/anonvector/slipgate).
