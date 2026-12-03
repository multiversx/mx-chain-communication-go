package libp2p

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p-pubsub"
	pubsubPb "github.com/libp2p/go-libp2p-pubsub/pb"
	libp2pCrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiversx/mx-chain-core-go/core"
	"github.com/multiversx/mx-chain-core-go/core/check"
	"github.com/multiversx/mx-chain-storage-go/lrucache"
	"github.com/multiversx/mx-chain-storage-go/types"

	"github.com/multiversx/mx-chain-communication-go/p2p"
	"github.com/multiversx/mx-chain-communication-go/p2p/data"
	"github.com/multiversx/mx-chain-communication-go/p2p/libp2p/disabled"
)

// TODO remove the header size of the message when commit d3c5ecd3a3e884206129d9f2a9a4ddfd5e7c8951 from
// https://github.com/libp2p/go-libp2p-pubsub/pull/189/commits will be part of a new release
var messageHeader = 64 * 1024 // 64kB
var maxSendBuffSize = (1 << 21) - messageHeader

const durationBetweenSends = time.Microsecond * 10
const equivalentMessagesCacheSize = 1000

// ArgMessagesHandler is the DTO struct used to create a new instance of messages handler
type ArgMessagesHandler struct {
	PubSub             PubSub
	DirectSender       p2p.DirectSender
	Throttler          core.Throttler
	OutgoingCLB        ChannelLoadBalancer
	Marshaller         p2p.Marshaller
	ConnMonitor        ConnectionMonitor
	PeersRatingHandler p2p.PeersRatingHandler
	PeerThrottler      DirectMsgThrottlerHandler
	SyncTimer          p2p.SyncTimer
	PeerID             core.PeerID
	NetworkType        p2p.NetworkType
	Logger             p2p.Logger
}

type messagesHandler struct {
	ctx                context.Context
	cancelFunc         context.CancelFunc
	pubSub             PubSub
	directSender       p2p.DirectSender
	throttler          core.Throttler
	peerThrottler      DirectMsgThrottlerHandler
	outgoingCLB        ChannelLoadBalancer
	marshaller         p2p.Marshaller
	connMonitor        ConnectionMonitor
	peersRatingHandler p2p.PeersRatingHandler
	debugger           p2p.Debugger
	mutDebugger        sync.RWMutex
	syncTimer          p2p.SyncTimer
	peerID             core.PeerID
	networkType        p2p.NetworkType
	log                p2p.Logger

	mutTopics          sync.RWMutex
	processors         map[string]TopicProcessor
	topics             map[string]PubSubTopic
	subscriptions      map[string]PubSubSubscription
	equivalentMessages map[string]types.Cacher
}

// NewMessagesHandler creates a new instance of messages handler
func NewMessagesHandler(args ArgMessagesHandler) (*messagesHandler, error) {
	err := checkArgMessagesHandler(args)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	handler := &messagesHandler{
		ctx:                ctx,
		cancelFunc:         cancel,
		pubSub:             args.PubSub,
		directSender:       args.DirectSender,
		throttler:          args.Throttler,
		peerThrottler:      args.PeerThrottler,
		outgoingCLB:        args.OutgoingCLB,
		marshaller:         args.Marshaller,
		connMonitor:        args.ConnMonitor,
		peersRatingHandler: args.PeersRatingHandler,
		debugger:           disabled.NewP2PDebugger(),
		syncTimer:          args.SyncTimer,
		peerID:             args.PeerID,
		processors:         make(map[string]TopicProcessor),
		topics:             make(map[string]PubSubTopic),
		subscriptions:      make(map[string]PubSubSubscription),
		equivalentMessages: make(map[string]types.Cacher),
		networkType:        args.NetworkType,
		log:                args.Logger,
	}

	err = handler.directSender.RegisterDirectMessageProcessor(handler)
	if err != nil {
		return nil, err
	}

	go handler.processChannelLoadBalancer(handler.outgoingCLB)

	return handler, nil
}

func checkArgMessagesHandler(args ArgMessagesHandler) error {
	if args.PubSub == nil {
		return p2p.ErrNilPubSub
	}
	if check.IfNil(args.DirectSender) {
		return p2p.ErrNilDirectSender
	}
	if check.IfNil(args.Throttler) {
		return p2p.ErrNilThrottler
	}
	if check.IfNil(args.OutgoingCLB) {
		return p2p.ErrNilChannelLoadBalancer
	}
	if check.IfNil(args.Marshaller) {
		return p2p.ErrNilMarshaller
	}
	if check.IfNil(args.ConnMonitor) {
		return p2p.ErrNilConnectionMonitor
	}
	if check.IfNil(args.PeersRatingHandler) {
		return p2p.ErrNilPeersRatingHandler
	}
	if check.IfNil(args.PeerThrottler) {
		return p2p.ErrNilDirectMsgThrottlerHandler
	}
	if check.IfNil(args.SyncTimer) {
		return p2p.ErrNilSyncTimer
	}
	if check.IfNil(args.Logger) {
		return p2p.ErrNilLogger
	}

	return nil
}

func (handler *messagesHandler) processChannelLoadBalancer(outgoingCLB ChannelLoadBalancer) {
	for {
		select {
		case <-time.After(durationBetweenSends):
		case <-handler.ctx.Done():
			handler.log.Debug("closing messages handler's send from channel load balancer go routine")
			return
		}

		sendableData := outgoingCLB.CollectOneElementFromChannels()
		if sendableData == nil {
			continue
		}

		handler.mutTopics.RLock()
		topic := handler.topics[sendableData.Topic]
		handler.mutTopics.RUnlock()
		if topic == nil {
			errTopic := fmt.Errorf("%w: %s", p2p.ErrNilTopic, sendableData.Topic)
			handler.log.Warn("writing on a topic that the node did not register on - message dropped",
				"network", handler.networkType,
				"topic", sendableData.Topic,
			)
			completeSend(sendableData, errTopic)

			continue
		}

		packedSendableDataBuff, errMarshal := handler.createMessageBytesWithError(sendableData.Buff)
		if errMarshal != nil {
			handler.log.Warn("error sending data", "error", errMarshal)
			completeSend(sendableData, errMarshal)
			continue
		}

		errPublish := handler.publish(topic, sendableData, packedSendableDataBuff)
		completeSend(sendableData, errPublish)
		if errPublish != nil {
			handler.log.Trace("error sending data", "network", handler.networkType, "error", errPublish)
		}
	}
}

func completeSend(sendableData *SendableData, err error) {
	if sendableData.Completion != nil {
		select {
		case sendableData.Completion <- err:
		default:
		}
	}
}

func (handler *messagesHandler) publish(topic PubSubTopic, data *SendableData, packedSendableDataBuff []byte) error {
	options := make([]pubsub.PubOpt, 0, 1)

	if data.Sk != nil {
		options = append(options, pubsub.WithSecretKeyAndPeerId(data.Sk, data.ID))
	}
	if data.Completion != nil {
		options = append(options, pubsub.WithReadiness(pubsub.MinTopicSize(1)))
	}

	publishContext := handler.ctx
	if data.Context != nil {
		publishContext = data.Context
	}

	return topic.Publish(publishContext, packedSendableDataBuff, options...)
}

// Broadcast tries to send a byte buffer onto a topic using the topic name as channel
func (handler *messagesHandler) Broadcast(topic string, buff []byte) {
	handler.BroadcastOnChannel(topic, topic, buff)
}

// BroadcastOnChannel tries to send a byte buffer onto a topic using provided channel
func (handler *messagesHandler) BroadcastOnChannel(channel string, topic string, buff []byte) {
	go func() {
		err := handler.broadcastOnChannelBlocking(channel, topic, buff)
		if err != nil {
			handler.log.Warn("p2p broadcast", "network", handler.networkType, "error", err.Error())
		}
	}()
}

// broadcastOnChannelBlocking tries to send a byte buffer onto a topic using provided channel
// It is a blocking method. It needs to be launched on a go routine
func (handler *messagesHandler) broadcastOnChannelBlocking(channel string, topic string, buff []byte) error {
	err := handler.checkSendableData(buff)
	if err != nil {
		return err
	}

	if !handler.throttler.CanProcess() {
		return p2p.ErrTooManyGoroutines
	}

	handler.throttler.StartProcessing()

	sendable := &SendableData{
		Buff:  buff,
		Topic: topic,
		ID:    peer.ID(handler.peerID),
	}
	handler.outgoingCLB.GetChannelOrDefault(channel) <- sendable
	handler.throttler.EndProcessing()
	return nil
}

// broadcastOnChannelSync queues one broadcast on the named channel and waits
// until the local pubsub Publish call has completed. Calls made serially on the
// same channel are therefore published in the same order.
func (handler *messagesHandler) broadcastOnChannelSync(ctx context.Context, channel string, topic string, buff []byte) error {
	if ctx == nil {
		return p2p.ErrNilContext
	}

	err := handler.checkSendableData(buff)
	if err != nil {
		return err
	}

	if !handler.throttler.CanProcess() {
		return p2p.ErrTooManyGoroutines
	}

	handler.throttler.StartProcessing()
	defer handler.throttler.EndProcessing()

	completion := make(chan error, 1)
	sendable := &SendableData{
		Buff:       buff,
		Topic:      topic,
		ID:         peer.ID(handler.peerID),
		Context:    ctx,
		Completion: completion,
	}

	select {
	case handler.outgoingCLB.GetChannelOrDefault(channel) <- sendable:
	case <-ctx.Done():
		return ctx.Err()
	case <-handler.ctx.Done():
		return handler.ctx.Err()
	}

	select {
	case err = <-completion:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-handler.ctx.Done():
		return handler.ctx.Err()
	}
}

// BroadcastUsingPrivateKey tries to send a byte buffer onto a topic using the topic name as channel
func (handler *messagesHandler) BroadcastUsingPrivateKey(
	topic string,
	buff []byte,
	pid core.PeerID,
	skBytes []byte,
) {
	handler.BroadcastOnChannelUsingPrivateKey(topic, topic, buff, pid, skBytes)
}

// BroadcastOnChannelUsingPrivateKey tries to send a byte buffer onto a topic using provided channel
func (handler *messagesHandler) BroadcastOnChannelUsingPrivateKey(
	channel string,
	topic string,
	buff []byte,
	pid core.PeerID,
	skBytes []byte,
) {
	go func() {
		err := handler.broadcastOnChannelBlockingUsingPrivateKey(channel, topic, buff, pid, skBytes)
		if err != nil {
			handler.log.Warn("p2p broadcast using private key", "network", handler.networkType, "error", err.Error())
		}
	}()
}

// broadcastOnChannelBlockingUsingPrivateKey tries to send a byte buffer onto a topic using provided channel
// It is a blocking method. It needs to be launched on a go routine
func (handler *messagesHandler) broadcastOnChannelBlockingUsingPrivateKey(
	channel string,
	topic string,
	buff []byte,
	pid core.PeerID,
	skBytes []byte,
) error {
	id := peer.ID(pid)
	sk, err := libp2pCrypto.UnmarshalSecp256k1PrivateKey(skBytes)
	if err != nil {
		return err
	}

	err = handler.checkSendableData(buff)
	if err != nil {
		return err
	}

	if !handler.throttler.CanProcess() {
		return p2p.ErrTooManyGoroutines
	}

	handler.throttler.StartProcessing()

	sendable := &SendableData{
		Buff:  buff,
		Topic: topic,
		Sk:    sk,
		ID:    id,
	}
	handler.outgoingCLB.GetChannelOrDefault(channel) <- sendable
	handler.throttler.EndProcessing()
	return nil
}

func (handler *messagesHandler) checkSendableData(buff []byte) error {
	if len(buff) > maxSendBuffSize {
		return fmt.Errorf("%w, to be sent: %d, maximum: %d", p2p.ErrMessageTooLarge, len(buff), maxSendBuffSize)
	}
	if len(buff) == 0 {
		return p2p.ErrEmptyBufferToSend
	}

	return nil
}

// RegisterMessageProcessor registers a message process on a topic. The function allows registering multiple handlers
// on a topic. Each handler should be associated with a new identifier on the same topic. Using same identifier on different
// topics is allowed. The order of handler calling on a particular topic is not deterministic.
func (handler *messagesHandler) RegisterMessageProcessor(topic string, identifier string, msgProcessor p2p.MessageProcessor) error {
	if check.IfNil(msgProcessor) {
		return fmt.Errorf("%w when calling messagesHandler.RegisterMessageProcessor for topic %s",
			p2p.ErrNilValidator, topic)
	}

	handler.mutTopics.Lock()
	defer handler.mutTopics.Unlock()

	topicProcs := handler.processors[topic]
	if topicProcs == nil {
		topicProcs = newTopicProcessors()

		err := handler.pubSub.RegisterTopicValidator(topic, handler.pubsubCallback(topicProcs, topic))
		if err != nil {
			return err
		}

		cache, err := lrucache.NewCache(equivalentMessagesCacheSize)
		if err != nil {
			return err
		}

		handler.processors[topic] = topicProcs
		handler.equivalentMessages[topic] = cache
	}

	err := topicProcs.AddTopicProcessor(identifier, msgProcessor)
	if err != nil {
		return fmt.Errorf("%w, topic %s", err, topic)
	}

	return nil
}

func (handler *messagesHandler) pubsubCallback(topicProcs TopicProcessor, topic string) pubsub.ValidatorEx {
	return func(ctx context.Context, pid peer.ID, message *pubsub.Message) pubsub.ValidationResult {
		fromConnectedPeer := core.PeerID(pid)
		msg, err := handler.transformAndCheckMessage(message, fromConnectedPeer, topic)
		if err != nil {
			handler.log.Trace("p2p validator - new message", "error", err.Error(), "topic", topic)
			return pubsub.ValidationReject
		}

		identifiers, msgProcessors := topicProcs.GetList()
		validationResult := pubsub.ValidationIgnore
		var msgId []byte
		for index, msgProc := range msgProcessors {
			processorMsgID, processErr := msgProc.ProcessReceivedMessage(msg, fromConnectedPeer, handler)
			err = processErr
			if err != nil {
				if errors.Is(err, p2p.ErrMessageShouldBeIgnored) {
					continue
				}

				handler.log.Trace("p2p validator",
					"network", handler.networkType,
					"error", err.Error(),
					"topic", topic,
					"originator", p2p.MessageOriginatorPid(msg),
					"from connected peer", p2p.PeerIdToShortString(fromConnectedPeer),
					"seq no", sequenceForLog(msg.SeqNo()),
					"topic identifier", identifiers[index],
				)
				validationResult = pubsub.ValidationReject
				continue
			}

			if validationResult != pubsub.ValidationReject {
				validationResult = pubsub.ValidationAccept
			}
			msgId = processorMsgID
		}

		handler.processDebugMessage(topic, fromConnectedPeer, uint64(len(message.Data)), validationResult == pubsub.ValidationReject)

		if validationResult == pubsub.ValidationAccept && !handler.isEquivalentMessageFirstBroadcast(msgId, topic) {
			return pubsub.ValidationIgnore
		}

		return validationResult
	}
}

func (handler *messagesHandler) isEquivalentMessageFirstBroadcast(messageId []byte, topic string) bool {
	if len(messageId) == 0 {
		return true
	}

	handler.mutTopics.RLock()
	cache, ok := handler.equivalentMessages[topic]
	handler.mutTopics.RUnlock()

	if !ok {
		return true
	}

	has, _ := cache.HasOrAdd(messageId, struct{}{}, 0)
	if has {
		// force LRU cache update
		_, _ = cache.Get(messageId)
	}
	return !has
}

func (handler *messagesHandler) transformAndCheckMessage(pbMsg *pubsub.Message, pid core.PeerID, topic string) (p2p.MessageP2P, error) {
	msg, errUnmarshal := NewMessage(pbMsg, handler.marshaller, p2p.Broadcast)
	if errUnmarshal != nil {
		// this error is so severe that will need to blacklist both the originator and the connected peer as there is
		// no way this node can communicate with them
		handler.blacklistPid(pid, p2p.WrongP2PMessageBlacklistDuration)
		if pbMsg != nil && len(pbMsg.From) > 0 {
			pidFrom := core.PeerID(pbMsg.From)
			handler.blacklistPid(pidFrom, p2p.WrongP2PMessageBlacklistDuration)
		}
		return nil, errUnmarshal
	}

	err := handler.checkMessage(msg, pid, topic)
	if err != nil {
		return nil, err
	}

	return msg, nil
}

func (handler *messagesHandler) checkMessage(msg p2p.MessageP2P, pid core.PeerID, topic string) error {
	err := handler.validateMessageByTimestamp(msg)
	if err != nil {
		// not reprocessing nor re-broadcasting the same message over and over again
		handler.log.Trace("received an invalid message",
			"network", handler.networkType,
			"originator pid", p2p.MessageOriginatorPid(msg),
			"from connected pid", p2p.PeerIdToShortString(pid),
			"sequence", sequenceForLog(msg.SeqNo()),
			"timestamp", msg.Timestamp(),
			"error", err,
		)
		handler.processDebugMessage(topic, pid, uint64(len(msg.Data())), true)

		return err
	}

	return nil
}

func sequenceForLog(seq []byte) string {
	const maxBytes = 16
	if len(seq) > maxBytes {
		return hex.EncodeToString(seq[:maxBytes]) + "..."
	}
	return hex.EncodeToString(seq)
}

func (handler *messagesHandler) blacklistPid(pid core.PeerID, banDuration time.Duration) {
	if handler.connMonitor.PeerDenialEvaluator().IsDenied(pid) {
		return
	}
	if len(pid) == 0 {
		return
	}

	displayID := p2p.PeerIDForLog(pid)
	handler.log.Debug("blacklisted due to incompatible p2p message",
		"pid", displayID,
		"time", banDuration,
	)

	err := handler.connMonitor.PeerDenialEvaluator().UpsertPeerID(pid, banDuration)
	if err != nil {
		handler.log.Warn("error blacklisting peer ID in network messenger",
			"pid", displayID,
			"error", err.Error(),
		)
	}
}

// validateMessageByTimestamp will check that the message time stamp should be in the interval
// (now-pubsubTimeCacheDuration+acceptMessagesInAdvanceDuration, now+acceptMessagesInAdvanceDuration)
func (handler *messagesHandler) validateMessageByTimestamp(msg p2p.MessageP2P) error {
	now := handler.syncTimer.CurrentTime()
	isInFuture := now.Add(acceptMessagesInAdvanceDuration).Unix() < msg.Timestamp()
	if isInFuture {
		return fmt.Errorf("%w, self timestamp %d, message timestamp %d",
			p2p.ErrMessageTooNew, now.Unix(), msg.Timestamp())
	}

	past := now.Unix() - int64(pubsubTimeCacheDuration.Seconds())
	if msg.Timestamp() < past {
		return fmt.Errorf("%w, self timestamp %d, message timestamp %d",
			p2p.ErrMessageTooOld, now.Unix(), msg.Timestamp())
	}

	return nil
}

func (handler *messagesHandler) processDebugMessage(topic string, fromConnectedPeer core.PeerID, size uint64, isRejected bool) {
	handler.mutDebugger.RLock()
	defer handler.mutDebugger.RUnlock()

	if fromConnectedPeer == handler.peerID {
		handler.debugger.AddOutgoingMessage(topic, size, isRejected)
	} else {
		handler.debugger.AddIncomingMessage(topic, size, isRejected)
	}
}

// UnregisterMessageProcessor unregisters a message processes on a topic
func (handler *messagesHandler) UnregisterMessageProcessor(topic string, identifier string) error {
	handler.mutTopics.Lock()
	defer handler.mutTopics.Unlock()

	topicProcs := handler.processors[topic]
	if topicProcs == nil {
		return nil
	}

	err := topicProcs.RemoveTopicProcessor(identifier)
	if err != nil {
		return err
	}

	identifiers, _ := topicProcs.GetList()
	if len(identifiers) == 0 {
		handler.processors[topic] = nil

		return handler.pubSub.UnregisterTopicValidator(topic)
	}

	return nil
}

// UnregisterAllMessageProcessors will unregister all message processors for topics
func (handler *messagesHandler) UnregisterAllMessageProcessors() error {
	handler.mutTopics.Lock()
	defer handler.mutTopics.Unlock()

	for topic := range handler.processors {
		err := handler.pubSub.UnregisterTopicValidator(topic)
		if err != nil {
			return err
		}

		delete(handler.processors, topic)
	}
	return nil
}

// SendToConnectedPeer sends a direct message to a connected peer
func (handler *messagesHandler) SendToConnectedPeer(topic string, buff []byte, peerID core.PeerID) error {
	err := handler.checkSendableData(buff)
	if err != nil {
		return err
	}

	buffToSend := handler.createMessageBytes(buff)
	if len(buffToSend) == 0 {
		return nil
	}

	if peerID == handler.peerID {
		return handler.sendDirectToSelf(topic, buffToSend)
	}

	err = handler.directSender.Send(topic, buffToSend, peerID)
	handler.mutDebugger.RLock()
	handler.debugger.AddOutgoingMessage(topic, uint64(len(buffToSend)), err != nil)
	handler.mutDebugger.RUnlock()

	return err
}

func (handler *messagesHandler) sendDirectToSelf(topic string, buff []byte) error {
	pubSubMsg := &pubsub.Message{
		Message: &pubsubPb.Message{
			From:      handler.peerID.Bytes(),
			Data:      buff,
			Seqno:     handler.directSender.NextSequenceNumber(),
			Topic:     &topic,
			Signature: handler.peerID.Bytes(),
		},
	}

	msg, err := NewMessage(pubSubMsg, handler.marshaller, p2p.Direct)
	if err != nil {
		return err
	}

	_, err = handler.ProcessReceivedMessage(msg, handler.peerID, handler)
	return err
}

// ProcessReceivedMessage handles received direct messages
func (handler *messagesHandler) ProcessReceivedMessage(message p2p.MessageP2P, fromConnectedPeer core.PeerID, source p2p.MessageHandler) ([]byte, error) {
	if check.IfNil(message) {
		return []byte{}, nil
	}
	if check.IfNil(source) {
		return []byte{}, nil
	}

	topic := message.Topic()
	err := handler.checkMessage(message, fromConnectedPeer, topic)
	if err != nil {
		return nil, err
	}

	handler.mutTopics.RLock()
	topicProcs := handler.processors[topic]
	handler.mutTopics.RUnlock()

	if check.IfNil(topicProcs) {
		return nil, fmt.Errorf("%w on HandleDirectMessageReceived for topic %s", p2p.ErrNilValidator, topic)
	}
	identifiers, msgProcessors := topicProcs.GetList()

	shouldThrottle := fromConnectedPeer != handler.peerID
	if shouldThrottle && !handler.peerThrottler.TryStartProcessing(fromConnectedPeer) {
		return nil, p2p.ErrTooManyGoroutines
	}

	go func(msg p2p.MessageP2P) {
		if shouldThrottle {
			defer handler.peerThrottler.EndProcessing(fromConnectedPeer)
		}

		// we won't recheck the message id against the cacher here as there might be collisions since we are using
		// a separate sequence counter for direct sender
		messageOk := true
		for index, msgProc := range msgProcessors {
			_, errProcess := msgProc.ProcessReceivedMessage(msg, fromConnectedPeer, source)
			if errProcess != nil {
				handler.log.Trace("p2p validator",
					"error", errProcess.Error(),
					"topic", msg.Topic(),
					"originator", p2p.MessageOriginatorPid(msg),
					"from connected peer", p2p.PeerIdToShortString(fromConnectedPeer),
					"seq no", sequenceForLog(msg.SeqNo()),
					"topic identifier", identifiers[index],
				)
				messageOk = false
			}
		}

		handler.mutDebugger.RLock()
		handler.debugger.AddIncomingMessage(msg.Topic(), uint64(len(msg.Data())), !messageOk)
		handler.mutDebugger.RUnlock()

		if messageOk {
			handler.increaseRatingIfNeeded(msg, fromConnectedPeer)
		}
	}(message)

	return []byte{}, nil
}

func (handler *messagesHandler) increaseRatingIfNeeded(msg p2p.MessageP2P, fromConnectedPeer core.PeerID) {
	isDirectMessage := msg.BroadcastMethod() == p2p.Direct
	isRequestMessage := strings.Contains(msg.Topic(), core.TopicRequestSuffix)
	shouldIncreaseRating := isDirectMessage && !isRequestMessage
	if shouldIncreaseRating {
		handler.peersRatingHandler.IncreaseRating(fromConnectedPeer)
	}
}

func (handler *messagesHandler) createMessageBytes(buff []byte) []byte {
	buffToSend, errMarshal := handler.createMessageBytesWithError(buff)
	if errMarshal != nil {
		handler.log.Warn("error sending data", "error", errMarshal)
		return nil
	}

	return buffToSend
}

func (handler *messagesHandler) createMessageBytesWithError(buff []byte) ([]byte, error) {
	message := &data.TopicMessage{
		Version:   currentTopicMessageVersion,
		Payload:   buff,
		Timestamp: handler.syncTimer.CurrentTime().Unix(),
	}

	buffToSend, errMarshal := handler.marshaller.Marshal(message)
	if errMarshal != nil {
		return nil, errMarshal
	}

	return buffToSend, nil
}

// CreateTopic opens a new topic using pubsub infrastructure
func (handler *messagesHandler) CreateTopic(name string, createChannelForTopic bool) error {
	handler.mutTopics.Lock()
	defer handler.mutTopics.Unlock()

	_, found := handler.topics[name]
	if found {
		return nil
	}

	topic, err := handler.pubSub.Join(name)
	if err != nil {
		return fmt.Errorf("%w for topic %s", err, name)
	}

	handler.topics[name] = topic
	subscrRequest, err := topic.Subscribe()
	if err != nil {
		return fmt.Errorf("%w for topic %s", err, name)
	}

	handler.subscriptions[name] = subscrRequest
	if createChannelForTopic {
		err = handler.outgoingCLB.AddChannel(name)
	}

	// just a dummy func to consume messages received by the newly created topic
	go func() {
		var errSubscrNext error
		for {
			_, errSubscrNext = subscrRequest.Next(handler.ctx)
			if errSubscrNext != nil {
				handler.log.Debug("closed subscription",
					"topic", subscrRequest.Topic(),
					"err", errSubscrNext,
				)
				return
			}
		}
	}()

	return err
}

// HasTopic returns true if the topic has been created
func (handler *messagesHandler) HasTopic(name string) bool {
	handler.mutTopics.RLock()
	defer handler.mutTopics.RUnlock()

	_, ok := handler.topics[name]
	return ok
}

// UnJoinAllTopics call close on all topics
func (handler *messagesHandler) UnJoinAllTopics() error {
	handler.mutTopics.Lock()
	defer handler.mutTopics.Unlock()

	var errFound error
	for topicName, t := range handler.topics {
		subscription := handler.subscriptions[topicName]
		if subscription != nil {
			subscription.Cancel()
		}

		err := t.Close()
		if err != nil {
			handler.log.Warn("error closing topic",
				"topic", topicName,
				"error", err,
			)
			errFound = err
		}

		delete(handler.topics, topicName)
	}

	return errFound
}

// SetDebugger sets the debugger
func (handler *messagesHandler) SetDebugger(debugger p2p.Debugger) error {
	if check.IfNil(debugger) {
		return p2p.ErrNilDebugger
	}

	handler.mutDebugger.Lock()
	handler.debugger = debugger
	handler.mutDebugger.Unlock()

	return nil
}

// Close closes the messages handler
func (handler *messagesHandler) Close() error {
	handler.cancelFunc()

	var err error
	handler.log.Debug("closing messages handler's outgoing load balancer...")
	errOCLB := handler.outgoingCLB.Close()
	if errOCLB != nil {
		err = errOCLB
		handler.log.Warn("messagesHandler.Close",
			"component", "outgoingCLB",
			"error", err)
	}

	handler.log.Debug("closing messages handler's debugger...")
	handler.mutDebugger.Lock()
	errDebugger := handler.debugger.Close()
	handler.mutDebugger.Unlock()
	if errDebugger != nil {
		err = errDebugger
		handler.log.Warn("messagesHandler.Close",
			"component", "debugger",
			"error", err)
	}

	return err
}

// IsInterfaceNil returns true if there is no value under the interface
func (handler *messagesHandler) IsInterfaceNil() bool {
	return handler == nil
}
