// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/hilli/go-kef-w2/kefw2"
)

type playerRadioQueueClient interface {
	GetPlayQueue() (*kefw2.RowsResponse, error)
	AddToQueue([]kefw2.ContentItem, bool) error
}

type playerRadioQueue struct {
	dir string
}

type playerRadioSavedQueue struct {
	SavedQueue `yaml:",inline"`
	Speaker    string `yaml:"speaker"`
}

func (s playerRadioQueue) path(speaker string) (string, error) {
	dir := s.dir
	if dir == "" {
		var err error
		dir, err = getQueuesDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, fmt.Sprintf("radio-return-%x.yaml", sha256.Sum256([]byte(speaker)))), nil
}

func playerRadioReadQueue(ctx context.Context, client playerRadioQueueClient) (*kefw2.RowsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	queue, err := client.GetPlayQueue()
	if err != nil {
		return nil, fmt.Errorf("reading queue before radio action: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if queue == nil || queue.RowsRedirect != "" || queue.RowsCount != len(queue.Rows) {
		return nil, errors.New("speaker returned an incomplete queue; radio action canceled")
	}
	return queue, nil
}

func playerRadioTracks(rows []kefw2.ContentItem) ([]SavedTrack, error) {
	tracks := make([]SavedTrack, len(rows))
	for i, row := range rows {
		tracks[i] = toSavedTrack(row)
		if tracks[i].Resource.URI == "" || tracks[i].Resource.MimeType == "" {
			return nil, fmt.Errorf("queue track %d cannot be restored; radio action canceled", i+1)
		}
	}
	return tracks, nil
}

// save runs under the session mutation gate, immediately before radio playback.
func (s playerRadioQueue) save(ctx context.Context, client playerRadioQueueClient, speaker string) error {
	queue, err := playerRadioReadQueue(ctx, client)
	if err != nil || len(queue.Rows) == 0 {
		return err
	}
	tracks, err := playerRadioTracks(queue.Rows)
	if err != nil {
		return err
	}
	path, err := s.path(speaker)
	if err != nil {
		return err
	}
	snapshot := playerRadioSavedQueue{
		SavedQueue: SavedQueue{Name: "Queue before radio on " + speaker, Tracks: tracks}, Speaker: speaker,
	}
	data, err := yaml.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("encoding radio queue snapshot: %w", err)
	}
	if err := playerRadioWriteSnapshot(path, data); err != nil {
		return fmt.Errorf("saving queue before radio (playback unchanged): %w", err)
	}
	confirmed, err := playerRadioReadQueue(ctx, client)
	if err != nil {
		return err
	}
	if queue.RowsVersion != confirmed.RowsVersion || !reflect.DeepEqual(queue.Rows, confirmed.Rows) {
		return errors.New("queue changed while saving it; select the station again")
	}
	return nil
}

func playerRadioWriteSnapshot(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".radio-return-*.yaml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// restore never clears or starts a queue. A conflict or failed append leaves
// the on-disk snapshot available for explicit recovery with queue load.
func (s playerRadioQueue) restore(ctx context.Context, client playerRadioQueueClient, speaker string) error {
	path, err := s.path(speaker)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path) //nolint:gosec // Fixed queues directory plus a SHA-256 speaker identifier.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading radio queue snapshot: %w", err)
	}
	var snapshot playerRadioSavedQueue
	if err := yaml.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("reading radio queue snapshot: %w", err)
	}
	if snapshot.Speaker != speaker || len(snapshot.Tracks) == 0 {
		return errors.New("invalid radio queue snapshot; saved file retained")
	}
	rows := make([]kefw2.ContentItem, len(snapshot.Tracks))
	for i, track := range snapshot.Tracks {
		rows[i] = track.toContentItem()
	}
	if _, err := playerRadioTracks(rows); err != nil {
		return err
	}
	queue, err := playerRadioReadQueue(ctx, client)
	if err != nil {
		return err
	}
	if len(queue.Rows) != 0 {
		return errors.New("queue is no longer empty; saved radio queue retained without replacing it")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := client.AddToQueue(rows, false); err != nil {
		return fmt.Errorf("restoring radio queue may have partially succeeded; snapshot retained: %w", err)
	}
	for range 20 {
		queue, err = playerRadioReadQueue(ctx, client)
		if err != nil {
			return err
		}
		tracks, trackErr := playerRadioTracks(queue.Rows)
		if trackErr == nil && reflect.DeepEqual(tracks, snapshot.Tracks) {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("queue restored but snapshot cleanup failed: %w", err)
			}
			return nil
		}
		if err := playerDiscoveryWait(ctx, 250*time.Millisecond); err != nil {
			return err
		}
	}
	return errors.New("restored queue not confirmed; snapshot retained, review the queue before retrying")
}
