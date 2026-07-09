# llmproxy

A production-style **LLM gateway** written in Go. It sits in front of multiple
LLM providers behind a single OpenAI-compatible API and adds the operational
layer real deployments need: **model-based routing**, **retries and failover**,
**response caching**, **per-key authentication and rate limiting**, and
**usage/cost tracking** — all observable through a built-in dashboard, a
Prometheus `/metrics` endpoint, and structured logs.

It ships as a **single static binary** and runs **zero-config**: with no setup it
starts a built-in mock provider and a seeded dev key, so you can try the whole
system without any API keys.

![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![License](https://img.shields.io/badge/License-MIT-green)
![Build](https://img.shields.io/badge/build-passing-brightgreen)

---

## Why this exists

Applications that use LLMs quickly accumulate the same cross-cutting concerns:
juggling multiple provider SDKs, retrying transient failures, failing over when a
provider is down, controlling spend, rate-limiting tenants, and understanding
usage. `llmproxy` centralizes all of that behind one endpoint so client code
stays a thin OpenAI call — and you can switch or blend providers without
touching it.

## Features

- **OpenAI-compatible API** — `POST /v1/chat/completions` (streaming and
  non-streaming). Point any OpenAI SDK at the gateway by changing the base URL.
- **Multi-provider** — first-class adapters for **OpenAI**, **Anthropic**, and
  any OpenAI-compatible endpoint (e.g. a local Ollama server), plus a **mock**
  provider for development and tests. The Anthropic adapter does real
  request/response and streaming-event translation to and from the OpenAI shape.
- **Smart routing** — map models to providers by exact name or glob
  (`gpt-*`, `claude-*`), with an ordered failover list per route.
- **Resilience** — exponential-backoff retries on transient upstream errors
  (429/5xx/network) and automatic failover to the next provider.
- **Response caching** — TTL cache for identical requests, surfaced via an
  `X-Cache: HIT|MISS` header.
- **Auth & rate limiting** — SHA-256-hashed API keys with per-key
  requests-per-minute token buckets.
- **Usage & cost tracking** — every request is logged with tokens, estimated
  USD cost, latency, provider, and status, persisted to **SQLite or Postgres**.
- **Observability** — a live dashboard, a Prometheus `/metrics` endpoint, a
  `/healthz` check, structured `slog` access logs, and an `X-Request-ID` on
  every response.
- **Ops-ready** — graceful shutdown, a multi-stage `Dockerfile` (distroless), and
  a `docker-compose.yml` with an optional Postgres profile.

## Architecture

```
                          ┌──────────────────────────────────────────────┐
   client (OpenAI SDK)    │                  llmproxy                     │
        │                 │                                              │
        ▼                 │  ┌─────────────┐   middleware chain          │
  POST /v1/chat/  ───────►│  │  request-id │→ logging → recover          │
     completions          │  └─────────────┘                            │
                          │        │                                    │
                          │        ▼   auth (API key) → rate limit      │
                          │  ┌───────────────────────────────────────┐  │
                          │  │              gateway                   │  │
                          │  │  router → cache → retry/failover       │  │
                          │  └───────────────────────────────────────┘  │
                          │        │              │            │         │
                          │        ▼              ▼            ▼         │
                          │   ┌────────┐    ┌──────────┐  ┌────────┐    │
                          │   │ OpenAI │    │Anthropic │  │  mock  │    │
                          │   └────────┘    └──────────┘  └────────┘    │
                          │        │                                    │
                          │        ▼   record usage + metrics           │
                          │  ┌─────────────┐   ┌──────────┐             │
                          │  │ store (SQL) │   │ metrics  │──► /metrics  │
                          │  └─────────────┘   └──────────┘             │
                          │        │                                    │
                          │        └──► /v1/admin/stats ──► dashboard    │
                          └──────────────────────────────────────────────┘
```

## Quick start

Requires Go 1.26+.

```bash
git clone https://github.com/AyushJha121/llmproxy.git
cd llmproxy
go run ./cmd/llmproxy
```

You'll see the gateway start with a mock provider and a seeded dev key:

```
level=WARN msg="no API keys configured; seeded a development key" key=sk-llmproxy-dev
level=INFO msg="providers configured" providers=[mock(mock)]
level=INFO msg="llmproxy listening" addr=:8080 dashboard=http://localhost:8080/
```

Send a request (works immediately, no API keys needed):

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-llmproxy-dev" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "mock-model",
    "messages": [{"role": "user", "content": "hello there"}]
  }'
```

```json
{
  "id": "chatcmpl-mock-...",
  "object": "chat.completion",
  "model": "mock-model",
  "choices": [{
    "index": 0,
    "message": {"role": "assistant", "content": "This is a mock completion..."},
    "finish_reason": "stop"
  }],
  "usage": {"prompt_tokens": 5, "completion_tokens": 20, "total_tokens": 25}
}
```

Then open the dashboard at **http://localhost:8080/**.

### Streaming

```bash
curl -N http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-llmproxy-dev" \
  -d '{"model":"mock-model","stream":true,"messages":[{"role":"user","content":"stream this"}]}'
```

Responses are Server-Sent Events in the OpenAI `chat.completion.chunk` format,
terminated by `data: [DONE]`.

### Using it from the OpenAI Python SDK

```python
from openai import OpenAI

client = OpenAI(base_url="http://localhost:8080/v1", api_key="sk-llmproxy-dev")
resp = client.chat.completions.create(
    model="gpt-4o",
    messages=[{"role": "user", "content": "Route me through the gateway"}],
)
print(resp.choices[0].message.content)
```

## Configuration

The gateway runs with sane defaults and no config file. To use real providers,
copy [`config.example.yaml`](config.example.yaml) to `config.yaml` and run
`go run ./cmd/llmproxy -config config.yaml`. Secrets use `${ENV_VAR}` expansion.

```yaml
providers:
  - name: openai
    type: openai
    api_key: "${OPENAI_API_KEY}"
  - name: anthropic
    type: anthropic
    api_key: "${ANTHROPIC_API_KEY}"

routes:
  - model: "gpt-*"
    providers: ["openai"]
  - model: "claude-*"
    providers: ["anthropic", "openai"]   # fail over to openai if anthropic is down

api_keys:
  - name: "team-alpha"
    key: "${LLMPROXY_KEY_ALPHA}"
    rpm: 600
```

**Routing & failover.** A request's `model` is matched against routes (exact
first, then glob), producing an ordered list of providers. The gateway retries
the primary with exponential backoff on transient errors, then fails over to the
next provider. For non-streaming requests, failover is transparent; for
streaming it applies until the first chunk is on the wire.

## API reference

| Method & path                | Auth | Description                                   |
|------------------------------|------|-----------------------------------------------|
| `POST /v1/chat/completions`  | key  | Chat completion (streaming & non-streaming)   |
| `GET  /v1/models`            | key  | List known models                             |
| `GET  /v1/admin/stats`       | key  | Aggregate usage (tokens, cost, by model/provider) |
| `GET  /v1/admin/requests`    | key  | Recent request log (`?limit=N`)               |
| `GET  /healthz`              | —    | Liveness check                                |
| `GET  /metrics`              | —    | Prometheus metrics                            |
| `GET  /`                     | —    | Dashboard                                     |

Responses include `X-Request-ID`, `X-LLMProxy-Provider`, and (for completions)
`X-Cache`.

## Observability

- **Dashboard** (`/`) — KPI cards (requests, tokens, cost), per-model and
  per-provider breakdowns, a live request log, and a "Try it" playground.
- **Metrics** (`/metrics`) — Prometheus counters:

  ```
  llmproxy_requests_total{provider="openai",model="gpt-4o",status="success"} 12
  llmproxy_tokens_total{provider="openai",model="gpt-4o"} 8123
  llmproxy_cost_usd_total{provider="openai",model="gpt-4o"} 0.0423
  ```

- **Logs** — one structured line per request with method, path, status,
  duration, request ID, and API-key name.

## Docker

```bash
docker compose up --build          # SQLite, mock provider, dashboard on :8080
docker compose --profile postgres up --build   # with a Postgres backend
```

The image is a multi-stage build producing a static binary on a distroless base.

## Testing

```bash
make test        # unit + integration tests
make test-race   # with the race detector
make cover       # coverage summary
```

Coverage spans the resilience core (retry/failover with fake providers), routing,
caching, pricing, the SQL store, and an end-to-end HTTP test through the real
handler (auth, validation, streaming, stats, metrics).

## Project layout

```
cmd/llmproxy/          entrypoint: flags, logger, graceful shutdown
internal/
  app/                 dependency wiring (store, providers, gateway, server)
  config/              YAML + env config with defaults
  llm/                 canonical OpenAI-shaped types
  providers/           openai, anthropic, mock adapters + registry
  router/              model → provider resolution
  gateway/             routing + cache + retry/failover + accounting
  cache/               TTL response cache
  store/               SQLite/Postgres persistence
  usage/               per-model cost calculation
  metrics/             Prometheus text exposition
  middleware/          request-id, logging, recover, auth, rate limit
  server/              HTTP routes and handlers
  web/                 embedded dashboard
```

## Design highlights

- **One canonical dialect.** Everything internal speaks OpenAI-shaped types;
  each provider translates at its edge. Adding a provider means implementing one
  interface.
- **Dependency inversion for testability.** The gateway depends on a small
  `ProviderRegistry` interface, so resilience behavior is tested with fakes — no
  network required.
- **Portable persistence.** A single DML path serves SQLite and Postgres via
  placeholder rebinding, with timestamps stored as integers to sidestep driver
  differences.
- **Pure-Go SQLite** (`modernc.org/sqlite`) keeps the binary CGO-free and fully
  static.

## Roadmap

- Token-bucket **budget caps** (hard spend limits per key)
- **Semantic caching** via embeddings
- Additional providers (Gemini, Bedrock)
- Prometheus **latency histograms**
- Admin API to manage keys at runtime

## License

[MIT](LICENSE)
