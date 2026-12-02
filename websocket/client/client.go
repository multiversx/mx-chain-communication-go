package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/multiversx/mx-chain-communication-go/websocket"
	"github.com/multiversx/mx-chain-communication-go/websocket/connection"
	"github.com/multiversx/mx-chain-communication-go/websocket/data"
	"github.com/multiversx/mx-chain-communication-go/websocket/transceiver"
	"github.com/multiversx/mx-chain-core-go/core"
	"github.com/multiversx/mx-chain-core-go/core/check"
)

// ArgsWebSocketClient holds the arguments needed for creating a client
type ArgsWebSocketClient struct {
	RetryDurationInSeconds     int
	AckTimeoutInSeconds        int
	WithAcknowledge            bool
	BlockingAckOnError         bool
	DropMessagesIfNoConnection bool
	URL                        string
	PayloadConverter           websocket.PayloadConverter
	Log                        core.Logger
	PayloadVersion             uint32
}

type client struct {
	url                        string
	retryDuration              time.Duration
	cancel                     context.CancelFunc
	log                        core.Logger
	mutConn                    sync.RWMutex
	wsConn                     outboundConnection
	transceiver                Transceiver
	dropMessagesIfNoConnection bool
}

// NewWebSocketClient will create a new instance of WebSocket client
func NewWebSocketClient(args ArgsWebSocketClient) (*client, error) {
	err := checkArgs(args)
	if err != nil {
		return nil, err
	}

	argsTransceiver := transceiver.ArgsTransceiver{
		PayloadConverter:   args.PayloadConverter,
		Log:                args.Log,
		RetryDurationInSec: args.RetryDurationInSeconds,
		AckTimeoutInSec:    args.AckTimeoutInSeconds,
		BlockingAckOnError: args.BlockingAckOnError,
		WithAcknowledge:    args.WithAcknowledge,
		PayloadVersion:     args.PayloadVersion,
	}
	wsTransceiver, err := transceiver.NewTransceiver(argsTransceiver)
	if err != nil {
		return nil, err
	}

	wsUrl, err := url.Parse(args.URL)
	if err != nil || (wsUrl.Scheme != "ws" && wsUrl.Scheme != "wss") {
		return nil, fmt.Errorf("invalid WebSocket URL: %v", err)
	}

	wsUrl.Path = data.WSRoute

	ctx, cancel := context.WithCancel(context.Background())
	wsClient := &client{
		url:                        wsUrl.String(),
		wsConn:                     connection.NewWSConnClient(time.Duration(args.RetryDurationInSeconds) * time.Second),
		retryDuration:              time.Duration(args.RetryDurationInSeconds) * time.Second,
		cancel:                     cancel,
		transceiver:                wsTransceiver,
		log:                        args.Log,
		dropMessagesIfNoConnection: args.DropMessagesIfNoConnection,
	}

	go wsClient.run(ctx)

	return wsClient, nil
}

func checkArgs(args ArgsWebSocketClient) error {
	if check.IfNil(args.Log) {
		return core.ErrNilLogger
	}
	if check.IfNil(args.PayloadConverter) {
		return data.ErrNilPayloadConverter
	}
	if args.URL == "" {
		return data.ErrEmptyUrl
	}
	if args.RetryDurationInSeconds == 0 {
		return data.ErrZeroValueRetryDuration
	}
	return nil
}

func (c *client) run(ctx context.Context) {
	timer := time.NewTimer(c.retryDuration)
	defer timer.Stop()
	conn := c.currentConnection()
	for {
		err := conn.OpenConnectionContext(ctx, c.url)
		if ctx.Err() != nil {
			return
		}
		if err != nil && !errors.Is(err, data.ErrConnectionAlreadyOpen) {
			c.log.Warn(fmt.Sprintf("c.openConnection(), retrying in %v...", c.retryDuration), "error", err)
		}

		if err == nil {
			if !c.transceiver.Listen(conn) {
				return
			}
			_ = conn.Close()

			// Keep late send timeouts scoped to their original connection.
			conn = connection.NewWSConnClient(c.retryDuration)
			c.mutConn.Lock()
			c.wsConn = conn
			c.mutConn.Unlock()
		}

		timer.Reset(c.retryDuration)
		select {
		case <-timer.C:
		case <-ctx.Done():
			return
		}
	}
}

func (c *client) currentConnection() outboundConnection {
	c.mutConn.RLock()
	defer c.mutConn.RUnlock()

	return c.wsConn
}

// Send will send the provided payload from args
func (c *client) Send(payload []byte, topic string) error {
	conn := c.currentConnection()
	dropMessage := c.dropMessagesIfNoConnection && !conn.IsOpen()
	if dropMessage {
		return nil
	}

	return c.transceiver.Send(payload, topic, conn)
}

// SetPayloadHandler set the payload handler
func (c *client) SetPayloadHandler(handler websocket.PayloadHandler) error {
	return c.transceiver.SetPayloadHandler(handler)
}

// Close will close the component
func (c *client) Close() error {
	c.cancel()

	var lastErr error

	c.log.Info("closing client...")
	err := c.transceiver.Close()
	if err != nil {
		c.log.Warn("client.Close() transceiver", "error", err)
		lastErr = err
	}

	err = c.currentConnection().Close()
	if err != nil {
		c.log.Warn("client.Close() cannot close connection", "error", err)
		lastErr = err
	}

	return lastErr
}

// IsInterfaceNil returns true if there is no value under the interface
func (c *client) IsInterfaceNil() bool {
	return c == nil
}
