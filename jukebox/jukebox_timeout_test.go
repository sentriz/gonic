package jukebox

import (
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/dexterlb/mpvipc"
	"github.com/stretchr/testify/require"
)

// mpv that accepts the connection and never answers, like the stuck connection in #805
func newSilentJukebox(t *testing.T) *Jukebox {
	t.Helper()

	sockPath := filepath.Join(t.TempDir(), "mpv.sock")
	ln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()

	conn := mpvipc.NewConnection(sockPath)
	require.NoError(t, conn.Open())
	t.Cleanup(func() { _ = conn.Close() })
	return &Jukebox{conn: conn}
}

func TestCallTimesOutWhenMPVDoesNotAnswer(t *testing.T) {
	old := mpvCallTimeout
	mpvCallTimeout = 100 * time.Millisecond
	t.Cleanup(func() { mpvCallTimeout = old })

	j := newSilentJukebox(t)

	done := make(chan error, 1)
	go func() {
		_, err := j.GetVolumePct()
		if err == nil {
			// the lock must be free again, so a second call returns too
			_, err = j.GetVolumePct()
		} else if errors.Is(err, ErrMPVTimeout) {
			_, err = j.GetStatus()
			if err == nil {
				err = ErrMPVTimeout
			}
		}
		done <- err
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrMPVTimeout)
	case <-time.After(5 * time.Second):
		t.Fatal("jukebox call still blocked after 5s")
	}
}
