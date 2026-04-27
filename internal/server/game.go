package server

import (
	"net"
	"sync"
	"time"

	"tic-tac-toe/internal/protocols"

	"github.com/google/uuid"
)

const (
	ReconnectTimeout = 120 * time.Second

	PLAYER_1_MARK string = "X"
	PLAYER_2_MARK string = "O"
)

type Token string

type Player struct {
	Token   Token
	Conn    net.Conn
	Mark    string
	writeMu sync.Mutex // serialises concurrent writes to Conn
}

func (p *Player) Send(msg protocols.Message) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	protocols.SendMessage(p.Conn, msg) //nolint:errcheck — closed conn is handled by the reader goroutine
}

type BoardGame struct {
	Board  [3][3]string
	Status string
	Winner string
}

type Lobby struct {
	Game             *BoardGame
	Player_1         *Player
	Player_2         *Player
	Turn             string // mark of the player whose turn it is
	ID               uuid.UUID
	reconnectTimeout time.Duration
	mu               sync.Mutex // protects Game and Turn
	MoveChannel      chan protocols.Move
	done             chan struct{} // closed to broadcast game-over or disconnect
	closeOnce        sync.Once
}

type GameManager struct {
	Lobbies   map[uuid.UUID]*Lobby
	Sessions  map[Token]uuid.UUID
	Players   map[Token]*Player
	OpenLobby *Lobby
	mu        sync.Mutex
}

func NewGameManager() *GameManager {
	return &GameManager{
		Lobbies:  make(map[uuid.UUID]*Lobby),
		Sessions: make(map[Token]uuid.UUID),
		Players:  make(map[Token]*Player),
	}
}

func (g *GameManager) removeLobby(lobby *Lobby) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.Lobbies, lobby.ID)
	if lobby.Player_1 != nil {
		delete(g.Sessions, lobby.Player_1.Token)
		delete(g.Players, lobby.Player_1.Token)
	}
	if lobby.Player_2 != nil {
		delete(g.Sessions, lobby.Player_2.Token)
		delete(g.Players, lobby.Player_2.Token)
	}
	if g.OpenLobby != nil && g.OpenLobby.ID == lobby.ID {
		g.OpenLobby = nil
	}
}

// HandleDisconnect is safe to call from multiple goroutines; only the first call takes effect.
func (g *GameManager) HandleDisconnect(lobby *Lobby, disconnected *Player) {
	lobby.closeOnce.Do(func() {
		close(lobby.done)

		// Notify the opponent
		if lobby.Player_2 != nil {
			var opponent *Player
			if disconnected.Mark == PLAYER_1_MARK {
				opponent = lobby.Player_2
			} else {
				opponent = lobby.Player_1
			}
			opponent.Send(protocols.Message{Command: protocols.CommandGameClosed})
		}

		g.removeLobby(lobby)
	})
}

// JoinLobby assigns the connecting player to a lobby, creating one if none is waiting.
// All map mutations happen under g.mu; I/O and goroutine spawning happen after the lock
// is released so a slow client can never stall other connections.
func (g *GameManager) JoinLobby(token Token, conn net.Conn) (*Lobby, *Player) {
	player := &Player{Token: token, Conn: conn}

	g.mu.Lock()
	var lobby *Lobby
	var gameReady bool
	if g.OpenLobby == nil {
		id := uuid.New()
		lobby = &Lobby{
			Game:             &BoardGame{Status: protocols.ONGOING},
			Player_1:         player,
			Turn:             PLAYER_1_MARK,
			ID:               id,
			reconnectTimeout: ReconnectTimeout,
			MoveChannel:      make(chan protocols.Move, 16),
			done:             make(chan struct{}),
		}
		player.Mark = PLAYER_1_MARK
		g.Lobbies[id] = lobby
		g.Players[token] = player
		g.Sessions[token] = id
		g.OpenLobby = lobby
	} else {
		lobby = g.OpenLobby
		player.Mark = PLAYER_2_MARK
		lobby.Player_2 = player
		g.OpenLobby = nil
		g.Players[token] = player
		g.Sessions[token] = lobby.ID
		gameReady = true
	}
	g.mu.Unlock()

	// I/O and goroutine spawning happen outside the lock.
	player.Send(protocols.Message{Command: protocols.ConnectOKCommand, Data: protocols.ConnectOK{Mark: player.Mark}})
	if gameReady {
		go g.RunLobby(lobby.ID)
	} else {
		player.Send(protocols.Message{Command: protocols.CommandWaiting})
	}
	return lobby, player
}

// RunLobby is the single goroutine that owns all game state for one match.
func (g *GameManager) RunLobby(id uuid.UUID) {
	g.mu.Lock()
	lobby, ok := g.Lobbies[id]
	g.mu.Unlock()
	if !ok {
		return
	}

	sendState := func() {
		p1Turn := lobby.Turn == PLAYER_1_MARK
		gs := protocols.GameState{
			Board:  lobby.Game.Board,
			Status: lobby.Game.Status,
			Winner: lobby.Game.Winner,
		}
		gs.Turn = p1Turn
		lobby.Player_1.Send(protocols.Message{Command: protocols.CommandGameState, Data: gs})
		gs.Turn = !p1Turn
		lobby.Player_2.Send(protocols.Message{Command: protocols.CommandGameState, Data: gs})
	}

	sendState() // send initial board (X moves first)

	for {
		select {
		case <-lobby.done:
			return
		case move := <-lobby.MoveChannel:
			if !g.applyMove(lobby, move) {
				continue
			}
			sendState()
			if lobby.Game.Status != protocols.ONGOING {
				// Game ended naturally — close without notifying opponent (they got the final state)
				lobby.closeOnce.Do(func() {
					close(lobby.done)
					g.removeLobby(lobby)
				})
				return
			}
		}
	}
}

// applyMove validates and applies one move. Returns false (and sends error to client) if invalid.
func (g *GameManager) applyMove(lobby *Lobby, move protocols.Move) bool {
	var player *Player
	switch Token(move.Token) {
	case lobby.Player_1.Token:
		player = lobby.Player_1
	case lobby.Player_2.Token:
		player = lobby.Player_2
	default:
		return false
	}

	var errMsg string

	lobby.mu.Lock()
	switch {
	case player.Mark != lobby.Turn:
		errMsg = "not your turn"
	case move.Row < 0 || move.Row > 2 || move.Col < 0 || move.Col > 2:
		errMsg = "position out of bounds"
	case lobby.Game.Board[move.Row][move.Col] != "":
		errMsg = "cell already occupied"
	default:
		lobby.Game.Board[move.Row][move.Col] = player.Mark
		if checkWin(lobby.Game) {
			lobby.Game.Status = protocols.WINNER
			lobby.Game.Winner = player.Mark
		} else if checkDraw(lobby.Game) {
			lobby.Game.Status = protocols.DRAW
		} else {
			lobby.Turn = otherMark(lobby.Turn)
		}
	}
	lobby.mu.Unlock()

	if errMsg != "" {
		player.Send(protocols.Message{Command: protocols.CommandError, Data: protocols.ErrorMsg{Message: errMsg}})
		return false
	}
	return true
}

func otherMark(mark string) string {
	if mark == PLAYER_1_MARK {
		return PLAYER_2_MARK
	}
	return PLAYER_1_MARK
}

func checkWin(game *BoardGame) bool {
	b := game.Board
	for i := 0; i < 3; i++ {
		if b[i][0] != "" && b[i][0] == b[i][1] && b[i][1] == b[i][2] {
			return true
		}
		if b[0][i] != "" && b[0][i] == b[1][i] && b[1][i] == b[2][i] {
			return true
		}
	}
	if b[0][0] != "" && b[0][0] == b[1][1] && b[1][1] == b[2][2] {
		return true
	}
	if b[0][2] != "" && b[0][2] == b[1][1] && b[1][1] == b[2][0] {
		return true
	}
	return false
}

func checkDraw(game *BoardGame) bool {
	for _, row := range game.Board {
		for _, cell := range row {
			if cell == "" {
				return false
			}
		}
	}
	return true
}
