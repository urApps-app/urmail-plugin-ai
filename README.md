# urmail-ai

Official AI Mail Assistant WASM plugin (`.urplug`) for [urMail.cn](https://github.com/urApps-app/urmail).

Provides privacy-first email summarization, writing assistance, and phishing risk analysis supporting OpenAI-compatible gateways, Anthropic, Azure OpenAI, and local Ollama, with optional per-mailbox BYOK and daily usage quotas.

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
