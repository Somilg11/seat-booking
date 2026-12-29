# Cinema Seat Booking

[![CI](https://github.com/Somilg11/seat-booking/actions/workflows/ci.yml/badge.svg)](https://github.com/Somilg11/seat-booking/actions/workflows/ci.yml)

A seat reservation service in Go and Redis that prevents double booking under
high contention.

Choosing a seat places a temporary hold on it, two minutes by default. The user then
confirms the booking or releases the seat. Abandoned holds expire on their own. Every
state change is atomic in Redis, so the guarantee holds across several app instances.

**Features**

- Exactly one winner per seat, tested with 100,000 concurrent attempts
- Self-expiring holds, with no cleanup job
- Only the user who holds a seat can confirm or release it
- Seat map UI with a live countdown
- Health check, graceful shutdown, Docker Compose setup and CI

## The problem

Two users click "Book" on seat A1 at the same instant. Only one should win.

```mermaid
sequenceDiagram
    participant A as User A
    participant S as Seat A1
    participant B as User B
    A->>S: Is it free?
    B->>S: Is it free?
    S-->>A: Yes
    S-->>B: Yes
    A->>S: Write booking
    B->>S: Write booking
    Note over A,B: Both succeed, and the seat is sold twice
```

Without protection, both succeed. The check and the write must be one atomic step.

## Run it

With Docker:

```bash
docker compose up --build
```

Or with Go 1.25+ and a local Redis, from the repository root:

```bash
docker compose up -d redis   # or: redis-server
go run ./cmd
```

Open http://localhost:8080 in two windows to act as two users.

| Variable     | Default          | Meaning                     |
| ------------ | ---------------- | --------------------------- |
| `ADDR`       | `:8080`          | HTTP listen address         |
| `REDIS_ADDR` | `localhost:6379` | Redis address               |
| `HOLD_TTL`   | `2m0s`           | How long a hold lasts       |

## How it works

### Architecture

```mermaid
flowchart LR
    UI["Browser UI"] -->|HTTP and JSON| H["Handler<br/>parsing, status codes"]
    H --> S["Service<br/>validation"]
    S --> I{{"BookingStore interface"}}
    I --> R["RedisStore<br/>used by the server"]
    I --> C["ConcurrentStore<br/>in-memory, used in tests"]
    R -->|Lua scripts| DB[("Redis")]
```

### Booking flow

```mermaid
sequenceDiagram
    actor A as Alice
    actor B as Bob
    participant API as Go API
    participant R as Redis
    A->>API: Hold seat A1
    API->>R: Hold script: SET NX with TTL
    R-->>API: Written
    API-->>A: 201 with session ID
    B->>API: Hold seat A1
    API->>R: Hold script: SET NX with TTL
    R-->>API: Key already exists
    API-->>B: 409 seat is already taken
    A->>API: Confirm session
    API->>R: Confirm script: check owner, remove TTL
    R-->>API: OK
    API-->>A: 200 confirmed
```

### Seat lifecycle

```mermaid
stateDiagram-v2
    [*] --> Available
    Available --> Held: hold
    Held --> Confirmed: confirm
    Held --> Available: release
    Held --> Available: TTL expires
    Confirmed --> [*]
```

### Data model

Redis holds two keys per booking:

| Key                       | Value        | TTL                              |
| ------------------------- | ------------ | -------------------------------- |
| `seat:{movieID}:{seatID}` | booking JSON | set while held, none if confirmed |
| `session:{sessionID}`     | seat key     | same as the seat                 |

- **Hold:** `SET seat NX PX ttl`. `NX` writes only if the key is absent, so Redis
  picks exactly one winner. The session key is written in the same Lua script.
- **Confirm:** a Lua script checks that the seat still belongs to this session and
  user, then rewrites it without a TTL.
- **Release:** the same checks, then both keys are deleted. Confirmed seats are refused.
- **Expiry:** Redis drops the keys when the TTL runs out. No cleanup job is needed.

### Why Lua scripts

With separate commands, a hold can expire between the ownership check and the
write. If another user takes the seat in that gap, the late confirm overwrites
their hold. Redis runs a script without interleaving other commands, which closes
the gap even with several app instances.

### Three stores

`MemoryStore` is the naive version with the race. `ConcurrentStore` fixes it with a
mutex, but only within one process. `RedisStore` moves the atomic step into Redis,
so it holds across processes.

## API

| Method and path                                | Body            | Success |
| ---------------------------------------------- | --------------- | ------- |
| `GET /movies`                                  |                 | 200     |
| `GET /movies/{movieID}/seats`                  |                 | 200, taken seats only |
| `POST /movies/{movieID}/seats/{seatID}/hold`   | `{"user_id":""}` | 201    |
| `PUT /sessions/{sessionID}/confirm`            | `{"user_id":""}` | 200    |
| `DELETE /sessions/{sessionID}`                 | `{"user_id":""}` | 204    |
| `GET /healthz`                                 |                 | 200     |

Errors are `{"error":"..."}` with 400 (bad input), 403 (not your session),
404 (unknown movie, seat or expired session), 409 (seat taken or already confirmed).

## Tests

```bash
go test -race ./...
```

Redis tests are skipped if Redis is not on `localhost:6379`; set `REDIS_ADDR` to
use another one. The main test starts 100,000 goroutines for one seat and requires
exactly one success, with every other attempt rejected as "seat taken".

## Limitations

- No authentication: `user_id` is supplied by the client.
- One hold at a time per user is enforced by the UI, not the server.
- The movie catalog is hard-coded.
- The scripts touch two keys, so Redis Cluster would need hash tags in the key names.
- The UI polls every two seconds rather than receiving pushes.
