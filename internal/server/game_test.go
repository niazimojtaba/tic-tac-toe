package server

import (
	"net"
	"testing"

	"tic-tac-toe/internal/protocols"
)

func TestCheckWin(t *testing.T) {
	cases := []struct {
		name  string
		board [3][3]string
		want  bool
	}{
		{"empty", [3][3]string{}, false},
		{"row0", [3][3]string{{"X", "X", "X"}, {}, {}}, true},
		{"row1", [3][3]string{{}, {"O", "O", "O"}, {}}, true},
		{"row2", [3][3]string{{}, {}, {"X", "X", "X"}}, true},
		{"col0", [3][3]string{{"X"}, {"X"}, {"X"}}, true},
		{"col2", [3][3]string{{"", "", "O"}, {"", "", "O"}, {"", "", "O"}}, true},
		{"diag main", [3][3]string{{"X", "", ""}, {"", "X", ""}, {"", "", "X"}}, true},
		{"diag anti", [3][3]string{{"", "", "O"}, {"", "O", ""}, {"O", "", ""}}, true},
		{"no win", [3][3]string{{"X", "O", "X"}, {"O", "X", "O"}, {"O", "X", "O"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkWin(&BoardGame{Board: tc.board}); got != tc.want {
				t.Errorf("checkWin = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckDraw(t *testing.T) {
	full := [3][3]string{{"X", "O", "X"}, {"O", "X", "O"}, {"O", "X", "O"}}
	if !checkDraw(&BoardGame{Board: full}) {
		t.Error("expected draw on full board")
	}
	if checkDraw(&BoardGame{Board: [3][3]string{}}) {
		t.Error("empty board should not be a draw")
	}
}


func newTestLobby(t *testing.T) (*Lobby, *Player, *Player) {
	t.Helper()

	// net.Pipe() returns two connected ends.
	// The server writes to serverConn; clientConn is drained so writes don't block.
	serverConn1, clientConn1 := net.Pipe()
	serverConn2, clientConn2 := net.Pipe()

	t.Cleanup(func() {
		serverConn1.Close(); clientConn1.Close()
		serverConn2.Close(); clientConn2.Close()
	})

	drain := func(c net.Conn) {
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := c.Read(buf); err != nil {
					return
				}
			}
		}()
	}
	drain(clientConn1)
	drain(clientConn2)

	p1 := &Player{Token: "p1", Conn: serverConn1, Mark: PLAYER_1_MARK}
	p2 := &Player{Token: "p2", Conn: serverConn2, Mark: PLAYER_2_MARK}
	lobby := &Lobby{
		Game:        &BoardGame{Status: protocols.ONGOING},
		Player_1:    p1,
		Player_2:    p2,
		Turn:        PLAYER_1_MARK,
		MoveChannel: make(chan protocols.Move, 16),
		done:        make(chan struct{}),
	}
	return lobby, p1, p2
}

func TestApplyMove_TurnEnforcement(t *testing.T) {
	gm := NewGameManager()
	lobby, _, _ := newTestLobby(t)

	// P2 tries to move first — should be rejected.
	if gm.applyMove(lobby, protocols.Move{Token: "p2", Row: 0, Col: 0}) {
		t.Error("expected rejection when moving out of turn")
	}
	if lobby.Game.Board[0][0] != "" {
		t.Error("board should be unchanged after rejected move")
	}
}

func TestApplyMove_OccupiedCell(t *testing.T) {
	gm := NewGameManager()
	lobby, _, _ := newTestLobby(t)

	if !gm.applyMove(lobby, protocols.Move{Token: "p1", Row: 0, Col: 0}) {
		t.Fatal("first move should succeed")
	}
	if gm.applyMove(lobby, protocols.Move{Token: "p2", Row: 0, Col: 0}) {
		t.Error("expected rejection for occupied cell")
	}
}

func TestApplyMove_OutOfBounds(t *testing.T) {
	gm := NewGameManager()
	lobby, _, _ := newTestLobby(t)

	if gm.applyMove(lobby, protocols.Move{Token: "p1", Row: 3, Col: 0}) {
		t.Error("expected rejection for out-of-bounds row")
	}
	if gm.applyMove(lobby, protocols.Move{Token: "p1", Row: 0, Col: -1}) {
		t.Error("expected rejection for negative col")
	}
}

func TestApplyMove_WinDetection(t *testing.T) {
	gm := NewGameManager()
	lobby, _, _ := newTestLobby(t)

	// X wins top row; O fills col 1
	moves := []protocols.Move{
		{Token: "p1", Row: 0, Col: 0}, // X
		{Token: "p2", Row: 1, Col: 0}, // O
		{Token: "p1", Row: 0, Col: 1}, // X
		{Token: "p2", Row: 1, Col: 1}, // O
		{Token: "p1", Row: 0, Col: 2}, // X wins
	}
	for _, m := range moves {
		gm.applyMove(lobby, m)
	}
	if lobby.Game.Status != protocols.WINNER {
		t.Errorf("expected winner, got %s", lobby.Game.Status)
	}
	if lobby.Game.Winner != PLAYER_1_MARK {
		t.Errorf("expected X winner, got %s", lobby.Game.Winner)
	}
}

func TestApplyMove_DrawDetection(t *testing.T) {
	gm := NewGameManager()
	lobby, _, _ := newTestLobby(t)

	// X O X / O X X / O X O — no winner, board full
	moves := []protocols.Move{
		{Token: "p1", Row: 0, Col: 0}, // X
		{Token: "p2", Row: 0, Col: 1}, // O
		{Token: "p1", Row: 0, Col: 2}, // X
		{Token: "p2", Row: 1, Col: 0}, // O
		{Token: "p1", Row: 1, Col: 1}, // X
		{Token: "p2", Row: 2, Col: 0}, // O
		{Token: "p1", Row: 1, Col: 2}, // X
		{Token: "p2", Row: 2, Col: 2}, // O
		{Token: "p1", Row: 2, Col: 1}, // X — draw
	}
	for _, m := range moves {
		gm.applyMove(lobby, m)
	}
	if lobby.Game.Status != protocols.DRAW {
		t.Errorf("expected draw, got %s", lobby.Game.Status)
	}
}
