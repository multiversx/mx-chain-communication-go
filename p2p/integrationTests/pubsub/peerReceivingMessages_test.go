package peerDisconnecting

import (
	"encoding/hex"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/multiversx/mx-chain-core-go/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/multiversx/mx-chain-communication-go/p2p"
	"github.com/multiversx/mx-chain-communication-go/p2p/integrationTests"
)

var durationTest = 30 * time.Second

type messageProcessorStub struct {
	ProcessReceivedMessageCalled func(message p2p.MessageP2P, source p2p.MessageHandler) ([]byte, error)
}

// ProcessReceivedMessage -
func (mps *messageProcessorStub) ProcessReceivedMessage(message p2p.MessageP2P, _ core.PeerID, source p2p.MessageHandler) ([]byte, error) {
	return mps.ProcessReceivedMessageCalled(message, source)
}

// IsInterfaceNil returns true if there is no value under the interface
func (mps *messageProcessorStub) IsInterfaceNil() bool {
	return mps == nil
}

func TestPeerReceivesTheSameMessageMultipleTimesShouldNotHappen(t *testing.T) {
	if testing.Short() {
		t.Skip("this is not a short test")
	}

	numOfPeers := 20

	// Step 1. Create advertiser
	advertiser := integrationTests.CreateMessengerWithKadDht("")

	// Step 2. Create numOfPeers instances of messenger type and call bootstrap
	peers := make([]p2p.Messenger, numOfPeers)
	for i := 0; i < numOfPeers; i++ {
		node := integrationTests.CreateMessengerWithKadDht(integrationTests.GetConnectableAddress(advertiser))
		peers[i] = node
	}

	// cleanup function that closes all messengers
	defer func() {
		for i := 0; i < numOfPeers; i++ {
			if peers[i] != nil {
				_ = peers[i].Close()
			}
		}

		if advertiser != nil {
			_ = advertiser.Close()
		}
	}()

	chanStop := make(chan struct{})

	// Step 3. Register pubsub validators
	mutMapMessages := sync.Mutex{}
	mapMessages := make(map[int]map[string]struct{})
	testTopic := "test"

	for i := 0; i < numOfPeers; i++ {
		idx := i
		mapMessages[idx] = make(map[string]struct{})
		err := peers[idx].CreateTopic(testTopic, true)
		if err != nil {
			fmt.Println("CreateTopic failed:", err.Error())
			continue
		}

		err = peers[idx].RegisterMessageProcessor(testTopic, "test", &messageProcessorStub{
			ProcessReceivedMessageCalled: func(message p2p.MessageP2P, source p2p.MessageHandler) ([]byte, error) {
				time.Sleep(time.Second)

				mutMapMessages.Lock()
				defer mutMapMessages.Unlock()

				msgId := "peer: " + message.Peer().Pretty() + " - seqNo: 0x" + hex.EncodeToString(message.SeqNo())
				_, ok := mapMessages[idx][msgId]
				if ok {
					assert.Fail(t, "message %s received twice", msgId)
					chanStop <- struct{}{}
				}

				mapMessages[idx][msgId] = struct{}{}
				return []byte{}, nil
			},
		})
		if err != nil {
			fmt.Println("RegisterMessageProcessor:", err.Error())
		}
	}

	// Step 4. Call bootstrap on all peers
	err := advertiser.Bootstrap()
	if err != nil {
		fmt.Println("Bootstrap failed:", err.Error())
	}
	for _, p := range peers {
		err = p.Bootstrap()
		if err != nil {
			fmt.Printf("Bootstrap() for peer id %s failed:%s\n", p.ID(), err.Error())
		}
	}
	integrationTests.WaitForBootstrapAndShowConnected(peers, integrationTests.P2pBootstrapDelay)

	// Step 5. Continuously send messages from one peer
	for timeStart := time.Now(); timeStart.Add(durationTest).Unix() > time.Now().Unix(); {
		peers[0].Broadcast(testTopic, []byte("test buff"))
		select {
		case <-chanStop:
			return
		default:
		}
		time.Sleep(time.Millisecond)
	}
}

// TestBroadcastMessageComesFormTheConnectedPeers tests what happens in a network when a message comes through pubsub
// The receiving peer should get the message only from one of the connected peers
func TestBroadcastMessageComesFormTheConnectedPeers(t *testing.T) {
	if testing.Short() {
		t.Skip("this is not a short test")
	}

	topic := "test_topic"
	broadcastMessageDuration := time.Second * 2
	peers, err := integrationTests.CreateFixedNetworkOf8Peers()
	require.NoError(t, err)

	defer func() {
		integrationTests.ClosePeers(peers)
	}()

	// Node 0 can receive a broadcast from node 6 only through nodes 1 and 3.

	interceptors, err := createTopicsAndMockInterceptors(peers, topic)
	require.NoError(t, err)

	broadcastIdx := 6
	receiverIdx := 0
	shouldReceiveFrom := []int{1, 3}

	broadcastPeer := peers[broadcastIdx]
	receiverInterceptor := interceptors[receiverIdx]
	require.Eventually(t, func() bool {
		if len(receiverInterceptor.AllMessages()) > 0 {
			return true
		}
		broadcastPeer.Broadcast(topic, []byte("ready"))
		return false
	}, 10*time.Second, 100*time.Millisecond, "warm-up broadcast did not reach node 0")

	const payload = "test broadcast"
	broadcastPeer.Broadcast(topic, []byte(payload))
	time.Sleep(broadcastMessageDuration)

	countReceivedMessages := 0
	for _, idx := range shouldReceiveFrom {
		connectedPid := peers[idx].ID()
		for _, msg := range receiverInterceptor.Messages(connectedPid) {
			if string(msg.Data()) == payload {
				countReceivedMessages++
			}
		}
	}

	assert.Equal(t, 1, countReceivedMessages)
}

func createTopicsAndMockInterceptors(peers []p2p.Messenger, topic string) ([]*messageProcessor, error) {
	interceptors := make([]*messageProcessor, len(peers))

	for idx, p := range peers {
		err := p.CreateTopic(topic, true)
		if err != nil {
			return nil, fmt.Errorf("%w, pid: %s", err, p.ID())
		}

		interceptors[idx] = newMessageProcessor()
		err = p.RegisterMessageProcessor(topic, "test", interceptors[idx])
		if err != nil {
			return nil, fmt.Errorf("%w, pid: %s", err, p.ID())
		}
	}

	return interceptors, nil
}
