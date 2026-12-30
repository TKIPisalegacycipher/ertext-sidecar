package gm

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
)

type fakePairer struct {
	session   *libgm.PairingSession
	finishErr error
	canceled  []*libgm.PairingSession
}

func (f *fakePairer) StartGaiaPairing(context.Context, context.Context, *libgm.BotGuardToken) (string, *libgm.PairingSession, error) {
	return "🦊", f.session, nil
}

func (f *fakePairer) FinishGaiaPairing(context.Context, *libgm.PairingSession) (string, error) {
	return "", f.finishErr
}

func (f *fakePairer) CancelGaiaPairing(_ context.Context, ps *libgm.PairingSession) error {
	f.canceled = append(f.canceled, ps)
	return errors.New("cancel failed")
}

func TestAnUnfinishedPairingIsCanceledOnThePhone(t *testing.T) {
	f := &fakePairer{session: &libgm.PairingSession{}, finishErr: context.DeadlineExceeded}
	var emoji string
	err := pairGaia(t.Context(), f, func(e string) { emoji = e })
	require.Equal(t, context.DeadlineExceeded, err, "the pairing's own error, not the cancel's")
	require.Equal(t, "🦊", emoji)
	require.Len(t, f.canceled, 1)
	require.Same(t, f.session, f.canceled[0])
}

func TestAFinishedPairingIsNotCanceled(t *testing.T) {
	f := &fakePairer{session: &libgm.PairingSession{}}
	require.NoError(t, pairGaia(t.Context(), f, func(string) {}))
	require.Empty(t, f.canceled)
}
