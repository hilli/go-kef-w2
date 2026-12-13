// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"gopkg.in/yaml.v3"

	"github.com/hilli/go-kef-w2/kefw2"
)

type playerRadioTestQueue struct {
	rows     []kefw2.ContentItem
	adds     int
	start    bool
	addError error
}

func (q *playerRadioTestQueue) GetPlayQueue() (*kefw2.RowsResponse, error) {
	return &kefw2.RowsResponse{Rows: clonePlayerQueueItems(q.rows), RowsCount: len(q.rows)}, nil
}

func (q *playerRadioTestQueue) AddToQueue(rows []kefw2.ContentItem, start bool) error {
	q.adds++
	q.start = start
	q.rows = append(q.rows, clonePlayerQueueItems(rows)...)
	return q.addError
}

func playerRadioTestTracks() []kefw2.ContentItem {
	return []kefw2.ContentItem{
		(SavedTrack{Title: "Second", Artist: "Artist", Resource: SavedTrackResource{
			URI: "http://library.example/second.flac", MimeType: "audio/flac",
		}}).toContentItem(),
		(SavedTrack{Title: "First", Artist: "Artist", Resource: SavedTrackResource{
			URI: "http://library.example/first.flac", MimeType: "audio/flac",
		}}).toContentItem(),
	}
}

func TestPlayerRadioQueueSurvivesStationAndSpeakerSwitches(t *testing.T) {
	ctx := context.Background()
	store := playerRadioQueue{dir: t.TempDir()}
	queue := &playerRadioTestQueue{rows: playerRadioTestTracks()}
	if err := store.save(ctx, queue, "speaker-a"); err != nil {
		t.Fatal(err)
	}
	path, _ := store.path("speaker-a")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	queue.rows = nil
	if err := store.save(ctx, queue, "speaker-a"); err != nil {
		t.Fatal(err)
	}
	preserved, err := os.ReadFile(path)
	if err != nil || string(preserved) != string(original) {
		t.Fatal("changing radio station replaced the saved queue with an empty one")
	}
	if err := store.restore(ctx, queue, "speaker-b"); err != nil || queue.adds != 0 {
		t.Fatal("another speaker restored the wrong queue")
	}

	reopened := playerRadioQueue{dir: store.dir}
	if err := reopened.restore(ctx, queue, "speaker-a"); err != nil {
		t.Fatal(err)
	}
	if queue.adds != 1 || queue.start || !reflect.DeepEqual(queue.rows, playerRadioTestTracks()) {
		t.Fatalf("restore reordered tracks, started playback or duplicated writes: %+v", queue)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("confirmed restoration did not retire the snapshot")
	}
}

func TestPlayerRadioQueueRetainsRecoveryOnConflictOrAppendFailure(t *testing.T) {
	ctx := context.Background()
	store := playerRadioQueue{dir: t.TempDir()}
	queue := &playerRadioTestQueue{rows: playerRadioTestTracks()}
	if err := store.save(ctx, queue, "speaker"); err != nil {
		t.Fatal(err)
	}
	if err := store.restore(ctx, queue, "speaker"); err == nil || queue.adds != 0 {
		t.Fatal("restore replaced or appended to a nonempty queue")
	}
	queue.rows = nil
	queue.addError = errors.New("connection lost after append")
	if err := store.restore(ctx, queue, "speaker"); err == nil || queue.adds != 1 {
		t.Fatal("failed append was presented as a successful restoration")
	}
	path, _ := store.path("speaker")
	if _, err := os.Stat(path); err != nil {
		t.Fatal("uncertain restore discarded the saved queue")
	}
	if err := store.restore(ctx, queue, "speaker"); err == nil || queue.adds != 1 {
		t.Fatal("retry duplicated a possibly applied append")
	}
}

func TestPlayerRadioSelectionBacksUpBeforePlayback(t *testing.T) {
	for _, nonempty := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty", true: "changed-since-empty-display"}[nonempty], func(t *testing.T) {
			station := kefw2.ContentItem{Type: kefw2.ContentTypeAudio, Path: "radio:/exact"}
			backend := playerDiscoveryUITestItemBackend(station)
			model, ui, target, _ := playerDiscoveryUITestModel(t, backend)
			model.ui.queue.current.Snapshot = &playerQueueSnapshot{}
			queue := &playerRadioTestQueue{}
			if nonempty {
				queue.rows = playerRadioTestTracks()
			}
			backend.queue = func(context.Context, playerSpeaker) (*kefw2.RowsResponse, error) {
				return queue.GetPlayQueue()
			}
			var plays int
			backend.mutate = func(_ context.Context, actual playerSpeaker, name string, _ kefw2.ContentItem) error {
				if name != "play-radio" {
					return nil
				}
				plays++
				if actual != target {
					t.Error("radio was retargeted")
				}
				path, _ := ui.radioQueue.path(target.IPAddress)
				data, err := os.ReadFile(path)
				if !nonempty {
					if !errors.Is(err, os.ErrNotExist) {
						t.Error("empty queue created a snapshot")
					}
					return nil
				}
				var saved playerRadioSavedQueue
				if err != nil || yaml.Unmarshal(data, &saved) != nil ||
					len(saved.Tracks) != 2 || saved.Tracks[0].Title != "Second" {
					t.Error("radio started without a durable, ordered queue snapshot")
				}
				return nil
			}
			playerDiscoveryUITestSearch(t, model, ui, "station")
			p := ui.presentation()
			command := playerDiscoveryUITestSend(model, playerDiscoveryPlayMsg{
				generation: p.generation, request: p.state.request, index: 0,
			})
			if ui.confirmation != nil || command == nil {
				t.Fatal("displayed empty queue prompted instead of preparing radio playback")
			}
			playerDiscoveryUITestComplete(t, model, command)
			if plays != 1 || ui.action == nil || ui.action.err != nil {
				t.Fatalf("radio did not play exactly once: plays=%d action=%+v", plays, ui.action)
			}
		})
	}
}

func TestPlayerRadioSelectionAbortsWhenBackupFails(t *testing.T) {
	for _, failure := range []string{"unrestorable", "read", "incomplete", "write"} {
		t.Run(failure, func(t *testing.T) {
			testPlayerRadioBackupFailure(t, failure)
		})
	}
}

func testPlayerRadioBackupFailure(t *testing.T, failure string) {
	t.Helper()
	station := kefw2.ContentItem{Type: kefw2.ContentTypeAudio, Path: "radio:/exact"}
	backend := playerDiscoveryUITestItemBackend(station)
	backend.queue = func(context.Context, playerSpeaker) (*kefw2.RowsResponse, error) {
		switch failure {
		case "unrestorable":
			return &kefw2.RowsResponse{Rows: []kefw2.ContentItem{{Title: "Unrestorable"}}, RowsCount: 1}, nil
		case "read":
			return nil, errors.New("queue unavailable")
		case "incomplete":
			return &kefw2.RowsResponse{Rows: playerRadioTestTracks(), RowsCount: 100}, nil
		default:
			return (&playerRadioTestQueue{rows: playerRadioTestTracks()}).GetPlayQueue()
		}
	}
	backend.source = func(context.Context, playerSpeaker) (kefw2.Source, error) {
		return kefw2.SourceBluetooth, nil
	}
	model, ui, _, _ := playerDiscoveryUITestModel(t, backend)
	if failure == "write" {
		path := ui.radioQueue.dir + "/not-a-directory"
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		ui.radioQueue.dir = path
	}
	model.ui.queue.current.Snapshot = &playerQueueSnapshot{}
	playerDiscoveryUITestSearch(t, model, ui, "station")
	p := ui.presentation()
	playerDiscoveryUITestComplete(t, model, playerDiscoveryUITestSend(model, playerDiscoveryPlayMsg{
		generation: p.generation, request: p.state.request, index: 0,
	}))
	playerDiscoveryUITestNoWrites(t, backend.calls())
	if ui.action == nil || ui.action.err == nil {
		t.Fatal("failed queue backup did not produce an actionable error")
	}
}

func TestPlayerStopUsesCLIControlAndRestoresRadioQueue(t *testing.T) {
	ctx := context.Background()
	fixture, speaker := newCLIFixture(t)
	queue := &playerRadioTestQueue{rows: playerRadioTestTracks()}
	controls, err := newPlayerControls(&speaker)
	if err != nil {
		t.Fatal(err)
	}
	controls.radioQueue.dir = t.TempDir()
	if err := controls.radioQueue.save(ctx, queue, speaker.IPAddress); err != nil {
		t.Fatal(err)
	}
	fixture.data["player:player/data"] = `[{"state":"playing","mediaRoles":{"audioType":"audioBroadcast","mediaData":{"metaData":{"live":true}}}}]`
	snapshot, err := controls.Perform(ctx, playerControlStop)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Data.Playback == nil || snapshot.Data.Playback.State != "stopped" {
		t.Fatal("Stop did not read back the stopped state")
	}
	posts := fixture.postRequests()
	if len(posts) != 2 || posts[0].Path != "player:player/control" ||
		!strings.Contains(string(*posts[0].Value), `"control":"stop"`) ||
		posts[1].Path != "playlists:pl/addexternalitems" {
		t.Fatalf("Stop toggled pause, cleared the queue, or started playback: %+v", posts)
	}
	client := kefw2.NewAirableClient(&speaker)
	restored, err := client.GetPlayQueue()
	if err != nil || len(restored.Rows) != 2 || restored.Rows[0].Title != "Second" {
		t.Fatalf("Stop did not restore the queue order: %+v %v", restored, err)
	}
}

func TestPlayerStopShortcutAndButtonDoNotDependOnPauseSupport(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		m := testPlayerArtworkModel(t)
		m.ui.controls = newPlayerControlsUI()
		testPlayerArtworkStatus(m, "Radio", "")
		m.ui.controls.state = playerControlsUIState{ready: true, confirmed: m.snapshot}
		var messages []tea.Msg
		if mouse {
			view := m.View()
			rect, ok := m.ui.root.Frame().Rect(playerFocusStop)
			if !ok {
				t.Fatal("Stop button missing")
			}
			click := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
			messages = playerLayoutTestMessages(view.OnMouse(click))
			_, cmd := m.Update(click)
			messages = append(messages, playerLayoutTestMessages(cmd)...)
			release := tea.MouseReleaseMsg{X: click.X, Y: click.Y, Button: click.Button}
			messages = append(messages, playerLayoutTestMessages(m.View().OnMouse(release))...)
			_, cmd = m.Update(release)
			messages = append(messages, playerLayoutTestMessages(cmd)...)
		} else {
			_, cmd := m.Update(tea.KeyPressMsg{Code: 'X', Text: "X"})
			messages = playerLayoutTestMessages(cmd)
		}
		if len(messages) != 1 {
			t.Fatalf("Stop did not dispatch exactly once (mouse=%t): %v", mouse, messages)
		}
		scoped, ok := messages[0].(playerScopedMsg)
		if !ok {
			t.Fatal("Stop was not scoped to the speaker")
		}
		if request, ok := scoped.message.(playerTransportRequest); !ok || request.action != playerControlStop {
			t.Fatalf("Stop did not use the transport action: %#v", scoped.message)
		}
	}
}

func TestPlayerRadioQueueRestoresPodcastServiceMetadata(t *testing.T) {
	ctx := context.Background()
	store := playerRadioQueue{dir: t.TempDir()}
	episode := kefw2.ContentItem{
		Title: "Episode", Type: kefw2.ContentTypeAudio, Path: "airable:/podcast/episode",
		Context: &kefw2.Context{Path: "airable:/podcast", Title: "Show", Type: "container"},
		MediaData: &kefw2.MediaData{
			MetaData: kefw2.MediaMetaData{
				Album: "Show", ServiceID: "airablePodcasts", PrePlayPath: "airable:/preplay",
				ContentPlayContextPath: "airable:/context", MaximumRetryCount: 3,
			},
			Resources: []kefw2.MediaResource{
				{URI: "https://cdn.example/episode.mp3", MimeType: "audio/mpeg", Duration: 60000},
				{URI: "https://cdn.example/episode.aac", MimeType: "audio/aac", BitRate: 64, Duration: 60000},
			},
		},
	}
	queue := &playerRadioTestQueue{rows: []kefw2.ContentItem{episode}}
	if err := store.save(ctx, queue, "speaker"); err != nil {
		t.Fatal(err)
	}
	queue.rows = nil
	if err := store.restore(ctx, queue, "speaker"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(queue.rows, []kefw2.ContentItem{episode}) {
		t.Fatalf("restored podcast lost metadata:\ngot  %+v\nwant %+v", queue.rows[0], episode)
	}
}
