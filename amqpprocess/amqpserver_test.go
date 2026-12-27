package amqpprocess

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
	"go.pact.im/x/process"
)

const (
	amqpFrameMethod byte = 1
	amqpFrameEnd    byte = 0xCE

	classConnection uint16 = 10
	classChannel    uint16 = 20
	classConfirm    uint16 = 85

	methodConnStart   uint16 = 10
	methodConnStartOk uint16 = 11
	methodConnTune    uint16 = 30
	methodConnTuneOk  uint16 = 31
	methodConnOpen    uint16 = 40
	methodConnOpenOk  uint16 = 41
	methodConnClose   uint16 = 50
	methodConnCloseOk uint16 = 51

	methodChanOpen    uint16 = 10
	methodChanOpenOk  uint16 = 11
	methodChanClose   uint16 = 40
	methodChanCloseOk uint16 = 41

	methodConfirmSelect   uint16 = 10
	methodConfirmSelectOk uint16 = 11
)

// inMemoryAMQPServer serves the minimal AMQP 0-9-1 wire framing needed for
// real *amqp.Connection and *amqp.Channel lifecycle tests over net.Pipe with
// zero real sockets or network I/O.
type inMemoryAMQPServer struct {
	wg sync.WaitGroup
}

func (s *inMemoryAMQPServer) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, server := net.Pipe()
	s.wg.Go(func() {
		defer func() { _ = server.Close() }()
		serveAMQP(server)
	})
	return client, nil
}

func (s *inMemoryAMQPServer) wait() {
	s.wg.Wait()
}

func serveAMQP(conn net.Conn) {
	// Read 8-byte protocol header "AMQP\x00\x00\x09\x01".
	var protoHdr [8]byte
	if _, err := io.ReadFull(conn, protoHdr[:]); err != nil {
		return
	}

	// Send Connection.Start (version 0.9, empty properties, PLAIN, en_US).
	startPayload := []byte{
		0, 9, // major, minor
		0, 0, 0, 0, // empty server-properties table
		0, 0, 0, 5, 'P', 'L', 'A', 'I', 'N', // mechanisms
		0, 0, 0, 5, 'e', 'n', '_', 'U', 'S', // locales
	}
	if err := writeAMQPMethod(conn, 0, classConnection, methodConnStart, startPayload); err != nil {
		return
	}

	for {
		ch, classID, methodID, err := readAMQPMethod(conn)
		if err != nil {
			return
		}
		switch {
		case classID == classConnection && methodID == methodConnStartOk:
			// Send Connection.Tune (channel-max=0, frame-max=131072, heartbeat=0).
			var tune [8]byte
			binary.BigEndian.PutUint32(tune[2:6], 131072)
			if err := writeAMQPMethod(conn, 0, classConnection, methodConnTune, tune[:]); err != nil {
				return
			}
		case classID == classConnection && methodID == methodConnTuneOk:
			// No reply; client sends Connection.Open next.
		case classID == classConnection && methodID == methodConnOpen:
			if err := writeAMQPMethod(conn, 0, classConnection, methodConnOpenOk, []byte{0}); err != nil {
				return
			}
		case classID == classConnection && methodID == methodConnClose:
			_ = writeAMQPMethod(conn, 0, classConnection, methodConnCloseOk, nil)
			return
		case classID == classChannel && methodID == methodChanOpen:
			// Channel.OpenOk carries an empty longstr (4 zero bytes).
			if err := writeAMQPMethod(conn, ch, classChannel, methodChanOpenOk, []byte{0, 0, 0, 0}); err != nil {
				return
			}
		case classID == classChannel && methodID == methodChanClose:
			if err := writeAMQPMethod(conn, ch, classChannel, methodChanCloseOk, nil); err != nil {
				return
			}
		case classID == classConfirm && methodID == methodConfirmSelect:
			if err := writeAMQPMethod(conn, ch, classConfirm, methodConfirmSelectOk, nil); err != nil {
				return
			}
		}
	}
}

func writeAMQPMethod(w io.Writer, channel, classID, methodID uint16, args []byte) error {
	payloadLen := 4 + len(args)
	frame := make([]byte, 7+payloadLen+1)
	frame[0] = amqpFrameMethod
	binary.BigEndian.PutUint16(frame[1:3], channel)
	binary.BigEndian.PutUint32(frame[3:7], uint32(payloadLen))
	binary.BigEndian.PutUint16(frame[7:9], classID)
	binary.BigEndian.PutUint16(frame[9:11], methodID)
	copy(frame[11:11+len(args)], args)
	frame[len(frame)-1] = amqpFrameEnd
	_, err := w.Write(frame)
	return err
}

func readAMQPMethod(r io.Reader) (uint16, uint16, uint16, error) {
	var hdr [7]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, 0, err
	}
	ch := binary.BigEndian.Uint16(hdr[1:3])
	size := binary.BigEndian.Uint32(hdr[3:7])
	buf := make([]byte, size+1)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, 0, 0, err
	}
	if hdr[0] != amqpFrameMethod || size < 4 {
		return ch, 0, 0, nil
	}
	return ch, binary.BigEndian.Uint16(buf[0:2]), binary.BigEndian.Uint16(buf[2:4]), nil
}

func TestEndToEndInMemoryAMQPServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var srv inMemoryAMQPServer
		defer srv.wait()

		conn := &Connection{
			Connector: &Dialer{
				Address: "amqp://guest:guest@[::1]:5672/",
				Config: amqp.Config{
					// Exercise TLSClientConfig.Clone() path (ignored for amqp://).
					TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
				},
				Dial: srv.dial,
			},
			Executor: flaky.Once(),
		}

		pubCh := &Channel{
			Connection: conn,
			Setup:      ConfirmMode,
		}

		sessionReady := make(chan struct{})
		sess := &Session{
			Connection: conn,
			Build: func(_ context.Context, _ *amqp.Channel) (process.Runner, error) {
				return process.RunnerFunc(func(ctx context.Context, cb process.Callback) error {
					close(sessionReady)
					return cb(ctx)
				}), nil
			},
		}

		app := process.Chain(
			conn,
			process.Parallel(pubCh, sess),
		)
		err := app.Run(t.Context(), func(ctx context.Context) error {
			<-sessionReady
			synctest.Wait()

			// Exercise Connection.Channel + ConnHandle.Channel on real *amqp.Connection.
			ephemeral, err := conn.Channel(ctx)
			if err != nil {
				return err
			}
			if err := ephemeral.Close(); err != nil {
				return err
			}

			// Exercise Channel.Acquire + Lease.Channel + Lease.Release on real *amqp.Channel.
			lease, err := pubCh.Acquire(ctx)
			if err != nil {
				return err
			}
			if lease.Channel() == nil {
				return errors.New("nil leased *amqp.Channel")
			}
			lease.Release()
			return nil
		})
		if err != nil {
			t.Fatalf("app.Run() = %v, want nil", err)
		}
	})
}
