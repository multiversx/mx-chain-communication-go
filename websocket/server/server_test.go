package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gorilla "github.com/gorilla/websocket"
	"github.com/multiversx/mx-chain-communication-go/testscommon"
	"github.com/multiversx/mx-chain-communication-go/websocket"
	"github.com/multiversx/mx-chain-communication-go/websocket/data"
	"github.com/stretchr/testify/require"
)

func createArgs() ArgsWebSocketServer {
	payloadConverter, _ := websocket.NewWebSocketPayloadConverter(&testscommon.MarshallerMock{})
	return ArgsWebSocketServer{
		RetryDurationInSeconds: 1,
		BlockingAckOnError:     false,
		WithAcknowledge:        false,
		URL:                    "url",
		PayloadConverter:       payloadConverter,
		Log:                    &testscommon.LoggerMock{},
		PayloadVersion:         1,
	}
}

func TestNewWebSocketsServer(t *testing.T) {
	t.Parallel()

	t.Run("should work", func(t *testing.T) {
		args := createArgs()
		ws, err := NewWebSocketServer(args)
		require.NotNil(t, ws)
		require.Nil(t, err)
		require.False(t, ws.IsInterfaceNil())
	})

	t.Run("empty url, should return error", func(t *testing.T) {
		args := createArgs()
		args.URL = ""
		ws, err := NewWebSocketServer(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrEmptyUrl, err)
	})

	t.Run("nil payload converter, should return error", func(t *testing.T) {
		args := createArgs()
		args.PayloadConverter = nil
		ws, err := NewWebSocketServer(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrNilPayloadConverter, err)
	})

	t.Run("zero retry duration in seconds, should return error", func(t *testing.T) {
		args := createArgs()
		args.RetryDurationInSeconds = 0
		ws, err := NewWebSocketServer(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrZeroValueRetryDuration, err)
	})

	t.Run("with acknowledge and zero ack timeout in seconds, should return error", func(t *testing.T) {
		args := createArgs()
		args.WithAcknowledge = true
		args.AckTimeoutInSeconds = 0
		ws, err := NewWebSocketServer(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrZeroValueAckTimeout, err)
	})

	t.Run("without acknowledge and zero ack timeout in seconds, should work", func(t *testing.T) {
		args := createArgs()
		args.WithAcknowledge = false
		args.AckTimeoutInSeconds = 0
		ws, err := NewWebSocketServer(args)
		require.NotNil(t, ws)
		require.Nil(t, err)
	})

	t.Run("with acknowledge and non-zero ack timeout in seconds, should work", func(t *testing.T) {
		args := createArgs()
		args.WithAcknowledge = true
		args.AckTimeoutInSeconds = 1
		ws, err := NewWebSocketServer(args)
		require.NotNil(t, ws)
		require.Nil(t, err)
	})
}

func TestServer_ListenAndClose(t *testing.T) {
	count := uint64(0)
	wg := sync.WaitGroup{}
	wg.Add(1)

	args := createArgs()
	args.URL = "localhost:9211"
	args.Log = &testscommon.LoggerStub{
		InfoCalled: func(message string, args ...interface{}) {
			if message == "server was closed" {
				atomic.AddUint64(&count, 1)
				wg.Done()
			}
		},
	}
	wsServer, _ := NewWebSocketServer(args)

	_ = wsServer.Close()
	wg.Wait()
	require.Equal(t, uint64(1), atomic.LoadUint64(&count))
}

func TestServer_ListenAndRegisterPayloadHandlerAndClose(t *testing.T) {
	wg := sync.WaitGroup{}
	wg.Add(1)

	args := createArgs()
	args.Log = &testscommon.LoggerStub{
		InfoCalled: func(message string, args ...interface{}) {
			if message == "server was closed" {
				wg.Done()
			}
		},
	}

	args.URL = "localhost:9211"
	wsServer, _ := NewWebSocketServer(args)

	_ = wsServer.SetPayloadHandler(&testscommon.PayloadHandlerStub{})
	wsServer.connectionHandler(&testscommon.WebsocketConnectionStub{
		ReadMessageCalled: func() (messageType int, payload []byte, err error) {
			return 0, nil, errors.New("local error")
		},
	})

	_ = wsServer.Close()
	wg.Wait()
}

func TestServer_DropMessageInCaseOfNoConnection(t *testing.T) {
	args := createArgs()
	args.DropMessagesIfNoConnection = true
	args.URL = "localhost:9211"
	wsServer, _ := NewWebSocketServer(args)

	defer func() {
		_ = wsServer.Close()
	}()

	err := wsServer.Send([]byte("test"), "test")
	require.Nil(t, err)
}

func TestServer_SendReturnsErrorIfNoConnection(t *testing.T) {
	args := createArgs()
	args.DropMessagesIfNoConnection = false
	args.URL = "localhost:9211"
	wsServer, _ := NewWebSocketServer(args)

	defer func() {
		_ = wsServer.Close()
	}()

	err := wsServer.Send([]byte("test"), "test")
	require.Equal(t, data.ErrNoClientsConnected, err)
}

func TestServer_RemovesConnectionAfterAckWriteFailure(t *testing.T) {
	args := createArgs()
	s := &server{
		log:                 args.Log,
		retryDuration:       time.Second,
		transceiversAndConn: newTransceiversAndConnHolder(),
		payloadConverter:    args.PayloadConverter,
		payloadHandler:      &testscommon.PayloadHandlerStub{},
	}
	payload, err := args.PayloadConverter.ConstructPayload(&data.WsMessage{
		Type: data.PayloadMessage, WithAcknowledge: true,
	})
	require.NoError(t, err)
	closed := make(chan struct{})
	var reads, writes atomic.Int32
	s.connectionHandler(&testscommon.WebsocketConnectionStub{
		ReadMessageCalled: func() (int, []byte, error) {
			if reads.Add(1) > 1 {
				return 0, nil, data.ErrConnectionNotOpen
			}
			return 2, payload, nil
		},
		WriteMessageCalled: func(int, []byte) error {
			if writes.Add(1) == 1 {
				return io.ErrClosedPipe
			}
			return nil
		},
		CloseCalled: func() error { close(closed); return nil },
	})
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not release the connection after failed ack")
	}
	require.EqualValues(t, 1, reads.Load())
	require.EqualValues(t, 1, writes.Load())
	require.Empty(t, s.transceiversAndConn.getAll())
}

func TestServer_ConcurrentUpgradesKeepRegisteredHandler(t *testing.T) {
	args := createArgs()
	var processed atomic.Int32
	handler := &testscommon.PayloadHandlerStub{ProcessPayloadCalled: func([]byte, string, uint32) error {
		processed.Add(1)
		return nil
	}}
	s := &server{
		log:                 &testscommon.LoggerStub{},
		retryDuration:       time.Second,
		transceiversAndConn: newTransceiversAndConnHolder(),
		payloadConverter:    args.PayloadConverter,
		payloadHandler:      handler,
	}
	endpoint := httptest.NewServer(s.newHTTPServer("", data.WSRoute).Handler)
	defer endpoint.Close()
	url := "ws" + strings.TrimPrefix(endpoint.URL, "http") + data.WSRoute
	const numClients = 8
	clients := make([]*gorilla.Conn, numClients)
	errs := make([]error, numClients)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range clients {
		wg.Go(func() {
			<-start
			errs[i] = s.SetPayloadHandler(handler)
			if errs[i] == nil {
				clients[i], _, errs[i] = gorilla.DefaultDialer.Dial(url, http.Header{"Origin": {"https://other.example"}})
			}
		})
	}
	close(start)
	wg.Wait()
	for _, conn := range clients {
		if conn != nil {
			t.Cleanup(func() { _ = conn.Close() })
		}
	}
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool { return len(s.transceiversAndConn.getAll()) == numClients }, 2*time.Second, time.Millisecond)
	require.NoError(t, s.SetPayloadHandler(&testscommon.PayloadHandlerStub{}))

	payload, err := args.PayloadConverter.ConstructPayload(&data.WsMessage{Type: data.PayloadMessage, WithAcknowledge: true})
	require.NoError(t, err)
	for _, conn := range clients {
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
		require.NoError(t, conn.WriteMessage(gorilla.BinaryMessage, payload))
		_, ack, err := conn.ReadMessage()
		require.NoError(t, err)
		msg, err := args.PayloadConverter.ExtractWsMessage(ack)
		require.NoError(t, err)
		require.EqualValues(t, data.AckMessage, msg.Type)
	}
	require.EqualValues(t, numClients, processed.Load())
}

func TestServer_CloseAllowsHandlerRegistrationDuringCallback(t *testing.T) {
	s := &server{
		httpServer:          &testscommon.HttpServerStub{},
		transceiversAndConn: newTransceiversAndConnHolder(),
		log:                 &testscommon.LoggerStub{},
	}
	replacement := &testscommon.PayloadHandlerStub{}
	expected := errors.New("handler close")
	require.NoError(t, s.SetPayloadHandler(&testscommon.PayloadHandlerStub{CloseCalled: func() error {
		if err := s.SetPayloadHandler(replacement); err != nil {
			return err
		}
		return expected
	}}))
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, expected)
	case <-time.After(2 * time.Second):
		t.Fatal("registration blocked during handler close")
	}
	require.Same(t, replacement, s.currentPayloadHandler())
}

func newShutdownTestServer() *server {
	args := createArgs()
	return &server{
		httpServer:          &testscommon.HttpServerStub{},
		transceiversAndConn: newTransceiversAndConnHolder(),
		log:                 args.Log,
		payloadHandler:      &testscommon.PayloadHandlerStub{},
		payloadConverter:    args.PayloadConverter,
		retryDuration:       time.Second,
	}
}

func TestServer_RejectsNilHandlerAndRetainsPreviousHandler(t *testing.T) {
	s := newShutdownTestServer()
	expected := errors.New("handler closed")
	handler := &testscommon.PayloadHandlerStub{CloseCalled: func() error { return expected }}
	require.NoError(t, s.SetPayloadHandler(handler))
	require.ErrorIs(t, s.SetPayloadHandler(nil), data.ErrNilPayloadProcessor)
	require.ErrorIs(t, s.SetPayloadHandler((*testscommon.PayloadHandlerStub)(nil)), data.ErrNilPayloadProcessor)
	require.ErrorIs(t, s.Close(), expected)
}

func TestServer_ReleasesUnregisteredSocket(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*testing.T, *server)
	}{
		{"registration after shutdown", func(t *testing.T, s *server) { require.NoError(t, s.Close()) }},
		{"invalid transceiver", func(_ *testing.T, s *server) { s.retryDuration = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShutdownTestServer()
			tc.prepare(t, s)
			release := make(chan struct{})
			defer close(release)
			var closes atomic.Int32
			s.connectionHandler(&testscommon.WebsocketConnectionStub{
				CloseCalled:       func() error { closes.Add(1); return nil },
				ReadMessageCalled: func() (int, []byte, error) { <-release; return 0, nil, io.EOF },
			})
			require.EqualValues(t, 1, closes.Load())
			require.Empty(t, s.transceiversAndConn.getAll())
		})
	}
}

func TestServer_ShutdownOwnsRegisteredConnections(t *testing.T) {
	s := newShutdownTestServer()
	release := make(chan struct{})
	defer close(release)
	var closes atomic.Int32
	s.connectionHandler(&testscommon.WebsocketConnectionStub{
		CloseCalled:       func() error { closes.Add(1); return nil },
		ReadMessageCalled: func() (int, []byte, error) { <-release; return 0, nil, io.EOF },
	})
	require.NoError(t, s.Close())
	require.EqualValues(t, 1, closes.Load())
	require.False(t, s.transceiversAndConn.remove(""))
	require.Empty(t, s.transceiversAndConn.getAll())
}
