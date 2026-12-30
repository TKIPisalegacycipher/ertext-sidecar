package translate

import (
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

// fieldMuted is where Messages for Web reads a conversation's mute state (a bool). libgm doesn't
// name it, so it arrives as an unknown field. From the web client's static JavaScript.
const fieldMuted protowire.Number = 7

// eachUnknown calls f for each field libgm doesn't know in c, in wire order. isVarint says whether
// v is its value. It stops at malformed bytes.
func eachUnknown(c *gmproto.Conversation, f func(n protowire.Number, v uint64, isVarint bool)) {
	raw := []byte(c.ProtoReflect().GetUnknown())
	for len(raw) > 0 {
		num, typ, n := protowire.ConsumeTag(raw)
		if n < 0 {
			return
		}
		raw = raw[n:]
		if typ == protowire.VarintType {
			v, n := protowire.ConsumeVarint(raw)
			if n < 0 {
				return
			}
			f(num, v, true)
			raw = raw[n:]
			continue
		}
		n = protowire.ConsumeFieldValue(num, typ, raw)
		if n < 0 {
			return
		}
		f(num, 0, false)
		raw = raw[n:]
	}
}

func muted(c *gmproto.Conversation) bool {
	out := false
	eachUnknown(c, func(n protowire.Number, v uint64, isVarint bool) {
		if n == fieldMuted && isVarint {
			out = v != 0
		}
	})
	return out
}

// FieldReport names the fields libgm doesn't know in c, for checking by hand which one carries a
// setting: "7=true 30=false 37=set". Never a value other than a boolean.
func FieldReport(c *gmproto.Conversation) string {
	seen := map[protowire.Number]string{}
	eachUnknown(c, func(n protowire.Number, v uint64, isVarint bool) {
		switch {
		case isVarint && v == 0:
			seen[n] = "false"
		case isVarint && v == 1:
			seen[n] = "true"
		default:
			seen[n] = "set"
		}
	})
	if len(seen) == 0 {
		return "none"
	}
	numbers := make([]protowire.Number, 0, len(seen))
	for n := range seen {
		numbers = append(numbers, n)
	}
	slices.Sort(numbers)
	parts := make([]string, len(numbers))
	for i, n := range numbers {
		parts[i] = strconv.Itoa(int(n)) + "=" + seen[n]
	}
	return strings.Join(parts, " ")
}
