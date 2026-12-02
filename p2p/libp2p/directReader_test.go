package libp2p

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"testing/iotest"

	ggio "github.com/gogo/protobuf/io"
	pb "github.com/libp2p/go-libp2p-pubsub/pb"
	"github.com/stretchr/testify/require"
)

func TestReadDirectMessageCompatibleFraming(t *testing.T) {
	var wire bytes.Buffer
	writer := ggio.NewDelimitedWriter(&wire)
	topic := "frames"
	messages := []*pb.Message{
		{},
		{From: []byte("first"), Topic: &topic, Seqno: []byte{1}, Signature: []byte("signature")},
		{Data: bytes.Repeat([]byte{2}, 4093)},
		{Data: bytes.Repeat([]byte{3}, 4094)},
		{Data: bytes.Repeat([]byte{4}, maxSendBuffSize-4)},
		{Data: []byte("last")},
	}
	require.Equal(t, 4096, messages[2].Size())
	require.Equal(t, 4097, messages[3].Size())
	require.Equal(t, maxSendBuffSize, messages[4].Size())
	for _, msg := range messages {
		require.NoError(t, writer.WriteMsg(msg))
	}

	reader := bufio.NewReader(iotest.HalfReader(&wire))
	var received []*pb.Message
	for range messages {
		msg := &pb.Message{}
		require.NoError(t, readDirectMessage(reader, msg))
		received = append(received, msg)
	}
	require.Equal(t, messages, received)
	require.ErrorIs(t, readDirectMessage(reader, &pb.Message{}), io.EOF)
}

func TestReadDirectMessageFrameErrors(t *testing.T) {
	for _, test := range []struct {
		name     string
		length   uint64
		body     []byte
		expected error
	}{
		{"above maximum", uint64(maxSendBuffSize) + 1, nil, io.ErrShortBuffer},
		{"maximum uint64", ^uint64(0), nil, io.ErrShortBuffer},
		{"before small body", 10, nil, io.EOF},
		{"before large body", uint64(maxSendBuffSize), nil, io.EOF},
		{"partial small body", 10, []byte{1}, io.ErrUnexpectedEOF},
		{"partial large body", uint64(maxSendBuffSize), []byte{1}, io.ErrUnexpectedEOF},
		{"ends at buffer boundary", 8192, make([]byte, 2048), io.ErrUnexpectedEOF},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := append(binary.AppendUvarint(nil, test.length), test.body...)
			require.ErrorIs(t, readDirectMessage(bufio.NewReader(bytes.NewReader(wire)), &pb.Message{}), test.expected)
		})
	}

	for _, length := range []uint64{10, uint64(maxSendBuffSize)} {
		prefix := binary.AppendUvarint(nil, length)
		reader := io.MultiReader(bytes.NewReader(prefix), iotest.ErrReader(io.ErrClosedPipe))
		require.ErrorIs(t, readDirectMessage(bufio.NewReader(reader), &pb.Message{}), io.ErrClosedPipe)
	}

	for _, wire := range [][]byte{{0x80}, {1, 0xff}, bytes.Repeat([]byte{0xff}, 11)} {
		require.Error(t, readDirectMessage(bufio.NewReader(bytes.NewReader(wire)), &pb.Message{}))
	}
}

func TestReadDirectMessageFinalReadWithError(t *testing.T) {
	msg := &pb.Message{Data: bytes.Repeat([]byte{42}, 8192)}
	var wire bytes.Buffer
	require.NoError(t, ggio.NewDelimitedWriter(&wire).WriteMsg(msg))
	full := wire.Bytes()
	for _, length := range []int{len(full) - 1, len(full)} {
		input := io.MultiReader(bytes.NewReader(full[:length]), iotest.ErrReader(io.ErrClosedPipe))
		reader := bufio.NewReader(iotest.DataErrReader(input))
		var got pb.Message
		err := readDirectMessage(reader, &got)
		if length < len(full) {
			require.ErrorIs(t, err, io.ErrClosedPipe)
		} else {
			require.NoError(t, err)
			require.Equal(t, msg.Data, got.Data)
		}
	}
}

type readSizeRecorder struct {
	io.Reader
	largest int
}

func (rec *readSizeRecorder) Read(p []byte) (int, error) {
	rec.largest = max(rec.largest, len(p))
	return rec.Reader.Read(p)
}

func TestReadDirectMessageStartsWithSmallReads(t *testing.T) {
	prefix := binary.AppendUvarint(nil, 64*1024)
	source := &readSizeRecorder{Reader: bytes.NewReader(prefix)}
	reader := bufio.NewReader(source)
	require.ErrorIs(t, readDirectMessage(reader, &pb.Message{}), io.EOF)
	require.LessOrEqual(t, source.largest, reader.Size())
}
