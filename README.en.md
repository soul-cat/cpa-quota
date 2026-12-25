# cpa-quota

[中文](README.md)

CLIProxyAPI (CPA 8.0+) quota plugin: implements the v8 `QuotaProvider` for Claude, Codex, Antigravity, Google AI Ultra, GLM (Zhipu Coding Plan), OpenCode Go, Ollama Cloud, Kimi, xAI, Devin, Copilot and Meta, with normalized quota windows and an embedded dashboard.

## Overview

The plugin queries each provider on the server and normalizes the result into the v8 `subscription / summary / groups[].buckets[]` shape. CPA serves it through `/v8/management/plugins/cpa-quota/quota`, so the dashboard only renders data and carries no provider-specific quota logic.

The dashboard provides card and quota-timeline views; the timeline supports monthly, 14-day and 5-hour spans, with provider filters, search, and quota reset. Independent Antigravity quota groups get their own timeline rows and pick windows separately instead of competing for one lane. After a successful reset CPA also clears that credential's cooldown, so the account rejoins scheduling immediately instead of waiting it out.

For Claude, a reset lists the upstream reset grants so you can pick the opportunity to spend. If the claim outcome is unknown, retrying reuses the same `request_id` to avoid a double spend.

## Development

Requirements:

- Go 1.25+ with CGO (GCC or Clang)
- Node.js 24+ / pnpm 12+

```bash
(cd web && pnpm install && pnpm run dev) # frontend only
(cd web && pnpm run test)                # key resolution tests
go test ./...                            # backend tests
./build.sh                               # build frontend and shared library
```

For frontend development, open `http://localhost:5173/?api_base=http://127.0.0.1:8317` and point it at a running CPA instance.

## Build and deployment

### Install from the plugin store

Once listed in the official plugin store, search for `CPA Quota` in the Management Center. Alternatively, add this repository's store source to CPA:

```yaml
plugins:
  enabled: true
  dir: "plugins"
  store-sources:
    - "https://raw.githubusercontent.com/tom2almighty/cpa-quota/main/plugin-store/registry.json"
  configs:
    cpa-quota:
      enabled: true
```

### Manual install

Download the archive for your platform from [Releases](https://github.com/tom2almighty/cpa-quota/releases) and place `cpa-quota.so` (Linux), `.dylib` (macOS) or `.dll` (Windows) into CPA's `plugins` directory.

### Local packaging

```bash
./scripts/package-release.sh 0.8.0
```

Artifacts are written to `release-dist/` with platform archives and `checksums.txt`.

### Usage

Only remembered keys in the official Management Center's current v2 storage format are reused. For older saved sessions, sign in and save the key again in the Management Center, or enter it manually on the plugin page.

Open `Quota Monitor` from the Management Center plugin list. The page reads credentials and quota through the CPA v8 management API. It reuses the management key saved by cpa-dashboard or the official Management Center, or accepts a manually entered key.

Supported providers:

- Claude (including reset grants; distinguishes Max 5x, Max 20x and active Team plans by organization)
- Codex (including reset credits; queries the SIWC credential partition when `use_siwc` is enabled)
- Antigravity
- Google AI Ultra (monthly remaining share and reset time; set `google_ultra_client_version` in plugin settings if upstream requires client attribution headers)
- Kimi / Kimi AI (plan names come from the official account profile; profile failures do not hide quota)
- xAI
- Devin
- GitHub Copilot (queries `premium_interactions` remaining share, counts and monthly reset date)
- Meta
- GLM / Zhipu Coding Plan (5-hour, weekly and monthly MCP call limits; add a quota-only credential such as `{"type":"zhipu","api_key":"...","label":"GLM Coding Plan"}`; supports `bigmodel.cn` / `open.bigmodel.cn`)
- OpenCode Go (rolling 5-hour, weekly and monthly limits; use a credential such as `{"type":"opencode-go","api_key":"..."}`)
- Ollama Cloud (monthly plan allowance, legacy session/weekly windows, and included / purchased balances; use `{"type":"ollama-cloud","api_key":"..."}` or legacy `type: ollama`)

### Docker

Mount CPA's plugin directory:

```yaml
services:
  cli-proxy-api:
    image: ghcr.io/router-for-me/cliproxyapi:latest
    volumes:
      - ./plugins:/app/plugins
      - ./config.yaml:/app/config.yaml
    ports:
      - "8317:8317"
```

Place the shared library in `./plugins` and restart the container.

## License

[AGPL-3.0](LICENSE)
