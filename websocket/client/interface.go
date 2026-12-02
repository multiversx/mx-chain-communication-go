package client

import (
	"context"

	"github.com/multiversx/mx-chain-communication-go/websocket"
)

// Transceiver defines what a WebSocket transceiver should be able to do
type Transceiver interface {
	Send(payload []byte, topic string, connection websocket.WSConClient) error
	SetPayloadHandler(handler websocket.PayloadHandler) error
	Listen(connection websocket.WSConClient) (closed bool)
	Close() error
}

type outboundConnection interface {
	websocket.WSConClient
	OpenConnectionContext(ctx context.Context, url string) error
}
