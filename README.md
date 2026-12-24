# urmail-ai

Version 4.3.2 · Verify compatibility with urMail v2.16.0 and align signing toolchain. Model settings, consent and budget limits are unchanged. No manual upgrade steps are required.

Official AI Mail Assistant WASM plugin (`.urplug`) for [urMail](https://github.com/urApps-app/urmail).

Version **4.3.2** implements the six `ai.task@1` tasks in urMail 2.x (tested up to `2.16.0`). Members use the workspace reading pane and composer. The application owns the OpenAI-compatible (including `o1`/`o3`/`o4`/`gpt-5` reasoning models), Anthropic, Azure OpenAI (with configurable `api-version`), Google Gemini, and Ollama connections and encrypted personal keys.

The core resolves the effective payer, destination and maximum usage before it sends content. Company budgets, cloud grants, durable summaries and history are managed by the core. Local endpoints require operator approval in the application configuration and the host network allowlist. Public Ollama endpoints are cloud providers. Unknown upstream outcomes preserve the reservation and use the same operation ID for receipt lookup. Encrypted recovery receipts expire after 24 hours.

Version 4.3.0 supports explicit Chinese and English summary output. The source language remains separate. Existing summaries, task receipts, spending limits and provider settings are preserved.

Version 4.2.4 updates compatibility metadata for urMail 2.13.0. Administrator configuration remains read-only in the plugin. Use the host console to edit settings with a checked configuration version. This update preserves existing keys, usage records and task receipts.

Version 4.2.3 erases acknowledged result content while preserving the terminal receipt and usage. Core 2.12.0 issues a fresh provider request ID when a released default summary is requested again. Uncertain executions are reconciled using the original ID and must not be replayed.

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
