# urmail-ai

Official AI Mail Assistant WASM plugin (`.urplug`) for [urMail](https://github.com/urApps-app/urmail).

Provides privacy-first email summarization, writing assistance, and phishing risk analysis supporting OpenAI-compatible gateways, Anthropic, Azure OpenAI, and local Ollama, with optional per-mailbox BYOK and daily usage quotas.

Current version: **3.1.0** (the manifest `version` is the single source of truth; `frontend/package.json` and this file must match it, enforced by `go test`).

## Contract (urMail core `ui_contract` 1)

| Item | Declaration |
| --- | --- |
| `compatibility.ui_contract` | `1` |
| Host capabilities | `core:api@1` (read own config), `core:kv@1` (cache, quota, consent, encrypted BYOK keys), `net:http@1` (AI providers; `allowed_hosts: ["*"]` because endpoints are operator/BYOK supplied) |
| Backend hooks | `mail.message.render_meta` (filter, priority 20, `timeout_ms` 500, `fail-open`, **not** `security_critical`) |
| SMTP/auth hooks, routes, ticks, scopes | none |
| Core runtime keys used by the ESM UI | `globalThis.__URMAIL_RUNTIME__` entries `react`, `react/jsx-runtime`, `@urmail/ui` (Badge, Button, Card*, Input); everything else goes through the `UrMailPluginContext` passed to `register()` (`regions`, `api`, `router`, `i18n`; namespace `plugin:urmail-ai`) |
| Core CSS variables used | `--um-border`, `--um-ground`, `--um-ink-secondary`, `--um-row-hover`, `--um-surface` |

The plugin never terminates a hook pipeline: the render-meta filter only adds badges/banners and returns the input unchanged on any error.

## Prerequisites

- Go 1.24+
- `urmailctl` (from `urmail` repository, or a released binary)
- Ed25519 signing key for packaging `.urplug`

## Development

```bash
# Run unit tests, WASM compile check, manifest validation, and i18n check
make test

# Build plugin.wasm (GOOS=wasip1 GOARCH=wasm)
make build

# Stage assets and pack signed dist/urmail-ai.urplug
make pack

# Clean build artifacts
make clean
```

Override defaults when packing:

```bash
make pack URMAILCTL=/path/to/urmailctl SIGNING_KEY=/path/to/signing.key
```

## License

GNU Affero General Public License v3.0 (AGPL-3.0). See [LICENSE](LICENSE).
