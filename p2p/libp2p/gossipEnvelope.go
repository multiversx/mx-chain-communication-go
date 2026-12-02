package libp2p

import (
	"bytes"
	"crypto/ed25519"
	"slices"

	pubsub "github.com/libp2p/go-libp2p-pubsub"
	pb "github.com/libp2p/go-libp2p-pubsub/pb"
	cryptopb "github.com/libp2p/go-libp2p/core/crypto/pb"
	"github.com/libp2p/go-libp2p/core/peer"
)

// An inline peer ID holds up to 42 key bytes and a two-byte multihash header.
const maxGossipFromSize = 44

func newGossipRPCInspector(allowedTopics []string) func(peer.ID, *pubsub.RPC) error {
	var filter pubsub.SubscriptionFilter
	if allowedTopics != nil {
		filter = pubsub.NewAllowlistSubscriptionFilter(allowedTopics...)
	}

	return func(_ peer.ID, rpc *pubsub.RPC) error {
		rpc.Publish = slices.DeleteFunc(rpc.Publish, invalidGossipEnvelope)
		if filter != nil {
			rpc.Subscriptions = slices.DeleteFunc(rpc.Subscriptions, func(sub *pb.RPC_SubOpts) bool {
				return sub == nil || sub.Topicid == nil || !filter.CanSubscribe(sub.GetTopicid())
			})
		}
		return nil
	}
}

func invalidGossipEnvelope(msg *pb.Message) bool {
	if msg == nil || len(msg.From) > maxGossipFromSize || len(msg.Seqno) > sequenceNumberSize {
		return true
	}
	if msg.Signature == nil || len(msg.From) == 0 || msg.From[0] != 0 {
		return false
	}

	return !hasInlineKeyHeader(msg.From, cryptopb.KeyType_Secp256k1, 33) &&
		!hasInlineKeyHeader(msg.From, cryptopb.KeyType_Ed25519, ed25519.PublicKeySize)
}

func hasInlineKeyHeader(from []byte, kind cryptopb.KeyType, keySize byte) bool {
	// The identity multihash wraps a PublicKey protobuf with Type (field 1) followed by Data (field 2).
	header := [...]byte{0, 4 + keySize, 0x08, byte(kind), 0x12, keySize}
	return len(from) == len(header)+int(keySize) && bytes.HasPrefix(from, header[:])
}
