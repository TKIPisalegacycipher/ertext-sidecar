package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/translate"
)

func (s *Server) handle(req *pb.Request) *pb.Response {
	switch b := req.GetBody().(type) {
	case *pb.Request_Ping:
		return &pb.Response{Result: &pb.Response_Pong{Pong: &pb.Pong{}}}
	case *pb.Request_StartPairing:
		return s.startPairing()
	case *pb.Request_StartGoogleLogin:
		return s.startGoogleLogin(b.StartGoogleLogin)
	case *pb.Request_RefreshPairing:
		return s.refreshPairing()
	case *pb.Request_Connect:
		return s.connect(b.Connect)
	case *pb.Request_Disconnect:
		s.replace(nil)
		return ack()
	case *pb.Request_Unpair:
		return s.unpair()
	case *pb.Request_SetActive:
		return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
			return ackOr(c.SetActiveSession(ctx))
		})
	case *pb.Request_ListConversations:
		return s.listConversations(b.ListConversations)
	case *pb.Request_FetchMessages:
		return s.fetchMessages(b.FetchMessages)
	case *pb.Request_SendMessage:
		return s.sendMessage(b.SendMessage)
	case *pb.Request_ResendMessage:
		return s.resendMessage(b.ResendMessage)
	case *pb.Request_SendReaction:
		return s.sendReaction(b.SendReaction)
	case *pb.Request_MarkRead:
		return s.markRead(b.MarkRead)
	case *pb.Request_SetTyping:
		return s.setTyping(b.SetTyping)
	case *pb.Request_MarkUnread:
		return s.markUnread(b.MarkUnread)
	case *pb.Request_ArchiveConversation:
		return s.archiveConversation(b.ArchiveConversation)
	case *pb.Request_SetConversationBlocked:
		return s.setConversationBlocked(b.SetConversationBlocked)
	case *pb.Request_DeleteConversation:
		return s.deleteConversation(b.DeleteConversation)
	case *pb.Request_DeleteMessage:
		return s.deleteMessage(b.DeleteMessage)
	case *pb.Request_GetOrCreateConversation:
		return s.getOrCreateConversation(b.GetOrCreateConversation)
	case *pb.Request_RenameGroup:
		return s.renameGroup(b.RenameGroup)
	case *pb.Request_LeaveGroup:
		return s.leaveGroup(b.LeaveGroup)
	case *pb.Request_AddGroupMember:
		return s.addGroupMember(b.AddGroupMember)
	case *pb.Request_RemoveGroupMember:
		return s.removeGroupMember(b.RemoveGroupMember)
	case *pb.Request_ListContacts:
		return s.listContacts(b.ListContacts)
	case *pb.Request_CheckRcs:
		return s.checkRcs(b.CheckRcs)
	case *pb.Request_ListBlockedContacts:
		return s.listBlockedContacts()
	case *pb.Request_DownloadMedia:
		return s.downloadMedia(b.DownloadMedia)
	case *pb.Request_ListStickerPacks:
		return s.listStickerPacks()
	case *pb.Request_DownloadSticker:
		return s.downloadSticker(b.DownloadSticker)
	case *pb.Request_UploadMedia:
		return s.uploadMedia(b.UploadMedia)
	case *pb.Request_RequestFullMedia:
		return s.requestFullMedia(b.RequestFullMedia)
	case *pb.Request_GetThumbnails:
		return s.getThumbnails(b.GetThumbnails)
	case *pb.Request_GetContactThumbnails:
		return s.getContactThumbnails(b.GetContactThumbnails)
	default:
		return errResp(fmt.Errorf("%w: unknown request body %T", translate.ErrBadRequest, b))
	}
}

func (s *Server) connect(r *pb.Connect) *pb.Response {
	if len(r.GetSessionBlob()) == 0 {
		return errResp(fmt.Errorf("%w: session_blob required", translate.ErrBadRequest))
	}
	c, err := s.newClient(r.GetSessionBlob())
	if err != nil {
		return errResp(err)
	}
	saver := &sessionSaver{s: s, c: c, last: r.GetSessionBlob()}
	c.SetEventHandler(s.handlerFor(c, saver))
	s.replaceWith(c, saver)
	ctx, cancel := context.WithTimeout(s.ctx, requestTimeout)
	defer cancel()
	if err := c.FetchConfig(ctx); err != nil {
		s.log.Warn().Err(err).Msg("fetch config failed; connecting anyway") // as mautrix-gmessages does
	}
	if err := c.Connect(s.ctx); err != nil { // long polling lives on the server context
		saver.flush() // before c goes: Rust connects again with the session it has saved
		s.abandon(c)
		rejected := authRejected(err)
		if rejected == errLinkRefused {
			s.log.Warn().Int("status", http.StatusForbidden).Msg("google refused the token refresh on connect")
		}
		return errResp(rejected)
	}
	if s.current() != c { // a later Connect/StartPairing replaced c while it was connecting
		c.Disconnect()
		return errResp(fmt.Errorf("connect superseded by a later Connect/StartPairing"))
	}
	return ack()
}

// abandon drops c after a failed start. libgm may already be long polling (StartLogin starts the
// poll before it can fail), so c is disconnected whether or not it is still current. Disconnect is
// idempotent, so disconnecting a client a later request already replaced is harmless.
func (s *Server) abandon(c gm.Client) {
	s.dropIf(c)
	c.Disconnect()
}

// handlerFor forwards c's libgm events while c is the current client. AuthTokenRefreshed and
// CookiesUpdated become SessionUpdated through saver, cookie changes at most once a minute. Like
// mautrix-gmessages, MESSAGE_DELETED is ignored while the phone's database syncs (the flag is per
// client); when the sync completes, translate emits ResyncNeeded. A panic is logged (value type
// only) and the event dropped.
func (s *Server) handlerFor(c gm.Client, saver *sessionSaver) func(evt any) {
	var dbSyncing atomic.Bool
	return func(evt any) {
		defer s.logPanic(fmt.Sprintf("%T", evt))
		if s.current() != c {
			return
		}
		if syncing, ok := translate.MobileDBSync(evt); ok {
			dbSyncing.Store(syncing)
		} else if dbSyncing.Load() && translate.SuppressedDuringDBSync(evt) {
			s.log.Debug().Msg("ignoring MESSAGE_DELETED during mobile database sync")
			return
		}
		switch evt.(type) {
		case *events.AuthTokenRefreshed:
			saver.save()
			return
		case *events.CookiesUpdated:
			saver.cookiesChanged()
			return
		case *events.ListenFatalError:
			saver.flush() // before the state: Rust connects again with the session it has saved
		}
		if wm, ok := evt.(*libgm.WrappedMessage); ok && wm != nil && wm.Message != nil {
			s.logMedia(wm.Message)
			s.logFailure(wm.Message)
		}
		if settings, ok := evt.(*gmproto.Settings); ok && settings != nil {
			s.updatePhone(c, settings)
		}
		for _, e := range translate.Event(evt) {
			if up := e.GetMessageUpserted(); up != nil && !up.GetIsOld() {
				s.phoneState().Explain(up.GetMessage())
			}
			s.emit(e)
		}
	}
}

// logPanic, deferred, logs a panic while handling event by its value's type only, and ends it.
func (s *Server) logPanic(event string) {
	if p := recover(); p != nil {
		s.log.Error().Str("panic_type", fmt.Sprintf("%T", p)).Str("event", event).
			Msg("event handler panicked; event dropped")
	}
}

func pairQr(url string) *pb.Event {
	return &pb.Event{Body: &pb.Event_PairQr{PairQr: &pb.PairQr{Url: url}}}
}

func (s *Server) startPairing() *pb.Response {
	c, err := s.newClient(nil)
	if err != nil {
		return errResp(err)
	}
	c.SetEventHandler(func(evt any) { s.log.Debug().Type("event", evt).Msg("ignoring pre-pairing event") })
	c.SetPairCallback(func(*gmproto.PairedData) { go s.pairDone(c) })
	s.replace(c)
	ctx, cancel := context.WithTimeout(s.ctx, requestTimeout)
	defer cancel()
	if err := c.FetchConfig(ctx); err != nil {
		s.abandon(c)
		return errResp(err)
	}
	url, err := c.StartLogin(s.ctx) // its long poll lives on the server context
	if err != nil {
		s.abandon(c) // StartLogin may have started the long poll before failing
		return errResp(err)
	}
	if s.current() != c { // a later Connect/StartPairing replaced c while it was starting
		c.Disconnect()
		return errResp(fmt.Errorf("pairing superseded by a later Connect/StartPairing"))
	}
	s.emit(pairQr(url))
	return ack()
}

// googleLoginTimeout bounds the whole Google-account pairing, including the wait for the user to
// tap the emoji on the phone.
const googleLoginTimeout = 5 * time.Minute

// startGoogleLogin runs Google-account ("gaia") pairing and replies only once it has finished.
// Like pairDone, on success it takes the session, drops the pairing client, waits PairSettle and
// emits PairSuccess (Rust then Connects); the Ack follows. Cookies, the emoji and the session are
// never logged.
func (s *Server) startGoogleLogin(r *pb.StartGoogleLogin) *pb.Response {
	if len(r.GetCookies()) == 0 {
		return errResp(badRequest("cookies required"))
	}
	c, err := s.newClient(nil)
	if err != nil {
		return errResp(err)
	}
	c.SetCookies(r.GetCookies())
	c.SetEventHandler(func(evt any) { s.log.Debug().Type("event", evt).Msg("ignoring pre-pairing event") })
	s.replace(c)
	ctx, cancel := context.WithTimeout(s.ctx, googleLoginTimeout)
	defer cancel()
	fail := func(err error) *pb.Response {
		superseded := s.current() != c
		s.abandon(c) // pairing may have started a long poll before failing
		if superseded {
			return errResp(fmt.Errorf("google login %w", errSuperseded))
		}
		return errResp(signInRejected(err))
	}
	if err := c.FetchConfig(ctx); err != nil {
		return fail(err)
	}
	err = c.DoGaiaPairing(ctx, func(emoji string) {
		if s.current() == c {
			s.emit(&pb.Event{Body: &pb.Event_PairEmoji{PairEmoji: &pb.PairEmoji{Emoji: emoji}}})
		}
	})
	if err != nil {
		return fail(err)
	}
	blob, err := c.SessionBlob()
	c.Disconnect()
	if !s.dropIf(c) {
		return errResp(fmt.Errorf("google login %w", errSuperseded))
	}
	if err != nil {
		return errResp(fmt.Errorf("pairing succeeded but session could not be saved: %w", err))
	}
	select {
	case <-time.After(s.PairSettle):
	case <-s.ctx.Done():
		return errResp(s.ctx.Err())
	}
	s.emit(&pb.Event{Body: &pb.Event_PairSuccess{PairSuccess: &pb.PairSuccess{SessionBlob: blob}}})
	return ack()
}

func (s *Server) refreshPairing() *pb.Response {
	c := s.current()
	if c == nil {
		return errResp(errNotConnected)
	}
	url, err := c.RefreshPhoneRelay()
	if err != nil {
		return errResp(err)
	}
	s.emit(pairQr(url))
	return ack()
}

// pairDone mirrors mautrix-gmessages' finishLogin: take the session, drop the pairing client,
// give the phone a moment to save the pairing, then hand the session to Rust (which Connects).
func (s *Server) pairDone(c gm.Client) {
	blob, err := c.SessionBlob()
	c.Disconnect()
	if !s.dropIf(c) {
		return // superseded by another StartPairing/Connect
	}
	if err != nil {
		s.emit(&pb.Event{Body: &pb.Event_ConnectionState{ConnectionState: &pb.ConnectionState{
			State: pb.ConnState_CONN_STATE_ERROR, Detail: "pairing succeeded but session could not be saved",
		}}})
		return
	}
	select {
	case <-time.After(s.PairSettle):
	case <-s.ctx.Done():
		return
	}
	s.emit(&pb.Event{Body: &pb.Event_PairSuccess{PairSuccess: &pb.PairSuccess{SessionBlob: blob}}})
}

func (s *Server) unpair() *pb.Response {
	c := s.current()
	if c == nil {
		return errResp(errNotConnected)
	}
	ctx, cancel := context.WithTimeout(s.ctx, requestTimeout)
	defer cancel()
	err := c.Unpair(ctx)
	if s.dropIf(c) { // a Connect/StartPairing during Unpair keeps its newer client
		c.Disconnect()
	}
	return ackOr(err)
}

func badRequest(format string, args ...any) error {
	return fmt.Errorf("%w: %s", translate.ErrBadRequest, fmt.Sprintf(format, args...))
}

func (s *Server) listConversations(r *pb.ListConversations) *pb.Response {
	count := int64(r.GetCount())
	if count <= 0 {
		count = 100
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.ListConversations(ctx, &gmproto.ListConversationsRequest{
			Count: count, Folder: translate.Folder(r.GetFolder()), Cursor: translate.GMCursor(r.GetCursor()),
		})
		if err != nil {
			return errResp(err)
		}
		return &pb.Response{Result: &pb.Response_ConversationPage{ConversationPage: translate.ConversationPage(resp)}}
	})
}

func (s *Server) fetchMessages(r *pb.FetchMessages) *pb.Response {
	if r.GetConversationId() == "" {
		return errResp(badRequest("conversation_id required"))
	}
	count := int64(r.GetCount())
	if count <= 0 {
		count = 25
	}
	cur := translate.GMCursor(r.GetCursor())
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.FetchMessages(ctx, r.GetConversationId(), count, cur)
		if err != nil {
			return errResp(err)
		}
		s.logMedia(resp.GetMessages()...)
		return &pb.Response{Result: &pb.Response_MessagePage{MessagePage: translate.MessagePage(resp, cur)}}
	})
}

// logMedia writes a debug line for each message that carries media or a location: how many
// MessageInfo entries of each type, how many media have no media_id, and the embedded byte count.
// Counts only, never content.
func (s *Server) logMedia(msgs ...*gmproto.Message) {
	if !s.log.Debug().Enabled() {
		return
	}
	for _, m := range msgs {
		st := translate.MediaStats(m)
		if st.Media+st.Location == 0 {
			continue
		}
		s.log.Debug().Str("message_id", m.GetMessageID()).
			Int("text", st.Text).Int("media", st.Media).Int("location", st.Location).Int("other", st.Other).
			Int("empty_media_id", st.EmptyMediaID).Int("embedded_bytes", st.EmbeddedBytes).
			Msg("message media")
	}
}

// logFailure writes a line for a message that failed: its status, libgm's unexplained codes, and
// whether the phone sent a text for it. Never the texts: they can hold names and numbers.
func (s *Server) logFailure(m *gmproto.Message) {
	st := m.GetMessageStatus()
	if !translate.IsFailure(st.GetStatus()) {
		return
	}
	s.log.Info().Str("message_id", m.GetMessageID()).Stringer("status", st.GetStatus()).
		Int64("sub_code", st.GetSubCode()).Int64("third_code", st.GetThirdCode()).
		Bool("has_err_msg", st.GetErrMsg() != "").Bool("has_status_text", st.GetStatusText() != "").
		Msg("message failed")
}

func (s *Server) sendMessage(r *pb.SendMessage) *pb.Response {
	gmReq, err := translate.SendMessageRequest(r)
	if err != nil {
		return errResp(err)
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.SendMessage(ctx, gmReq)
		if err != nil {
			return errResp(err)
		}
		if resp.GetStatus() != gmproto.SendMessageResponse_SUCCESS {
			s.log.Warn().Str("tmp_id", gmReq.GetTmpID()).Stringer("status", resp.GetStatus()).
				Bool("account_switch", resp.GetGoogleAccountSwitch() != nil).Msg("phone refused a message")
			res := errResp(fmt.Errorf("%w: %s", errSendFailed, resp.GetStatus()))
			res.GetError().Failure = s.phoneState().Refusal(resp.GetStatus())
			return res
		}
		return ack()
	})
}

func (s *Server) sendReaction(r *pb.SendReaction) *pb.Response {
	gmReq, err := translate.SendReactionRequest(r)
	if err != nil {
		return errResp(err)
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.SendReaction(ctx, gmReq)
		if err != nil {
			return errResp(err)
		}
		if !resp.GetSuccess() {
			return errResp(fmt.Errorf("%w: reaction rejected", errSendFailed))
		}
		return ack()
	})
}

func (s *Server) markRead(r *pb.MarkRead) *pb.Response {
	if r.GetConversationId() == "" || r.GetMessageId() == "" {
		return errResp(badRequest("conversation_id and message_id required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		return ackOr(c.MarkRead(ctx, r.GetConversationId(), r.GetMessageId()))
	})
}

// setTyping tells the conversation we started or stopped typing. libgm doesn't wait for the phone.
func (s *Server) setTyping(r *pb.SetTyping) *pb.Response {
	if r.GetConversationId() == "" {
		return errResp(badRequest("conversation_id required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		return ackOr(c.SetTyping(ctx, r.GetConversationId(), r.GetTyping(), translate.SIMPayload(r.GetSim())))
	})
}

// libgm doesn't name these ConversationActionStatus values; they come from Messages for Web's
// archive and unarchive actions.
const (
	actionUnarchive gmproto.ConversationActionStatus = 3
	actionArchive   gmproto.ConversationActionStatus = 4
)

// archiveConversation moves a conversation between the phone's Inbox and Archive folders, the way
// Messages for Web does: an archive/unarchive Action plus the conversation reference in field 6
// (libgm's misnamed DeleteData). A rejected update comes back as SEND_FAILED.
func (s *Server) archiveConversation(r *pb.ArchiveConversation) *pb.Response {
	if r.GetConversationId() == "" {
		return errResp(badRequest("conversation_id required"))
	}
	action := actionArchive
	if !r.GetArchived() {
		action = actionUnarchive
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.UpdateConversation(ctx, &gmproto.UpdateConversationRequest{
			Action:         action,
			ConversationID: r.GetConversationId(),
			Data: &gmproto.UpdateConversationRequest_DeleteData{DeleteData: &gmproto.DeleteConversationData{
				ConversationID: r.GetConversationId(),
			}},
		})
		if err != nil {
			return errResp(err)
		}
		if !resp.GetSuccess() {
			return errResp(fmt.Errorf("%w: archive rejected", errSendFailed))
		}
		return ack()
	})
}

// setConversationBlocked blocks (and reports) or unblocks a conversation the way mautrix-gmessages'
// HandleMatrixBlockUser does: the action, the conversation reference with the other person's number
// when the phone gives one, and, for a block, field 5. A rejected update comes back as SEND_FAILED.
func (s *Server) setConversationBlocked(r *pb.SetConversationBlocked) *pb.Response {
	id := r.GetConversationId()
	switch {
	case id == "":
		return errResp(badRequest("conversation_id required"))
	case r.GetReportSpam() && !r.GetBlocked():
		return errResp(badRequest("report_spam needs blocked"))
	}
	ref := &gmproto.DeleteConversationData{ConversationID: id}
	update := &gmproto.UpdateConversationRequest{
		Action:         gmproto.ConversationActionStatus_UNBLOCK,
		ConversationID: id,
		Data:           &gmproto.UpdateConversationRequest_DeleteData{DeleteData: ref},
	}
	if r.GetBlocked() {
		update.Action = gmproto.ConversationActionStatus_BLOCK
		if r.GetReportSpam() {
			update.Action = gmproto.ConversationActionStatus_BLOCK_AND_REPORT
		}
		update.Action5 = &gmproto.ConversationAction5{Field2: true}
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		conv, err := c.GetConversation(ctx, id)
		switch {
		case err != nil:
			return errResp(err)
		case conv == nil || conv.GetStatus() == gmproto.ConversationStatus_DELETED:
			return errResp(fmt.Errorf("%w: not on the phone", errSendFailed))
		case conv.GetIsGroupChat():
			return errResp(badRequest("a group can't be blocked"))
		}
		for _, p := range conv.GetParticipants() {
			if number := p.GetID().GetNumber(); p.GetIsVisible() && !p.GetIsMe() && number != "" {
				ref.Phone = &number
				break
			}
		}
		resp, err := c.UpdateConversation(ctx, update)
		if err != nil {
			return errResp(err)
		}
		if !resp.GetSuccess() {
			return errResp(fmt.Errorf("%w: block rejected", errSendFailed))
		}
		return ack()
	})
}

// deleteConversation deletes a conversation on the phone. The phone number is left empty (libgm
// then omits it), as mautrix-gmessages does when it can't find one.
func (s *Server) deleteConversation(r *pb.DeleteConversation) *pb.Response {
	if r.GetConversationId() == "" {
		return errResp(badRequest("conversation_id required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		return ackOr(c.DeleteConversation(ctx, r.GetConversationId(), ""))
	})
}

// deleteMessage deletes one message on the phone. The phone answers with a success flag; a refusal
// is SEND_FAILED.
func (s *Server) deleteMessage(r *pb.DeleteMessage) *pb.Response {
	if r.GetMessageId() == "" {
		return errResp(badRequest("message_id required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.DeleteMessage(ctx, r.GetMessageId())
		if err != nil {
			return errResp(err)
		}
		if !resp.GetSuccess() {
			return errResp(fmt.Errorf("%w: delete rejected", errSendFailed))
		}
		return ack()
	})
}

// requestFullMedia asks the phone to upload the original and acks that it was asked. The phone
// follows with a message update whose media has a media_id. When its answer already holds that
// message, it is sent on as the update, marked old: it's a message the user already has.
func (s *Server) requestFullMedia(r *pb.RequestFullMedia) *pb.Response {
	if r.GetMessageId() == "" || r.GetActionMessageId() == "" {
		return errResp(badRequest("message_id and action_message_id required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		msg, err := c.GetFullSizeImage(ctx, r.GetMessageId(), r.GetActionMessageId())
		answered := err == nil && translate.HasOriginal(msg, r.GetMessageId(), r.GetActionMessageId())
		s.log.Info().Str("message_id", r.GetMessageId()).Bool("ok", err == nil).Bool("answered", answered).
			Msg("requested full-size media")
		if answered && s.current() == c {
			for _, e := range translate.Event(&libgm.WrappedMessage{Message: msg, IsOld: true}) {
				s.emit(e)
			}
		}
		return ackOr(err)
	})
}

func (s *Server) getThumbnails(r *pb.GetThumbnails) *pb.Response {
	if len(r.GetParticipantIds()) == 0 {
		return errResp(badRequest("participant_ids required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		return thumbnailsOr(c.GetParticipantThumbnail(ctx, r.GetParticipantIds()...))
	})
}

// getContactThumbnails answers the phone's contact photos keyed by contact id. Logs counts only.
func (s *Server) getContactThumbnails(r *pb.GetContactThumbnails) *pb.Response {
	if len(r.GetContactIds()) == 0 {
		return errResp(badRequest("contact_ids required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp := thumbnailsOr(c.GetContactThumbnail(ctx, r.GetContactIds()...))
		s.log.Info().Int("asked", len(r.GetContactIds())).
			Int("thumbnails", len(resp.GetThumbnails().GetThumbnails())).Msg("got contact thumbnails")
		return resp
	})
}

// thumbnailsOr translates a libgm thumbnail answer as is; Rust skips entries with no image.
func thumbnailsOr(resp *gmproto.GetThumbnailResponse, err error) *pb.Response {
	if err != nil {
		return errResp(err)
	}
	out := &pb.Thumbnails{}
	for _, th := range resp.GetThumbnail() {
		out.Thumbnails = append(out.Thumbnails, &pb.Thumbnail{
			ParticipantId: th.GetIdentifier(), Image: th.GetData().GetImageBuffer(),
		})
	}
	return &pb.Response{Result: &pb.Response_Thumbnails{Thumbnails: out}}
}

func (s *Server) downloadMedia(r *pb.DownloadMedia) *pb.Response {
	dest := r.GetDestPath()
	if r.GetMediaId() == "" || !filepath.IsAbs(dest) {
		return errResp(badRequest("media_id and an absolute dest_path required"))
	}
	return s.withClient(downloadTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		return ackOr(download(ctx, c, r.GetMediaId(), r.GetKey(), dest))
	})
}

// download decrypts via libgm into dest+".part", then renames over dest.
func download(ctx context.Context, c gm.Client, mediaID string, key []byte, dest string) (err error) {
	rc, err := c.DownloadMedia(ctx, mediaID, key)
	if err != nil {
		return err
	}
	defer rc.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	part := dest + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(part)
		}
	}()
	if _, err = io.Copy(f, rc); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(part, dest)
}
