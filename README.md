# Rockets 🚀

A service that consumes rocket telemetry messages and serves the current state of every rocket over a REST API.
Built for Lunar's backend engineer challenge (the original brief is in [`cmd/README.md`](cmd/README.md)).

Messages arrive **out of order** and **at least once**. The service applies them in `messageNumber` order per rocket,
ignores duplicates, and stores the result in Postgres.

## Quick start

Requirements: Docker (with Compose) and Go 1.27+ (only for running locally / tests). `golangci-lint` v2 is needed for `make lint`.

### The test program

The `rockets` test program comes with the challenge ZIP and is not committed (`data/` is git-ignored).
`make load` runs its **Linux amd64** build inside a container, so put it here:

```
data/
└── linux_amd64/
    └── rockets      # chmod +x data/linux_amd64/rockets
```

The Linux build is used even on macOS, because Docker runs Linux containers (Apple Silicon runs it under emulation).
Everything else works without it; only `make load` needs it.

### Run it

```bash
make env                     # create .env from .env.example (optional; never overwrites an existing .env)
make up                      # Postgres + API on :8088 + Grafana/LGTM on :3000 (migrations run on startup)
make load                    # run the rockets test program against the API
curl localhost:8088/rockets  # see the rockets
make down-v                  # stop and remove the database volume
```

Swagger UI: <http://localhost:8088/swagger/index.html>
Grafana: <http://localhost:3000/d/rockets-overview> (no login needed; see [Observability](#observability))

If port 5432 is already taken on your machine, set `POSTGRES_PORT` (and the port in `DATABASE_URL`) in `.env`,
or run `POSTGRES_PORT=5433 make up`.

To run the API outside Docker against the compose database: `make run`.

## API

| Method | Path | Description |
|---|---|---|
| `POST` | `/messages` | Receive a rocket message. `200 {"outcome": "applied" \| "buffered" \| "duplicate" \| "ignored"}`, `400` invalid message, `413` body over 1 MiB, `503` storage unavailable (the sender retries) |
| `GET` | `/rockets?sort=<field>&order=<asc\|desc>` | All launched rockets. `sort`: `channel` (default), `type`, `speed`, `mission`, `status`, `launchedAt` |
| `GET` | `/rockets/{channel}` | One rocket. `404` if unknown or not launched yet |
| `GET` | `/rockets/{channel}/messages?page=<n>&limit=<n>` | Messages received for a launched rocket, in message-number order, with their `state` (`pending`, `applied`, `ignored`), `receivedAt` and `processedAt`. Paginated: `page` defaults to 1, `limit` (messages per page) defaults to and is capped at 100; missing or invalid values use the default. `404` if unknown or not launched yet |
| `GET` | `/swagger/index.html` | API docs |

Example rocket:

```json
{
  "channel": "467cbde6-01a1-5883-b6df-9bb52c2a468d",
  "type": "Thor-Agena",
  "speed": 5500,
  "mission": "SKYLAB",
  "status": "IN_FLIGHT",
  "launchedAt": "2026-12-13T06:42:25.654021466Z",
  "updatedAt": "2026-12-13T06:42:26.609052175Z",
  "lastMessageNumber": 2
}
```

Example message page (`GET /rockets/{channel}/messages?limit=2`):

```json
{
  "metadata": { "page": 1, "pageSize": 2, "totalRecords": 2091, "totalPages": 1046 },
  "data": [
    {
      "messageNumber": 1,
      "messageType": "RocketLaunched",
      "messageTime": "2026-12-13T09:25:22.184570505Z",
      "message": { "type": "New-Shepard", "launchSpeed": 500, "mission": "APOLLO_SOYUZ" },
      "state": "applied",
      "receivedAt": "2026-12-13T09:25:22.1853Z",
      "processedAt": "2026-12-13T09:25:22.1853Z"
    },
    {
      "messageNumber": 2,
      "messageType": "RocketSpeedIncreased",
      "messageTime": "2026-12-13T09:25:22.31Z",
      "message": { "by": 3000 },
      "state": "applied",
      "receivedAt": "2026-12-13T09:25:22.3207Z",
      "processedAt": "2026-12-13T09:25:22.3207Z"
    }
  ]
}
```

A page past the end returns an empty `data` array with the same metadata. The count and the page are read in one
read-only transaction, so `totalRecords` matches the page even while messages arrive.

## Configuration

Configuration comes from environment variables. For local development, create a `.env` from the template and adjust
it:

```bash
make env    # same as: cp .env.example .env (skipped if .env already exists)
```

`.env` is git-ignored and **optional**: every variable has a default (see the table below), so the service, the tests
and CI all run without it. Create it when you need to change something, for example the Postgres port. On startup, `cmd/api` and `cmd/migrate` load it with
[godotenv](https://github.com/joho/godotenv), and variables already set in the environment take precedence.
The Makefile and Docker Compose read the same file, so `POSTGRES_PORT` and `DATABASE_URL` stay consistent across
`make run`, `make migrate-*` and `make up`. Inside Compose, the API container gets its own `DATABASE_URL` pointing at
the `postgres` service; `.env` is not copied into the image.

| Variable | Default | Used by |
|---|---|---|
| `DATABASE_URL` | `postgres://rockets:rockets@localhost:5432/rockets?sslmode=disable` | api, migrate |
| `PORT` | `8088` | api |
| `MIGRATE_ON_START` | `true` | api |
| `LOG_FORMAT` | `json` (`text` also supported) | api, migrate |
| `LOG_LEVEL` | `info` (`debug`, `warn`, `error`) | api, migrate |
| `POSTGRES_PORT` | `5432` | Compose (published port), Makefile |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | empty (telemetry off) | api; Compose sets `http://otel-lgtm:4317` |
| `OTEL_SDK_DISABLED` | `false` | api; `true` turns telemetry off even with an endpoint |
| `OTEL_RESOURCE_ATTRIBUTES` | empty | api; extra resource attributes, e.g. `deployment.environment.name=local` |
| `GRAFANA_PORT` / `OTLP_GRPC_PORT` / `OTLP_HTTP_PORT` | `3000` / `4317` / `4318` | Compose (published ports of `otel-lgtm`) |

## Make targets

| Target | What it does |
|---|---|
| `env` | Create `.env` from `.env.example` if it doesn't exist |
| `up` / `down` / `down-v` / `logs` | Manage the compose stack |
| `run` | Postgres in compose, API with `go run` |
| `load` | Run the rockets test program; pass flags with `ARGS="--max-messages=1000"` |
| `build` / `docker-build` | Build `bin/api` and `bin/migrate`, or the image |
| `test` / `test-race` / `test-shuffle` | All tests; with the race detector; shuffled and run twice |
| `lint` / `fmt` / `vet` | golangci-lint (incl. import order), auto-format, `go vet` + `sqlc vet` |
| `generate` / `docs` / `check-generate` | Regenerate sqlc code / Swagger docs; fail if generated code is stale |
| `migrate-up` / `migrate-down` / `migrate-status` | Run migrations with the standalone `cmd/migrate` |

Migrations also run automatically on API startup (`MIGRATE_ON_START`). In the container both binaries are present:
`docker compose run --rm api /migrate status`.

## Testing

`make test` runs everything. The persistence tests start a real Postgres with
[testcontainers](https://golang.testcontainers.org/), so **Docker must be running**.

- **Domain**: the state machine (every state × event), out-of-order and shuffled delivery produce identical state,
  duplicates, gap buffering, snapshot/restore.
- **Codec**: the captured real payloads, round trips and 19 invalid-message cases.
- **App / HTTP**: use cases and handlers against hand-written fakes.
- **Persistence**: migrations up/down/up, 50 concurrent updates to one rocket, lock timeouts, rollback on error,
  shuffled delivery across transactions, sorting.

CI (GitHub Actions) runs `lint`, `test`, `test-shuffle` and `test-race` as separate jobs.

## Design

Hexagonal architecture with a DDD core. Dependencies point inward only: adapters → usecase → domain.

```
cmd/api, cmd/migrate          entry points: config, logging, wiring
internal/domain/rocket        aggregate, value objects, events, state machine (no infrastructure)
internal/usecase              use cases: Ingester (write), Queries (read)
internal/adapter/codec        message JSON <-> domain events (anti-corruption layer)
internal/adapter/httpapi      gin handlers, DTOs, Swagger docs
internal/adapter/persistence  Postgres store (pgx + sqlc), goose migrations
internal/telemetry            OpenTelemetry setup and the instrumented receiver
internal/logging              slog setup (stdout, plus OpenTelemetry when enabled)
deploy/grafana                Grafana dashboard and its provisioning config
```

**Ports are consumer-defined interfaces.** There is no shared `ports` package: each consumer declares the small
interface it needs (`usecase` declares `rocketStore` and `rocketReader`, `httpapi` declares `receiver` and
`rocketQueries`), and adapters return concrete types. `main` is the only place that knows them all.

**Rocket lifecycle.**

```
AWAITING_LAUNCH ──Launched──▶ IN_FLIGHT ──Exploded──▶ EXPLODED (terminal)
                                │  ▲
                                └──┘ SpeedIncreased / SpeedDecreased / MissionChanged
```

A rocket exists from its first message but stays hidden until launched. Any other transition is invalid.

**Ordering and duplicates.** The `Rocket` aggregate keeps `lastApplied` and a `pending` buffer:

- a message numbered `<= lastApplied`, or already pending, is a duplicate and changes nothing;
- otherwise it is buffered, and every contiguous message from `lastApplied + 1` is applied in order.

So ordering decides *when* an event reaches the state machine, and the state machine decides *whether* it is
allowed. A disallowed event (e.g. a speed change after an explosion) is logged and skipped but still advances
`lastApplied`, so one bad message can never block the rest of a rocket's stream.

**Storage.** Two tables:

- `rockets` holds each rocket's current state and `last_applied`: the read model behind `GET /rockets`.
- `rocket_messages` holds every message received, once (primary key `channel, message_number`), with its `state`:
  `pending` while it waits for an earlier message, then `applied` or `ignored`, plus `received_at` and
  `processed_at`.

Both are written in the same transaction, so they never disagree: replaying a rocket's `rocket_messages` in
message-number order through `rocket.New` and `Record` rebuilds its `rockets` row exactly (a test checks this after
shuffled, duplicated delivery). Messages applied before migration `00002` were not kept, so for rockets that existed
then, the history only starts at the messages that were still pending.

**Concurrency.** Each message is handled synchronously in one short transaction: create the rocket row if missing,
lock it with `SELECT … FOR UPDATE`, restore the aggregate, record the event, save. Messages for the same rocket
serialise on the row lock; different rockets proceed in parallel. A `lock_timeout` of 5s and a 10s request deadline
turn a stuck lock into a `503`, which the sender retries.

**Request flow for `POST /messages`.** Everything between `BEGIN` and `COMMIT` is one transaction:

```
httpapi      decode JSON → rocket.Event (codec), call Receive
   │
usecase      Ingester.Receive → store.Update(channel, fn)
   │
persistence  BEGIN
             ensure the rocket row exists
             SELECT … FOR UPDATE            lock the rocket row
             load its pending rows from rocket_messages
             Restore the aggregate
   │
domain       fn: rocket.Record(event)
               duplicate (≤ lastApplied or already pending)? → no change
               otherwise add it to pending, then apply lastApplied+1, +2, …
               while they are present, in order, through the state machine
   │
persistence  insert the new message as pending if it was buffered
             mark every applied or ignored message (with processed_at)
             save the rocket (state, lastApplied)
             COMMIT                         lock released
   │
httpapi      200 {"outcome": "applied" | "buffered" | "duplicate"}
```

The domain decides what to apply and returns a `Result` listing the applied and ignored events; persistence turns
that into `rocket_messages` rows, and `usecase` logs ignored events. If message 2 is missing, messages 3, 4 and 5 are
stored as `pending` and each return `buffered`; when 2 arrives, its request applies 2–5 in order, marks all four
`applied` and commits once. A duplicate changes nothing in either table.

## Observability

`make up` also starts [`grafana/otel-lgtm`](https://github.com/grafana/docker-otel-lgtm): an OpenTelemetry
Collector with Grafana, Prometheus (metrics), Tempo (traces) and Loki (logs) in one container. The API sends all
three signals to it over OTLP/gRPC.

- **Dashboard**: <http://localhost:3000/d/rockets-overview> ("Rockets service", provisioned from
  `deploy/grafana/dashboards`). It shows message throughput and **processing time** by outcome, HTTP **response time**
  (p50/p95/p99) and **failure rate** per route, requests by status, and recent warnings and errors.
- **Traces**: every request gets a span from [otelgin](https://pkg.go.dev/go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin),
  with a `rockets.receive` child span carrying the channel, message number, type and outcome. Explore → Tempo.
- **Logs**: `slog` writes to stdout and, through a `slog.NewMultiHandler`, to OpenTelemetry, so logs land in Loki
  with the trace ID attached. `LOG_LEVEL` applies to both.

| Metric | Type | Labels |
|---|---|---|
| `rockets.message.processing.duration` (s) | histogram | `rockets.message.type`, `rockets.outcome` |
| `rockets.messages` | counter | `rockets.message.type`, `rockets.outcome` |
| `http.server.request.duration` (s) | histogram (otelgin) | `http.route`, `http.request.method`, `http.response.status_code` |

`rockets.outcome` is `applied`, `buffered`, `duplicate`, `ignored` or `error`.

Processing metrics come from `telemetry.Receiver`, a decorator around the ingester that satisfies the same
`receiver` interface the HTTP adapter consumes. The domain and `usecase` packages contain no telemetry code.

Telemetry is **off unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set**, so tests and a bare `go run` export nothing. To
send data from `make run` to the compose LGTM stack, set `OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317` (or
your `OTLP_GRPC_PORT`) in `.env`.

## Shortcuts and trade-offs

- **Synchronous processing, no inbox.** At this load one transaction per request is cheap, and a `200` means the
  change is already durable. If load grew, an inbox table plus workers could sit behind the same `receiver`
  interface without touching the domain or HTTP code.
- **A missing message blocks later ones.** Buffered messages wait until the gap is filled. The sender guarantees
  at-least-once delivery, so it will arrive; a "skip the gap after a timeout" policy is a possible extension.
- **Sorting uses `CASE` expressions** because sqlc has no dynamic `ORDER BY`. It is injection-safe (bound
  parameters, whitelisted fields) but can't use indexes; fine for tens of rockets.
- **Message payloads are stored as JSONB** in `rocket_messages`, in the same format the messages arrive in, so the
  same codec reads them back.
- **`rocket_messages` grows by one row per message** (about 40 MB for a full 100,000-message run). A retention or
  archiving policy would be needed for long-running production use.
- **Speed never goes negative**: a decrease larger than the current speed floors at 0.

## Future improvements

### More observability

Metrics, traces and logs are in place (see [Observability](#observability)). The next signals worth adding, to
decide where to optimise:

- **Database spans and pool metrics** with [otelpgx](https://github.com/exaring/otelpgx), to separate time spent
  waiting on the rocket row lock from query time, and to see connection pool saturation.
- **Buffered messages**: a gauge of `pending` messages per rocket, to spot gaps that never get filled.
- **Alerts** on the 5xx failure rate and p95 response time, so regressions are noticed without watching dashboards.

With these we can tell whether rising response times come from lock contention on busy rockets, a saturated
connection pool or slow queries, and so whether to tune the pool, add an inbox with background workers, or change
the schema.

### Paginating the rocket list

`GET /rockets` returns every launched rocket in one response. That is fine for the 20 or so rockets the test program
creates, but the response and the query grow with the number of rockets. It could take the same `page` and `limit`
parameters as `GET /rockets/{channel}/messages` and return the same `metadata` (`page`, `pageSize`, `totalRecords`,
`totalPages`) alongside the rockets.

At larger scale, the `CASE`-based sorting (see [Shortcuts and trade-offs](#shortcuts-and-trade-offs)) would need to
change too: it can't use indexes, so every page would still sort all rockets. Building the `ORDER BY` from the
whitelisted sort field, with an index per sortable column, would let Postgres read only the rows for the requested
page.
