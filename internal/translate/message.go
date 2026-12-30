package translate

import (
	"slices"
	"strings"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func Message(m *gmproto.Message) *pb.Message {
	st := m.GetMessageStatus().GetStatus()
	out := &pb.Message{
		Id:                  messageID(m),
		TmpId:               m.GetTmpID(),
		ConversationId:      messageConversationID(m),
		SenderParticipantId: m.GetParticipantID(),
		TimestampUs:         m.GetTimestamp(),
		Kind:                kind(m.GetType(), st),
		Status:              Status(st),
		RawStatus:           int32(st),
		Subject:             m.GetSubject(),
		ReplyToId:           m.GetReplyMessage().GetMessageID(),
		FromMe:              isOutgoing(st),
		LinkPreview:         linkPreview(m.GetLinkPreview()),
	}
	var texts []string
	for _, info := range m.GetMessageInfo() {
		switch d := info.GetData().(type) {
		case *gmproto.MessageInfo_MessageContent:
			if t := d.MessageContent.GetContent(); t != "" {
				texts = append(texts, t)
			}
		case *gmproto.MessageInfo_MediaContent:
			if !isBotJSON(d.MediaContent) {
				out.Media = append(out.Media, media(d.MediaContent, info.GetActionMessageID()))
			}
		case *gmproto.MessageInfo_LocationContent:
			if t := d.LocationContent.GetMessageContent().GetContent(); t != "" {
				texts = append(texts, t)
			}
			if c := d.LocationContent.GetMediaContent(); c != nil {
				out.Media = append(out.Media, media(c, info.GetActionMessageID()))
			}
		}
	}
	out.Text = strings.Join(texts, "\n")
	for _, r := range m.GetReactions() {
		out.Reactions = append(out.Reactions, &pb.Reaction{
			Emoji:          r.GetData().GetUnicode(),
			ParticipantIds: r.GetParticipantIDs(),
		})
	}
	out.Failure = failure(out)
	return out
}

// linkPreview passes on the preview Google sent with a text, as it came: nil when there was none, or
// when it names no link or says nothing about it. The client decides what of it to trust.
func linkPreview(p *gmproto.LinkPreview) *pb.LinkPreview {
	if p.GetURL() == "" || (p.GetTitle() == "" && p.GetDescription() == "") {
		return nil
	}
	return &pb.LinkPreview{
		Url:         p.GetURL(),
		Title:       p.GetTitle(),
		Description: p.GetDescription(),
		ImageUrl:    p.GetImageURL(),
		Domain:      p.GetDomain(),
	}
}

// isBotJSON reports the JSON of a business chat's card or suggested reply, which the phone lists as
// media but never uploads. As an attachment it would wait for its file forever.
func isBotJSON(c *gmproto.MediaContent) bool {
	if c.GetMediaID() != "" || c.GetThumbnailMediaID() != "" {
		return false
	}
	switch c.GetMimeType() {
	case "application/vnd.gsma.botmessage.v1.0+json", "application/vnd.gsma.botsuggestion.response.v1.0+json":
		return true
	}
	return false
}

// HasOriginal reports whether m is the message id with the original of its media part actionID.
func HasOriginal(m *gmproto.Message, id, actionID string) bool {
	if m == nil || messageID(m) != id || messageConversationID(m) == "" || IsDeleted(m.GetMessageStatus().GetStatus()) {
		return false
	}
	for _, info := range m.GetMessageInfo() {
		if info.GetActionMessageID() == actionID && info.GetMediaContent().GetMediaID() != "" {
			return true
		}
	}
	return false
}

func media(c *gmproto.MediaContent, actionID string) *pb.Media {
	return &pb.Media{
		MediaId:         c.GetMediaID(),
		Key:             c.GetDecryptionKey(),
		ThumbMediaId:    c.GetThumbnailMediaID(),
		ThumbKey:        c.GetThumbnailDecryptionKey(),
		Mime:            c.GetMimeType(),
		Name:            c.GetMediaName(),
		Size:            c.GetSize(),
		Width:           c.GetDimensions().GetWidth(),
		Height:          c.GetDimensions().GetHeight(),
		ActionMessageId: actionID,
		Data:            c.GetMediaData(),
	}
}

// MessagePage normalises libgm's paging: libgm returns newest first, its cursor timestamp is in
// milliseconds while message timestamps are microseconds, and a backward page can include items at
// or after the cursor. The result is oldest first, strictly older than reqCursor, with Next set
// whenever the page is non-empty (an empty page = fully backfilled). libgm's own cursor is used
// only if it moves past reqCursor; otherwise Next is derived from the oldest kept message.
func MessagePage(resp *gmproto.ListMessagesResponse, reqCursor *gmproto.Cursor) *pb.MessagePage {
	msgs := slices.Clone(resp.GetMessages())
	slices.Reverse(msgs)
	page := &pb.MessagePage{TotalMessages: resp.GetTotalMessages()}
	var oldest *gmproto.Message
	for _, m := range msgs {
		if reqCursor != nil && m.GetTimestamp()/1000 >= reqCursor.GetLastItemTimestamp() {
			continue
		}
		if oldest == nil {
			oldest = m
		}
		page.Messages = append(page.Messages, Message(m))
	}
	if oldest == nil {
		return page
	}
	if c := resp.GetCursor(); c != nil && c.GetLastItemID() != "" && advances(c, reqCursor) {
		page.Next = cursor(c)
	} else {
		page.Next = &pb.Cursor{LastItemId: messageID(oldest), LastItemTsMs: oldest.GetTimestamp() / 1000}
	}
	return page
}

// advances reports whether libgm's next cursor moves strictly backwards from the request cursor;
// one that doesn't would make the client re-request the same page forever.
func advances(next, req *gmproto.Cursor) bool {
	if req == nil {
		return true
	}
	return next.GetLastItemTimestamp() < req.GetLastItemTimestamp() && next.GetLastItemID() != req.GetLastItemID()
}
