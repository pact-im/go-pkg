// Package server provides a minimal in-memory RESP server for testing
// respprocess packages without external processes or real sockets.
package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"go.pact.im/x/process"
)

// New returns a [process.Runner] that accepts connections on lis and serves
// each connection using [Serve], closing lis and waiting for active connection
// handlers to finish on shutdown.
func New(lis net.Listener) process.Runner {
	var (
		closed atomic.Bool
		wg     sync.WaitGroup
	)

	return process.Leaf(
		func(_ context.Context) error {
			for {
				conn, err := lis.Accept()
				if err != nil {
					wg.Wait()
					if closed.Load() || errors.Is(err, net.ErrClosed) {
						return nil
					}
					return err
				}

				wg.Go(func() {
					Serve(conn)
				})
			}
		},
		func(_ context.Context) error {
			closed.Store(true)
			err := lis.Close()
			wg.Wait()
			return err
		},
	)
}

// Serve handles a minimal subset of RESP2/RESP3 commands (HELLO, PING,
// CLUSTER, CLIENT) over conn until conn is closed or encounters an I/O error.
func Serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	r := bufio.NewReader(conn)
	for {
		args, err := readCommand(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}

		var reply string
		switch strings.ToUpper(args[0]) {
		case "HELLO":
			if len(args) > 1 && args[1] == "2" {
				reply = "*2\r\n+proto\r\n:2\r\n"
			} else {
				reply = "%1\r\n+proto\r\n:3\r\n"
			}
		case "PING":
			reply = "+PONG\r\n"
		case "CLUSTER":
			reply = "-ERR This instance has cluster support disabled\r\n"
		default:
			reply = "+OK\r\n"
		}

		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}

func readCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for range n {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimSuffix(strings.TrimSuffix(hdr, "\n"), "\r")
		if !strings.HasPrefix(hdr, "$") {
			return nil, errors.New("unexpected RESP bulk header")
		}
		size, err := strconv.Atoi(hdr[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:size]))
	}
	return args, nil
}
