package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"tic-tac-toe/internal/protocols"
)

func main() {
	addr := flag.String("addr", "localhost:8080", "server address")
	token := flag.String("token", "", "unique session token (required)")
	flag.Parse()

	if *token == "" {
		log.Fatalf("client: -token is required (any unique string, e.g. 'alice')")
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	fmt.Println("Moves: row col  (e.g. '0 2')")
	connect(*addr, protocols.Token(*token), sigCh)
}

func connect(address string, token protocols.Token, sigCh <-chan os.Signal) {
	conn, err := dialWithRetry(address, 5)
	if err != nil {
		log.Fatalf("client: cannot connect: %v", err)
	}
	defer conn.Close()

	// One reader per connection — reused for all reads.
	reader := bufio.NewReader(conn)

	if err := protocols.SendMessage(conn, protocols.Message{
		Command: protocols.CommandConnect,
		Data:    protocols.Connect{Token: token},
	}); err != nil {
		log.Fatalf("client: send connect: %v", err)
	}

	var myMark string
	done := make(chan struct{})

	// Read loop: print board state, detect game end.
	go func() {
		defer close(done)
		for {
			msg, err := protocols.ReceiveMessage(reader)
			if err != nil {
				fmt.Println("\n[disconnected from server]")
				return
			}
			switch msg.Command {
			case protocols.CommandWaiting:
				fmt.Println("[waiting for opponent…]")
			case protocols.ConnectOKCommand:
				myMark = msg.Data.(protocols.ConnectOK).Mark
				fmt.Printf("[connected as %s]\n", myMark)
			case protocols.CommandGameState:
				gs := msg.Data.(protocols.GameState)
				printBoard(gs.Board)
				switch gs.Status {
				case protocols.ONGOING:
					if gs.Turn {
						fmt.Print("Your turn > ")
					} else {
						fmt.Println("[waiting for opponent's move…]")
					}
				case protocols.WINNER:
					if gs.Winner == myMark {
						fmt.Println("[YOU WIN!]")
					} else {
						fmt.Println("[you lose]")
					}
					return
				case protocols.DRAW:
					fmt.Println("[draw!]")
					return
				}
			case protocols.CommandGameClosed:
				fmt.Println("[opponent disconnected — game closed]")
				return
			case protocols.CommandError:
				fmt.Printf("[rejected: %s]\n", msg.Data.(protocols.ErrorMsg).Message)
				fmt.Print("Your turn > ")
			}
		}
	}()

	// Write loop: read stdin and send moves.
	go func() {
		stdin := bufio.NewScanner(os.Stdin)
		for stdin.Scan() {
			select {
			case <-done:
				return
			default:
			}
			parts := strings.Fields(stdin.Text())
			if len(parts) != 2 {
				fmt.Println("usage: row col  (e.g. '1 2')")
				continue
			}
			row, err1 := strconv.Atoi(parts[0])
			col, err2 := strconv.Atoi(parts[1])
			if err1 != nil || err2 != nil {
				fmt.Println("row and col must be integers 0–2")
				continue
			}
			if err := protocols.SendMessage(conn, protocols.Message{
				Command: protocols.CommandMove,
				Data:    protocols.Move{Token: token, Row: row, Col: col},
			}); err != nil {
				fmt.Printf("[send error: %v]\n", err)
				return
			}
		}
	}()

	select {
	case <-done:
	case <-sigCh:
		fmt.Println("\n[interrupted]")
	}
}

func dialWithRetry(addr string, attempts int) (net.Conn, error) {
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			time.Sleep(time.Duration(i) * 500 * time.Millisecond)
			fmt.Printf("[retrying connection… attempt %d]\n", i+1)
		}
		conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func printBoard(board [3][3]string) {
	fmt.Println("  0 1 2")
	for r, row := range board {
		fmt.Printf("%d ", r)
		for c, cell := range row {
			if cell == "" {
				cell = "."
			}
			fmt.Print(cell)
			if c < 2 {
				fmt.Print("|")
			}
		}
		fmt.Println()
	}
}
