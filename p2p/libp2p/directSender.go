package libp2p

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	ggio "github.com/gogo/protobuf/io"
	"github.com/gogo/protobuf/proto"
	pool "github.com/libp2p/go-buffer-pool"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
	pubsubPb "github.com/libp2p/go-libp2p-pubsub/pb"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiversx/mx-chain-core-go/core"
	"github.com/multiversx/mx-chain-core-go/core/check"
	"github.com/whyrusleeping/timecache"

	"github.com/multiversx/mx-chain-communication-go/p2p"
)

var _ p2p.DirectSender = (*directSender)(nil)

const timeSeenMessages = time.Second * 120
const maxMutexes = 10000
const sequenceNumberSize = 8
const directSendWriteTimeout = 5 * time.Second

type directSender struct {
	counter           uint64
	ctx               context.Context
	hostP2P           host.Host
	mutMessageHandler sync.RWMutex
	messageHandler    p2p.MessageHandler
	mutSeenMessages   sync.Mutex
	seenMessages      *timecache.TimeCache
	mutexForPeer      *MutexHolder
	signer            p2p.SignerVerifier
	marshaller        p2p.Marshaller
	log               p2p.Logger
}

// NewDirectSender returns a new instance of direct sender object
func NewDirectSender(
	ctx context.Context,
	h host.Host,
	signer p2p.SignerVerifier,
	marshaller p2p.Marshaller,
	logger p2p.Logger,
) (*directSender, error) {

	if h == nil {
		return nil, p2p.ErrNilHost
	}
	if ctx == nil {
		return nil, p2p.ErrNilContext
	}
	if check.IfNil(signer) {
		return nil, p2p.ErrNilP2PSigner
	}
	if check.IfNil(marshaller) {
		return nil, p2p.ErrNilMarshaller
	}
	if check.IfNil(logger) {
		return nil, p2p.ErrNilLogger
	}

	mutexForPeer, err := NewMutexHolder(maxMutexes)
	if err != nil {
		return nil, err
	}

	ds := &directSender{
		counter:      uint64(time.Now().UnixNano()),
		ctx:          ctx,
		hostP2P:      h,
		seenMessages: timecache.NewTimeCache(timeSeenMessages),
		mutexForPeer: mutexForPeer,
		signer:       signer,
		marshaller:   marshaller,
		log:          logger,
	}

	// wire-up a handler for direct messages
	h.SetStreamHandler(DirectSendID, ds.directStreamHandler)

	return ds, nil
}

// RegisterDirectMessageProcessor registers the handler to be called when a new direct message is received
func (ds *directSender) RegisterDirectMessageProcessor(handler p2p.MessageHandler) error {
	if check.IfNil(handler) {
		return p2p.ErrNilDirectSendMessageHandler
	}

	ds.mutMessageHandler.Lock()
	ds.messageHandler = handler
	ds.mutMessageHandler.Unlock()

	return nil
}

func (ds *directSender) directStreamHandler(s network.Stream) {
	go func() {
		reader := bufio.NewReader(s)
		for {
			msg := &pubsubPb.Message{}

			err := readDirectMessage(reader, msg)
			if err != nil {
				// stream has encountered an error, close this go routine

				if err != io.EOF {
					_ = s.Reset()
					ds.log.Trace("error reading rpc",
						"from", s.Conn().RemotePeer(),
						"error", err.Error(),
					)
				} else {
					// Just be nice. They probably won't read this
					// but it doesn't hurt to send it.
					_ = s.Close()
				}
				return
			}

			err = ds.processReceivedDirectMessage(msg, s.Conn().RemotePeer())
			if err != nil {
				ds.log.Trace("p2p processReceivedDirectMessage", "error", err.Error())
			}
		}
	}()
}

// Allocate large frame buffers as bytes arrive, then release them before the next frame.
func readDirectMessage(reader *bufio.Reader, msg *pubsubPb.Message) error {
	length, err := binary.ReadUvarint(reader)
	if err != nil {
		return err
	}
	if length > uint64(maxSendBuffSize) {
		return io.ErrShortBuffer
	}

	size := int(length)
	if size <= reader.Size() {
		body, err := reader.Peek(size)
		if err != nil {
			if err == io.EOF && len(body) > 0 {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		err = proto.Unmarshal(body, msg)
		_, _ = reader.Discard(len(body))
		return err
	}

	var body []byte
	defer func() { pool.Put(body) }()
	for read := 0; read < size; {
		if read == len(body) {
			next := pool.Get(min(size, max(pool.MinRead, 4*read)))
			copy(next, body)
			pool.Put(body)
			body = next
		}
		n, err := reader.Read(body[read:])
		read += n
		if err != nil && read < size {
			if err == io.EOF && read > 0 {
				return io.ErrUnexpectedEOF
			}
			return err
		}
	}
	return proto.Unmarshal(body, msg)
}

func (ds *directSender) processReceivedDirectMessage(message *pubsubPb.Message, fromConnectedPeer peer.ID) error {
	ds.mutMessageHandler.RLock()
	defer ds.mutMessageHandler.RUnlock()

	if check.IfNil(ds.messageHandler) {
		return p2p.ErrNilDirectSendMessageHandler
	}

	if message == nil {
		return p2p.ErrNilMessage
	}
	if message.Topic == nil {
		return p2p.ErrNilTopic
	}
	if !bytes.Equal(message.GetFrom(), []byte(fromConnectedPeer)) {
		return fmt.Errorf("%w mismatch between From and fromConnectedPeer values", p2p.ErrInvalidValue)
	}
	if message.Key != nil {
		return fmt.Errorf("%w for Key field as the node accepts only nil on this field", p2p.ErrInvalidValue)
	}
	if len(message.Seqno) > sequenceNumberSize {
		return fmt.Errorf("%w for SeqNo field as the node accepts only a maximum %d bytes", p2p.ErrInvalidValue, sequenceNumberSize)
	}
	if ds.checkAndSetSeenMessage(message) {
		return p2p.ErrAlreadySeenMessage
	}
	err := ds.checkSig(message)
	if err != nil {
		return err
	}

	pbMessage := &pubsub.Message{
		Message: message,
	}

	msg, err := NewMessage(pbMessage, ds.marshaller, p2p.Direct)
	if err != nil {
		return err
	}

	_, err = ds.messageHandler.ProcessReceivedMessage(msg, core.PeerID(fromConnectedPeer), ds.messageHandler)
	return err
}

func (ds *directSender) checkAndSetSeenMessage(msg *pubsubPb.Message) bool {
	msgId := string(msg.GetFrom()) + string(msg.GetSeqno())

	ds.mutSeenMessages.Lock()
	defer ds.mutSeenMessages.Unlock()

	if ds.seenMessages.Has(msgId) {
		return true
	}

	ds.seenMessages.Add(msgId)
	return false
}

// NextSequenceNumber returns the next uint64 found in *counter as byte slice
func (ds *directSender) NextSequenceNumber() []byte {
	seqno := make([]byte, sequenceNumberSize)
	newVal := atomic.AddUint64(&ds.counter, 1)
	binary.BigEndian.PutUint64(seqno, newVal)
	return seqno
}

// Send will send a direct message to the connected peer
func (ds *directSender) Send(topic string, buff []byte, peer core.PeerID) error {
	if len(buff) >= maxSendBuffSize {
		return fmt.Errorf("%w, to be sent: %d, maximum: %d", p2p.ErrMessageTooLarge, len(buff), maxSendBuffSize)
	}

	mut := ds.mutexForPeer.Get(string(peer))
	mut.Lock()
	defer mut.Unlock()

	conn, err := ds.getConnection(peer)
	if err != nil {
		return err
	}

	stream, err := ds.getOrCreateStream(conn)
	if err != nil {
		return err
	}

	err = stream.SetWriteDeadline(time.Now().Add(directSendWriteTimeout))
	if err != nil {
		_ = stream.Reset()
		_ = stream.Close()
		return err
	}
	defer func() { _ = stream.SetWriteDeadline(time.Time{}) }() // clear deadline before releasing

	msg, err := ds.createMessage(topic, buff, conn)
	if err != nil {
		return err
	}

	bufw := bufio.NewWriter(stream)
	w := ggio.NewDelimitedWriter(bufw)

	err = w.WriteMsg(msg)
	if err != nil {
		_ = stream.Reset()
		_ = stream.Close()
		return err
	}

	err = bufw.Flush()
	if err != nil {
		_ = stream.Reset()
		_ = stream.Close()
		return err
	}

	return nil
}

func (ds *directSender) getConnection(p core.PeerID) (network.Conn, error) {
	conns := ds.hostP2P.Network().ConnsToPeer(peer.ID(p))
	if len(conns) == 0 {
		return nil, p2p.ErrPeerNotDirectlyConnected
	}

	// return the connection that has the highest number of streams
	lStreams := 0
	var conn network.Conn
	for _, c := range conns {
		length := len(c.GetStreams())
		if length >= lStreams {
			lStreams = length
			conn = c
		}
	}

	return conn, nil
}

func (ds *directSender) getOrCreateStream(conn network.Conn) (network.Stream, error) {
	streams := conn.GetStreams()
	var foundStream network.Stream
	for i := 0; i < len(streams); i++ {
		isExpectedStream := streams[i].Protocol() == DirectSendID
		isSendableStream := streams[i].Stat().Direction == network.DirOutbound

		if isExpectedStream && isSendableStream {
			foundStream = streams[i]
			break
		}
	}

	var err error

	if foundStream == nil {
		ctx, cancel := context.WithTimeout(ds.ctx, directSendWriteTimeout)
		defer cancel()

		foundStream, err = ds.hostP2P.NewStream(ctx, conn.RemotePeer(), DirectSendID)
		if err != nil {
			return nil, err
		}
	}

	return foundStream, nil
}

func (ds *directSender) createMessage(topic string, buff []byte, conn network.Conn) (*pubsubPb.Message, error) {
	seqno := ds.NextSequenceNumber()
	mes := pubsubPb.Message{}
	mes.Data = buff
	mes.Topic = &topic
	mes.From = []byte(conn.LocalPeer())
	mes.Seqno = seqno
	mes.Key = nil

	buff, err := mes.Marshal()
	if err != nil {
		return nil, err
	}

	buff = withSignPrefix(buff)

	mes.Signature, err = ds.signer.Sign(buff)
	if err != nil {
		return nil, err
	}

	return &mes, nil
}

func (ds *directSender) checkSig(message *pubsubPb.Message) error {
	if len(message.Signature) == 0 {
		return nil // TODO will remove this in the future
	}

	copyMessage := *message
	copyMessage.Signature = nil
	copyMessage.Key = nil

	buff, err := copyMessage.Marshal()
	if err != nil {
		return err
	}

	buff = withSignPrefix(buff)

	return ds.signer.Verify(buff, core.PeerID(message.From), message.Signature)
}

func withSignPrefix(bytes []byte) []byte {
	return append([]byte(pubsub.SignPrefix), bytes...)
}

// IsInterfaceNil returns true if there is no value under the interface
func (ds *directSender) IsInterfaceNil() bool {
	return ds == nil
}
