# ertext-sidecar

The Google Messages backend for [Okojo](https://github.com/TKIPisalegacycipher/Okojo)'s Messages module.
Okojo starts this process and talks to it over stdio using the protocol in
`proto/ertext/v1/ertext.proto`. The protocol was built for Ertext, a former stand-alone client whose
library crates now live in Okojo as `crates/ertext-*` (TKIPisalegacycipher/Okojo#1554), which is why
the protocol and this program keep the Ertext name. The process wraps
[mautrix-gmessages](https://github.com/mautrix/gmessages)' `libgm` and keeps no state on disk.

## License

- This program: **AGPL-3.0** (see `LICENSE`), because it links libgm (AGPL-3.0).
- `proto/`: **MIT** (see `proto/LICENSE`), so other programs can implement the protocol.

## Build

    go build -trimpath -ldflags "-X main.version=$(git describe --always --dirty)" -o ertext-sidecar.exe ./cmd/ertext-sidecar

## Develop

    go test ./...
    go tool buf lint
    go tool buf generate   # after editing the .proto; commit the regenerated internal/pb

Set `ERTEXT_SIDECAR_FIELD_REPORT=1` to log, for each conversation, the fields libgm doesn't name (numbers and booleans only).

## Protocol

Frames: a u32 little-endian length, then a protobuf `ertext.v1.Envelope`, with a 16 MiB maximum.
The sidecar first writes `Event{hello}`, then answers every `Request` with exactly one `Response`
carrying the same `id`, in any order, and sends `Event`s at any time. Logs go to stderr.
Golden frames for cross-language tests are in `proto/testdata/`.

## Pairing

Google has discontinued QR-code pairing, so `StartPairing`/`RefreshPairing` no longer work in
practice. Pair with a Google account instead: send `StartGoogleLogin` with the cookies of a
signed-in messages.google.com session. The sidecar emits `PairEmoji` for the user to tap on the
phone, then `PairSuccess` with the session blob, and replies Ack only when pairing has finished
(or an `RpcError` such as `PAIRING_REJECTED`, `NO_PHONE`, `NOT_SIGNED_IN` or `TIMEOUT`). After
that, `Connect` with the blob as before.
