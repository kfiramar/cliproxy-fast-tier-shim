# CLIProxy Fast Tier Shim

Small Go HTTP compatibility shim that sits in front of CLIProxyAPI and injects `service_tier="priority"` for OpenAI Responses requests when the caller did not already specify a tier.

## What it does

- listens on a local port (default `8317`)
- forwards to upstream CLIProxyAPI (default `127.0.0.1:8318`)
- injects `service_tier: "priority"` for `/v1/responses` and `/api/v1/responses`
- leaves requests unchanged if `service_tier` is already present
- supports a live on/off toggle via a small state file without restarting the service
- handles both `Content-Length` and chunked request bodies

## Why this exists

Current CLIProxyAPI support for Codex/OpenAI fast-tier behavior is not fully end-to-end, so this shim provides a stable HTTP-layer workaround that survives upstream binary updates.

## Files

- `main.go` - the shim implementation
- `go.mod` - module definition
- `systemd/cli-proxy-fast-tier.service` - sample user service unit

## Environment variables

- `LISTEN_HOST` (default `0.0.0.0`)
- `LISTEN_PORT` (default `8317`)
- `UPSTREAM_HOST` (default `127.0.0.1`)
- `UPSTREAM_PORT` (default `8318`)
- `API_KEY_FILE` (default `~/.config/cliproxyapi/api-key.txt`)
- `FAST_TIER_TOGGLE_FILE` (default `~/.config/cliproxyapi/fast-tier-mode`)
- `FAST_TIER_DEFAULT_ENABLED` (default `true`)
- `FAST_TIER_PATHS` (comma-separated, default `/v1/responses,/api/v1/responses`)
- `FAST_TIER_MODEL_PREFIXES` (comma-separated, default `gpt-,o1,o3,o4`)

## Runtime toggle

The shim checks `FAST_TIER_TOGGLE_FILE` on each request:

- `on`, `true`, `1`, `enabled`, `priority` => inject fast tier
- `off`, `false`, `0`, `disabled`, `default` => do not inject fast tier
- missing or unrecognized file contents => fall back to `FAST_TIER_DEFAULT_ENABLED`

Example:

```bash
printf 'off\n' > ~/.config/cliproxyapi/fast-tier-mode
printf 'on\n' > ~/.config/cliproxyapi/fast-tier-mode
rm -f ~/.config/cliproxyapi/fast-tier-mode
```

## Build

```bash
go build -o cliproxy-fast-tier-shim .
```

## Run directly

```bash
./cliproxy-fast-tier-shim
```

## Sample systemd user install

```bash
mkdir -p ~/.config/systemd/user
cp systemd/cli-proxy-fast-tier.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now cli-proxy-fast-tier.service
```

Adjust `ExecStart=` in the unit file to point at your built binary path.
