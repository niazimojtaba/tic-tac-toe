# Architecture & Design Decisions

## High-Level Structure

```
cmd/server/main.go      — entry point: TCP listen, SIGINT shutdown via context
cmd/client/main.go      — entry point: connect, stdin loop, board display

internal/protocols/     — wire format: message types, JSON framing
internal/server/
  server.go             — TCP accept loop, one goroutine per connection
  game.go               — lobby pairing, game loop goroutine, move validation
```

---

## Concurrency Model

```
  ┌─────────────────────────────────────────────────────────────┐
  │  TCP Accept loop (main goroutine of Server.Run)             │
  └─────────────────────────┬───────────────────────────────────┘
                             │ go HandleConnection (one per client)
          ┌──────────────────┴──────────────────┐
          │ HandleConnection  [Player X]         │
          │  ┌──────────────────────────────┐    │
          │  │ reader goroutine             │    │
          │  │  ReceiveMessage(reader)      │    │  msgCh (chan Message, 8)
          │  │  → msgCh                    │────┤
          │  └──────────────────────────────┘    │
          │  select {                            │
          │    <-ctx.Done()  (server shutdown)   │
          │    <-timeout.C  (inactivity)         │
          │    <-lobby.done (game over)          │
          │    <-msgCh      (new message)        │
          │      → lobby.MoveChannel            │
          │  }                                   │
          └──────────────────────────────────────┘
                             │
                             │ (same pattern for Player O)
                             │
          ┌──────────────────▼──────────────────┐
          │ RunLobby goroutine                   │
          │  owns: board, turn, status, winner   │
          │  select {                            │
          │    <-lobby.done  (disconnect/over)   │
          │    <-lobby.MoveChannel               │
          │      → validate → apply → sendState  │
          │  }                                   │
          └──────────────────────────────────────┘
```

### Why this shape?

- **One goroutine per connection** isolates I/O wait from game logic.
- **Reader sub-goroutine** unblocks the `HandleConnection` select from I/O, allowing timeout and shutdown signals to fire even when the client is silent.
- **One goroutine per game** (`RunLobby`) is the sole writer of game state — no shared mutable state across goroutines, no board-level locks needed during reads in the same goroutine.
- **Buffered `MoveChannel`** (capacity 16) decouples the connection goroutine from the game goroutine; back-pressure is bounded and recoverable.

---

## Synchronisation Primitives

| Primitive | Protects | Justification |
|---|---|---|
| `GameManager.mu` | `Lobbies`, `Sessions`, `Players`, `OpenLobby` maps | Multiple `HandleConnection` goroutines pair concurrently |
| `Player.writeMu` | `conn.Write` path | `RunLobby.sendState` and `HandleDisconnect.Send` can both write to the same connection |
| `Lobby.mu` | `Game.Board`, `Game.Status`, `Game.Winner`, `Turn` | `applyMove` writes; lock kept for defensive correctness |
| `Lobby.closeOnce` (`sync.Once`) | `close(lobby.done)` | Guarantees exactly one close regardless of who wins the race |
| `lobby.done` (`chan struct{}`, closed) | Game-over broadcast | Closed channel is always readable — all goroutines watching this lobby unblock at once |

### Lock ordering (no cycle → no deadlock)

```
GameManager.mu  →  Player.writeMu  →  Lobby.mu
```

- `GameManager.mu` is released **before** any `player.Send` call (I/O stays outside the lock).
- `Player.writeMu` is a leaf: nothing inside `Send` acquires another lock.
- `Lobby.mu` is held only in `applyMove`, which is called only from `RunLobby` (single goroutine); the lock is released before `player.Send`.

---

## Network Reliability — Failure Scenarios

### 1. Client disconnects mid-game (TCP RST or FIN)

```
reader goroutine:  ReceiveMessage → EOF → close(msgCh)
HandleConnection:  case m, ok := <-msgCh; ok == false
                   → HandleDisconnect(lobby, disconnectedPlayer)
HandleDisconnect:  closeOnce.Do {
                     close(lobby.done)          // broadcasts to RunLobby + opponent's HandleConnection
                     opponent.Send(game_closed) // writeMu serialises with RunLobby sends
                     removeLobby()              // frees maps
                   }
RunLobby:          <-lobby.done → return        // no goroutine leak
opponent client:   receives game_closed → prints "[opponent disconnected]" → exits
```

**Result:** clean exit for all goroutines, opponent notified, maps freed.

---

### 2. Waiting player disconnects (no opponent yet)

```
reader goroutine:  EOF → close(msgCh)
HandleConnection:  → HandleDisconnect(lobby, player)
HandleDisconnect:  closeOnce.Do {
                     close(lobby.done)
                     lobby.Player_2 == nil → no opponent to notify
                     removeLobby()       // also clears g.OpenLobby
                   }
```

**Result:** the open slot is freed; the next connecting client starts a fresh lobby.

---

### 3. Both clients disconnect simultaneously

Both `HandleConnection` goroutines race to call `HandleDisconnect`:

```
Goroutine A (first):  closeOnce.Do fires   → close(done), notify B, removeLobby
Goroutine B (second): closeOnce.Do is no-op → nothing happens
```

`sync.Once` guarantees exactly one cleanup. The `opponent.Send` in the first call writes to B's already-closed connection — `SendMessage` returns an error that is intentionally ignored (the reader goroutine already detected the close).

---

### 4. Server shutdown (SIGINT / SIGTERM)

```
signal handler: cancel context
Server.Run:     <-ctx.Done() → ln.Close()
HandleConnection (both players): <-ctx.Done() → HandleDisconnect(lobby, player)
```

Both `HandleConnection` goroutines see `ctx.Done()` near-simultaneously. `sync.Once` ensures only one `HandleDisconnect` body runs. The other is a no-op.

Client receives EOF (connection closed by server) → prints `[disconnected from server]`.

---

### 5. Inactivity timeout (120 s)

If a player stops sending messages for 120 seconds:

```
HandleConnection:  timeout.Timer fires → HandleDisconnect(lobby, player)
```

Opponent receives `game_closed`. The timeout resets on every received message (including moves when it is not that player's turn).

---

### 6. Race: game ends exactly as a player disconnects

```
X plays final move → RunLobby calls sendState (final board) → closeOnce.Do closes done
O's connection drops simultaneously → HandleConnection calls HandleDisconnect
HandleDisconnect.closeOnce.Do → no-op (already closed by RunLobby)
```

Both sides exit cleanly. O may or may not have received the final board state before the connection dropped — the TCP send could have already been buffered on the OS side.

---

### 7. Invalid / out-of-turn moves

Server rejects silently and sends an error message back to the offending client; board state is unchanged. The other player is not affected.

```
move arrives at RunLobby.MoveChannel
applyMove:
  case player.Mark != lobby.Turn  → send error "not your turn"
  case row/col out of [0,2]       → send error "position out of bounds"
  case cell != ""                 → send error "cell already occupied"
  → return false, no state change
```

