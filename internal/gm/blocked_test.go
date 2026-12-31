package gm

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/proto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
)

func TestBlockedRequestIsEmptyOnTheWire(t *testing.T) {
	b, err := proto.Marshal(&gmext.FetchBlockedContactsRequest{})
	require.NoError(t, err)
	require.Empty(t, b, "the web client sets no limit")
}

func TestBlockedAnswerDecodesEveryNumber(t *testing.T) {
	// {2: {2: "A", 3: {2: "1"}, 3: {2: "2"}}}
	got, err := decodeBlocked([]byte{0x12, 0x0d, 0x12, 0x01, 'A', 0x1a, 0x03, 0x12, 0x01, '1', 0x1a, 0x03, 0x12, 0x01, '2'})
	require.NoError(t, err)
	require.Len(t, got.GetContacts(), 1)
	require.Equal(t, "A", got.GetContacts()[0].GetName())
	require.Len(t, got.GetContacts()[0].GetNumbers(), 2)
	got, err = decodeBlocked(nil)
	require.NoError(t, err, "nobody is blocked")
	require.Empty(t, got.GetContacts())
	_, err = decodeBlocked([]byte{0xff})
	require.Error(t, err)
}

func TestBlockedReplyWithoutEncryptedDataIsAnError(t *testing.T) {
	_, err := blockedAnswer(&libgm.IncomingRPCMessage{
		Message: &gmproto.RPCMessageData{UnencryptedData: []byte("SECRET")},
	})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "SECRET")
}

func TestBlockedReplyThatDecryptsToNothingIsAnEmptyList(t *testing.T) {
	got, err := blockedAnswer(&libgm.IncomingRPCMessage{
		Message:       &gmproto.RPCMessageData{EncryptedData: []byte{1}},
		DecryptedData: []byte{},
	})
	require.NoError(t, err)
	require.Empty(t, got.GetContacts())
}
