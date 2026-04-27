# Networked Tic-Tac-Toe

A TCP-based multiplayer Tic-Tac-Toe server and client written in idiomatic Go.

## Build

```bash
go build -o bin/server ./cmd/server
go build -o bin/client ./cmd/client
```

## Run

**Terminal 1 — start the server:**
```bash
./bin/server -addr :8080
```

**Terminal 2 — first player (gets mark X):**
```bash
./bin/client -addr localhost:8080 -token alice
```

**Terminal 3 — second player (gets mark O):**
```bash
./bin/client -addr localhost:8080 -token bob
```

The `-token` flag is any unique string per session. Once two clients connect they are immediately paired and the game begins.

## Playing

Enter moves as `row col` (0-indexed, space-separated):

```
  0 1 2
0 . . .
1 . . .
2 . . .
```

Examples: `0 0` = top-left, `1 1` = centre, `2 2` = bottom-right.

The server rejects out-of-turn moves, out-of-bounds positions, and already-occupied cells with an error message; the board is not updated.

## Scale

Up to 100 clients (50 simultaneous games) work without configuration changes. Each game pair runs in an isolated goroutine with no shared mutable state across games.

## Tests

```bash
go test -race ./...
```

## Protocol

Newline-delimited JSON over TCP. One JSON object per line.

### Client → Server

```json
{"command":"connect","data":{"token":"<unique-string>"}}
{"command":"move","data":{"token":"<token>","row":1,"col":2}}
```

### Server → Client

```json
{"command":"connect_ok","data":{"mark":"X"}}
{"command":"waiting","data":null}
{"command":"game_state","data":{"board":[[".",".","."],[".",".","."],[".",".","."]],  "status":"ongoing","turn":true}}
{"command":"game_state","data":{"board":[...],"status":"winner","winner":"X","turn":false}}
{"command":"game_state","data":{"board":[...],"status":"draw","turn":false}}
{"command":"game_closed","data":null}
{"command":"error","data":{"message":"not your turn"}}
```

`turn: true` means it is this client's turn to move.

## Architecture

```
cmd/server/main.go     TCP listen, SIGINT graceful shutdown via context
cmd/client/main.go     connect, stdin reader, board renderer

internal/protocols/    Message types and JSON framing (newline-delimited)
internal/server/
  server.go            TCP accept loop; one goroutine per connection
  game.go              Lobby pairing, game loop goroutine, move validation
```

### Concurrency model

- **One goroutine per connection** (`HandleConnection`) owns the TCP read loop.  
  It creates a dedicated inner reader goroutine that blocks on I/O and forwards messages via a buffered channel, so the outer select can also listen for server shutdown, inactivity timeout, and game-over signals — all without busy-waiting.

- **One goroutine per game** (`RunLobby`) owns all mutable game state (board, turn, status).  
  Moves arrive via a buffered channel; the goroutine is the only writer of game state, eliminating the need for locks on reads within the same goroutine.

- **`done chan struct{}`** (closed, not sent) broadcasts game-over to all goroutines watching that lobby — both `HandleConnection` goroutines and `RunLobby`. `sync.Once` ensures the channel is closed exactly once regardless of which goroutine triggers shutdown (game over vs. disconnect vs. server shutdown).

- **Per-player write mutex** (`Player.writeMu`) serialises the rare case where `RunLobby` and a `HandleDisconnect` call might concurrently write to the same TCP connection.

- **`sync.Mutex` on `GameManager`** protects the lobby/session/player maps.  
  Lock ordering: `GameManager.mu` → `Player.writeMu` → `Lobby.mu`. No reverse ordering exists, so deadlock is structurally impossible.

### Why TCP with newline-delimited JSON?

TCP gives a persistent, bidirectional byte stream that matches the stateful nature of an ongoing game. HTTP's request/response model would require polling or WebSockets, adding complexity with no benefit. JSON is human-readable and easy to inspect during debugging; protobuf would be preferable at 10 000+ concurrent games where encoding overhead matters.

### What changes at production scale?

- Persistent game state (Redis) with reconnect tokens for mid-game drop-outs  
- Multiple server instances behind a load balancer (sticky sessions by lobby ID)  
- Structured logging (slog) and OpenTelemetry traces  
- Metrics: active games, move latency, disconnection rate
