package protocols

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
)

type Command string
type Token string

// Client → Server
const (
	CommandConnect Command = "connect"
	CommandMove    Command = "move"
)

// Server → Client
const (
	ConnectOKCommand  Command = "connect_ok"
	CommandWaiting    Command = "waiting"
	CommandGameState  Command = "game_state"
	CommandGameClosed Command = "game_closed"
	CommandError      Command = "error"
)

// GameState status values
const (
	ONGOING string = "ongoing"
	WINNER  string = "winner"
	DRAW    string = "draw"
)

type Message struct {
	Command Command     `json:"command"`
	Data    interface{} `json:"data"`
}

func (m *Message) UnmarshalJSON(b []byte) error {
	var wire struct {
		Command Command         `json:"command"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	m.Command = wire.Command
	if len(wire.Data) == 0 || string(wire.Data) == "null" {
		m.Data = nil
		return nil
	}
	switch wire.Command {
	case CommandConnect:
		var d Connect
		if err := json.Unmarshal(wire.Data, &d); err != nil {
			return err
		}
		m.Data = d
	case CommandMove:
		var d Move
		if err := json.Unmarshal(wire.Data, &d); err != nil {
			return err
		}
		m.Data = d
	case ConnectOKCommand:
		var d ConnectOK
		if err := json.Unmarshal(wire.Data, &d); err != nil {
			return err
		}
		m.Data = d
	case CommandGameState:
		var d GameState
		if err := json.Unmarshal(wire.Data, &d); err != nil {
			return err
		}
		m.Data = d
	case CommandError:
		var d ErrorMsg
		if err := json.Unmarshal(wire.Data, &d); err != nil {
			return err
		}
		m.Data = d
	default:
		m.Data = nil
	}
	return nil
}

type ConnectOK struct {
	Mark string `json:"mark"`
}

type GameState struct {
	Board  [3][3]string `json:"board"`
	Status string       `json:"status"`
	Turn   bool         `json:"turn"`
	Winner string       `json:"winner,omitempty"`
}

type Move struct {
	Token Token `json:"token"`
	Row   int   `json:"row"`
	Col   int   `json:"col"`
}

type Connect struct {
	Token Token `json:"token"`
}

type ErrorMsg struct {
	Message string `json:"message"`
}

func ReceiveMessage(r *bufio.Reader) (Message, error) {
	msg := Message{}
	line, err := r.ReadBytes('\n')
	if err != nil {
		return msg, err
	}
	return msg, json.Unmarshal(line, &msg)
}

func SendMessage(conn net.Conn, msg Message) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(conn, "%s\n", b)
	return err
}
