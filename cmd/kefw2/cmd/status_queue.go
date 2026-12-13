// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hilli/go-kef-w2/kefw2"
)

func playingQueueTrack(pd kefw2.PlayerData) bool {
	return (pd.State == kefw2.PlayerStatePlaying || pd.State == kefw2.PlayerStatePaused) &&
		(strings.HasPrefix(pd.TrackRoles.Path, "playlists:item/") || pd.MediaRoles.Path == "playlists:pq/getitems" ||
			pd.MediaRoles.MediaData.MetaData.PlayLogicPath == "playlists:playlogic")
}

func queueTrackIndex(pd kefw2.PlayerData, rows []kefw2.ContentItem) int {
	if !playingQueueTrack(pd) {
		return -1
	}
	track := pd.TrackRoles
	id := track.ID
	if id == "" && strings.HasPrefix(track.Path, "playlists:item/") {
		id = strings.TrimPrefix(track.Path, "playlists:item/")
	}
	matchers := []func(kefw2.ContentItem) bool{
		func(row kefw2.ContentItem) bool { return track.Path != "" && row.Path == track.Path },
		func(row kefw2.ContentItem) bool { return id != "" && row.ID == id },
		func(row kefw2.ContentItem) bool {
			if row.MediaData != nil {
				for _, playing := range track.MediaData.Resources {
					for _, queued := range row.MediaData.Resources {
						if playing.URI != "" && playing.URI == queued.URI {
							return true
						}
					}
				}
			}
			return false
		},
		func(row kefw2.ContentItem) bool { return track.Title != "" && row.Title == track.Title },
	}
	for _, matches := range matchers {
		index := -1
		for i, row := range rows {
			if !matches(row) {
				continue
			}
			if index >= 0 {
				return -1
			}
			index = i
		}
		if index >= 0 {
			return index
		}
	}
	return -1
}

func statusTrack(pd kefw2.PlayerData) *trackStatus {
	return &trackStatus{
		Title: pd.TrackRoles.Title, Artist: pd.TrackRoles.MediaData.MetaData.Artist,
		Album: pd.TrackRoles.MediaData.MetaData.Album, ImageURL: pd.TrackRoles.Icon,
	}
}

func applyQueueTrack(track *trackStatus, pd kefw2.PlayerData, rows []kefw2.ContentItem) {
	if track == nil || !playingQueueTrack(pd) {
		return
	}
	index := queueTrackIndex(pd, rows)
	if index < 0 {
		return
	}
	item := rows[index]
	if strings.TrimSpace(item.Title) != "" {
		track.Title = item.Title
	}
	if item.MediaData != nil {
		if track.Artist == "" {
			track.Artist = item.MediaData.MetaData.Artist
		}
		if track.Album == "" {
			track.Album = item.MediaData.MetaData.Album
		}
	}
	if track.ImageURL == "" {
		track.ImageURL = item.Icon
	}
}

func resolveStatusQueueTrack(
	ctx context.Context, speaker *kefw2.KEFSpeaker, pd kefw2.PlayerData, track *trackStatus,
) error {
	if !playingQueueTrack(pd) || track == nil {
		return nil
	}
	queue, err := kefw2.NewAirableClient(speaker, kefw2.WithContext(ctx)).GetPlayQueue()
	if err != nil {
		return fmt.Errorf("getting playing queue metadata: %w", err)
	}
	applyQueueTrack(track, pd, queue.Rows)
	return nil
}

func readDisplayStatus(ctx context.Context, speaker *kefw2.KEFSpeaker) (statusSnapshot, error) {
	snapshot, err := readStatus(ctx, speaker)
	if err != nil {
		return snapshot, err
	}
	if snapshot.Data.Source == kefw2.SourceWiFi && snapshot.Data.Playback != nil {
		err = resolveStatusQueueTrack(ctx, speaker, snapshot.Player, snapshot.Data.Playback.Track)
	}
	return snapshot, err
}

// displayStatusReader serves watch refreshes. Play-time events arrive every
// second, so it reuses the queue lookup until the playing track changes
// instead of reading the whole queue each time.
type displayStatusReader struct {
	speaker  *kefw2.KEFSpeaker
	key      string
	resolved trackStatus
}

func (r *displayStatusReader) read(ctx context.Context) (statusSnapshot, error) {
	snapshot, err := readStatus(ctx, r.speaker)
	if err != nil || snapshot.Data.Source != kefw2.SourceWiFi || snapshot.Data.Playback == nil {
		return snapshot, err
	}
	track := snapshot.Data.Playback.Track
	if track == nil || !playingQueueTrack(snapshot.Player) {
		return snapshot, nil
	}
	key, keyErr := json.Marshal(struct {
		Roles kefw2.PlayerTrackRoles
		Track trackStatus
	}{snapshot.Player.TrackRoles, *track})
	if keyErr == nil && r.key == string(key) {
		*track = r.resolved
		return snapshot, nil
	}
	r.key = ""
	if err := resolveStatusQueueTrack(ctx, r.speaker, snapshot.Player, track); err != nil {
		return snapshot, err
	}
	if keyErr == nil {
		r.key, r.resolved = string(key), *track
	}
	return snapshot, nil
}
