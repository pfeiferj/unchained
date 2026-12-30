# unchained

Back up recordings from a comma device to a computer. Run the same client on both ends. File names and contents travel directly between them over encrypted WebRTC, not through the signaling server. Backups are one-way; deletions never propagate.

## Quick start: sync token

[Build the clients](#build-go-125) or [download a release](#releases-and-ci). These examples use the build output names. Copy `build/unchained-client-arm64` to the comma device. Prefer not to copy a token? Use [SSH pairing](#ssh-pairing-optional) instead.

**On the comma device**, while parked and on an unmetered connection, start the sender with `SYNC_TOKEN` unset:

```sh
./unchained-client-arm64 -mode send
```

The sender creates a private token on first use. **On your computer**, replace `comma` with the device's SSH address. Copy the token once, then start the receiver:

```sh
scp comma:/data/media/0/unchained/sync.token ~/sync.token
./build/unchained-client -mode receive -token-file ~/sync.token -dir ~/openpilot-backup
```

Keep the token outside the backup directory. Never commit it or send it to the relay. By default, anyone with the token can enroll a new receiver. See [peer approval](#device-identity-and-enrollment) to restrict access.

The receiver stays running. Look for `stored` messages after the next scan. By default, backups include camera footage. Add `-files qlog.zst,rlog.zst` to the sender for logs only.

## Build (Go 1.25+)

```sh
make        # Build all three binaries in build/
make test
make lint   # Check all packages using .golangci.yml
```

For linting, install [golangci-lint v2](https://golangci-lint.run/docs/welcome/install/local/) on your PATH. Normal builds do not require it.

## Releases and CI

Run `./build/unchained-client -version` or `./build/unchained-server -version` to print the version and Git revision without starting a session. Make builds default to `dev` and the current commit. Direct `go build` and Docker builds without metadata report `dev (unknown)`.

`make release VERSION=v1.2.3` builds local artifacts under `build/release/` without publishing. Clients target Linux and macOS (amd64 and arm64) and Windows (amd64); servers target Linux (amd64 and arm64). For a comma device, download `unchained-client-linux-arm64` and `checksums.txt` from the same GitHub release. Verify before installing, for example on Linux:

```sh
sha256sum --check --ignore-missing checksums.txt
chmod +x unchained-client-linux-arm64
```

GitHub Actions runs tests, race detection, vet, lint, the ARM64 build, `govulncheck`, Compose validation and both Docker builds on pushes and pull requests. Pushing a stable tag such as `v1.2.3` also publishes a GitHub release with binaries and checksums, plus Linux amd64/arm64 images `ghcr.io/<owner>/<repo>-client:v1.2.3` and `ghcr.io/<owner>/<repo>-server:v1.2.3` (lowercase). Each stable release also tags both images as `latest`. Publishing requires contents and packages write access for the workflow token. Check package visibility before sharing images.

## Docker and environment variables

Run `docker compose --project-directory . -f examples/compose.yml up -d` from the repository root to start the [server](examples/compose.yml). The [Docker examples](examples/) use `latest` from GHCR. To pin a release, set `UNCHAINED_IMAGE` (server) or `UNCHAINED_CLIENT_IMAGE` (receiver) to the full versioned image name in `.env`. Compose binds HTTP to loopback for a reverse proxy and publishes UDP 3478 directly. Stop with `docker compose --project-directory . -f examples/compose.yml down`.

`make docker` builds both images. Use `make docker-client` or `make docker-server` for just one. Both images run as non-root. The server runs HTTP signaling and UDP STUN. This example keeps HTTP on localhost for a reverse proxy and publishes STUN directly:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -p 3478:3478/udp ghcr.io/pfeiferj/unchained-server:latest
```

On Linux, host networking lets the client advertise host addresses for WebRTC and reach the local server. Run as your own UID to access bind mounts. For a receiver with a copied `sync.token`:

```sh
mkdir -p backup receiver-state
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/backup:/data" -v "$PWD/sync.token:/sync.token:ro" \
  -e UNCHAINED_SERVER=http://127.0.0.1:8080 -e UNCHAINED_STUN=stun:127.0.0.1:3478 \
  -v "$PWD/receiver-state:/state" -e UNCHAINED_STATE_DIR=/state \
  -e UNCHAINED_MODE=receive -e UNCHAINED_DIR=/data \
  -e UNCHAINED_TOKEN_FILE=/sync.token ghcr.io/pfeiferj/unchained-client:latest
```

For a sender, mount the source read-only and persist the generated token separately:

```sh
mkdir -p pairing
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/sample:/data:ro" -v "$PWD/pairing:/pairing" \
  -e UNCHAINED_SERVER=http://127.0.0.1:8080 -e UNCHAINED_STUN=stun:127.0.0.1:3478 \
  -e UNCHAINED_MODE=send -e UNCHAINED_DIR=/data \
  -e UNCHAINED_CACHE=/pairing/checksums.db -e UNCHAINED_STATE_DIR=/pairing \
  -e UNCHAINED_TOKEN_FILE=/pairing/sync.token \
  ghcr.io/pfeiferj/unchained-client:latest
```

Copy `pairing/sync.token` securely to the receiver before starting it. Both modes default to `https://unchained.pfeifer.dev` for signaling and `stun:unchained.pfeifer.dev:3478` for STUN. Remove both overrides to use these defaults. Changing the signaling URL does not change the STUN address.

Pass Docker flags after the image name.

## Configuration

**Precedence:** command-line flags → environment variables → config files → defaults. Use `-help` on either binary for all flags. In Docker or a native shell, drop the leading dash, uppercase the flag, replace hyphens with underscores and prefix `UNCHAINED_`. For example, `-max-receivers 3` becomes `UNCHAINED_MAX_RECEIVERS=3`.

For token pairing, `-token-file` takes precedence over `SYNC_TOKEN`. Otherwise, a nonempty `SYNC_TOKEN` supplies the token directly.

Create `~/.config/unchained/client.conf` or `~/.config/unchained/server.conf` to set defaults for that command. If `XDG_CONFIG_HOME` is an absolute path, it replaces `~/.config`. Both files are optional.

Copy one of these profiles to `client.conf` on each endpoint, or use `server.conf` for the signaling server:

| Profile | Setup |
| --- | --- |
| [Recurring sender](examples/sender.conf) | Offer all supported files every 15 minutes, including on-demand video. |
| [Logs-only sender](examples/sender-logs.conf) | Offer only logs every 30 minutes; camera requests are unavailable. |
| [Archive receiver](examples/receiver-archive.conf) | Keep all available files without automatic cleanup or a web UI. |
| [Local dashboard](examples/receiver-web.conf) | Sync logs and previews, request full-resolution footage as needed. **Deletes oldest backups above 100 GiB.** |
| [HTTPS dashboard](examples/receiver-proxy.conf) | Serve the dashboard behind a same-host reverse proxy. Replace the example hostname. |
| [Signaling and STUN server](examples/server.conf) | Self-host signaling behind a TLS proxy. Add the indicated endpoint settings to both clients. |

Adjust absolute paths and permissions before starting. Keep each device's state directory private and separate. Start the sender first, then securely copy its `sync.token` to the receiver's configured path. For either dashboard, set the password in the [receiver web UI](#receiver-web-ui) on first run.

For example, to configure a recurring sender in `client.conf`:

```ini
# Sender defaults
mode=send
max-receivers=3
files=qlog.zst,rlog.zst
```

Run `unchained-client -max-receivers 1` to override just the receiver limit for one run. For `server.conf`, use server flags such as `listen=127.0.0.1:8080`.

Use one `name=value` per line without leading dashes or quotes. Values use CLI syntax; `stun=` sets an empty string. Blank lines and full-line `#` comments are ignored. Paths are literal, so use absolute paths instead of `~` or `$HOME`.

## SSH pairing (optional)

Senders default to `-pairing auto`: they accept sync tokens and SSH pairing at the same time when usable SSH public keys are present at startup. If the key file is missing or contains no usable keys, token sync still works. Restart after adding your first key. To enable SSH on a comma device, configure openpilot to download your GitHub SSH public keys, then start the sender:

```sh
./unchained-client-arm64 -mode send
```

Use `-pairing token` or `-pairing ssh` on the sender to allow only one method, or `-pairing both` to require both to initialize. Both methods share the sender's `-max-receivers` slots. Keep the SSH secret (`-pairing-file`) separate from the sync token (`-token-file`).

Receivers still default to token pairing. To use SSH, specify the matching private key:

```sh
./unchained-client -mode receive -pairing ssh -ssh-key ~/.ssh/id_ed25519 -dir ~/backups
```

Enter the desired device's **eight-digit PIN**. Keep sender logs private: they contain the PIN, which changes on startup and after each pairing. Rerun the receiver command to reconnect without a PIN. Encrypted keys still require a passphrase. No SSH daemon or device address is needed.

- **Keys:** Both peers must use the same relay. Use `-pairing ssh` without `-token-file` on the receiver. The sender rechecks `/data/params/d/GithubSshKeys` before each connection (`-ssh-authorized-keys` overrides it). Use plain OpenSSH public keys without options. Removing a key blocks new sessions only.
- **Multiple devices:** Use a separate `-pairing-file` per device and SSH key, e.g. `~/.local/state/unchained/civic.pair`. The default is `~/.local/state/unchained/ssh.pair`. Move it aside to pair again. Never copy the sender's `unchained-ssh.secret`; replacing it requires all receivers to pair again.
- **Discovery:** Anyone who knows the public key can see a live invitation. Each candidate must prove knowledge of the PIN before WebRTC setup. Reconnects use private discovery and a fresh SSH signature. If pairing times out, wait 30 seconds before retrying. An invitation allows eight attempts, with up to three replies per direct IP, including shared NATs and proxies.

### Trigger pairing from an openpilot fork (Linux)

Register `UnchainedPairingPin` as a string Param in the fork (exclude it from logging and backups). Start the recurring SSH sender as the same user as the UI:

```sh
./unchained-client-arm64 -mode send -pairing ssh \
  -pairing-pin-param
```

This disables PIN logging and closes first-time pairing until the sender receives `SIGUSR1`. Already paired receivers can still reconnect. The sender writes `inactive` to `/data/params/d/UnchainedPairingPin` on startup. Use the live sender PID from your process manager, not a process-name match.

```python
import os
import signal
from openpilot.common.params import Params

params = Params()

# On Pair button press, after sender startup:
os.kill(sender_pid, signal.SIGUSR1)

# Call from a UI timer. Hide the PIN if inactive or unavailable.
def pairing_pin():
    pin = params.get('UnchainedPairingPin')
    if isinstance(pin, bytes):
        pin = pin.decode('ascii')
    return pin if pin and len(pin) == 8 and pin.isdigit() else None
```

Wait for a fresh value after signaling. The Param contains exactly eight ASCII digits (preserve leading zeros) or `inactive`. A new signal replaces the PIN and wakes a sleeping sender without bypassing metered-network protection. Successful use, two-minute expiry and graceful shutdown reset the Param to `inactive` without deleting it. Hide the PIN if the sender exits: a crash may leave a stale value until restart.

## Device identity and enrollment

Both sync token and SSH pairing require authenticated v1 signaling and device identity verification before WebRTC setup.

`-enrollment automatic` (default) trusts first contact with valid credentials, pins one sender per credential and permits multiple receivers. Use `-enrollment approval` on either side to require manual approval. An unknown peer is recorded as pending and cannot start WebRTC. Compare its full ID with the other machine's local ID over a trusted channel, approve locally, then reconnect.

| Action | Command (replace `ID` with the full peer ID) |
| --- | --- |
| Show local ID and known peers | `unchained-client -list-peers` |
| Approve a pending peer | `unchained-client -approve-peer ID` |
| Revoke a peer | `unchained-client -revoke-peer ID` |

Revocation affects new sessions, not active transfers. It blocks the ID in existing records and requires approval for new identities on affected credentials. Revoke a former sender before approving its replacement. Rotate compromised credentials too: revocation alone does not prevent their use for signaling.

`device.db` contains private identity and trust records. Keep it outside the sync tree and persist it across restarts. It defaults to `$XDG_STATE_HOME/unchained` (normally `~/.local/state/unchained`) or `/data/media/0/unchained` on comma. Use `-state-dir` consistently to override its directory. On comma, default `sync.token`, `unchained-ssh.secret`, receiver `ssh.pair` and `checksums.db` also live under `/data/media/0/unchained/`. The pairing PIN stays in the `UnchainedPairingPin` Param.

## Try locally

Run these commands from the project root in three terminals. Start the sender before the receiver so it can create `sync.token`.

```sh
# 1. Server
./build/unchained-server -stun-listen 127.0.0.1:3478

# 2. Sender
mkdir -p sample && echo hello > sample/qlog.zst
./build/unchained-client -server http://127.0.0.1:8080 -stun stun:127.0.0.1:3478 -mode send -token-file ./sync.token -dir ./sample -min-age 0s

# 3. Receiver
./build/unchained-client -server http://127.0.0.1:8080 -stun stun:127.0.0.1:3478 -mode receive -token-file ./sync.token -dir ./backup
```

Check `backup/qlog.zst`. Later scans skip identical files. Stop each process with Ctrl-C.

### Multiple receivers

One sender can serve **three receivers concurrently** by default. Set `-max-receivers` from 1 to 8 on the sender; use 1 for serial operation. A one-shot sender still serves just one session.

Copy the same `sync.token` securely to each trusted receiver. Use a separate destination for each. Receivers can choose different routes, files, and ordering within the sender's allowed files. They share the sender's checksum cache, not download progress. A disconnect affects only that session; a metered network pauses all sessions on a comma device.

Sender slots are available immediately after a successful transfer. Use `-interval 0` on the sender for a single session. Positive sender intervals from older configurations no longer impose a delay. Upgrade receivers first to avoid older receivers reconnecting continuously.

Receivers sync immediately at startup, then wait `-interval` (default `15m`) after each successful automatic sync. For example, use `-interval 30m` on the receiver for a 30-minute wait. `-min-age` still controls which files the sender can offer.

## Self-hosting

Run `./build/unchained-server` behind an HTTPS reverse proxy forwarding to `127.0.0.1:8080`. Allow GET and POST on `/v1/{id}` and POST on `/v1/discovery/` for SSH. Forward `Unchained-*` headers, disable caching, and allow at least 60 seconds for long polling. Clients only allow plaintext HTTP on localhost. The server allows 60 signaling requests per minute and 8 concurrent signaling requests per IP (HTTP 429 above either limit). STUN drops packets over 120 per minute per IP. Limits use the socket peer, not forwarding headers: clients behind a reverse proxy share its quota. Also rate-limit individual clients at the proxy. Rooms are in memory, so use a single instance.

A v1 room address is an Ed25519 verification key. Requests sign the method, room, timestamp, nonce and payload digest. Synchronize clocks within one minute. Replay tracking resets on relay restart. After pairing, peers sign fresh X25519 keys and the session transcript before using the resulting session secret to protect SDP. The relay sees addresses, timing and message sizes and can still block traffic. Logs use per-process keyed aliases; direct IPs and normalized, untrusted forwarded IPs remain visible. Disable raw path and header logging at reverse proxies.

Add `-server https://sync.example.org -stun stun:stun.example.org:3478` to **both** client commands, substituting your hostnames.

The built-in STUN listener defaults to `:3478` on UDP. Open UDP 3478 in the firewall and point the STUN hostname directly at the server; an HTTPS-only proxy will not forward it. Rate-limit public UDP independently of HTTP. Use `-stun-listen=` to disable the listener or `-stun=` to disable discovery on a client. STUN helps discover public addresses but does not relay traffic. Restrictive firewalls or carrier NAT can prevent direct connections; there is no TURN fallback.

## Integrating the sender into an openpilot fork

Use openpilot's process manager to start the sender offroad and stop it when the device goes onroad. This example uses the [upstream process configuration](https://github.com/commaai/openpilot/blob/1b90e806774cb4e1e00b6621da6e5e890a5c3748/openpilot/system/manager/process_config.py) and sends only logs, not camera footage.

### 1. Package the ARM64 client

Run these commands from the unchained checkout on your development machine. Set `FORK` to the root of your openpilot checkout:

```sh
FORK=/path/to/your/openpilot-fork
make comma
install -Dm755 build/unchained-client-arm64 "$FORK/openpilot/system/unchained/unchained-client"
```

Include the executable in your fork's deployment or repeat the install step in its release build. The device doesn't need Go. If your fork uses `system/` instead of `openpilot/system/`, adjust both the install path and the working directory below to match the `loggerd` entry.

### 2. Register the sender

In `openpilot/system/manager/process_config.py`, add this entry **inside** the `procs` list:

```python
  NativeProcess(
    "unchained", "openpilot/system/unchained",
    ["./unchained-client", "-mode", "send", "-files", "qlog.zst,rlog.zst"],
    only_offroad, enabled=not PC,
  ),
```

The sender stays available between scans. It reads `/data/media/0/realdata` and uses the default signaling and STUN services. To self-host, add `"-server", "https://sync.example.org", "-stun", "stun:sync.example.org:3478"` to the argument list and use the same endpoints on the receiver.

### 3. Pair and verify

Deploy and restart while parked. Once offroad, check `pgrep -af unchained-client` on the device. Follow the computer steps in the [quick start](#quick-start-sync-token) or [trigger SSH pairing from the UI](#trigger-pairing-from-an-openpilot-fork-linux). Never include credentials in your fork.

## Selecting files

Both modes accept `-files` with comma-separated exact filenames. Omit it to allow all six: `ecamera.hevc,fcamera.hevc,dcamera.hevc,qcamera.ts,qlog.zst,rlog.zst`. Unknown or empty entries are errors.

For example, add `-files fcamera.hevc,qlog.zst,rlog.zst` on the sender and `-files dcamera.hevc,qlog.zst,rlog.zst` on the receiver. Only the two logs transfer. The receiver sends its selection over the encrypted channel before the scan. The sender hashes and offers only files allowed by both lists, and the receiver checks each offer again. Changing a list does not remove existing backups.

## Receiving one route

For a segment directory like `000001a3--c20ba54385--0/`, add `-route 000001a3--c20ba54385` to the receiver command. This selects all numbered segments of that route. Use the local route ID without the dongle ID or final `--segment` number.

Legacy timestamp IDs such as `2025-01-02--03-04-05` also work. Omit `-route` to receive all routes. Both `-files` lists still apply.

List routes without downloading files or creating a destination. The sender must be running and available for a scan. The list goes to stdout and includes only routes with files allowed by both peers. Counts include locked segments and recently modified files.

```sh
./build/unchained-client -mode receive -token-file ~/sync.token -list-routes -route-timeout 2m
./build/unchained-client -mode receive -token-file ~/sync.token -dir ~/openpilot-backup \
  -route 000001a3--c20ba54385 -route-timeout 1h -bandwidth-limit 10M
```

With `-route`, the receiver exits successfully when at least one allowed file matches, all matching files are synced, and the route snapshot is stable across the transfer. Already-synced files count. Locked segments, files newer than `-min-age`, missing routes, and selections with no permitted files cause the receiver to wait for another sender scan. Leave the sender running for automatic rechecks. Files recorded after the final scan need another run. Without `-route` or `-list-routes`, the receiver stays running.

`-route-timeout` sets an overall deadline for listing or syncing a selected route, including connection and transfer time. The default is unlimited. On timeout the receiver exits with an error and retains partial files.

## Receiver web UI

**Multi-device:** Start a continuous receiver without a token file, `SYNC_TOKEN` or SSH pairing and open <http://127.0.0.1:8080/>:

```sh
./build/unchained-client -mode receive -dir ~/unchained-devices -web 127.0.0.1:8080
```

Under **Add device**, enter a unique name and either upload the sender’s `sync.token` file or paste its 64 hexadecimal characters. Each sender needs its own token. Use the sidebar to switch libraries or choose **Add device** below the device list. Open the gear beside a device to set it as the default or delete it. The default appears first and opens after login. Deleting a device stops sync and removes its token and schedule, but keeps downloaded backups on disk. Adding it again creates a new backup directory. All devices sync in the background, even when you switch views or close the browser. Each device starts syncing as soon as you add it. In the device’s settings popover, set **Sync interval** (for example `5m` or `2h`) and click **Save interval** to override the receiver default. Save a blank field to restore the default. File requests wake a waiting receiver immediately; they do not interrupt an active transfer or postpone the next automatic sync.

The receiver stores names, IDs and reusable sync tokens in `device.db` under `-state-dir`. Keep that database private and use loopback or trusted HTTPS when entering credentials. Backups live in separate `<dir>/<device-id>/` directories; `-max-storage` applies to each device separately. Keep the same state and backup directories across restarts. Existing single-device backups aren't moved automatically.

**Single-device:** Configure `-token-file`, `SYNC_TOKEN` or SSH pairing to use the existing single library directly under `-dir`. For example:

```sh
./build/unchained-client -mode receive -token-file ~/sync.token -dir ~/openpilot-backup \
  -files qlog.zst,rlog.zst,qcamera.ts -web 127.0.0.1:8080
```

The UI is off by default. When enabled, it requires a password on every listen address, including loopback. Use the exact URL printed by the client.

**Disable login:** `-web-no-password` (or `UNCHAINED_WEB_NO_PASSWORD=true`) skips login without deleting the stored password. Anyone who can reach the UI can then view footage, request files and, in multi-device mode, add senders.

**First sign-in:** The first person to submit a valid password sets it for the receiver. Keep the UI private until setup is complete. Open the UI and choose and confirm a unique password of at least 12 characters. The receiver signs you in and saves only an Argon2id hash with a random salt and its parameters in `device.db` in the receiver state directory. Subsequent logins need only the password.

**Upgrading:** Remove the old password file setting and any dedicated file mount. Old passwords are not imported. Set a new password in the UI and securely dispose of any old plaintext copy.

**Change password:** While signed in, select **Change password**, enter the current password, then enter and confirm the new one. This browser stays signed in and all other sessions are signed out.

**Forgot your password?** Stop the receiver and run `unchained-client -reset-web-password` as the same user. If the receiver uses a custom state directory, include the same `-state-dir /path/to/state`. This command clears only the web password and exits. Restart the receiver with login enabled and keep the UI private until you set a new password. The first person to complete setup chooses it.

Sessions expire after 12 hours, on **Sign out**, or when the receiver restarts. Login does not add TLS: keep the UI private and use a trusted host, since browsers share cookies across ports on the same hostname.

### Docker and reverse proxies

`-web` sets the listening address. For wildcard listeners such as `0.0.0.0:8081` or `[::]:8081`, also set `-web-origin` to the exact browser origin (scheme and hostname, plus any nonstandard port). Use one origin per receiver, with no path prefix.

[compose.receiver.yml](examples/compose.receiver.yml) runs the receiver independently of the signaling server. For multi-device mode remove `UNCHAINED_TOKEN_FILE` and the `/sync.token` bind mount from the example. For single-device mode put the sender's `sync.token` in the project directory. Then run:

```sh
mkdir -p backup receiver-state
export RECEIVER_UID=$(id -u) RECEIVER_GID=$(id -g)
docker compose --project-directory . -f examples/compose.receiver.yml up -d
```

Open `http://127.0.0.1:8081` on the Docker host and set the password on first run. The hash persists in `receiver-state/device.db`. The receiver listens on all interfaces **inside** the container, but the host publishes the port only on loopback. Ensure the selected UID can read the secrets and write both directories. For an existing receiver, reuse its persistent state directory.

For remote access, keep that port private. Set `UNCHAINED_WEB_ORIGIN=https://drives.example.com` in `.env`, rerun the Compose command and use a trusted HTTPS proxy on the host. Example Caddyfile:

```caddyfile
drives.example.com {
    reverse_proxy 127.0.0.1:8081
}
```

Preserve the original `Host` header (Caddy and Traefik defaults; in Nginx use `proxy_set_header Host $http_host;`). The receiver ignores forwarded headers and sets Secure session cookies for an HTTPS origin. The proxy must terminate TLS; the receiver still speaks HTTP. Use a trusted certificate for remote clip encoding, which requires a secure browser context. Do not send passwords over plaintext LAN connections.

### Using the receiver UI

- Browse locally backed-up routes, segment counts, file coverage and sizes. Select a camera and starting segment, then **Watch**. Playback advances through available segments. Each segment is loaded and repackaged into MP4 in the browser, not transcoded. Raw `.hevc` cameras assume 20 fps and require browser and device HEVC support. Try `qcamera.ts` if unavailable.
- Route list times are UTC and cover the available local logs. The receiver uses the latest usable `clocks.wallTimeNanos` reading and monotonic event timestamps to reconstruct both endpoints, so an early clock correction does not distort the range. If the device never synchronized, the date may still be wrong. Without a usable clock the list shows **Time unavailable**.
- **Drive summary** shows the vehicle brand and openpilot fingerprint when available, plus peak speed, time-weighted average speed and estimated distance. The receiver reads `qlog.zst` first per segment and falls back to `rlog.zst` if necessary. It integrates valid `carState.vEgo` samples, including stops, without bridging missing segments or intervals longer than two seconds. Results reflect local data only.
- The route map fits the available GPS path. **Fit route** resets the view after zooming or panning. During playback, a red marker follows the camera's recording timestamps. Without an encode index, the player estimates timing from the first log event. Gaps in GPS coverage can hide the marker. The path works offline; enabling **OpenStreetMap tiles** sends tile requests for the visible area to `tile.openstreetmap.org`.
- Open **Create clip** below the player. Seek and use **Mark Start** and **Mark End**, or select each segment and enter seconds within it. For example, start at 55 seconds in segment 0 and end at 5 seconds in segment 1. **Download clip** re-encodes the selected camera into a single video-only H.264 MP4. All intervening segments must be local. The browser needs WebCodecs support for the source codec and H.264 encoding. Keep the tab open; the finished clip is buffered in browser memory.
- Under **Route files**, select a local segment and choose **Download** to save its original log or camera file to your browser. The filename includes the route and segment. Only completed files are available.
- **Download route ZIP** saves all completed local files for the route. **All segments ZIP** saves just the selected file type across available segments. Both preserve folders such as `route--0/qlog.zst` and `route--1/qlog.zst`. Request missing files first if you need them included.
- Choose **Request** beside `fcamera.hevc` to fetch that file type across one route, without changing `-files`. The receiver uses one connected session per queued request, then resumes normal sync. Sender permissions, availability and `-max-storage` still apply. Requests are held in memory; retry incomplete requests manually. The file panel updates automatically; **Refresh player** picks up new footage.

The client embeds the generated Go templ views, HTMX, DaisyUI and player assets. No separate web server, CDN, Node.js or FFmpeg is needed to run it. To regenerate the checked-in views and bundles after editing `cmd/client/web.templ` or `cmd/client/player.js`, run `make ui` with Go and npm, then `make client`. The player uses [Mediabunny](https://www.npmjs.com/package/mediabunny/v/1.66.8) (MPL-2.0; source in the linked package). Dependency licenses are served at `/assets/licenses.txt`.

## Receiver storage limit

Add `-max-storage 100G` to a continuous receiver to keep up to 100 GiB of completed backups. Use `UNCHAINED_MAX_STORAGE=100G` or `max-storage=100G` in a config file. Values are integer bytes with optional `K`, `M`, or `G` suffixes (powers of 1024). Zero (default) disables cleanup. This option cannot be combined with `-route`.

**Use a dedicated destination.** At the start of each sync session and after verified downloads, the receiver deletes files as needed, oldest route ID first, then lowest numeric segment, then filename. All regular files with supported backup names under `-dir` count, even those excluded by the current `-files` list. The receiver skips offers that exceed the limit or would displace newer backups. Sender files are untouched.

This is not a hard disk quota. Leave space for the incoming file, interrupted `.partial` downloads, the checksum cache and other unrelated files; these are not counted or pruned.

## Progress and bandwidth

Both peers log progress during longer transfers and report transferred files, skips, payload bytes, elapsed time and average throughput per scan. Resumed bytes already present count toward file progress, not transferred bytes.

Set `-bandwidth-limit` on either peer in bytes per second. Integer suffixes `K`, `M`, and `G` use powers of 1024 (`10M` = 10 MiB/s). The sender's limit is shared across concurrent uploads. Each receiver can further limit its own session. Zero means unlimited. The cap covers file payload, not protocol overhead or retransmissions.

## Transfer priority and checksum cache

The v1 data channel starts with the receiver’s selection. The sender streams file offers in priority order, waiting for the receiver to skip, resume, or request each file.

- File type takes precedence across all routes: `qlog.zst`, `qcamera.ts`, `rlog.zst`, `fcamera.hevc`, `ecamera.hevc`, then `dcamera.hevc`.
- Within each type, route IDs sort newest first by default. Use `-order oldest` to prioritize older routes. The receiver’s explicit `-order` overrides the sender’s setting. Segments within a route are sent in ascending numeric order.
- Each client keeps a local SQLite checksum cache. Entries match by absolute path, size, and modification time, plus device, inode, and change time on Linux. Entries older than 30 days are removed at startup. The receiver still checks that the destination exists and verifies every completed download with SHA-256.
- `-cache auto` uses `/data/media/0/unchained/checksums.db` on comma, `unchained/checksums.db` under the OS user cache directory on other senders, and `.unchained.db` in the receiver destination. If the automatic location is unavailable, the client logs a warning and continues without caching. Set `-cache /path/to/cache.db` to choose a writable location, or `-cache=` to force a fresh hash every scan. Cache files contain local paths and checksums; keep them private.

## Behavior

- Sender defaults to `/data/media/0/realdata`. It recursively copies only selected regular files, including potentially sensitive camera footage. Use `-dir` to narrow the source. There is no ignition guard; run while parked.
- Native comma senders (`/AGNOS` or `/TICI` present) monitor NetworkManager on the system D-Bus before signaling and during sync. Only unmetered or guessed-unmetered connections are allowed. Metered, unknown, or unavailable status pauses the sender, including one-shot runs. It retries when an unmetered connection returns. If notifications are unavailable, it polls once a second during sync and every 10 seconds while paused. A network switch can still carry buffered data before detection. This uses the system's primary connection status, not a Wi-Fi-only policy. Containers without the device markers and other hosts do not run this check.
- Directories containing a `*.lock` entry are skipped, as are files newer than `-min-age` (default `2m`). These are heuristics, not a filesystem snapshot.
- Changed files replace their destination only after verification. Use a dedicated destination. Neither source nor destination deletions are propagated.
- The sender stays running unless started with `-interval 0`. Stop with Ctrl-C.
- Interrupted downloads stay beside the destination as `<filename>.partial`. On the next pass the sender verifies the saved prefix with SHA-256 and sends only missing bytes, restarting from zero on mismatch. The receiver verifies the full file before renaming it. Use a dedicated destination with a single writer. Keep partials for resume or remove them when the receiver is stopped to reclaim space.
