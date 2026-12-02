package transceiver

import (
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multiversx/mx-chain-core-go/core"
	"github.com/multiversx/mx-chain-core-go/data/outport"
	"github.com/stretchr/testify/require"

	"github.com/multiversx/mx-chain-communication-go/testscommon"
	webSocket "github.com/multiversx/mx-chain-communication-go/websocket"
	"github.com/multiversx/mx-chain-communication-go/websocket/connection"
	"github.com/multiversx/mx-chain-communication-go/websocket/data"
)

func createArgs() ArgsTransceiver {
	payloadConverter, _ := webSocket.NewWebSocketPayloadConverter(&testscommon.MarshallerMock{})
	return ArgsTransceiver{
		BlockingAckOnError: false,
		PayloadConverter:   payloadConverter,
		Log:                &testscommon.LoggerMock{},
		RetryDurationInSec: 1,
		AckTimeoutInSec:    2,
		WithAcknowledge:    false,
	}
}

func TestNewReceiver(t *testing.T) {
	t.Parallel()

	t.Run("should work", func(t *testing.T) {
		args := createArgs()
		ws, err := NewTransceiver(args)
		require.NotNil(t, ws)
		require.Nil(t, err)
	})

	t.Run("empty logger, should return error", func(t *testing.T) {
		args := createArgs()
		args.Log = nil
		ws, err := NewTransceiver(args)
		require.Nil(t, ws)
		require.Equal(t, core.ErrNilLogger, err)
	})

	t.Run("nil payload converter, should return error", func(t *testing.T) {
		args := createArgs()
		args.PayloadConverter = nil
		ws, err := NewTransceiver(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrNilPayloadConverter, err)
	})

	t.Run("zero retry duration in seconds, should return error", func(t *testing.T) {
		args := createArgs()
		args.RetryDurationInSec = 0
		ws, err := NewTransceiver(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrZeroValueRetryDuration, err)
	})
	t.Run("zero acknowledge timeout, should return error", func(t *testing.T) {
		args := createArgs()
		args.AckTimeoutInSec = 0
		args.WithAcknowledge = true
		ws, err := NewTransceiver(args)
		require.Nil(t, ws)
		require.Equal(t, data.ErrZeroValueAckTimeout, err)
	})
}

func TestReceiver_ListenAndClose(t *testing.T) {
	args := createArgs()
	webSocketsReceiver, err := NewTransceiver(args)
	require.Nil(t, err)

	count := uint64(0)
	conn := &testscommon.WebsocketConnectionStub{
		ReadMessageCalled: func() (messageType int, payload []byte, err error) {
			time.Sleep(time.Second)
			if atomic.LoadUint64(&count) == 1 {
				return 0, nil, errors.New("closed")
			}
			return 0, nil, nil
		},
		CloseCalled: func() error {
			atomic.AddUint64(&count, 1)
			return nil
		},
	}
	wg := &sync.WaitGroup{}
	wg.Add(1)

	go func() {
		webSocketsReceiver.Listen(conn)
		atomic.AddUint64(&count, 1)
		wg.Done()
	}()

	_ = webSocketsReceiver.Close()
	_ = conn.Close()
	wg.Wait()

	require.Equal(t, uint64(2), atomic.LoadUint64(&count))
}

func TestReceiver_ListenAndSendAck(t *testing.T) {
	args := createArgs()
	webSocketsReceiver, err := NewTransceiver(args)
	require.Nil(t, err)

	_ = webSocketsReceiver.SetPayloadHandler(&testscommon.PayloadHandlerStub{
		ProcessPayloadCalled: func(_ []byte, _ string, _ uint32) error {
			return nil
		},
	})

	mutex := sync.RWMutex{}
	count := uint64(0)
	conn := &testscommon.WebsocketConnectionStub{
		ReadMessageCalled: func() (int, []byte, error) {
			mutex.Lock()
			time.Sleep(500 * time.Millisecond)
			if count == 2 {
				mutex.Unlock()
				return 0, nil, errors.New("closed")
			}
			count++
			mutex.Unlock()

			preparedPayload, _ := args.PayloadConverter.ConstructPayload(&data.WsMessage{
				Payload:         []byte("something"),
				Topic:           outport.TopicSaveAccounts,
				Counter:         10,
				WithAcknowledge: true,
				Type:            data.PayloadMessage,
			})
			return websocket.BinaryMessage, preparedPayload, nil
		},
		CloseCalled: func() error {
			return nil
		},
		WriteMessageCalled: func(messageType int, d []byte) error {
			return nil
		},
	}

	_ = webSocketsReceiver.Listen(conn)

	_ = webSocketsReceiver.Close()
	_ = conn.Close()

	mutex.RLock()
	require.GreaterOrEqual(t, count, uint64(2))
	mutex.RUnlock()
}

func TestSender_AddConnectionSendAndClose(t *testing.T) {
	args := createArgs()
	args.WithAcknowledge = true
	webSocketTransceiver, _ := NewTransceiver(args)

	ack, err := args.PayloadConverter.ConstructPayload(&data.WsMessage{Counter: 1, Type: data.AckMessage})
	require.NoError(t, err)
	written := make(chan struct{})
	reads := 0
	conn := &testscommon.WebsocketConnectionStub{
		WriteMessageCalled: func(int, []byte) error { close(written); return nil },
		ReadMessageCalled: func() (int, []byte, error) {
			reads++
			switch reads {
			case 1:
				return websocket.BinaryMessage, []byte("0"), nil
			case 2:
				<-written
				return websocket.TextMessage, ack, nil
			default:
				return 0, nil, io.EOF
			}
		},
	}
	done := make(chan struct{})
	go func() { defer close(done); webSocketTransceiver.Listen(conn) }()
	require.NoError(t, webSocketTransceiver.Send([]byte("something"), outport.TopicFinalizedBlock, conn))
	<-done
	require.NoError(t, webSocketTransceiver.Close())
}

func TestSender_AddConnectionSendAndWaitForAckClose(t *testing.T) {
	args := createArgs()
	args.WithAcknowledge = true
	tx, err := NewTransceiver(args)
	require.NoError(t, err)
	written := make(chan struct{})
	conn := &testscommon.WebsocketConnectionStub{
		WriteMessageCalled: func(int, []byte) error { close(written); return nil },
	}
	result := make(chan error, 1)
	go func() { result <- tx.Send([]byte("something"), outport.TopicSaveAccounts, conn) }()
	<-written
	require.NoError(t, tx.Close())
	require.ErrorIs(t, <-result, data.ErrExpectedAckWasNotReceivedOnClose)
}

func TestWsTransceiverWaitForAck(t *testing.T) {
	args := createArgs()
	args.WithAcknowledge = true
	webSocketTransceiver, _ := NewTransceiver(args)

	ch := make(chan struct{})
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go func() {
		err := webSocketTransceiver.waitForAck(ch)
		require.Equal(t, data.ErrExpectedAckWasNotReceivedOnClose, err)
		wg.Done()
	}()

	time.Sleep(time.Second)
	err := webSocketTransceiver.Close()
	require.Nil(t, err)

	wg.Wait()
}

func TestWsTransceiver_SendMessageWaitAcKTimeout(t *testing.T) {
	args := createArgs()
	args.AckTimeoutInSec = 2
	args.WithAcknowledge = true

	webSocketTransceiver, _ := NewTransceiver(args)
	defer func() {
		_ = webSocketTransceiver.Close()
	}()

	closeCalled := false
	conn := &testscommon.WebsocketConnectionStub{
		CloseCalled: func() error {
			closeCalled = true
			return nil
		},
	}

	err := webSocketTransceiver.Send([]byte("message"), outport.TopicSaveBlock, conn)
	require.Equal(t, data.ErrAckTimeout, err)
	require.True(t, closeCalled)
	require.Equal(t, 0, getNumPendingAcks(webSocketTransceiver))
}

func getNumPendingAcks(wt *wsTransceiver) int {
	wt.mutMapAck.Lock()
	defer wt.mutMapAck.Unlock()

	return len(wt.mapAck)
}

func TestWsTransceiver_SendOnWriteErrorShouldCleanAckEntry(t *testing.T) {
	t.Parallel()

	args := createArgs()
	args.WithAcknowledge = true
	webSocketTransceiver, _ := NewTransceiver(args)
	defer func() {
		_ = webSocketTransceiver.Close()
	}()

	expectedErr := errors.New("write: broken pipe")
	conn := &testscommon.WebsocketConnectionStub{
		WriteMessageCalled: func(messageType int, data []byte) error {
			return expectedErr
		},
	}

	err := webSocketTransceiver.Send([]byte("message"), outport.TopicSaveBlock, conn)
	require.Equal(t, expectedErr, err)
	require.Equal(t, 0, getNumPendingAcks(webSocketTransceiver))
}

func TestWsTransceiver_SendWithReceivedAckShouldCleanAckEntry(t *testing.T) {
	t.Parallel()

	args := createArgs()
	args.WithAcknowledge = true
	webSocketTransceiver, _ := NewTransceiver(args)
	defer func() {
		_ = webSocketTransceiver.Close()
	}()

	conn := &testscommon.WebsocketConnectionStub{
		WriteMessageCalled: func(messageType int, data []byte) error {
			go webSocketTransceiver.handleAckMessage(1)
			return nil
		},
	}

	err := webSocketTransceiver.Send([]byte("message"), outport.TopicSaveBlock, conn)
	require.Nil(t, err)
	require.Equal(t, 0, getNumPendingAcks(webSocketTransceiver))
}

func TestWsTransceiver_SendOnWriteErrorShouldCloseConnection(t *testing.T) {
	t.Parallel()

	args := createArgs()
	webSocketTransceiver, _ := NewTransceiver(args)
	defer func() {
		_ = webSocketTransceiver.Close()
	}()

	expectedErr := errors.New("write: broken pipe")
	closeCalled := false
	conn := &testscommon.WebsocketConnectionStub{
		WriteMessageCalled: func(messageType int, data []byte) error {
			return expectedErr
		},
		CloseCalled: func() error {
			closeCalled = true
			return nil
		},
	}

	err := webSocketTransceiver.Send([]byte("message"), outport.TopicFinalizedBlock, conn)
	require.Equal(t, expectedErr, err)
	require.True(t, closeCalled)
}

func TestWsTransceiver_FailedSendKeepsSubsequentDialOpen(t *testing.T) {
	t.Parallel()

	args := createArgs()
	args.WithAcknowledge = true
	tx, err := NewTransceiver(args)
	require.NoError(t, err)
	defer func() { _ = tx.Close() }()

	server := testscommon.NewHttpTestEchoHandler()
	defer server.Close()
	conn := connection.NewWSConnClient(time.Second)
	defer func() { _ = conn.Close() }()

	senderConn := &testscommon.WebsocketConnectionStub{
		WriteMessageCalled: func(messageType int, payload []byte) error {
			writeErr := conn.WriteMessage(messageType, payload)
			require.ErrorIs(t, writeErr, data.ErrConnectionNotOpen)
			require.NoError(t, conn.OpenConnection("ws"+strings.TrimPrefix(server.URL, "http")+"/echo"))
			return writeErr
		},
		CloseCalled: conn.Close,
	}

	err = tx.Send([]byte("message"), outport.TopicFinalizedBlock, senderConn)
	require.ErrorIs(t, err, data.ErrConnectionNotOpen)
	require.Zero(t, getNumPendingAcks(tx))
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("next")))
}

func TestWsTransceiver_SendOnWriteSuccessShouldNotCloseConnection(t *testing.T) {
	t.Parallel()

	args := createArgs()
	webSocketTransceiver, _ := NewTransceiver(args)
	defer func() {
		_ = webSocketTransceiver.Close()
	}()

	closeCalled := false
	conn := &testscommon.WebsocketConnectionStub{
		WriteMessageCalled: func(messageType int, data []byte) error {
			return nil
		},
		CloseCalled: func() error {
			closeCalled = true
			return nil
		},
	}

	err := webSocketTransceiver.Send([]byte("message"), outport.TopicFinalizedBlock, conn)
	require.Nil(t, err)
	require.False(t, closeCalled)
}

func TestWsTransceiver_ListenReturnsTrue(t *testing.T) {
	args := createArgs()
	args.AckTimeoutInSec = 2
	args.WithAcknowledge = true

	webSocketTransceiver, _ := NewTransceiver(args)
	defer func() {
		_ = webSocketTransceiver.Close()
	}()

	count := 0
	conn := &testscommon.WebsocketConnectionStub{
		ReadMessageCalled: func() (messageType int, payload []byte, err error) {
			if count == 2 {
				return 0, nil, errors.New("test error")
			}
			count++

			time.Sleep(100 * time.Millisecond)
			return 0, nil, err
		},
	}

	closed := webSocketTransceiver.Listen(conn)
	require.True(t, closed)
}

func TestTransceiver_HandlerFailureAckPolicy(t *testing.T) {
	for _, blocking := range []bool{true, false} {
		args := createArgs()
		args.BlockingAckOnError = blocking
		tx, err := NewTransceiver(args)
		require.NoError(t, err)
		require.NoError(t, tx.SetPayloadHandler(&testscommon.PayloadHandlerStub{
			ProcessPayloadCalled: func([]byte, string, uint32) error { return errors.New("processing failed") },
		}))
		payload, err := args.PayloadConverter.ConstructPayload(&data.WsMessage{Type: data.PayloadMessage, WithAcknowledge: true, Counter: 12})
		require.NoError(t, err)
		wroteAck := false
		conn := &testscommon.WebsocketConnectionStub{WriteMessageCalled: func(_ int, b []byte) error {
			ack, err := args.PayloadConverter.ExtractWsMessage(b)
			require.NoError(t, err)
			require.EqualValues(t, data.AckMessage, ack.Type)
			require.EqualValues(t, 12, ack.Counter)
			wroteAck = true
			return nil
		}}
		require.NoError(t, tx.verifyPayloadAndSendAckIfNeeded(conn, payload))
		require.Equal(t, !blocking, wroteAck)
	}
}

func TestTransceiver_SkipsAckWithoutClosingListener(t *testing.T) {
	args := createArgs()
	tx, err := NewTransceiver(args)
	require.NoError(t, err)
	conn := &testscommon.WebsocketConnectionStub{WriteMessageCalled: func(int, []byte) error {
		t.Fatal("unexpected ack write")
		return nil
	}}
	for _, msg := range []*data.WsMessage{
		{Type: data.PayloadMessage},
		{Type: 99, WithAcknowledge: true},
	} {
		payload, err := args.PayloadConverter.ConstructPayload(msg)
		require.NoError(t, err)
		require.NoError(t, tx.verifyPayloadAndSendAckIfNeeded(conn, payload))
	}

	converter, err := webSocket.NewWebSocketPayloadConverter(&testscommon.MarshallerMock{Fail: true})
	require.NoError(t, err)
	tx.payloadParser = converter
	require.NoError(t, tx.sendAckIfNeeded(conn, &data.WsMessage{WithAcknowledge: true}))
}
