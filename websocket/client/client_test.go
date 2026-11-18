package client

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multiversx/mx-chain-communication-go/testscommon"
	txmock "github.com/multiversx/mx-chain-communication-go/testscommon/transceiver"
	"github.com/multiversx/mx-chain-communication-go/websocket"
	"github.com/multiversx/mx-chain-communication-go/websocket/data"
	"github.com/multiversx/mx-chain-communication-go/websocket/transceiver"
	"github.com/multiversx/mx-chain-core-go/core/closing"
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
	c := &client{
		wsConn:        first,
		transceiver:   tx,
		safeCloser:    closing.NewSafeChanCloser(),
		retryDuration: 10 * time.Millisecond,
		url:           "ws" + strings.TrimPrefix(server.URL, "http") + "/echo",
		log:           args.Log,
	}
	c.start()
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
	started := make(chan struct{})
	finish := make(chan struct{})
	closed := make(chan struct{}, 2)
	conn := &testscommon.WebsocketConnectionStub{
		OpenConnectionCalled: func(string) error {
			close(started)
			<-finish
			return nil
		},
		CloseCalled: func() error { closed <- struct{}{}; return nil },
	}
	c := &client{
		wsConn:        conn,
		safeCloser:    closing.NewSafeChanCloser(),
		transceiver:   &txmock.WebSocketTransceiverStub{},
		retryDuration: time.Second,
		log:           createArgs().Log,
	}
	c.start()
	<-started
	err := c.Close()
	close(finish)
	require.NoError(t, err)
	for range 2 {
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("connection returned by dial survived shutdown")
		}
	}
}
