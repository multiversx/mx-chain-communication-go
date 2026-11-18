package p2p_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/multiversx/mx-chain-communication-go/p2p"
	"github.com/multiversx/mx-chain-communication-go/p2p/message"
	"github.com/multiversx/mx-chain-core-go/core"
	"github.com/stretchr/testify/assert"
)

func TestDiagnosticFormattingBounds(t *testing.T) {
	for _, size := range []int{0, 39, 128, 129} {
		pid := core.PeerID(strings.Repeat("a", size))
		if size > 128 {
			assert.Equal(t, "<oversized>", p2p.PeerIDForLog(pid))
			assert.Equal(t, "<oversized>", p2p.PeerIdToShortString(pid))
		} else {
			pretty := pid.Pretty()
			assert.Equal(t, pretty, p2p.PeerIDForLog(pid))
			want := pretty
			if len(want) > 12 {
				want = "..." + pretty[len(pretty)-12:]
			}
			assert.Equal(t, want, p2p.MessageOriginatorPid(&message.Message{PeerField: pid}))
		}
	}
	seq := bytes.Repeat([]byte{0xab}, 17)
	assert.Equal(t, strings.Repeat("ab", len(seq)), p2p.MessageOriginatorSeq(&message.Message{SeqNoField: seq}))
}
