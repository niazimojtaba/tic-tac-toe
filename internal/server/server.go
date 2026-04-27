package server

import (
	"bufio"
	"context"
	"errors"
	"log"
	"net"
	"time"

	"tic-tac-toe/internal/protocols"
)

type Server struct {
	address string
	games   *GameManager
}

func NewServer(address string) *Server {
	return &Server{
		address: address,
		games:   NewGameManager(),
	}
}

func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.address)
	if err != nil {
		return err
	}
	log.Printf("server: listening on %s", s.address)

	go func() {
		<-ctx.Done()
		ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			log.Printf("server: accept: %v", err)
			continue
		}
		go s.HandleConnection(conn, ctx)
	}
}

func (s *Server) HandleConnection(conn net.Conn, ctx context.Context) {
	defer conn.Close()

	// One reader per connection — reused for all reads so buffered read-ahead is never lost.
	reader := bufio.NewReader(conn)

	// First message must be connect
	msg, err := protocols.ReceiveMessage(reader)
	if err != nil || msg.Command != protocols.CommandConnect {
		return
	}
	token := Token(msg.Data.(protocols.Connect).Token)
	lobby, player := s.games.JoinLobby(token, conn)
	if lobby == nil {
		return
	}

	// Dedicated reader goroutine — blocks on I/O and forwards messages via channel.
	// Closing msgCh signals EOF or any read error.
	msgCh := make(chan protocols.Message, 8)
	go func() {
		defer close(msgCh)
		for {
			m, err := protocols.ReceiveMessage(reader)
			if err != nil {
				return
			}
			msgCh <- m
		}
	}()

	// Inactivity timeout: reset on every received message.
	timeout := time.NewTimer(lobby.reconnectTimeout)
	defer timeout.Stop()

	for {
		select {
		case <-ctx.Done():
			// Server shutting down
			s.games.HandleDisconnect(lobby, player)
			return
		case <-timeout.C:
			log.Printf("server: player %s timed out", player.Token)
			s.games.HandleDisconnect(lobby, player)
			return
		case <-lobby.done:
			// Game ended (win/draw or opponent disconnected)
			return
		case m, ok := <-msgCh:
			if !ok {
				// Client closed connection
				s.games.HandleDisconnect(lobby, player)
				return
			}
			timeout.Reset(lobby.reconnectTimeout)
			if m.Command == protocols.CommandMove {
				move := m.Data.(protocols.Move)
				// Non-blocking send: if game is already over, lobby.done is closed and we exit.
				select {
				case lobby.MoveChannel <- move:
				case <-lobby.done:
					return
				}
			}
		}
	}
}
