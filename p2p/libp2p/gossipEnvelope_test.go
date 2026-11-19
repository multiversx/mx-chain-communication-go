package libp2p

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	pubsub "github.com/libp2p/go-libp2p-pubsub"
	pb "github.com/libp2p/go-libp2p-pubsub/pb"
	ic "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	mocknet "github.com/libp2p/go-libp2p/p2p/net/mock"
	"github.com/stretchr/testify/require"

	"github.com/multiversx/mx-chain-communication-go/testscommon"
)

func TestFilterGossipPublishes(t *testing.T) {
	boundary := &pb.Message{From: bytes.Repeat([]byte{1}, 44), Seqno: make([]byte, 8)}
	short := &pb.Message{Seqno: []byte{1}}
	empty := &pb.Message{}
	control := &pb.ControlMessage{Iwant: []*pb.ControlIWant{{MessageIDs: []string{"original ID"}}}}
	subs := []*pb.RPC_SubOpts{{}}
	entries := []*pb.Message{
		nil, boundary, {From: make([]byte, 45)}, short, {Seqno: make([]byte, 9)}, empty,
	}
	rpc := &pubsub.RPC{RPC: pb.RPC{Publish: entries, Control: control, Subscriptions: subs}}
	require.NoError(t, newGossipRPCInspector(nil)("relay", rpc))
	require.Equal(t, []*pb.Message{boundary, short, empty}, rpc.Publish)
	require.Same(t, control, rpc.Control)
	require.Same(t, subs[0], rpc.Subscriptions[0])
	for _, removed := range entries[len(rpc.Publish):] {
		require.Nil(t, removed)
	}
}

func TestGossipSubscriptionAllowlist(t *testing.T) {
	name := "allowed"
	unknown := "unknown"
	join, leave := true, false
	add := &pb.RPC_SubOpts{Topicid: &name, Subscribe: &join}
	remove := &pb.RPC_SubOpts{Topicid: &name, Subscribe: &leave}
	rejected := &pb.RPC_SubOpts{Topicid: &unknown, Subscribe: &join}
	missingName := &pb.RPC_SubOpts{Subscribe: &join}
	for _, tt := range []struct {
		name   string
		topics []string
		want   []*pb.RPC_SubOpts
	}{
		{"omitted", nil, []*pb.RPC_SubOpts{nil, missingName, rejected, add, remove, add}},
		{"empty", []string{}, nil},
		{"configured", []string{name}, []*pb.RPC_SubOpts{add, remove, add}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			inspect := newGossipRPCInspector(tt.topics)
			if len(tt.topics) != 0 {
				tt.topics[0] = unknown
			}
			entries := []*pb.RPC_SubOpts{nil, missingName, rejected, add, remove, add}
			valid := &pb.Message{}
			control := &pb.ControlMessage{}
			rpc := &pubsub.RPC{RPC: pb.RPC{
				Subscriptions: entries, Publish: []*pb.Message{nil, valid}, Control: control,
			}}
			require.NoError(t, inspect("relay", rpc))
			require.Len(t, rpc.Subscriptions, len(tt.want))
			for i, want := range tt.want {
				require.Equal(t, want, rpc.Subscriptions[i])
			}
			for _, removed := range entries[len(rpc.Subscriptions):] {
				require.Nil(t, removed)
			}
			require.Equal(t, []*pb.Message{valid}, rpc.Publish)
			require.Same(t, control, rpc.Control)
		})
	}
}

func TestGossipSubscriptionAllowlistBeforeLocalJoin(t *testing.T) {
	mesh := mocknet.New()
	defer func() { _ = mesh.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := mesh.GenPeer()
	require.NoError(t, err)
	dst, err := mesh.GenPeer()
	require.NoError(t, err)
	sender, err := pubsub.NewGossipSub(ctx, src)
	require.NoError(t, err)
	messenger := &networkMessenger{ctx: ctx, p2pHost: NewConnectableHost(dst)}
	receiver, err := messenger.createPubSub(withMessageSigning, []string{"known"})
	require.NoError(t, err)
	for _, name := range []string{"known", "custom"} {
		topic, err := sender.Join(name)
		require.NoError(t, err)
		_, err = topic.Subscribe()
		require.NoError(t, err)
	}
	_, err = mesh.LinkPeers(src.ID(), dst.ID())
	require.NoError(t, err)
	_, err = mesh.ConnectPeers(src.ID(), dst.ID())
	require.NoError(t, err)
	// Both announcements arrive in the initial hello, before the receiver joins either topic.
	require.Eventually(t, func() bool { return len(receiver.ListPeers("known")) == 1 }, 5*time.Second, 10*time.Millisecond)
	require.Empty(t, receiver.ListPeers("custom"))

	topic, err := receiver.Join("custom")
	require.NoError(t, err)
	_, err = topic.Subscribe()
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(sender.ListPeers("custom")) == 1 }, 5*time.Second, 10*time.Millisecond)
}

func TestSignedInlineGossipAuthor(t *testing.T) {
	for _, kind := range []int{ic.Ed25519, ic.Secp256k1} {
		_, key, err := ic.GenerateKeyPairWithReader(kind, 0, rand.Reader)
		require.NoError(t, err)
		id, err := peer.IDFromPublicKey(key)
		require.NoError(t, err)
		msg := &pb.Message{From: []byte(id), Signature: []byte{1}}
		require.False(t, invalidGossipEnvelope(msg))
		encodedKey, err := ic.MarshalPublicKey(key)
		require.NoError(t, err)
		msg.Key = encodedKey
		require.False(t, invalidGossipEnvelope(msg))

		// Swapping the protobuf fields preserves the key but changes its encoded identity.
		reordered := append([]byte{}, msg.From[:2]...)
		reordered = append(reordered, msg.From[4:]...)
		reordered = append(reordered, msg.From[2:4]...)
		msg.From = reordered
		require.True(t, invalidGossipEnvelope(msg))
		msg.Key = nil
		require.True(t, invalidGossipEnvelope(msg))
	}
	require.True(t, invalidGossipEnvelope(&pb.Message{From: []byte{0}, Signature: []byte{1}}))
}

func TestGossipEnvelopeInteroperability(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	mesh := mocknet.New()
	defer func() { _ = mesh.Close() }()

	const relay = 1
	var ids [3]peer.ID
	var topics [3]*pubsub.Topic
	var subs [3]*pubsub.Subscription
	for i := range ids {
		h, err := mesh.GenPeer()
		require.NoError(t, err)
		ids[i] = h.ID()
		var ps PubSub
		if i == relay {
			messenger := &networkMessenger{ctx: ctx, p2pHost: NewConnectableHost(h)}
			ps, err = messenger.createPubSub(withMessageSigning, []string{"compatibility"})
		} else {
			ps, err = pubsub.NewGossipSub(ctx, h)
		}
		require.NoError(t, err)
		topics[i], subs[i] = subscribeGossipTestTopic(t, ps)
		defer subs[i].Cancel()
	}
	for i := 1; i < len(ids); i++ {
		_, err := mesh.LinkPeers(ids[i-1], ids[i])
		require.NoError(t, err)
		_, err = mesh.ConnectPeers(ids[i-1], ids[i])
		require.NoError(t, err)
	}

	for _, kind := range []int{ic.Secp256k1, ic.Ed25519, ic.ECDSA, ic.RSA} {
		key, pub, err := ic.GenerateKeyPairWithReader(kind, 2048, rand.Reader)
		require.NoError(t, err)
		author, err := peer.IDFromPublicKey(pub)
		require.NoError(t, err)
		for _, publisher := range []int{relay, 0} {
			neighbors := 1
			if publisher == relay {
				neighbors = 2
			}
			payload := []byte{byte(kind), byte(publisher)}
			err = topics[publisher].Publish(ctx, payload, pubsub.WithSecretKeyAndPeerId(key, author), pubsub.WithReadiness(pubsub.MinTopicSize(neighbors)))
			require.NoError(t, err)
			for i, sub := range subs {
				msg, err := sub.Next(ctx)
				require.NoError(t, err)
				if i == 2 {
					require.Equal(t, ids[relay], msg.ReceivedFrom)
				}
				require.Equal(t, payload, msg.GetData())
				require.Equal(t, author, msg.GetFrom())
				require.NotEmpty(t, msg.GetSignature())
				require.Len(t, msg.GetSeqno(), 8)
				require.Equal(t, string(author)+string(msg.GetSeqno()), msg.ID)
			}
		}
	}
}

func subscribeGossipTestTopic(t *testing.T, ps PubSub) (*pubsub.Topic, *pubsub.Subscription) {
	t.Helper()
	topic, err := ps.Join("compatibility")
	require.NoError(t, err)
	sub, err := topic.Subscribe()
	require.NoError(t, err)
	return topic, sub
}

func TestGossipIngressWithHashedLocalIdentity(t *testing.T) {
	// Key inlining is process-wide. Isolate this setting from other libp2p hosts.
	const child = "MX_GOSSIP_HASHED_ID_TEST"
	if os.Getenv(child) != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestGossipIngressWithHashedLocalIdentity$", "-test.timeout=30s")
		cmd.Env = append(os.Environ(), child+"=1")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}

	key, pub, err := ic.GenerateKeyPairWithReader(ic.Secp256k1, 0, rand.Reader)
	require.NoError(t, err)
	author, err := peer.IDFromPublicKey(pub)
	require.NoError(t, err)
	require.Len(t, author, 39)
	peer.AdvancedEnableInlining = false

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	mesh := mocknet.New()
	defer func() { _ = mesh.Close() }()
	sender, err := mesh.GenPeer()
	require.NoError(t, err)
	receiver, err := mesh.GenPeer()
	require.NoError(t, err)
	oversizedAuthor := peer.ID(strings.Repeat("x", maxGossipFromSize+1))
	original, err := pubsub.NewGossipSub(ctx, sender, pubsub.WithMessageAuthor(oversizedAuthor), pubsub.WithMessageSignaturePolicy(noSignPolicy))
	require.NoError(t, err)
	messenger := &networkMessenger{ctx: ctx, p2pHost: NewConnectableHost(receiver), log: &testscommon.LoggerStub{}}
	patched, err := messenger.createPubSub(withoutMessageSigning, nil)
	require.NoError(t, err)
	topic, local := subscribeGossipTestTopic(t, original)
	defer local.Cancel()
	_, remote := subscribeGossipTestTopic(t, patched)
	defer remote.Cancel()
	require.NoError(t, mesh.LinkAll())
	require.NoError(t, mesh.ConnectAllButSelf())

	// Unsigned test mode makes the size filter the only reason to discard the first publish.
	require.NoError(t, topic.Publish(ctx, []byte("oversized"), pubsub.WithReadiness(pubsub.MinTopicSize(1))))
	require.NoError(t, topic.Publish(ctx, []byte("inline"), pubsub.WithSecretKeyAndPeerId(key, author)))
	msg, err := remote.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, []byte("inline"), msg.Data)
	require.Equal(t, author, msg.GetFrom())
	require.NotEmpty(t, msg.Signature)
	require.Nil(t, msg.Key)
}
