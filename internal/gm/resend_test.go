package gm

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
)

func TestResendWireFormat(t *testing.T) {
	b, err := proto.Marshal(&gmext.ResendMessageRequest{
		MessageId: "m", Conversation: &gmext.ConversationRef{ConversationId: "c"}})
	require.NoError(t, err)
	require.Equal(t, []byte{0x12, 0x01, 'm', 0x2a, 0x03, 0x0a, 0x01, 'c'}, b)
	b, err = proto.Marshal(&gmext.ResendMessageRequest{
		MessageId: "m", AsText: true, Conversation: &gmext.ConversationRef{ConversationId: "c"}})
	require.NoError(t, err)
	require.Equal(t, []byte{0x12, 0x01, 'm', 0x18, 0x01, 0x2a, 0x03, 0x0a, 0x01, 'c'}, b)
}
