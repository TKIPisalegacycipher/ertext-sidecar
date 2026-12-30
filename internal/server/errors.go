package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/translate"
)

var errNotConnected = errors.New("not connected: send Connect or StartPairing first")

// errSendFailed wraps a non-success status from the phone.
var errSendFailed = errors.New("send failed")

// errInternal is what a request gets when its handler panicked.
var errInternal = errors.New("internal error")

// errTooLarge is what a request gets when no frame can hold its answer.
var errTooLarge = errors.New("the answer is too large to send")

// errAuthRejected marks an error from Connect whose HTTP status says Google rejected the pairing.
var errAuthRejected = errors.New("session rejected")

// errLinkRefused is what the user is told when Connect's token refresh gets a 403.
var errLinkRefused = errors.New(translate.LinkRefused)

// authRejected marks Connect's error when its token refresh says that Google rejected the pairing:
// an HTTPError with 401 or 404. libgm's isFatalRefreshError counts 403 too, but a passing refusal
// gives one as well, and UNAUTHORIZED here makes Rust delete the session and every stored message.
// So a 403 becomes errLinkRefused, an ordinary error. This applies only to Connect's error: on
// other RPCs a 404 can be transient too.
func authRejected(err error) error {
	var httpErr events.HTTPError
	if !errors.As(err, &httpErr) || httpErr.Resp == nil {
		return err
	}
	switch httpErr.Resp.StatusCode {
	case http.StatusUnauthorized, http.StatusNotFound:
		return fmt.Errorf("%w: %w", errAuthRejected, err)
	case http.StatusForbidden:
		return errLinkRefused
	}
	return err
}

// errNotSignedIn marks a Google-account pairing error saying the cookies were rejected.
var errNotSignedIn = errors.New("google sign-in rejected")

// errSuperseded is what a start request gets when a later Connect/StartPairing/StartGoogleLogin
// replaced its client.
var errSuperseded = errors.New("superseded by a later Connect/StartPairing/StartGoogleLogin")

// signInRejected names error 49 from Google-account pairing (errAttestationRequired), and marks
// credential errors and HTTP 401s as errNotSignedIn: during pairing they mean the cookies are missing, expired or rejected.
func signInRejected(err error) error {
	if errors.Is(err, events.ErrAttestationRequired) {
		return fmt.Errorf("%w: %w", errAttestationRequired, err)
	}
	var httpErr events.HTTPError
	if translate.IsCredentialError(err) ||
		(errors.As(err, &httpErr) && httpErr.Resp != nil && httpErr.Resp.StatusCode == http.StatusUnauthorized) {
		return fmt.Errorf("%w: %w", errNotSignedIn, err)
	}
	return err
}

// errAttestationRequired is what Google's pairing error 49 becomes: it wants proof (a BotGuard
// token) that the request comes from a real browser. It stays INTERNAL, whose message Rust shows:
// signing in again wouldn't help, so NOT_SIGNED_IN would mislead.
var errAttestationRequired = errors.New("Google asked for a browser check that this app can't do (error 49), so it can't pair right now")

func codeFor(err error) pb.ErrorCode {
	switch {
	case errors.Is(err, errNotConnected):
		return pb.ErrorCode_ERROR_CODE_NOT_CONNECTED
	case errors.Is(err, translate.ErrBadRequest):
		return pb.ErrorCode_ERROR_CODE_BAD_REQUEST
	// Google-account pairing. ErrHadMultipleDevices wraps ErrPairingInitTimeout but means the
	// wrong phone may have been asked, so it stays INTERNAL with its message.
	case errors.Is(err, libgm.ErrHadMultipleDevices):
		return pb.ErrorCode_ERROR_CODE_INTERNAL
	case errors.Is(err, libgm.ErrIncorrectEmoji), errors.Is(err, libgm.ErrPairingCancelled):
		return pb.ErrorCode_ERROR_CODE_PAIRING_REJECTED
	case errors.Is(err, libgm.ErrNoDevicesFound), errors.Is(err, libgm.ErrPhoneNotFound):
		return pb.ErrorCode_ERROR_CODE_NO_PHONE
	case errors.Is(err, libgm.ErrNoCookies), errors.Is(err, errNotSignedIn):
		return pb.ErrorCode_ERROR_CODE_NOT_SIGNED_IN
	case errors.Is(err, libgm.ErrPairingTimeout), errors.Is(err, libgm.ErrPairingInitTimeout):
		return pb.ErrorCode_ERROR_CODE_TIMEOUT
	// ErrResponseWasAccountChange: the phone refused the request because of an account change, and
	// will until it is paired again.
	case errors.Is(err, errAuthRejected), errors.Is(err, libgm.ErrResponseWasAccountChange), translate.IsCredentialError(err):
		return pb.ErrorCode_ERROR_CODE_UNAUTHORIZED
	case errors.Is(err, libgm.ErrPhoneNotResponding):
		return pb.ErrorCode_ERROR_CODE_PHONE_NOT_RESPONDING
	case errors.Is(err, errSendFailed):
		return pb.ErrorCode_ERROR_CODE_SEND_FAILED
	case errors.Is(err, context.DeadlineExceeded):
		return pb.ErrorCode_ERROR_CODE_TIMEOUT
	default:
		return pb.ErrorCode_ERROR_CODE_INTERNAL
	}
}

func errResp(err error) *pb.Response {
	return &pb.Response{Result: &pb.Response_Error{Error: &pb.RpcError{Code: codeFor(err), Message: err.Error()}}}
}

func ack() *pb.Response { return &pb.Response{Result: &pb.Response_Ack{Ack: &pb.Ack{}}} }

func ackOr(err error) *pb.Response {
	if err != nil {
		return errResp(err)
	}
	return ack()
}
