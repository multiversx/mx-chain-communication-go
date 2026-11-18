package server

import (
	"sync"

	"github.com/multiversx/mx-chain-communication-go/websocket"
)

type tupleTransceiverAndConn struct {
	transceiver Transceiver
	conn        websocket.WSConClient
}

type transceiversAndConnHolder struct {
	mutex              sync.RWMutex
	transceiverAndConn map[string]tupleTransceiverAndConn
}

// NewTransceiversAndConnHolder will create a new instance of transceiversHolder
func newTransceiversAndConnHolder() *transceiversAndConnHolder {
	return &transceiversAndConnHolder{
		transceiverAndConn: map[string]tupleTransceiverAndConn{},
	}
}

func (th *transceiversAndConnHolder) addTransceiverAndConn(transceiver Transceiver, conn websocket.WSConClient) bool {
	th.mutex.Lock()
	defer th.mutex.Unlock()

	if th.transceiverAndConn == nil {
		return false
	}

	th.transceiverAndConn[conn.GetID()] = tupleTransceiverAndConn{
		transceiver: transceiver,
		conn:        conn,
	}
	return true
}

func (th *transceiversAndConnHolder) remove(id string) bool {
	th.mutex.Lock()
	defer th.mutex.Unlock()

	_, found := th.transceiverAndConn[id]
	delete(th.transceiverAndConn, id)
	return found
}

// getAll will return a map with all the stored transceivers
func (th *transceiversAndConnHolder) getAll() map[string]tupleTransceiverAndConn {
	th.mutex.RLock()
	defer th.mutex.RUnlock()

	transceiversAndConn := make(map[string]tupleTransceiverAndConn)
	for id, tuple := range th.transceiverAndConn {
		transceiversAndConn[id] = tuple
	}

	return transceiversAndConn
}

// takeAll prevents further registrations and hands the connections to shutdown.
func (th *transceiversAndConnHolder) takeAll() map[string]tupleTransceiverAndConn {
	th.mutex.Lock()
	defer th.mutex.Unlock()

	connections := th.transceiverAndConn
	th.transceiverAndConn = nil
	return connections
}
