# openpilot-sync

One-way backup from a comma device to a receiving computer using the same Go client on both. One signaling server supports multiple independent pairs without registration or server-side secrets. File names and contents travel directly over an encrypted, ordered Pion WebRTC data channel, not through the server.

## Build (Go 1.25+)

```sh
go build -o sync-server ./cmd/server
go build -o sync-client ./cmd/client
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o sync-client-arm64 ./cmd/client
go test ./...
```

## Try locally

The sender creates a private 256-bit token file before connecting and reuses it on restart. The receiver only reads an existing copy. Keep both files outside the synced directories. Anyone with the token can impersonate either peer. An explicit `-token-file` overrides `SYNC_TOKEN`; otherwise a nonempty `SYNC_TOKEN` bypasses file pairing.

Start the following in order, using separate terminals for the server, receiver and sender:

```sh
./sync-server
mkdir -p sample && echo hello > sample/qlog.zst
./sync-client -mode send -token-file ./sync.token -dir ./sample -min-age 0s -interval 1m
./sync-client -mode receive -token-file ./sync.token -dir ./backup
```

The receiver stays running. Repeat the sender command to skip identical files. Keep the destination separate from the source.

## Connect across networks

Run `./sync-server` behind an HTTPS reverse proxy forwarding to `127.0.0.1:8080`. Allow GET and POST on `/v2/`, disable caching, and allow at least 60 seconds for long polling. Clients only allow plaintext HTTP on localhost. The server caps concurrent requests but accepts unauthenticated traffic; add rate limiting at the proxy before exposing it publicly. Rooms are in memory, so use a single instance.

Clients derive separate routing IDs and AES-GCM keys with HKDF-SHA256. The receiver posts a fresh encrypted challenge to the pair's stable room. The sealed challenge determines the offer room and key; the sealed offer determines the answer room and key. Replaying a challenge can disrupt setup, but stale SDP cannot complete a fresh handshake. The server can see room IDs, client IP addresses, timing and message sizes, and can block connections. It cannot read the SDP or forge authenticated messages without the pair secret.

Copy the ARM64 binary to a compatible Linux comma device. Unset `SYNC_TOKEN` and start the comma command below first. It creates `/data/media/0/sync.token` with mode 0600. Copy it securely to the computer, e.g. `scp comma:/data/media/0/sync.token ~/sync.token` using your SSH alias. Never give the file to the server or commit it. Replace the example signaling URL and STUN address on both clients:

```sh
# Remote computer
./sync-client -mode receive -token-file ~/sync.token -dir ~/openpilot-backup \
  -server https://sync.example.org -stun stun:stun.example.org:3478

# Comma device
./sync-client-arm64 -mode send -interval 15m \
  -server https://sync.example.org -stun stun:stun.example.org:3478
```

Omit `-stun` on a shared LAN. STUN helps discover public addresses but does not relay traffic. Restrictive firewalls or carrier NAT can prevent direct connections; there is no TURN fallback.

## Selecting files

Both modes accept `-files` with comma-separated exact filenames. Omit it to allow all six: `ecamera.hevc,fcamera.hevc,dcamera.hevc,qcamera.ts,qlog.zst,rlog.zst`. Unknown or empty entries are errors.

For example, add `-files fcamera.hevc,qlog.zst,rlog.zst` on the sender and `-files dcamera.hevc,qlog.zst,rlog.zst` on the receiver. Only the two logs transfer. The sender never announces excluded files; the receiver sees metadata for offered files but requests only allowed contents. Changing a list does not remove existing backups.

## Receiving one route

For a segment directory like `000001a3--c20ba54385--0/`, add `-route 000001a3--c20ba54385` to the receiver command. This selects all numbered segments of that route. Use the local route ID without the dongle ID or final `--segment` number.

Legacy timestamp IDs such as `2025-01-02--03-04-05` also work. Omit `-route` to receive all routes. Both `-files` lists still apply.

With `-route`, the receiver exits successfully after a complete sender scan that includes at least one matching, allowed file. Already-synced files count. If nothing matches, the receiver keeps waiting. For an active route, later segments or files skipped due to locks or `-min-age` may require another run. Without `-route`, the receiver stays running. The sender still hashes and offers eligible files across all routes, but the receiver requests contents only for the selected route.

## Behavior

- Sender defaults to `/data/media/0/realdata`. It recursively copies only selected regular files, including potentially sensitive camera footage. Use `-dir` to narrow the source. There is no Wi-Fi, ignition, or bandwidth guard; use a suitable network and run while parked.
- Directories containing a `*.lock` entry are skipped, as are files newer than `-min-age` (default `2m`). These are heuristics, not a filesystem snapshot.
- Each pass hashes source files and same-sized destination files with SHA-256. This avoids redundant uploads but costs disk reads. Changed files replace their destination only after verification. Use a dedicated destination. Neither source nor destination deletions are propagated.
- Sender runs once unless `-interval` is supplied. Interrupted files restart from the beginning on the next pass. Stop with Ctrl-C.
