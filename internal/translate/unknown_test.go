package translate_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/translate"
)

func withUnknown(raw []byte) *gmproto.Conversation {
	c := &gmproto.Conversation{ConversationID: "c1"}
	c.ProtoReflect().SetUnknown(raw)
	return c
}

func varint(raw []byte, field protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(raw, field, protowire.VarintType), v)
}

func TestMutedComesFromUnknownField7(t *testing.T) {
	bytes7 := protowire.AppendBytes(protowire.AppendTag(nil, 7, protowire.BytesType), []byte{1})
	cases := map[string]struct {
		raw  []byte
		want bool
	}{
		"absent":            {nil, false},
		"true":              {varint(nil, 7, 1), true},
		"false":             {varint(nil, 7, 0), false},
		"after others":      {varint(varint(nil, 30, 1), 7, 1), true},
		"only others":       {varint(nil, 30, 1), false},
		"the last one wins": {varint(varint(nil, 7, 1), 7, 0), false},
		"not a bool":        {bytes7, false},
		"cut short":         {protowire.AppendTag(nil, 7, protowire.VarintType), false},
	}
	for name, c := range cases {
		require.Equal(t, c.want, translate.Conversation(withUnknown(c.raw)).GetMuted(), name)
	}
}

// Field 7 is read as an unknown field. If a libgm bump names it, it stops being unknown and every
// conversation would read as not muted: read the named field in translate.muted instead.
func TestLibgmStillDoesntNameField7(t *testing.T) {
	fields := (&gmproto.Conversation{}).ProtoReflect().Descriptor().Fields()
	require.Nil(t, fields.ByNumber(7))
}

func TestFieldReportHasNumbersAndBooleansOnly(t *testing.T) {
	raw := varint(varint(varint(nil, 30, 0), 7, 1), 41, 12345)
	raw = protowire.AppendBytes(protowire.AppendTag(raw, 37, protowire.BytesType), []byte("secret"))
	require.Equal(t, "7=true 30=false 37=set 41=set", translate.FieldReport(withUnknown(raw)))
	require.Equal(t, "none", translate.FieldReport(withUnknown(nil)))
}
