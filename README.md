# unchained

One-way backup from a comma device to a receiving computer using the same Go client on both. One signaling server supports multiple independent pairs without registration or server-side secrets. File names and contents travel directly over an encrypted, ordered Pion WebRTC data channel, not through the server.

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

GitHub Actions runs tests, race detection, vet, lint, the ARM64 build, `govulncheck`, Compose validation and both Docker builds on pushes and pull requests. Pushing a stable tag such as `v1.2.3` also publishes a GitHub release with binaries and checksums, plus Linux amd64/arm64 images `ghcr.io/<owner>/<repo>-client:v1.2.3` and `ghcr.io/<owner>/<repo>-server:v1.2.3` (lowercase). Publishing requires contents and packages write access for the workflow token. Check package visibility before sharing images.

## Docker and environment variables

Run `docker compose up -d --build` to build and start the server locally. For a published image, set `UNCHAINED_IMAGE=ghcr.io/<owner>/<repo>-server:v1.2.3` in `.env` and run `docker compose up -d --no-build --pull always`. Compose binds HTTP to loopback for a reverse proxy and publishes UDP 3478 directly. Stop with `docker compose down`.

`make docker` builds both images. Use `make docker-client` or `make docker-server` for just one. Both images run as non-root. The server runs HTTP signaling and UDP STUN. This example keeps HTTP on localhost for a reverse proxy and publishes STUN directly:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -p 3478:3478/udp unchained-server
```

On Linux, host networking lets the client advertise host addresses for WebRTC and reach the local server. Run as your own UID to access bind mounts. For a receiver with a copied `sync.token`:

```sh
mkdir -p backup receiver-state
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/backup:/data" -v "$PWD/sync.token:/sync.token:ro" \
  -e UNCHAINED_SERVER=http://127.0.0.1:8080 -e UNCHAINED_STUN=stun:127.0.0.1:3478 \
  -v "$PWD/receiver-state:/state" -e UNCHAINED_STATE_DIR=/state \
  -e UNCHAINED_MODE=receive -e UNCHAINED_DIR=/data \
  -e UNCHAINED_TOKEN_FILE=/sync.token unchained-client
```

For a sender, mount the source read-only and persist the generated token separately:

```sh
mkdir -p pairing
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/sample:/data:ro" -v "$PWD/pairing:/pairing" \
  -e UNCHAINED_SERVER=http://127.0.0.1:8080 -e UNCHAINED_STUN=stun:127.0.0.1:3478 \
  -e UNCHAINED_MODE=send -e UNCHAINED_DIR=/data \
  -e UNCHAINED_CACHE=/pairing/checksums.db -e UNCHAINED_STATE_DIR=/pairing \
  -e UNCHAINED_TOKEN_FILE=/pairing/sync.token -e UNCHAINED_INTERVAL=15m \
  unchained-client
```

Copy `pairing/sync.token` securely to the receiver before starting it. Both modes default to `https://unchained.pfeifer.dev` for signaling and `stun:unchained.pfeifer.dev:3478` for STUN. Remove both overrides to use these defaults. Changing the signaling URL does not change the STUN address.

Environment variables work in native binaries too. Explicit flags override environment variables, which override configuration files, which override built-in defaults. Pass flags after the image name.

| Flag | Environment variable |
| --- | --- |
| `-listen` (server only) | `UNCHAINED_LISTEN` |
| `-stun-listen` (server only) | `UNCHAINED_STUN_LISTEN` |
| `-version` | `UNCHAINED_VERSION` |
| `-mode` | `UNCHAINED_MODE` |
| `-server` | `UNCHAINED_SERVER` |
| `-stun` | `UNCHAINED_STUN` |
| `-dir` | `UNCHAINED_DIR` |
| `-min-age` | `UNCHAINED_MIN_AGE` |
| `-interval` | `UNCHAINED_INTERVAL` |
| `-max-receivers` | `UNCHAINED_MAX_RECEIVERS` |
| `-pairing` | `UNCHAINED_PAIRING` |
| `-ssh-key` | `UNCHAINED_SSH_KEY` |
| `-ssh-authorized-keys` | `UNCHAINED_SSH_AUTHORIZED_KEYS` |
| `-pairing-file` | `UNCHAINED_PAIRING_FILE` |
| `-pairing-pin-param` | `UNCHAINED_PAIRING_PIN_PARAM` |
| `-token-file` | `UNCHAINED_TOKEN_FILE` |
| `-files` | `UNCHAINED_FILES` |
| `-route` | `UNCHAINED_ROUTE` |
| `-list-routes` | `UNCHAINED_LIST_ROUTES` |
| `-route-timeout` | `UNCHAINED_ROUTE_TIMEOUT` |
| `-bandwidth-limit` | `UNCHAINED_BANDWIDTH_LIMIT` |
| `-order` | `UNCHAINED_ORDER` |
| `-cache` | `UNCHAINED_CACHE` |

## Configuration files

Create `~/.config/unchained/client.conf` or `~/.config/unchained/server.conf` to set defaults for that command. If `XDG_CONFIG_HOME` is an absolute path, it replaces `~/.config`. Both files are optional.

For example, to configure a recurring sender in `client.conf`:

```ini
# Sender defaults
mode=send
interval=15m
max-receivers=3
files=qlog.zst,rlog.zst
```

Run `unchained-client -interval 5m` to override just the interval for one run. For `server.conf`, use server flags such as `listen=127.0.0.1:8080`.

Use one `name=value` per line without leading dashes or quotes. Values use CLI syntax; `stun=` sets an empty string. Blank lines and full-line `#` comments are ignored. Paths are literal, so use absolute paths instead of `~` or `$HOME`.

## SSH pairing (optional)

Token pairing remains the default. To use SSH instead, configure openpilot to download your GitHub SSH public keys, then start the sender on the comma device:

```sh
./unchained-client-arm64 -mode send -pairing ssh -interval 15m
```

On the receiving computer, use the matching private key:

```sh
./unchained-client -mode receive -pairing ssh -ssh-key ~/.ssh/id_ed25519 -dir ~/backups
```

Enter the **eight-digit PIN** printed by the sender when prompted. Keep the sender's logs private. The PIN changes on every sender start and immediately after a successful pairing. Use the new PIN for each additional receiver. Rerun the same receiver command to reconnect without a PIN. Encrypted private keys still require their passphrase at startup. No SSH daemon or direct device address is required.

- Both ends must use the same signaling service and `-pairing ssh`. Omit `-token-file`; SSH mode does not use `SYNC_TOKEN`. The default receiver key is `~/.ssh/id_ed25519`.
- The sender reads `/data/params/d/GithubSshKeys` (override with `-ssh-authorized-keys`). It accepts plain OpenSSH public-key lines without options and rechecks authorization before each connection. Removing a key blocks new sessions, not established transfers.
- **Upgrade the relay before both clients.** Forward `/v3/discovery/` and `/v4/` to the same relay. Token mode needs only `/v4/`.
- A receiver signs a 30-second invitation. Multiple devices using the same GitHub key can read it without consuming it. Enter the PIN from the desired device. Each candidate gets a separate password-authenticated key exchange (PAKE); the receiver checks sender confirmation and the sender verifies a fresh SSH signature before WebRTC setup. If pairing times out, wait for the invitation to expire before retrying. Keep device clocks synchronized.
- Reconnects use a private route derived from the saved device/key credential and require a new SSH signature, not a public invitation. Keep a separate receiver file for each device, e.g. `-pairing-file ~/.local/state/unchained/civic.pair` and `-pairing-file ~/.local/state/unchained/corolla.pair`.
- Discovery is not anonymous. Observers who know the public key can see live invitations, and the relay sees connecting IPs. Unauthenticated responses are candidates only, not authenticated peers. Each invitation permits up to eight candidate attempts, with at most three replies per direct IP (including devices behind one NAT or proxy). Flooding or a malicious relay can still disrupt pairing. Secure the sender logs containing the PIN.
- Private state defaults to `/data/media/0/unchained/unchained-ssh.secret` on the sender and `~/.local/state/unchained/ssh.pair` on the receiver. Keep these files outside synced directories. **Do not copy the sender secret.** Use `-pairing-file` to override the local path, with a separate receiver file per device and SSH key. To pair again, move the receiver file aside. Replacing the sender secret requires all receivers to pair again.

### Trigger pairing from an openpilot fork (Linux)

Register `UnchainedPairingPin` as a string Param in the fork (exclude it from logging and backups). Start the recurring SSH sender as the same user as the UI:

```sh
./unchained-client-arm64 -mode send -pairing ssh -interval 15m \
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

Both pairing modes default to authenticated v4 rooms with no automatic downgrade. Existing credentials still work. Upgrade the relay first and update both peers together. For migration only, `-legacy-signaling` explicitly uses v2 without device verification or revocation. The server isolates v2 rooms; disable them with `-allow-legacy=false` after migration.

`-enrollment automatic` (default) trusts first contact with valid credentials, pins one sender per credential and permits multiple receivers. Use `-enrollment approval` on either side to require manual approval. An unknown peer is recorded as pending and cannot start WebRTC. Compare its full ID with the other machine's local ID over a trusted channel, approve locally, then reconnect.

```sh
unchained-client -list-peers
unchained-client -approve-peer <pending-id>
unchained-client -revoke-peer <trusted-id>
```

Revocation affects new sessions, not active transfers. It blocks the ID in existing records and requires approval for new identities on affected credentials. Revoke a former sender before approving its replacement. Rotate compromised credentials too: revocation alone does not prevent their use for signaling.

`device.db` contains private identity and trust records. Keep it outside the sync tree and persist it across restarts. It defaults to `$XDG_STATE_HOME/unchained` (normally `~/.local/state/unchained`) or `/data/media/0/unchained` on comma. Use `-state-dir` consistently to override its directory. On comma, default `sync.token`, `unchained-ssh.secret`, receiver `ssh.pair` and `checksums.db` also live under `/data/media/0/unchained/`. Stop old clients before upgrading. Old default sender files move on first use without replacing existing destinations. Explicit paths and the PIN Param are unchanged.

## Try locally

The sender creates a private 256-bit token file before connecting and reuses it on restart. The receiver only reads an existing copy. Keep both files outside the synced directories. Anyone with the token can impersonate either peer. An explicit `-token-file` overrides `SYNC_TOKEN`; otherwise a nonempty `SYNC_TOKEN` bypasses file pairing.

Start the following in order, using separate terminals for the server, receiver and sender:

```sh
./build/unchained-server -stun-listen 127.0.0.1:3478
mkdir -p sample && echo hello > sample/qlog.zst
./build/unchained-client -server http://127.0.0.1:8080 -stun stun:127.0.0.1:3478 -mode send -token-file ./sync.token -dir ./sample -min-age 0s -interval 1m
./build/unchained-client -server http://127.0.0.1:8080 -stun stun:127.0.0.1:3478 -mode receive -token-file ./sync.token -dir ./backup
```

The receiver stays running. Repeat the sender command to skip identical files. Keep the destination separate from the source.

### Multiple receivers

With a nonzero `-interval`, one sender can serve **three receivers concurrently** by default. Set `-max-receivers` from 1 to 8 on the sender; use 1 for serial operation. A one-shot sender still serves just one session.

Copy the same `sync.token` securely to each trusted receiver. Use a separate destination for each. Receivers can choose different routes, files, and ordering within the sender's allowed files. They share the sender's checksum cache, not download progress. A disconnect affects only that session; a metered network pauses all sessions on a comma device.

Each slot waits `-interval` after its session or signaling attempt ends. Slots are not reserved for specific devices: a receiver that reconnects immediately can use another available slot before the interval elapses.

## Connect across networks

Run `./build/unchained-server` behind an HTTPS reverse proxy forwarding to `127.0.0.1:8080`. Allow GET and POST on `/v4/`, POST on `/v3/discovery/` for SSH, and optionally `/v2/` for legacy clients. Forward `Unchained-*` headers, disable caching, and allow at least 60 seconds for long polling. Clients only allow plaintext HTTP on localhost. The server allows 60 signaling requests per minute and 8 concurrent signaling requests per IP (HTTP 429 above either limit). STUN drops packets over 120 per minute per IP. Limits use the socket peer, not forwarding headers: clients behind a reverse proxy share its quota. Also rate-limit individual clients at the proxy. Rooms are in memory, so use a single instance.

A v4 room address is an Ed25519 verification key. Requests sign the method, room, timestamp, nonce and payload digest. Synchronize clocks within one minute. Replay tracking resets on relay restart. After pairing, peers sign fresh X25519 keys and the session transcript before using the resulting session secret to protect SDP. The relay sees addresses, timing and message sizes and can still block traffic. Logs use per-process keyed aliases; direct IPs and normalized, untrusted forwarded IPs remain visible. Disable raw path and header logging at reverse proxies.

Copy `build/unchained-client-arm64` to a compatible Linux comma device. Unset `SYNC_TOKEN` and start the comma command below first. It creates `/data/media/0/unchained/sync.token` with mode 0600. Copy it securely to the computer, e.g. `scp comma:/data/media/0/unchained/sync.token ~/sync.token` using your SSH alias. Never give the file to the server or commit it. Replace the example signaling URL and STUN address on both clients:

```sh
# Remote computer
./build/unchained-client -mode receive -token-file ~/sync.token -dir ~/openpilot-backup \
  -server https://sync.example.org -stun stun:stun.example.org:3478

# Comma device
./unchained-client-arm64 -mode send -interval 15m \
  -server https://sync.example.org -stun stun:stun.example.org:3478
```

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
    ["./unchained-client", "-mode", "send", "-interval", "15m", "-files", "qlog.zst,rlog.zst"],
    only_offroad, enabled=not PC,
  ),
```

Keep a nonzero `-interval` so the process stays alive between scans. It reads `/data/media/0/realdata` and uses the default signaling and STUN services. To self-host, add `"-server", "https://sync.example.org", "-stun", "stun:sync.example.org:3478"` to the argument list and use the same endpoints on the receiver.

### 3. Pair and verify

Deploy the fork and restart the device while parked. Once offroad, check `pgrep -af unchained-client` on the device. On first startup the sender creates `/data/media/0/unchained/sync.token` unless `SYNC_TOKEN` is set. Never include this secret in your fork.

On the receiving computer, replace `comma` with the device's SSH address:

```sh
scp comma:/data/media/0/unchained/sync.token ~/sync.token
./build/unchained-client -mode receive -token-file ~/sync.token -dir ~/openpilot-backup
```

On an unmetered connection, look for `stored` messages on the receiver after the next scan. Only eligible files in the sender's list can be received.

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

With `-route`, the receiver exits successfully when at least one allowed file matches, all matching files are synced, and the route snapshot is stable across the transfer. Already-synced files count. Locked segments, files newer than `-min-age`, missing routes, and selections with no permitted files cause the receiver to wait for another sender scan. Use a recurring sender (`-interval`) for automatic rechecks. Files recorded after the final scan need another run. Without `-route` or `-list-routes`, the receiver stays running.

`-route-timeout` sets an overall deadline for listing or syncing a selected route, including connection and transfer time. The default is unlimited. On timeout the receiver exits with an error and retains partial files.

## Progress and bandwidth

Both peers log progress during longer transfers and report transferred files, skips, payload bytes, elapsed time and average throughput per scan. Resumed bytes already present count toward file progress, not transferred bytes.

Set `-bandwidth-limit` on either peer in bytes per second. Integer suffixes `K`, `M`, and `G` use powers of 1024 (`10M` = 10 MiB/s). The sender's limit is shared across concurrent uploads. Each receiver can further limit its own session. Zero means unlimited. The cap covers file payload, not protocol overhead or retransmissions.

## Transfer priority and checksum cache

Update both clients together: the v4 data channel starts with the receiver’s selection. The signaling server needs no changes. The sender streams file offers in priority order, waiting for the receiver to skip, resume, or request each file.

- File type takes precedence across all routes: `qlog.zst`, `qcamera.ts`, `rlog.zst`, `fcamera.hevc`, `ecamera.hevc`, then `dcamera.hevc`.
- Within each type, route IDs sort newest first by default. Use `-order oldest` to prioritize older routes. The receiver’s explicit `-order` overrides the sender’s setting. Segments within a route are sent in ascending numeric order.
- Each client keeps a local SQLite checksum cache. Entries match by absolute path, size, and modification time, plus device, inode, and change time on Linux. Entries older than 30 days are removed at startup. The receiver still checks that the destination exists and verifies every completed download with SHA-256.
- `-cache auto` uses `/data/media/0/unchained/checksums.db` on comma, `unchained/checksums.db` under the OS user cache directory on other senders, and `.unchained.db` in the receiver destination. If the automatic location is unavailable, the client logs a warning and continues without caching. Set `-cache /path/to/cache.db` to choose a writable location, or `-cache=` to force a fresh hash every scan. Cache files contain local paths and checksums; keep them private.

## Behavior

- Sender defaults to `/data/media/0/realdata`. It recursively copies only selected regular files, including potentially sensitive camera footage. Use `-dir` to narrow the source. There is no ignition guard; run while parked.
- Native comma senders (`/AGNOS` or `/TICI` present) monitor NetworkManager on the system D-Bus before signaling and during sync. Only unmetered or guessed-unmetered connections are allowed. Metered, unknown, or unavailable status pauses the sender, including one-shot runs. It retries when an unmetered connection returns without waiting for `-interval`. If notifications are unavailable, it polls once a second during sync and every 10 seconds while paused. A network switch can still carry buffered data before detection. This uses the system's primary connection status, not a Wi-Fi-only policy. Containers without the device markers and other hosts do not run this check.
- Directories containing a `*.lock` entry are skipped, as are files newer than `-min-age` (default `2m`). These are heuristics, not a filesystem snapshot.
- Changed files replace their destination only after verification. Use a dedicated destination. Neither source nor destination deletions are propagated.
- Sender runs once unless `-interval` is supplied. Stop with Ctrl-C.
- Interrupted downloads stay beside the destination as `<filename>.partial`. On the next pass the sender verifies the saved prefix with SHA-256 and sends only missing bytes, restarting from zero on mismatch. The receiver verifies the full file before renaming it. Use a dedicated destination with a single writer. Keep partials for resume or remove them when the receiver is stopped to reclaim space. Both clients must use the new transfer protocol.
