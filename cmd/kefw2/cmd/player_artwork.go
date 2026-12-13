// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"image"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/hilli/go-kef-w2/kefw2"
)

const (
	playerArtworkSlot      = "now-playing-artwork"
	playerArtworkWidth     = 12
	playerArtworkGap       = 1
	playerArtworkMinHeight = 3
)

type playerArtworkKey struct {
	track   trackStatus
	trackID string
	source  kefw2.Source
}

type playerArtwork struct {
	key     playerArtworkKey
	request uint64
	cancel  context.CancelFunc
	image   image.Image
	retryAt time.Time
}

type playerArtworkResult struct {
	request uint64
	image   image.Image
	err     error
}

func (a *playerArtwork) clear() {
	if a.cancel != nil {
		a.cancel()
	}
	a.key, a.cancel, a.image, a.retryAt = playerArtworkKey{}, nil, nil, time.Time{}
}

func (a *playerArtwork) sync(m *playerModel) tea.Cmd {
	if m.connection != playerReady || m.readErr != nil || m.ctx.Err() != nil {
		a.clear()
		return nil
	}
	snapshot := m.ui.confirmedSnapshot(m)
	if snapshot == nil || snapshot.Data.Power == kefw2.SpeakerStatusStandby ||
		snapshot.Data.Source == kefw2.SourceStandby || snapshot.Data.Playback == nil ||
		snapshot.Data.Playback.Track == nil || snapshot.Data.Playback.Track.ImageURL == "" {
		a.clear()
		return nil
	}
	key := playerArtworkKey{track: *snapshot.Data.Playback.Track,
		trackID: snapshot.Player.TrackRoles.ID, source: snapshot.Data.Source}
	if a.key != key {
		a.clear()
		a.key = key
	}
	if a.cancel != nil || a.image != nil || time.Now().Before(a.retryAt) {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	a.cancel = cancel
	a.request++
	request := a.request
	return playerScopedCmd(m.generation, func() tea.Msg {
		art, err := fetchWatchArtwork(ctx, key.track.ImageURL)
		return playerArtworkResult{request: request, image: art.image, err: err}
	})
}

func (a *playerArtwork) accept(result playerArtworkResult) {
	if a.cancel == nil || result.request != a.request {
		return
	}
	a.cancel()
	a.cancel = nil
	if result.err != nil {
		a.retryAt = time.Now().Add(watchRecoveryDelay)
		return
	}
	a.image, a.retryAt = result.image, time.Time{}
}

func (ui *playerLayoutUI) placeArtwork(m *playerModel, view *tea.View) {
	if ui.artwork.image == nil || ui.pointerModal(m) {
		return
	}
	frame := ui.root.Frame()
	rect, ok := frame.Rect(playerArtworkSlot)
	if !ok || rect.Dx() < playerArtworkWidth || rect.Dy() < playerArtworkMinHeight {
		return
	}
	// Animated bottom panes can overlap while they trade places.
	volume, _ := frame.Rect(playerBottomVolume + "-pane")
	if rect.Overlaps(volume) {
		return
	}
	clip := rect.Intersect(image.Rect(0, 0, m.width, m.height))
	if !clip.Empty() {
		view.Images = []tea.Image{{
			Image: ui.artwork.image, X: rect.Min.X, Y: rect.Min.Y,
			Width: rect.Dx(), Height: rect.Dy(), Clip: &clip,
		}}
	}
}
