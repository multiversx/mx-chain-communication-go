package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gorilla "github.com/gorilla/websocket"
	"github.com/multiversx/mx-chain-communication-go/testscommon"
	txmock "github.com/multiversx/mx-chain-communication-go/testscommon/transceiver"
	"github.com/multiversx/mx-chain-communication-go/websocket"
	"github.com/multiversx/mx-chain-communication-go/websocket/connection"
	"github.com/multiversx/mx-chain-communication-go/websocket/data"
	"github.com/multiversx/mx-chain-communication-go/websocket/transceiver"
	"github.com/multiversx/mx-chain-core-go/data/outport"
	"github.com/stretchr/testify/require"
)

func createArgs() ArgsWebSocketClient {
	payloadConverter, _ := websocket.NewWebSocketPayloadConverter(&testscommon.MarshallerMock{})
	return ArgsWebSocketClient{
		RetryDurationInSeconds: 1,
		BlockingAckOnError:     false,
		WithAcknowledge:        false,
		URL:                    "ws://localhost:12354",
		PayloadConverter:       payloadConverter,
		Log:                    &testscommon.LoggerMock{},
		PayloadVersion:         1,
	}
}

func TestNewWebSocketServer(t *testing.T) {
	t.Parallel()

	t.Run("should work", func(t *testing.T) {
		args := createArgs()
		ws, err := NewWebSocketClient(args)
		require.NotNil(t, ws)
		require.Nil(t, err)
		require.False(t, ws.IsInterfaceNil())
		t.Cleanup(func() { _ = ws.Close() })
	})

	t.Run("empty url, should return error", func(t *testing.T) {
		args := createArgs()
		args.URL = ""
		ws, err := NewWebSocketClient(args)
		require.Nil(t, ws)
		require.Equal(t, err, data.ErrEmptyUrl)
	})

	t.Run("nil payload converter, should return error", func(t *testing.T) {
		args := createArgs()
		args.PayloadConverter = nil
		ws, err := NewWebSocketClient(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrNilPayloadConverter, err)
	})

	t.Run("zero retry duration in seconds, should return error", func(t *testing.T) {
		args := createArgs()
		args.RetryDurationInSeconds = 0
		ws, err := NewWebSocketClient(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrZeroValueRetryDuration, err)
	})
}

func TestClient_SendAndClose(t *testing.T) {
	args := createArgs()
	args.DropMessagesIfNoConnection = false
	ws, err := NewWebSocketClient(args)
	require.Nil(t, err)

	count := uint64(0)

	wg := &sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		err = ws.Send([]byte("send"), outport.TopicSaveAccounts)
		require.Equal(t, "connection not open", err.Error())
		atomic.AddUint64(&count, 1)
	}()

	_ = ws.Close()
	wg.Wait()
	require.Equal(t, uint64(1), atomic.LoadUint64(&count))
}

func TestClient_Send(t *testing.T) {
	args := createArgs()
	args.DropMessagesIfNoConnection = false
	ws, err := NewWebSocketClient(args)
	require.Nil(t, err)

	count := uint64(0)
	wg := &sync.WaitGroup{}
	wg.Add(1)

	go func() {
		defer wg.Done()
		err = ws.Send([]byte("test"), outport.TopicFinalizedBlock)
		require.Equal(t, "connection not open", err.Error())
		atomic.AddUint64(&count, 1)
	}()

	time.Sleep(2 * time.Second)
	_ = ws.Close()
	wg.Wait()

	require.Equal(t, uint64(1), atomic.LoadUint64(&count))
}

func TestClient_DropMessageIfNoConnection(t *testing.T) {
	args := createArgs()
	args.DropMessagesIfNoConnection = true
	ws, err := NewWebSocketClient(args)
	require.Nil(t, err)

	defer func() {
		_ = ws.Close()
	}()

	err = ws.Send([]byte("test"), "test")
	require.Nil(t, err)
}

type connectedStub struct {
	*testscommon.WebsocketConnectionStub
}

func (s connectedStub) OpenConnectionContext(ctx context.Context, _ string) error {
	return ctx.Err()
}

func TestClient_AckWriteFailureRedialsWhileOldSendAwaitsAck(t *testing.T) {
	args := createArgs()
	tx, err := transceiver.NewTransceiver(transceiver.ArgsTransceiver{
		RetryDurationInSec: 1,
		PayloadConverter:   args.PayloadConverter,
		Log:                args.Log,
		WithAcknowledge:    true,
		AckTimeoutInSec:    1,
	})
	require.NoError(t, err)
	payload, err := args.PayloadConverter.ConstructPayload(&data.WsMessage{
		Type: data.PayloadMessage, WithAcknowledge: true,
	})
	require.NoError(t, err)

	sent := make(chan struct{})
	var reads, writes, closes atomic.Int32
	first := &testscommon.WebsocketConnectionStub{
		ReadMessageCalled: func() (int, []byte, error) {
			<-sent
			if reads.Add(1) > 1 {
				return 0, nil, data.ErrConnectionNotOpen
			}
			return 2, payload, nil
		},
		WriteMessageCalled: func(int, []byte) error {
			if writes.Add(1) == 1 {
				close(sent)
				return nil
			}
			return data.ErrConnectionNotOpen
		},
		CloseCalled: func() error { closes.Add(1); return nil },
	}
	server := testscommon.NewHttpTestEchoHandler()
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	c := &client{
		wsConn:        connectedStub{first},
		transceiver:   tx,
		cancel:        cancel,
		retryDuration: 10 * time.Millisecond,
		url:           "ws" + strings.TrimPrefix(server.URL, "http") + "/echo",
		log:           args.Log,
	}
	go c.run(ctx)
	defer func() { _ = c.Close() }()

	result := make(chan error, 1)
	go func() { result <- c.Send([]byte("first"), "topic") }()
	require.Eventually(t, func() bool { return c.currentConnection().IsOpen() }, time.Second, time.Millisecond)
	replacement := c.currentConnection()
	select {
	case <-result:
		t.Fatal("old send finished before reconnect")
	default:
	}
	require.ErrorIs(t, <-result, data.ErrAckTimeout)
	require.Same(t, replacement, c.currentConnection())
	require.True(t, replacement.IsOpen())
	require.EqualValues(t, 1, reads.Load())
	require.EqualValues(t, 2, writes.Load())
	require.EqualValues(t, 2, closes.Load())
}

func TestClient_ShutdownDuringDialClosesLateConnection(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	peerClosed := make(chan error, 1)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		upgrader := gorilla.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			defer func() { _ = conn.Close() }()
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			_, _, err = conn.ReadMessage()
		}
		peerClosed <- err
	}))
	defer endpoint.Close()
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &client{
		wsConn:        connection.NewWSConnClient(time.Second),
		cancel:        cancel,
		transceiver:   &txmock.WebSocketTransceiverStub{},
		retryDuration: time.Second,
		url:           "ws" + strings.TrimPrefix(endpoint.URL, "http"),
		log:           createArgs().Log,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.run(ctx)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("dial did not reach handshake")
	}
	result := make(chan error, 1)
	go func() { result <- c.Close() }()
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not cancel reconnects")
	}
	finish()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("client shutdown blocked")
	}
	select {
	case err := <-peerClosed:
		require.True(t, gorilla.IsCloseError(err, gorilla.CloseNormalClosure), "peer read: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("socket remained open")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client retry loop survived shutdown")
	}
}
