// Package gm is the only place that touches *libgm.Client. Everything else depends on the Client
// interface, so the server is tested with a fake and never reaches Google.
package gm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"runtime/debug"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exhttp"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
)

const libgmModule = "go.mau.fi/mautrix-gmessages"

type Client interface {
	SetEventHandler(libgm.EventHandler)
	SetPairCallback(func(*gmproto.PairedData))
	SessionBlob() ([]byte, error)
	FetchConfig(ctx context.Context) error
	// SetCookies sets the Google account cookies used by Google-account pairing.
	SetCookies(map[string]string)
	// DoGaiaPairing runs Google-account pairing, reporting the emoji to tap on the phone, and
	// returns once the phone has confirmed or rejected it.
	DoGaiaPairing(ctx context.Context, emojiCallback func(string)) error
	StartLogin(ctx context.Context) (string, error)
	RefreshPhoneRelay() (string, error)
	Connect(ctx context.Context) error
	Disconnect()
	Unpair(ctx context.Context) error
	SetActiveSession(ctx context.Context) error
	ListConversations(ctx context.Context, req *gmproto.ListConversationsRequest) (*gmproto.ListConversationsResponse, error)
	FetchMessages(ctx context.Context, conversationID string, count int64, cursor *gmproto.Cursor) (*gmproto.ListMessagesResponse, error)
	SendMessage(ctx context.Context, req *gmproto.SendMessageRequest) (*gmproto.SendMessageResponse, error)
	SendReaction(ctx context.Context, req *gmproto.SendReactionRequest) (*gmproto.SendReactionResponse, error)
	MarkRead(ctx context.Context, conversationID, messageID string) error
	SetTyping(ctx context.Context, conversationID string, typing bool, sim *gmproto.SIMPayload) error
	UpdateConversation(ctx context.Context, req *gmproto.UpdateConversationRequest) (*gmproto.UpdateConversationResponse, error)
	DeleteConversation(ctx context.Context, conversationID, phone string) error
	DeleteMessage(ctx context.Context, messageID string) (*gmproto.DeleteMessageResponse, error)
	GetOrCreateConversation(ctx context.Context, req *gmproto.GetOrCreateConversationRequest) (*gmproto.GetOrCreateConversationResponse, error)
	// GetConversation can answer nil without an error.
	GetConversation(ctx context.Context, conversationID string) (*gmproto.Conversation, error)
	LeaveRCSGroup(ctx context.Context, req *gmproto.LeaveRCSGroupRequest) (*gmproto.LeaveRCSGroupResponse, error)
	AddParticipantToRCSGroup(ctx context.Context, req *gmproto.AddParticipantToRCSGroupRequest) (*gmproto.AddParticipantToRCSGroupResponse, error)
	RemoveParticipantFromRCSGroup(ctx context.Context, req *gmproto.RemoveParticipantFromRCSGroupRequest) (*gmproto.RemoveParticipantFromRCSGroupResponse, error)
	// ListContacts answers one page; an empty pageToken asks for the first.
	ListContacts(ctx context.Context, pageToken string) (*gmproto.ListContactsResponse, error)
	ListTopContacts(ctx context.Context) (*gmproto.ListTopContactsResponse, error)
	// ResendMessage is ActionType 25, sent through libgm's internals (resend.go).
	ResendMessage(ctx context.Context, req *gmext.ResendMessageRequest) error
	// GetContactRCSGroupStatus is ActionType 26, sent through libgm's internals (rcs.go).
	GetContactRCSGroupStatus(ctx context.Context, req *gmext.GetContactRcsGroupStatusRequest) (*gmext.GetContactRcsGroupStatusResponse, error)
	// FetchBlockedContacts is ActionType 53, sent the same way (blocked.go).
	FetchBlockedContacts(ctx context.Context) (*gmext.FetchBlockedContactsResponse, error)
	DownloadMedia(ctx context.Context, mediaID string, key []byte) (io.ReadCloser, error)
	UploadMedia(ctx context.Context, data []byte, fileName, mime string) (*gmproto.MediaContent, error)
	// GetFullSizeImage asks the phone to upload the original. The message is nil unless the phone
	// answered with one.
	GetFullSizeImage(ctx context.Context, messageID, actionMessageID string) (*gmproto.Message, error)
	GetParticipantThumbnail(ctx context.Context, participantIDs ...string) (*gmproto.GetThumbnailResponse, error)
	GetContactThumbnail(ctx context.Context, contactIDs ...string) (*gmproto.GetThumbnailResponse, error)
	// ListStickerPacks and DownloadSticker ask Google's sticker service, not the phone.
	ListStickerPacks(ctx context.Context) ([]*gmproto.StickerPack, error)
	DownloadSticker(ctx context.Context, url string) ([]byte, error)
}

// Factory builds a client from a session blob (libgm AuthData JSON), or from fresh pairing keys
// when session is nil.
type Factory func(session []byte) (Client, error)

type libgmClient struct {
	*libgm.Client
	up       *libgm.Client // media uploads only (see uploadSettings); shares Client's AuthData
	stickers *libgm.Client // sticker pictures only (see httpsOnly)
}

// DownloadMedia is libgm's without the decrypted size.
func (c *libgmClient) DownloadMedia(ctx context.Context, mediaID string, key []byte) (io.ReadCloser, error) {
	rc, _, err := c.Client.DownloadMedia(ctx, mediaID, key)
	return rc, err
}

// uploadSettings are the HTTP settings for media uploads. libgm's client gives a whole request 5
// minutes and the reply 10 seconds once the body is sent, which a large video on a slow line can
// exceed. Here the caller's context is the limit instead.
func uploadSettings() exhttp.ClientSettings {
	return exhttp.SensibleClientSettings.WithGlobalTimeout(0).WithResponseHeaderTimeout(2 * time.Minute)
}

// UploadMedia shadows libgm's to run it on the client with uploadSettings. libgm's UploadMedia uses
// nothing of the client but its AuthData and HTTP client.
func (c *libgmClient) UploadMedia(ctx context.Context, data []byte, fileName, mime string) (*gmproto.MediaContent, error) {
	return c.up.UploadMedia(ctx, data, fileName, mime)
}

func (c *libgmClient) SetPairCallback(fn func(*gmproto.PairedData)) { c.PairCallback.Store(&fn) }

func (c *libgmClient) SetCookies(cookies map[string]string) { c.AuthData.SetCookies(cookies) }

// DoGaiaPairing starts and finishes Google-account pairing. It doesn't reconnect: the server
// disconnects the pairing client and Rust reconnects from the session blob (as mautrix-gmessages'
// finishLogin does). The long poll that pairing needs lives on ctx, like the bridge's bgCtx.
//
// It sends no BotGuard token: only a browser can make one. When Google insists on one, pairing
// fails with events.ErrAttestationRequired.
func (c *libgmClient) DoGaiaPairing(ctx context.Context, emojiCallback func(string)) error {
	return pairGaia(ctx, c.Client, emojiCallback)
}

// gaiaPairer is the part of libgm's client that pairGaia uses.
type gaiaPairer interface {
	StartGaiaPairing(ctx, bgCtx context.Context, token *libgm.BotGuardToken) (string, *libgm.PairingSession, error)
	FinishGaiaPairing(ctx context.Context, ps *libgm.PairingSession) (string, error)
	CancelGaiaPairing(ctx context.Context, ps *libgm.PairingSession) error
}

func pairGaia(ctx context.Context, c gaiaPairer, emojiCallback func(string)) error {
	emoji, ps, err := c.StartGaiaPairing(ctx, ctx, nil)
	if err != nil {
		return err
	}
	emojiCallback(emoji)
	if _, err = c.FinishGaiaPairing(ctx, ps); err != nil {
		// Takes the prompt off the phone when we gave up first. Does nothing if the phone answered.
		_ = c.CancelGaiaPairing(ctx, ps)
	}
	return err
}

func (c *libgmClient) SessionBlob() ([]byte, error) { return json.Marshal(c.AuthData) }

// libgmLevel caps libgm's logger at Error: its Debug/Trace output includes message content, and
// it logs base64 decrypted payloads at Warn (event_handler.go, "Got unknown event type").
func libgmLevel(parent zerolog.Level) zerolog.Level { return max(parent, zerolog.ErrorLevel) }

// NewFactory builds libgm clients whose logger is capped by libgmLevel.
func NewFactory(log zerolog.Logger) Factory {
	libLog := log.With().Str("component", "libgm").Logger().Level(libgmLevel(log.GetLevel()))
	return func(session []byte) (Client, error) {
		ad := libgm.NewAuthData()
		if session != nil {
			ad = &libgm.AuthData{}
			if err := json.Unmarshal(session, ad); err != nil {
				return nil, fmt.Errorf("decode session: %w", err)
			}
		}
		return &libgmClient{
			Client:   libgm.NewClient(ad, nil, libLog, mainClientSettings()),
			up:       libgm.NewClient(ad, nil, libLog, uploadSettings()),
			stickers: libgm.NewClient(ad, nil, libLog, httpsOnly(exhttp.SensibleClientSettings)),
		}, nil
	}
}

// LibgmVersion is the pinned mautrix-gmessages module version (a pseudo-version naming the commit).
func LibgmVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, d := range bi.Deps {
		if d.Path == libgmModule {
			if d.Replace != nil {
				return d.Replace.Version
			}
			return d.Version
		}
	}
	return "unknown"
}
