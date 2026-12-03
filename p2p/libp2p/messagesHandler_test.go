package libp2p_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p-pubsub"
	pubsubPb "github.com/libp2p/go-libp2p-pubsub/pb"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiversx/mx-chain-core-go/core"
	atomicCore "github.com/multiversx/mx-chain-core-go/core/atomic"
	"github.com/multiversx/mx-chain-core-go/marshal"
	"github.com/multiversx/mx-chain-crypto-go/signing"
	"github.com/multiversx/mx-chain-crypto-go/signing/secp256k1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/multiversx/mx-chain-communication-go/p2p"
	"github.com/multiversx/mx-chain-communication-go/p2p/data"
	"github.com/multiversx/mx-chain-communication-go/p2p/libp2p"
	p2pCrypto "github.com/multiversx/mx-chain-communication-go/p2p/libp2p/crypto"
	"github.com/multiversx/mx-chain-communication-go/p2p/message"
	"github.com/multiversx/mx-chain-communication-go/p2p/mock"
	"github.com/multiversx/mx-chain-communication-go/testscommon"
)

var (
	expectedError      = errors.New("expected error")
	providedTopic      = "topic"
	providedIdentifier = "identifier"
	providedPid        = core.PeerID("pid")
	providedData       = []byte("data")
	providedChannel    = "channel"
)

func createMockArgMessagesHandler() libp2p.ArgMessagesHandler {
	return libp2p.ArgMessagesHandler{
		PubSub:       &mock.PubSubStub{},
		DirectSender: &mock.DirectSenderStub{},
		Throttler:    &mock.ThrottlerStub{},
		OutgoingCLB: &mock.ChannelLoadBalancerStub{
			CollectOneElementFromChannelsCalled: func() *libp2p.SendableData {
				return &libp2p.SendableData{}
			},
		},
		Marshaller: &testscommon.ProtoMarshallerMock{},
		ConnMonitor: &mock.ConnectionMonitorStub{
			PeerDenialEvaluatorCalled: func() p2p.PeerDenialEvaluator {
				return &mock.PeerDenialEvaluatorStub{}
			},
		},
		PeersRatingHandler: &mock.PeersRatingHandlerStub{},
		PeerThrottler:      &mock.DirectMsgThrottlerHandlerStub{},
		SyncTimer:          &libp2p.LocalSyncTimer{},
		PeerID:             providedPid,
		Logger:             &testscommon.LoggerStub{},
	}
}

func TestNewMessagesHandler(t *testing.T) {
	t.Parallel()

	t.Run("nil PubSub should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PubSub = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilPubSub, err)
		assert.Nil(t, mh)
	})
	t.Run("nil DirectSender should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.DirectSender = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilDirectSender, err)
		assert.Nil(t, mh)
	})
	t.Run("nil Throttler should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.Throttler = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilThrottler, err)
		assert.Nil(t, mh)
	})
	t.Run("nil OutgoingCLB should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.OutgoingCLB = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilChannelLoadBalancer, err)
		assert.Nil(t, mh)
	})
	t.Run("nil Marshaller should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.Marshaller = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilMarshaller, err)
		assert.Nil(t, mh)
	})
	t.Run("nil ConnMonitor should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.ConnMonitor = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilConnectionMonitor, err)
		assert.Nil(t, mh)
	})
	t.Run("nil PeersRatingHandler should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PeersRatingHandler = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilPeersRatingHandler, err)
		assert.Nil(t, mh)
	})
	t.Run("nil SyncTimer should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.SyncTimer = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilSyncTimer, err)
		assert.Nil(t, mh)
	})
	t.Run("nil PeerThrottler should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PeerThrottler = nil
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, p2p.ErrNilDirectMsgThrottlerHandler, err)
		assert.Nil(t, mh)
	})
	t.Run("RegisterMessageHandler fails", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.DirectSender = &mock.DirectSenderStub{
			RegisterDirectMessageProcessorCalled: func(handler p2p.MessageHandler) error {
				return expectedError
			},
		}
		mh, err := libp2p.NewMessagesHandler(args)
		assert.Equal(t, expectedError, err)
		assert.Nil(t, mh)
	})
	t.Run("should work", func(t *testing.T) {
		t.Parallel()

		mh, err := libp2p.NewMessagesHandler(createMockArgMessagesHandler())
		assert.Nil(t, err)
		assert.NotNil(t, mh)
		assert.Nil(t, mh.Close())
	})
	t.Run("process loop", func(t *testing.T) {
		t.Parallel()

		t.Run("CollectOneElementFromChannels always returns nil", func(t *testing.T) {
			t.Parallel()

			args := createMockArgMessagesHandler()
			args.OutgoingCLB = &mock.ChannelLoadBalancerStub{
				CollectOneElementFromChannelsCalled: func() *libp2p.SendableData {
					return nil
				},
			}
			args.Marshaller = &testscommon.MarshallerStub{
				MarshalCalled: func(obj interface{}) ([]byte, error) {
					assert.Fail(t, "should not have been called")
					return nil, nil
				},
			}
			mh, _ := libp2p.NewMessagesHandler(args)
			assert.NotNil(t, mh)
			time.Sleep(time.Millisecond * 50)
			assert.Nil(t, mh.Close())
		})
		t.Run("topic not registered should not publish", func(t *testing.T) {
			t.Parallel()

			providedSendableData := &libp2p.SendableData{
				Buff:  []byte("provided buff"),
				Topic: "provided topic",
			}
			args := createMockArgMessagesHandler()
			args.OutgoingCLB = &mock.ChannelLoadBalancerStub{
				CollectOneElementFromChannelsCalled: func() *libp2p.SendableData {
					return providedSendableData
				},
			}
			args.Marshaller = &testscommon.MarshallerStub{
				MarshalCalled: func(obj interface{}) ([]byte, error) {
					assert.Fail(t, "should not have been called")
					return nil, nil
				},
			}
			mh, _ := libp2p.NewMessagesHandler(args)
			assert.NotNil(t, mh)
			time.Sleep(time.Millisecond * 50)
			assert.Nil(t, mh.Close())
		})
		t.Run("marshal of data fails", func(t *testing.T) {
			t.Parallel()

			args := createMockArgMessagesHandler()
			topics := map[string]libp2p.PubSubTopic{
				providedTopic: &mock.PubSubTopicStub{
					PublishCalled: func(ctx context.Context, data []byte, opts ...pubsub.PubOpt) error {
						assert.Fail(t, "should not have been called")
						return nil
					},
				},
			}
			wasMarshalCalled := atomicCore.Flag{}
			args.Marshaller = &testscommon.MarshallerStub{
				MarshalCalled: func(obj interface{}) ([]byte, error) {
					wasMarshalCalled.SetValue(true)
					return nil, expectedError
				},
			}
			args.OutgoingCLB = &mock.ChannelLoadBalancerStub{
				CollectOneElementFromChannelsCalled: func() *libp2p.SendableData {
					return &libp2p.SendableData{
						Topic: providedTopic,
					}
				},
			}
			mh := libp2p.NewMessagesHandlerWithTopics(args, topics, true)

			assert.NotNil(t, mh)
			time.Sleep(time.Millisecond * 50)
			assert.True(t, wasMarshalCalled.IsSet())
			assert.Nil(t, mh.Close())
		})
		t.Run("should work and publish", func(t *testing.T) {
			t.Parallel()

			keyGen := signing.NewKeyGenerator(secp256k1.NewSecp256k1())
			privateKey, _ := keyGen.GeneratePair()
			p2pPrivKey, _ := p2pCrypto.ConvertPrivateKeyToLibp2pPrivateKey(privateKey)
			completion := make(chan error, 1)
			providedSendableData := &libp2p.SendableData{
				Buff:       providedData,
				Topic:      providedTopic,
				Sk:         p2pPrivKey,
				Completion: completion,
			}
			providedMarshalledData := []byte("provided marshalled data")
			args := createMockArgMessagesHandler()
			args.OutgoingCLB = &mock.ChannelLoadBalancerStub{
				CollectOneElementFromChannelsCalled: func() *libp2p.SendableData {
					return providedSendableData
				},
			}
			wasPublishCalled := atomicCore.Flag{}
			topics := map[string]libp2p.PubSubTopic{
				providedTopic: &mock.PubSubTopicStub{
					PublishCalled: func(ctx context.Context, data []byte, opts ...pubsub.PubOpt) error {
						wasPublishCalled.SetValue(true)
						assert.Equal(t, providedMarshalledData, data)
						return expectedError // return error for extra coverage only
					},
				},
			}
			args.Marshaller = &testscommon.MarshallerStub{
				MarshalCalled: func(obj interface{}) ([]byte, error) {
					return providedMarshalledData, nil
				},
			}
			mh := libp2p.NewMessagesHandlerWithTopics(args, topics, true)
			assert.NotNil(t, mh)
			select {
			case errPublish := <-completion:
				assert.Equal(t, expectedError, errPublish)
			case <-time.After(time.Second):
				assert.Fail(t, "publication completion was not reported")
			}
			assert.True(t, wasPublishCalled.IsSet())
			assert.Nil(t, mh.Close())
		})
	})
}

func TestMessagesHandler_BroadcastOnChannelSyncReturnsCompletionError(t *testing.T) {
	t.Parallel()

	channel := make(chan *libp2p.SendableData)
	args := createMockArgMessagesHandler()
	args.Throttler = &mock.ThrottlerStub{
		CanProcessCalled: func() bool { return true },
	}
	args.OutgoingCLB = &mock.ChannelLoadBalancerStub{
		GetChannelOrDefaultCalled: func(_ string) chan *libp2p.SendableData {
			return channel
		},
	}
	mh := libp2p.NewMessagesHandlerWithNoRoutine(args)

	go func() {
		sendable := <-channel
		sendable.Completion <- expectedError
	}()

	err := mh.BroadcastOnChannelSync(context.Background(), providedChannel, providedTopic, providedData)
	assert.Equal(t, expectedError, err)
}

func TestMessagesHandler_BroadcastOnChannelSyncRejectsNilContext(t *testing.T) {
	t.Parallel()

	mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
	var ctx context.Context
	err := mh.BroadcastOnChannelSync(ctx, providedChannel, providedTopic, providedData)
	assert.Equal(t, p2p.ErrNilContext, err)
}

func TestMessagesHandler_BroadcastOnChannelSyncPropagatesPublishError(t *testing.T) {
	t.Parallel()

	args := createMockArgMessagesHandler()
	loadBalancer, err := libp2p.NewOutgoingChannelLoadBalancer(args.Logger)
	require.NoError(t, err)
	require.NoError(t, loadBalancer.AddChannel(providedChannel))
	args.OutgoingCLB = loadBalancer
	args.Throttler = &mock.ThrottlerStub{
		CanProcessCalled: func() bool { return true },
	}
	args.Marshaller = &testscommon.MarshallerStub{
		MarshalCalled: func(_ interface{}) ([]byte, error) {
			return []byte("marshalled"), nil
		},
	}
	topics := map[string]libp2p.PubSubTopic{
		providedTopic: &mock.PubSubTopicStub{
			PublishCalled: func(_ context.Context, _ []byte, _ ...pubsub.PubOpt) error {
				return expectedError
			},
		},
	}
	mh := libp2p.NewMessagesHandlerWithTopics(args, topics, true)
	t.Cleanup(func() { require.NoError(t, mh.Close()) })

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = mh.BroadcastOnChannelSync(ctx, providedChannel, providedTopic, providedData)
	assert.Equal(t, expectedError, err)
}

func TestMessagesHandler_broadcasts(t *testing.T) {
	t.Parallel()

	t.Run("data too big should error", testBroadcastOnChannelBlockingDataTooBig(nil))
	t.Run("empty data should error", testBroadcastOnChannelBlockingEmptyData(nil))
	t.Run("throttler can not process", testBroadcastOnChannelBlockingThrottlerCanNotProcess(nil, false))
	t.Run("should work", testBroadcastOnChannelBlockingShouldWork(nil, false))
	t.Run("Broadcast should work", testBroadcastOnChannelBlockingShouldWork(nil, true))
	t.Run("BroadcastOnChannel fails", testBroadcastOnChannelBlockingThrottlerCanNotProcess(nil, true))
}

func TestMessagesHandler_broadcastsUsingPrivateKey(t *testing.T) {
	t.Parallel()

	keyGen := signing.NewKeyGenerator(secp256k1.NewSecp256k1())
	privateKey, _ := keyGen.GeneratePair()
	skBytes, _ := privateKey.ToByteArray()
	t.Run("unmarshal of sk returns error", func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)
		err := mh.BroadcastOnChannelBlockingUsingPrivateKey(providedChannel, providedTopic, providedData, providedPid, []byte("invalid sk"))
		assert.NotNil(t, err)
	})
	t.Run("data too big should error", testBroadcastOnChannelBlockingDataTooBig(skBytes))
	t.Run("empty data should error", testBroadcastOnChannelBlockingEmptyData(skBytes))
	t.Run("throttler can not process", testBroadcastOnChannelBlockingThrottlerCanNotProcess(skBytes, false))
	t.Run("should work", testBroadcastOnChannelBlockingShouldWork(skBytes, false))
	t.Run("BroadcastUsingPrivateKey should work", testBroadcastOnChannelBlockingShouldWork(skBytes, true))
	t.Run("BroadcastOnChannelUsingPrivateKey fails", testBroadcastOnChannelBlockingThrottlerCanNotProcess(skBytes, true))
}

func testBroadcastOnChannelBlockingEmptyData(skBytes []byte) func(t *testing.T) {
	isMultikey := len(skBytes) > 0
	return func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)

		var err error
		if isMultikey {
			err = mh.BroadcastOnChannelBlockingUsingPrivateKey(providedChannel, providedTopic, []byte(""), providedPid, skBytes)
		} else {
			err = mh.BroadcastOnChannelBlocking(providedChannel, providedTopic, []byte(""))
		}
		assert.True(t, errors.Is(err, p2p.ErrEmptyBufferToSend))
	}
}

func testBroadcastOnChannelBlockingDataTooBig(skBytes []byte) func(t *testing.T) {
	isMultikey := len(skBytes) > 0
	return func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)

		providedBuff := bytes.Repeat([]byte("a"), 1<<21)
		var err error
		if isMultikey {
			err = mh.BroadcastOnChannelBlockingUsingPrivateKey(providedChannel, providedTopic, providedBuff, providedPid, skBytes)
		} else {
			err = mh.BroadcastOnChannelBlocking(providedChannel, providedTopic, providedBuff)
		}
		assert.True(t, errors.Is(err, p2p.ErrMessageTooLarge))
	}
}

func testBroadcastOnChannelBlockingThrottlerCanNotProcess(skBytes []byte, testingExportedMethod bool) func(t *testing.T) {
	isMultikey := len(skBytes) > 0
	return func(t *testing.T) {
		t.Parallel()

		defer checkForPanic(t)
		args := createMockArgMessagesHandler()
		wasCalled := atomicCore.Flag{}
		defer assert.False(t, wasCalled.IsSet())
		args.Throttler = &mock.ThrottlerStub{
			CanProcessCalled: func() bool {
				return false
			},
			StartProcessingCalled: func() {
				wasCalled.SetValue(true)
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		var err error
		if isMultikey {
			if testingExportedMethod {
				mh.BroadcastOnChannelUsingPrivateKey(providedChannel, providedTopic, providedData, providedPid, skBytes)
				time.Sleep(time.Second) // wait for the go routine to finish
				return
			}

			err = mh.BroadcastOnChannelBlockingUsingPrivateKey(providedChannel, providedTopic, providedData, providedPid, skBytes)
			assert.Equal(t, p2p.ErrTooManyGoroutines, err)
			return
		}

		if testingExportedMethod {
			mh.BroadcastOnChannel(providedChannel, providedTopic, providedData)
			time.Sleep(time.Second) // wait for the go routine to finish
			return
		}

		err = mh.BroadcastOnChannelBlocking(providedChannel, providedTopic, providedData)
		assert.Equal(t, p2p.ErrTooManyGoroutines, err)
	}
}

func testBroadcastOnChannelBlockingShouldWork(skBytes []byte, testingExportedMethod bool) func(t *testing.T) {
	isMultikey := len(skBytes) > 0
	return func(t *testing.T) {
		t.Parallel()

		defer checkForPanic(t)
		ch := make(chan *libp2p.SendableData)
		args := createMockArgMessagesHandler()
		wasCalled := atomicCore.Flag{}
		args.Throttler = &mock.ThrottlerStub{
			CanProcessCalled: func() bool {
				return true
			},
			EndProcessingCalled: func() {
				wasCalled.SetValue(true)
			},
		}
		args.OutgoingCLB = &mock.ChannelLoadBalancerStub{
			GetChannelOrDefaultCalled: func(pipe string) chan *libp2p.SendableData {
				return ch
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		go func() {
			if isMultikey {
				if testingExportedMethod {
					mh.BroadcastUsingPrivateKey(providedTopic, providedData, providedPid, skBytes)
					return
				}

				err := mh.BroadcastOnChannelBlockingUsingPrivateKey(providedChannel, providedTopic, providedData, providedPid, skBytes)
				assert.Nil(t, err)
				return
			}

			if testingExportedMethod {
				mh.Broadcast(providedTopic, providedData)
				return
			}

			err := mh.BroadcastOnChannelBlocking(providedChannel, providedTopic, providedData)
			assert.Nil(t, err)
		}()
		waitForChannelBlockingWithFinalCheck(t, ch, func() {
			assert.True(t, wasCalled.IsSet())
		})
	}
}

func TestMessagesHandler_RegisterMessageProcessor(t *testing.T) {
	t.Parallel()

	t.Run("nil msg processor should error", func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)

		err := mh.RegisterMessageProcessor(providedTopic, providedIdentifier, nil)
		assert.True(t, errors.Is(err, p2p.ErrNilValidator))
	})
	t.Run("new topic - should work", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		wasCalled := false
		args.PubSub = &mock.PubSubStub{
			RegisterTopicValidatorCalled: func(topic string, val interface{}, opts ...pubsub.ValidatorOpt) error {
				wasCalled = true
				assert.Equal(t, providedTopic, topic)
				return nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		err := mh.RegisterMessageProcessor(providedTopic, providedIdentifier, &mock.MessageProcessorStub{})
		assert.Nil(t, err)
		assert.True(t, wasCalled)
	})
	t.Run("new topic - register fails", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			RegisterTopicValidatorCalled: func(topic string, val interface{}, opts ...pubsub.ValidatorOpt) error {
				return expectedError
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		err := mh.RegisterMessageProcessor(providedTopic, providedIdentifier, &mock.MessageProcessorStub{})
		assert.Equal(t, expectedError, err)
	})
	t.Run("new topic - register fails should not poison the processors and equivalent messages maps", func(t *testing.T) {
		t.Parallel()

		processors := make(map[string]libp2p.TopicProcessor)
		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			RegisterTopicValidatorCalled: func(topic string, val interface{}, opts ...pubsub.ValidatorOpt) error {
				return expectedError
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.RegisterMessageProcessor(providedTopic, providedIdentifier, &mock.MessageProcessorStub{})
		assert.Equal(t, expectedError, err)
		assert.Equal(t, 0, len(processors))
		assert.Equal(t, 0, len(mh.EquivalentMessages()))
	})
	t.Run("new topic - retry after a failed registration should work", func(t *testing.T) {
		t.Parallel()

		processors := make(map[string]libp2p.TopicProcessor)
		registerCalls := 0
		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			RegisterTopicValidatorCalled: func(topic string, val interface{}, opts ...pubsub.ValidatorOpt) error {
				registerCalls++
				if registerCalls == 1 {
					return expectedError
				}

				return nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.RegisterMessageProcessor(providedTopic, providedIdentifier, &mock.MessageProcessorStub{})
		assert.Equal(t, expectedError, err)
		assert.Equal(t, 0, len(processors))

		err = mh.RegisterMessageProcessor(providedTopic, providedIdentifier, &mock.MessageProcessorStub{})
		assert.Nil(t, err)
		assert.Equal(t, 1, len(processors))
		_, ok := processors[providedTopic]
		assert.True(t, ok)
		assert.Equal(t, 1, len(mh.EquivalentMessages()))
	})
	t.Run("concurrent registration on multiple topics should not race", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			RegisterTopicValidatorCalled: func(topic string, val interface{}, opts ...pubsub.ValidatorOpt) error {
				return nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		numTopics := 50
		var wg sync.WaitGroup
		wg.Add(numTopics)
		for i := 0; i < numTopics; i++ {
			go func(idx int) {
				defer wg.Done()

				topic := fmt.Sprintf("topic_%d", idx)
				err := mh.RegisterMessageProcessor(topic, providedIdentifier, &mock.MessageProcessorStub{})
				assert.Nil(t, err)
			}(i)
		}
		wg.Wait()

		for i := 0; i < numTopics; i++ {
			topic := fmt.Sprintf("topic_%d", i)
			err := mh.RegisterMessageProcessor(topic, providedIdentifier, &mock.MessageProcessorStub{})
			assert.True(t, errors.Is(err, p2p.ErrMessageProcessorAlreadyDefined))
		}
	})
	t.Run("known topic - should work", func(t *testing.T) {
		t.Parallel()

		processors := map[string]libp2p.TopicProcessor{
			providedTopic: &mock.TopicProcessorStub{},
		}
		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			RegisterTopicValidatorCalled: func(topic string, val interface{}, opts ...pubsub.ValidatorOpt) error {
				assert.Fail(t, "should not have called this")
				return nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.RegisterMessageProcessor(providedTopic, providedIdentifier, &mock.MessageProcessorStub{})
		assert.Nil(t, err)
	})
	t.Run("known topic - add topic processors fails", func(t *testing.T) {
		t.Parallel()

		processors := map[string]libp2p.TopicProcessor{
			providedTopic: &mock.TopicProcessorStub{
				AddTopicProcessorCalled: func(identifier string, processor p2p.MessageProcessor) error {
					return expectedError
				},
			},
		}
		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			RegisterTopicValidatorCalled: func(topic string, val interface{}, opts ...pubsub.ValidatorOpt) error {
				return nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.RegisterMessageProcessor(providedTopic, providedIdentifier, &mock.MessageProcessorStub{})
		assert.True(t, errors.Is(err, expectedError))
	})
}

func TestMessagesHandler_pubsubCallback(t *testing.T) {
	t.Parallel()

	realPID, _ := core.NewPeerID("QmY33RXFSbFFpxD2ZfamQvXGULFUsxAYSR2VkTXVewuMNh")
	peerID := peer.ID(realPID)
	t.Run("transform and check message fails(nil msg) should return false", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		tp := &mock.MessageProcessorStub{}
		cb := mh.PubsubCallback(tp, providedTopic)
		assert.False(t, cb(context.Background(), peerID, nil))
	})
	t.Run("process message fails should return false", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PeersRatingHandler = &mock.PeersRatingHandlerStub{
			IncreaseRatingCalled: func(pid core.PeerID) {
				assert.Fail(t, "should not have been called")
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		tp := &mock.MessageProcessorStub{
			ProcessMessageCalled: func(message p2p.MessageP2P, fromConnectedPeer core.PeerID, source p2p.MessageHandler) ([]byte, error) {
				return nil, expectedError
			},
		}
		cb := mh.PubsubCallback(tp, providedTopic)
		assert.False(t, cb(context.Background(), peerID, createPubSubMsgWithTimestamp(time.Now().Unix(), realPID, args.Marshaller)))
	})
	t.Run("should work and return true", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		tp := &mock.MessageProcessorStub{}
		cb := mh.PubsubCallback(tp, providedTopic)
		assert.True(t, cb(context.Background(), peerID, createPubSubMsgWithTimestamp(time.Now().Unix(), realPID, args.Marshaller)))
	})
}

func TestMessagesHandler_PubsubCallbackExValidationResults(t *testing.T) {
	t.Parallel()

	realPID, _ := core.NewPeerID("QmY33RXFSbFFpxD2ZfamQvXGULFUsxAYSR2VkTXVewuMNh")
	peerID := peer.ID(realPID)
	msg := createPubSubMsgWithTimestamp(time.Now().Unix(), realPID, createMockArgMessagesHandler().Marshaller)

	t.Run("ignore result is preserved", func(t *testing.T) {
		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		topicProcs := &mock.TopicProcessorStub{
			GetListCalled: func() ([]string, []p2p.MessageProcessor) {
				return []string{"ignore"}, []p2p.MessageProcessor{&mock.MessageProcessorStub{
					ProcessMessageCalled: func(_ p2p.MessageP2P, _ core.PeerID, _ p2p.MessageHandler) ([]byte, error) {
						return []byte("id"), p2p.ErrMessageShouldBeIgnored
					},
				}}
			},
		}

		result := mh.PubsubCallbackEx(topicProcs, providedTopic)(context.Background(), peerID, msg)
		assert.Equal(t, pubsub.ValidationIgnore, result)
	})

	t.Run("reject takes precedence over accept and ignore", func(t *testing.T) {
		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		topicProcs := &mock.TopicProcessorStub{
			GetListCalled: func() ([]string, []p2p.MessageProcessor) {
				return []string{"ignore", "accept", "reject"}, []p2p.MessageProcessor{
					&mock.MessageProcessorStub{ProcessMessageCalled: func(_ p2p.MessageP2P, _ core.PeerID, _ p2p.MessageHandler) ([]byte, error) {
						return nil, p2p.ErrMessageShouldBeIgnored
					}},
					&mock.MessageProcessorStub{ProcessMessageCalled: func(_ p2p.MessageP2P, _ core.PeerID, _ p2p.MessageHandler) ([]byte, error) {
						return []byte("id"), nil
					}},
					&mock.MessageProcessorStub{ProcessMessageCalled: func(_ p2p.MessageP2P, _ core.PeerID, _ p2p.MessageHandler) ([]byte, error) {
						return nil, expectedError
					}},
				}
			},
		}

		result := mh.PubsubCallbackEx(topicProcs, providedTopic)(context.Background(), peerID, msg)
		assert.Equal(t, pubsub.ValidationReject, result)
	})

	t.Run("equivalent message is ignored", func(t *testing.T) {
		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		require.NoError(t, mh.RegisterMessageProcessor(providedTopic, "cache", &mock.MessageProcessorStub{}))
		topicProcs := &mock.TopicProcessorStub{
			GetListCalled: func() ([]string, []p2p.MessageProcessor) {
				return []string{"accept"}, []p2p.MessageProcessor{&mock.MessageProcessorStub{
					ProcessMessageCalled: func(_ p2p.MessageP2P, _ core.PeerID, _ p2p.MessageHandler) ([]byte, error) {
						return []byte("same id"), nil
					},
				}}
			},
		}
		callback := mh.PubsubCallbackEx(topicProcs, providedTopic)

		assert.Equal(t, pubsub.ValidationAccept, callback(context.Background(), peerID, msg))
		assert.Equal(t, pubsub.ValidationIgnore, callback(context.Background(), peerID, msg))
	})

	t.Run("concurrent equivalent messages have one winner", func(t *testing.T) {
		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		require.NoError(t, mh.RegisterMessageProcessor(providedTopic, "cache", &mock.MessageProcessorStub{}))
		topicProcs := &mock.TopicProcessorStub{
			GetListCalled: func() ([]string, []p2p.MessageProcessor) {
				return []string{"accept"}, []p2p.MessageProcessor{&mock.MessageProcessorStub{
					ProcessMessageCalled: func(_ p2p.MessageP2P, _ core.PeerID, _ p2p.MessageHandler) ([]byte, error) {
						return []byte("same concurrent id"), nil
					},
				}}
			},
		}
		callback := mh.PubsubCallbackEx(topicProcs, providedTopic)
		var accepted atomic.Int32
		var ignored atomic.Int32
		var wg sync.WaitGroup
		const numCalls = 100
		wg.Add(numCalls)
		for range numCalls {
			go func() {
				defer wg.Done()
				switch callback(context.Background(), peerID, msg) {
				case pubsub.ValidationAccept:
					accepted.Add(1)
				case pubsub.ValidationIgnore:
					ignored.Add(1)
				}
			}()
		}
		wg.Wait()

		assert.Equal(t, int32(1), accepted.Load())
		assert.Equal(t, int32(numCalls-1), ignored.Load())
	})
}

func TestMessagesHandler_UnregisterMessageProcessor(t *testing.T) {
	t.Parallel()

	t.Run("missing topic should work", func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)

		err := mh.UnregisterMessageProcessor(providedTopic, providedIdentifier)
		assert.Nil(t, err)
	})
	t.Run("remove topic processor returns error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		processors := map[string]libp2p.TopicProcessor{
			providedTopic: &mock.TopicProcessorStub{
				RemoveTopicProcessorCalled: func(identifier string) error {
					return expectedError
				},
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.UnregisterMessageProcessor(providedTopic, providedIdentifier)
		assert.Equal(t, expectedError, err)
	})
	t.Run("empty identifiers should work", func(t *testing.T) {
		t.Parallel()

		processors := map[string]libp2p.TopicProcessor{
			providedTopic: &mock.TopicProcessorStub{
				GetListCalled: func() ([]string, []p2p.MessageProcessor) {
					return []string{}, nil
				},
			},
		}
		args := createMockArgMessagesHandler()
		wasCalled := false
		args.PubSub = &mock.PubSubStub{
			UnregisterTopicValidatorCalled: func(topic string) error {
				wasCalled = true
				return nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.UnregisterMessageProcessor(providedTopic, providedIdentifier)
		assert.Nil(t, err)
		assert.True(t, wasCalled)
	})
	t.Run("identifiers left should work", func(t *testing.T) {
		t.Parallel()

		processors := map[string]libp2p.TopicProcessor{
			providedTopic: &mock.TopicProcessorStub{
				GetListCalled: func() ([]string, []p2p.MessageProcessor) {
					return []string{"id1", "id2"}, nil
				},
			},
		}
		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			UnregisterTopicValidatorCalled: func(topic string) error {
				assert.Fail(t, "should not have been called")
				return nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.UnregisterMessageProcessor(providedTopic, providedIdentifier)
		assert.Nil(t, err)
	})
}

func TestMessagesHandler_UnregisterAllMessageProcessors(t *testing.T) {
	t.Parallel()

	t.Run("pubSub returns error", func(t *testing.T) {
		t.Parallel()

		processors := map[string]libp2p.TopicProcessor{
			"topic1": &mock.TopicProcessorStub{
				RemoveTopicProcessorCalled: func(identifier string) error {
					return nil
				},
			},
			"topic2": &mock.TopicProcessorStub{
				RemoveTopicProcessorCalled: func(identifier string) error {
					return nil
				},
			},
		}
		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			UnregisterTopicValidatorCalled: func(topic string) error {
				return expectedError
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.UnregisterAllMessageProcessors()
		assert.Equal(t, expectedError, err)
	})
	t.Run("should work", func(t *testing.T) {
		t.Parallel()

		processors := map[string]libp2p.TopicProcessor{
			"topic1": &mock.TopicProcessorStub{
				RemoveTopicProcessorCalled: func(identifier string) error {
					return nil
				},
			},
			"topic2": &mock.TopicProcessorStub{
				RemoveTopicProcessorCalled: func(identifier string) error {
					return nil
				},
			},
		}
		expectedCounters := uint32(len(processors))
		args := createMockArgMessagesHandler()
		counterUnregister := uint32(0)
		args.PubSub = &mock.PubSubStub{
			UnregisterTopicValidatorCalled: func(topic string) error {
				atomic.AddUint32(&counterUnregister, 1)
				return nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.UnregisterAllMessageProcessors()
		assert.Nil(t, err)
		assert.Equal(t, 0, len(processors))
		assert.Equal(t, expectedCounters, atomic.LoadUint32(&counterUnregister))
	})
}

func TestMessagesHandler_SendToConnectedPeer(t *testing.T) {
	t.Parallel()

	t.Run("data not sendable should error", func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)
		err := mh.SendToConnectedPeer(providedTopic, []byte(""), providedPid)
		assert.True(t, errors.Is(err, p2p.ErrEmptyBufferToSend))
	})
	t.Run("marshal returns error should return nil", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.Marshaller = &testscommon.MarshallerStub{
			MarshalCalled: func(obj interface{}) ([]byte, error) {
				return nil, expectedError
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)
		err := mh.SendToConnectedPeer(providedTopic, providedData, providedPid)
		assert.Nil(t, err)
	})
	t.Run("should work to other peers", func(t *testing.T) {
		t.Parallel()

		providedPeer := core.PeerID("provided pid")
		providedSendableData := []byte("provided data")
		args := createMockArgMessagesHandler()
		args.Marshaller = &testscommon.MarshallerStub{
			MarshalCalled: func(obj interface{}) ([]byte, error) {
				return providedSendableData, nil
			},
		}
		wasCalled := false
		args.DirectSender = &mock.DirectSenderStub{
			SendCalled: func(topic string, buff []byte, peer core.PeerID) error {
				wasCalled = true
				assert.Equal(t, providedTopic, topic)
				assert.Equal(t, providedSendableData, buff)
				assert.Equal(t, providedPeer, peer)
				return nil
			},
		}

		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)
		err := mh.SendToConnectedPeer(providedTopic, providedData, providedPeer)
		assert.Nil(t, err)
		assert.True(t, wasCalled)
	})
	t.Run("send to self, NewMessage fails", func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)

		err := mh.SendToConnectedPeer(providedTopic, providedData, providedPid)
		assert.NotNil(t, err)
	})
	realPID, _ := core.NewPeerID("QmY33RXFSbFFpxD2ZfamQvXGULFUsxAYSR2VkTXVewuMNh")
	t.Run("send to self, check message fails", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PeerID = realPID
		counter := 0
		args.SyncTimer = &mock.SyncTimerStub{
			CurrentTimeCalled: func() time.Time {
				counter++
				if counter == 1 {
					// message is from the future
					return time.Time{}.Add(time.Hour)
				}

				return time.Time{}
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		err := mh.SendToConnectedPeer(providedTopic, providedData, realPID)
		assert.NotNil(t, err)
	})
	t.Run("send to self, nil topic procs should error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PeerID = realPID
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		err := mh.SendToConnectedPeer(providedTopic, providedData, realPID)
		assert.True(t, errors.Is(err, p2p.ErrNilValidator))
	})
	t.Run("send to self, should work", func(t *testing.T) {
		t.Parallel()

		processors := map[string]libp2p.TopicProcessor{
			providedTopic: &mock.TopicProcessorStub{
				GetListCalled: func() ([]string, []p2p.MessageProcessor) {
					return []string{providedTopic}, []p2p.MessageProcessor{&mock.MessageProcessorStub{}}
				},
			},
		}
		args := createMockArgMessagesHandler()
		args.PeerID = realPID
		ch := make(chan *libp2p.SendableData)
		args.PeersRatingHandler = &mock.PeersRatingHandlerStub{
			IncreaseRatingCalled: func(pid core.PeerID) {
				assert.Equal(t, realPID, pid)
				ch <- &libp2p.SendableData{}
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.SendToConnectedPeer(providedTopic, providedData, realPID)
		assert.Nil(t, err)
		waitForChannelBlockingWithFinalCheck(t, ch, func() {})
	})
	t.Run("send to self, should work, but one message fails to process", func(t *testing.T) {
		t.Parallel()

		counter := uint32(0)
		providedMsgProcessors := []p2p.MessageProcessor{
			&mock.MessageProcessorStub{
				ProcessMessageCalled: func(message p2p.MessageP2P, fromConnectedPeer core.PeerID, source p2p.MessageHandler) ([]byte, error) {
					atomic.AddUint32(&counter, 1)
					return nil, expectedError
				},
			}, &mock.MessageProcessorStub{
				ProcessMessageCalled: func(message p2p.MessageP2P, fromConnectedPeer core.PeerID, source p2p.MessageHandler) ([]byte, error) {
					atomic.AddUint32(&counter, 1)
					return nil, nil
				},
			},
		}
		processors := map[string]libp2p.TopicProcessor{
			providedTopic: &mock.TopicProcessorStub{
				GetListCalled: func() ([]string, []p2p.MessageProcessor) {
					return []string{providedTopic, providedTopic}, providedMsgProcessors
				},
			},
		}
		args := createMockArgMessagesHandler()
		args.PeerID = realPID
		args.PeersRatingHandler = &mock.PeersRatingHandlerStub{
			IncreaseRatingCalled: func(pid core.PeerID) {
				assert.Fail(t, "should have not been called")
			},
		}
		ch := make(chan *libp2p.SendableData)
		debugger := &mock.DebuggerStub{
			AddIncomingMessageCalled: func(topic string, size uint64, isRejected bool) {
				assert.Equal(t, providedTopic, topic)
				ch <- &libp2p.SendableData{}
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutineAndProcessors(args, processors)
		assert.NotNil(t, mh)

		err := mh.SetDebugger(debugger)
		assert.Nil(t, err)

		err = mh.SendToConnectedPeer(providedTopic, providedData, realPID)
		assert.Nil(t, err)
		waitForChannelBlockingWithFinalCheck(t, ch, func() {
			assert.Equal(t, uint32(2), atomic.LoadUint32(&counter))
		})
	})
}

func waitForChannelBlockingWithFinalCheck(t *testing.T, ch chan *libp2p.SendableData, finalCheck func()) {
	for {
		select {
		case <-ch:
			time.Sleep(time.Millisecond * 50) // allow processing to end
			finalCheck()
			return
		case <-time.After(time.Second * 3):
			assert.Fail(t, "failed due to timeout")
			return
		}
	}
}

func checkForPanic(t *testing.T) {
	r := recover()
	if r != nil {
		assert.Fail(t, fmt.Sprintf("should not have panicked: %v", r))
	}
}

func TestMessagesHandler_blacklistPid(t *testing.T) {
	t.Parallel()

	t.Run("pid already denied should return", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		wasCalled := false
		args.ConnMonitor = &mock.ConnectionMonitorStub{
			PeerDenialEvaluatorCalled: func() p2p.PeerDenialEvaluator {
				return &mock.PeerDenialEvaluatorStub{
					IsDeniedCalled: func(pid core.PeerID) bool {
						wasCalled = true
						assert.Equal(t, providedPid, pid)
						return true
					},
				}
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		mh.BlacklistPid(providedPid, time.Second)
		assert.True(t, wasCalled)
	})
	t.Run("empty pid should return", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.ConnMonitor = &mock.ConnectionMonitorStub{
			PeerDenialEvaluatorCalled: func() p2p.PeerDenialEvaluator {
				return &mock.PeerDenialEvaluatorStub{
					UpsertPeerIDCalled: func(pid core.PeerID, duration time.Duration) error {
						assert.Fail(t, "should not have been called")
						return nil
					},
				}
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		mh.BlacklistPid("", time.Second)
	})
	t.Run("upsert returns error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		wasCalled := false
		args.ConnMonitor = &mock.ConnectionMonitorStub{
			PeerDenialEvaluatorCalled: func() p2p.PeerDenialEvaluator {
				return &mock.PeerDenialEvaluatorStub{
					UpsertPeerIDCalled: func(pid core.PeerID, duration time.Duration) error {
						wasCalled = true
						return expectedError
					},
				}
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		mh.BlacklistPid(providedPid, time.Second)
		assert.True(t, wasCalled)
	})
}

func TestMessagesHandler_transformAndCheckMessage(t *testing.T) {
	t.Parallel()

	realPID, _ := core.NewPeerID("QmY33RXFSbFFpxD2ZfamQvXGULFUsxAYSR2VkTXVewuMNh")
	t.Run("new message fails", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		wasCalled := false
		args.ConnMonitor = &mock.ConnectionMonitorStub{
			PeerDenialEvaluatorCalled: func() p2p.PeerDenialEvaluator {
				return &mock.PeerDenialEvaluatorStub{
					UpsertPeerIDCalled: func(pid core.PeerID, duration time.Duration) error {
						wasCalled = true
						return nil
					},
				}
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		pubSubMsg := createPubSubMsgWithTimestamp(time.Now().Unix(), realPID, args.Marshaller)
		pubSubMsg.Topic = nil // fail NewMessage
		msg, err := mh.TransformAndCheckMessage(pubSubMsg, "pid", providedTopic)
		assert.Nil(t, msg)
		assert.NotNil(t, err)
		assert.True(t, wasCalled)
	})
	t.Run("validate timestamp fails, message in the future", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		timeStamp := time.Now().Unix() + 1
		timeStamp += int64(libp2p.AcceptMessagesInAdvanceDuration.Seconds())
		pubSubMsg := createPubSubMsgWithTimestamp(timeStamp, realPID, args.Marshaller)
		msg, err := mh.TransformAndCheckMessage(pubSubMsg, realPID, providedTopic)
		assert.Nil(t, msg)
		assert.True(t, errors.Is(err, p2p.ErrMessageTooNew))
	})
	t.Run("validate timestamp fails, message too old", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		timeStamp := time.Now().Unix() - 1
		timeStamp -= int64(libp2p.AcceptMessagesInAdvanceDuration.Seconds())
		timeStamp -= int64(libp2p.PubsubTimeCacheDuration.Seconds())
		pubSubMsg := createPubSubMsgWithTimestamp(timeStamp, realPID, args.Marshaller)
		msg, err := mh.TransformAndCheckMessage(pubSubMsg, realPID, providedTopic)
		assert.Nil(t, msg)
		assert.True(t, errors.Is(err, p2p.ErrMessageTooOld))
	})
	t.Run("validate timestamp fails from self, message too old", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PeerID = realPID
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		timeStamp := time.Now().Unix() - 1
		timeStamp -= int64(libp2p.AcceptMessagesInAdvanceDuration.Seconds())
		timeStamp -= int64(libp2p.PubsubTimeCacheDuration.Seconds())
		pubSubMsg := createPubSubMsgWithTimestamp(timeStamp, realPID, args.Marshaller)
		msg, err := mh.TransformAndCheckMessage(pubSubMsg, realPID, providedTopic)
		assert.Nil(t, msg)
		assert.True(t, errors.Is(err, p2p.ErrMessageTooOld))
	})
	t.Run("should work", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		pubSubMsg := createPubSubMsgWithTimestamp(time.Now().Unix(), realPID, args.Marshaller)
		msg, err := mh.TransformAndCheckMessage(pubSubMsg, realPID, providedTopic)
		assert.NotNil(t, msg)
		assert.Nil(t, err)
	})
}

func createPubSubMsgWithTimestamp(timestamp int64, pid core.PeerID, marshaller marshal.Marshalizer) *pubsub.Message {
	innerMessage := &data.TopicMessage{
		Payload:   providedData,
		Timestamp: timestamp,
		Version:   1,
	}

	buff, _ := marshaller.Marshal(innerMessage)
	return &pubsub.Message{
		Message: &pubsubPb.Message{
			From:      pid.Bytes(),
			Data:      buff,
			Topic:     &providedTopic,
			Signature: pid.Bytes(),
		},
	}
}

func TestMessagesHandler_CreateTopic(t *testing.T) {
	t.Parallel()

	t.Run("existing topic should return nil", func(t *testing.T) {
		t.Parallel()

		topics := map[string]libp2p.PubSubTopic{
			providedTopic: &mock.PubSubTopicStub{},
		}
		args := createMockArgMessagesHandler()
		mh := libp2p.NewMessagesHandlerWithTopics(args, topics, false)
		assert.NotNil(t, mh)

		err := mh.CreateTopic(providedTopic, false)
		assert.Nil(t, err)
	})
	t.Run("pubSub Join returns error", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PubSub = &mock.PubSubStub{
			JoinCalled: func(topic string, opts ...pubsub.TopicOpt) (*pubsub.Topic, error) {
				return nil, expectedError
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		err := mh.CreateTopic(providedTopic, false)
		assert.True(t, errors.Is(err, expectedError))
	})
}

func TestMessagesHandler_HasTopic(t *testing.T) {
	t.Parallel()

	mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
	assert.NotNil(t, mh)

	assert.False(t, mh.HasTopic(providedTopic))
}

func TestMessagesHandler_UnJoinAllTopics(t *testing.T) {
	t.Parallel()

	counterGetAllTopics := 0
	counterCancel := 0
	topics := map[string]libp2p.PubSubTopic{
		"topic1": &mock.PubSubTopicStub{
			CloseCalled: func() error {
				counterGetAllTopics++
				return nil
			},
		},
		"topic2": &mock.PubSubTopicStub{
			CloseCalled: func() error {
				counterGetAllTopics++
				return expectedError
			},
		},
	}
	subscriptions := map[string]libp2p.PubSubSubscription{
		"topic1": &mock.PubSubSubscriptionStub{
			CancelCalled: func() {
				counterCancel++
			},
		},
		"topic2": &mock.PubSubSubscriptionStub{
			CancelCalled: func() {
				counterCancel++
			},
		},
	}
	args := createMockArgMessagesHandler()
	mh := libp2p.NewMessagesHandlerWithNoRoutineTopicsAndSubscriptions(args, topics, subscriptions)
	assert.NotNil(t, mh)

	err := mh.UnJoinAllTopics()
	assert.Equal(t, expectedError, err)
	assert.Equal(t, 2, counterGetAllTopics)
	assert.Equal(t, 2, counterCancel)
}

func TestMessagesHandler_Close(t *testing.T) {
	t.Parallel()

	defer checkForPanic(t)
	args := createMockArgMessagesHandler()
	errCloseCLB := fmt.Errorf("%w for CLB", expectedError)
	errCloseDebugger := fmt.Errorf("%w for debugger", expectedError)
	args.OutgoingCLB = &mock.ChannelLoadBalancerStub{
		CloseCalled: func() error {
			return errCloseCLB
		},
	}
	debugger := &mock.DebuggerStub{
		CloseCalled: func() error {
			return errCloseDebugger
		},
	}

	mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
	assert.NotNil(t, mh)
	_ = mh.SetDebugger(debugger)
	err := mh.Close()
	assert.Equal(t, errCloseDebugger, err)
}

func TestMessagesHandler_ProcessReceivedMessage(t *testing.T) {
	t.Parallel()

	t.Run("nil message should return nil", func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)
		_, err := mh.ProcessReceivedMessage(nil, "pid", &mock.MessageHandlerStub{})
		assert.Nil(t, err)
	})
	t.Run("nil source should return nil", func(t *testing.T) {
		t.Parallel()

		mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
		assert.NotNil(t, mh)
		_, err := mh.ProcessReceivedMessage(&message.Message{}, "pid", nil)
		assert.Nil(t, err)
	})
	t.Run("remote peer without capacity should error", func(t *testing.T) {
		t.Parallel()

		remotePID, err := core.NewPeerID("QmY33RXFSbFFpxD2ZfamQvXGULFUsxAYSR2VkTXVewuMNh")
		require.NoError(t, err)
		args := createMockArgMessagesHandler()
		args.PeerThrottler = &mock.DirectMsgThrottlerHandlerStub{
			TryStartProcessingCalled: func(pid core.PeerID) bool {
				assert.Equal(t, remotePID, pid)
				return false
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		require.NotNil(t, mh)
		require.NoError(t, mh.RegisterMessageProcessor(providedTopic, providedIdentifier, &mock.MessageProcessorStub{}))

		pubSubMsg := createPubSubMsgWithTimestamp(time.Now().Unix(), remotePID, args.Marshaller)
		msg, err := libp2p.NewMessage(pubSubMsg, args.Marshaller, p2p.Direct)
		require.NoError(t, err)

		_, err = mh.ProcessReceivedMessage(msg, remotePID, &mock.MessageHandlerStub{})
		assert.ErrorIs(t, err, p2p.ErrTooManyGoroutines)
	})
	t.Run("remote capacity should be released after processing", func(t *testing.T) {
		t.Parallel()

		remotePID, err := core.NewPeerID("QmY33RXFSbFFpxD2ZfamQvXGULFUsxAYSR2VkTXVewuMNh")
		require.NoError(t, err)
		peerThrottler, err := libp2p.NewDirectMsgThrottlerHandler(libp2p.ArgDirectMsgThrottlerHandler{
			MaxGoroutinesPerPeer: 1,
		})
		require.NoError(t, err)

		firstStarted := make(chan struct{})
		finishFirst := make(chan struct{})
		firstFinished := make(chan struct{})
		var numCalls atomic.Int32
		processor := &mock.MessageProcessorStub{
			ProcessMessageCalled: func(_ p2p.MessageP2P, _ core.PeerID, _ p2p.MessageHandler) ([]byte, error) {
				if numCalls.Add(1) == 1 {
					close(firstStarted)
					<-finishFirst
					close(firstFinished)
				}

				return nil, nil
			},
		}
		args := createMockArgMessagesHandler()
		args.PeerThrottler = peerThrottler
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		require.NotNil(t, mh)
		require.NoError(t, mh.RegisterMessageProcessor(providedTopic, providedIdentifier, processor))

		pubSubMsg := createPubSubMsgWithTimestamp(time.Now().Unix(), remotePID, args.Marshaller)
		msg, err := libp2p.NewMessage(pubSubMsg, args.Marshaller, p2p.Direct)
		require.NoError(t, err)
		_, err = mh.ProcessReceivedMessage(msg, remotePID, &mock.MessageHandlerStub{})
		require.NoError(t, err)
		select {
		case <-firstStarted:
		case <-time.After(time.Second):
			require.Fail(t, "first message was not processed")
		}

		_, err = mh.ProcessReceivedMessage(msg, remotePID, &mock.MessageHandlerStub{})
		assert.ErrorIs(t, err, p2p.ErrTooManyGoroutines)

		close(finishFirst)
		select {
		case <-firstFinished:
		case <-time.After(time.Second):
			require.Fail(t, "first message did not finish")
		}
		require.Eventually(t, func() bool {
			_, processErr := mh.ProcessReceivedMessage(msg, remotePID, &mock.MessageHandlerStub{})
			return processErr == nil
		}, time.Second, time.Millisecond)
	})
	t.Run("send to self should not consume remote capacity", func(t *testing.T) {
		t.Parallel()

		selfPID, err := core.NewPeerID("QmY33RXFSbFFpxD2ZfamQvXGULFUsxAYSR2VkTXVewuMNh")
		require.NoError(t, err)
		args := createMockArgMessagesHandler()
		args.PeerID = selfPID
		args.PeerThrottler = &mock.DirectMsgThrottlerHandlerStub{
			TryStartProcessingCalled: func(_ core.PeerID) bool {
				assert.Fail(t, "should not throttle send-to-self processing")
				return false
			},
			EndProcessingCalled: func(_ core.PeerID) {
				assert.Fail(t, "should not release unreserved capacity")
			},
		}
		processed := make(chan struct{}, 1)
		processor := &mock.MessageProcessorStub{
			ProcessMessageCalled: func(_ p2p.MessageP2P, _ core.PeerID, _ p2p.MessageHandler) ([]byte, error) {
				processed <- struct{}{}
				return nil, nil
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		require.NotNil(t, mh)
		require.NoError(t, mh.RegisterMessageProcessor(providedTopic, providedIdentifier, processor))

		pubSubMsg := createPubSubMsgWithTimestamp(time.Now().Unix(), selfPID, args.Marshaller)
		msg, err := libp2p.NewMessage(pubSubMsg, args.Marshaller, p2p.Direct)
		require.NoError(t, err)
		_, err = mh.ProcessReceivedMessage(msg, selfPID, &mock.MessageHandlerStub{})
		require.NoError(t, err)

		select {
		case <-processed:
		case <-time.After(time.Second):
			assert.Fail(t, "self message was not processed")
		}
	})
}

func TestMessagesHandler_IncreaseRatingIfNeeded(t *testing.T) {
	t.Parallel()

	realPID, _ := core.NewPeerID("QmY33RXFSbFFpxD2ZfamQvXGULFUsxAYSR2VkTXVewuMNh")
	t.Run("broadcast message should not increase rating", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PeersRatingHandler = &mock.PeersRatingHandlerStub{
			IncreaseRatingCalled: func(pid core.PeerID) {
				assert.Fail(t, "should not have been called")
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		providedPubSubMsg := createPubSubMsgWithTimestamp(time.Now().Unix(), realPID, args.Marshaller)
		msg, _ := libp2p.NewMessage(providedPubSubMsg, args.Marshaller, p2p.Broadcast)
		mh.IncreaseRatingIfNeeded(msg, realPID)
	})
	t.Run("request message should not increase rating", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		args.PeersRatingHandler = &mock.PeersRatingHandlerStub{
			IncreaseRatingCalled: func(pid core.PeerID) {
				assert.Fail(t, "should not have been called")
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		providedPubSubMsg := createPubSubMsgWithTimestamp(time.Now().Unix(), realPID, args.Marshaller)
		requestTopic := fmt.Sprintf("topic_%s", core.TopicRequestSuffix)
		providedPubSubMsg.Topic = &requestTopic
		msg, _ := libp2p.NewMessage(providedPubSubMsg, args.Marshaller, p2p.Direct)
		mh.IncreaseRatingIfNeeded(msg, realPID)
	})
	t.Run("should increase rating", func(t *testing.T) {
		t.Parallel()

		args := createMockArgMessagesHandler()
		wasCalled := false
		args.PeersRatingHandler = &mock.PeersRatingHandlerStub{
			IncreaseRatingCalled: func(pid core.PeerID) {
				assert.Equal(t, realPID, pid)
				wasCalled = true
			},
		}
		mh := libp2p.NewMessagesHandlerWithNoRoutine(args)
		assert.NotNil(t, mh)

		providedPubSubMsg := createPubSubMsgWithTimestamp(time.Now().Unix(), realPID, args.Marshaller)
		msg, _ := libp2p.NewMessage(providedPubSubMsg, args.Marshaller, p2p.Direct)
		mh.IncreaseRatingIfNeeded(msg, realPID)
		assert.True(t, wasCalled)
	})
}

func TestMessagesHandler_SetDebugger(t *testing.T) {
	t.Parallel()

	mh := libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
	assert.NotNil(t, mh)

	err := mh.SetDebugger(nil)
	assert.Equal(t, p2p.ErrNilDebugger, err)

	err = mh.SetDebugger(&mock.DebuggerStub{})
	assert.Nil(t, err)
}

func TestMessagesHandler_IsInterfaceNil(t *testing.T) {
	t.Parallel()

	args := createMockArgMessagesHandler()
	args.Logger = nil
	mh, _ := libp2p.NewMessagesHandler(args)
	assert.True(t, mh.IsInterfaceNil())

	mh = libp2p.NewMessagesHandlerWithNoRoutine(createMockArgMessagesHandler())
	assert.False(t, mh.IsInterfaceNil())
}

func TestMessagesHandler_InvalidTimestampLogsBoundedSequence(t *testing.T) {
	args := createMockArgMessagesHandler()
	var fields []interface{}
	args.Logger = &testscommon.LoggerStub{TraceCalled: func(msg string, values ...interface{}) {
		if msg == "received an invalid message" {
			fields = values[0].([]interface{})
		}
	}}
	handler, err := libp2p.NewMessagesHandler(args)
	require.NoError(t, err)
	defer func() { _ = handler.Close() }()
	for _, size := range []int{0, 8, 16, 17} {
		fields = nil
		msg := &message.Message{SeqNoField: bytes.Repeat([]byte{0xab}, size)}
		_, err = handler.ProcessReceivedMessage(msg, providedPid, handler)
		require.ErrorIs(t, err, p2p.ErrMessageTooOld)
		want := strings.Repeat("ab", min(size, 16))
		if size > 16 {
			want += "..."
		}
		idx := slices.Index(fields, any("sequence"))
		require.NotEqual(t, -1, idx)
		require.Equal(t, want, fields[idx+1])
	}
}
