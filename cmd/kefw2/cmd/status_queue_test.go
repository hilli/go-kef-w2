// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/hilli/go-kef-w2/kefw2"
)

func statusQueueTestPlayback() kefw2.PlayerData {
	return kefw2.PlayerData{
		State: kefw2.PlayerStatePlaying, Status: kefw2.PlayerResource{Duration: 216000},
		TrackRoles: kefw2.PlayerTrackRoles{Path: "playlists:item/42", ID: "42", Title: "Forsvar1",
			MediaData: kefw2.PlayerMediaData{Resources: []kefw2.PlayerResource{{URI: "https://example.test/episode.mp3"}}}},
	}
}

func statusQueueTestRows() []kefw2.ContentItem {
	return []kefw2.ContentItem{
		{Title: "Another episode", ID: "41", Path: "airable:/episode/other"},
		{Title: "Techtopia Update Forsvarsteknologi", ID: "42", Path: "airable:/episode/chosen",
			MediaData: &kefw2.MediaData{Resources: []kefw2.MediaResource{{URI: "https://example.test/episode.mp3"}}}},
	}
}

func TestStatusQueueTrackIdentity(t *testing.T) {
	for _, mode := range []string{
		"path", "id", "uri", "title", "queue-source-path", "queue-stream", "ambiguous-id", "ambiguous-uri", "unmatched", "radio",
	} {
		t.Run(mode, func(t *testing.T) {
			pd, rows := statusQueueTestPlayback(), statusQueueTestRows()
			want := 1
			switch mode {
			case "path":
				rows[1].Path, pd.TrackRoles.ID = pd.TrackRoles.Path, "unrelated"
			case "uri":
				rows[1].ID = "different"
			case "title":
				rows[1].ID, rows[1].MediaData = "", nil
				pd.TrackRoles.Title = rows[1].Title
			case "queue-source-path":
				pd.TrackRoles.Path, pd.TrackRoles.ID = rows[1].Path, ""
				pd.MediaRoles.Path = "playlists:pq/getitems"
			case "queue-stream":
				pd.TrackRoles.Path, pd.TrackRoles.ID = "https://example.test/episode.mp3", ""
				pd.MediaRoles.Path = "playlists:pq/getitems"
			case "ambiguous-id":
				rows[0].ID, want = rows[1].ID, -1
			case "ambiguous-uri":
				rows[1].ID = ""
				rows[0].MediaData, want = rows[1].MediaData, -1
			case "unmatched":
				rows[1].ID, rows[1].MediaData, want = "", nil, -1
			case "radio":
				pd.TrackRoles.Path, want = "airable:/radio/station", -1
			}
			if got := queueTrackIndex(pd, rows); got != want {
				t.Fatalf("matched queue row %d, want %d", got, want)
			}
			track := statusTrack(pd)
			applyQueueTrack(track, pd, rows)
			if want >= 0 && track.Title != rows[want].Title || want < 0 && track.Title != pd.TrackRoles.Title {
				t.Fatalf("wrong display title: %q", track.Title)
			}
		})
	}
}

func TestStatusUsesDescriptiveQueueTitle(t *testing.T) {
	for _, args := range [][]string{{"st", "--minimal"}, {"status", "--json"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			fixture, speaker := newCLIFixture(t)
			fixture.data["player:player/data"] = `[{"state":"playing","status":{"duration":216000},` +
				`"trackRoles":{"path":"https://example.test/episode.mp3","id":"42","title":"Forsvar1",` +
				`"mediaData":{"resources":[{"uri":"https://example.test/episode.mp3"}]}},` +
				`"mediaRoles":{"path":"playlists:pq/getitems"}}]`
			// Leave IDs out so the wire-decoded stream URI must identify the episode.
			rows := statusQueueTestRows()
			rows[1].ID = ""
			queue, err := json.Marshal(kefw2.RowsResponse{RowsCount: 2, Rows: rows})
			if err != nil {
				t.Fatal(err)
			}
			fixture.rows["playlists:pq/getitems"] = string(queue)
			home := t.TempDir()
			stdout, stderr, err := runCLI(t, home, writeCLIConfig(t, home, speaker), args...)
			if err != nil || !strings.Contains(stdout, "Techtopia Update Forsvarsteknologi") ||
				strings.Contains(stdout, "Forsvar1") {
				t.Fatalf("status did not use the queue title: stdout=%q stderr=%q err=%v", stdout, stderr, err)
			}
			if len(fixture.postRequests()) != 0 {
				t.Fatal("reading descriptive metadata changed playback")
			}
		})
	}
}

func TestStatusQueueLookupFailureIsReported(t *testing.T) {
	fixture, speaker := newCLIFixture(t)
	fixture.data["player:player/data"] = `[{"state":"playing","trackRoles":{"path":"playlists:item/42","title":"Forsvar1"}}]`
	fixture.failPath = "playlists:pq/getitems"
	if _, err := readDisplayStatus(context.Background(), &speaker); err == nil ||
		!strings.Contains(err.Error(), "playing queue metadata") {
		t.Fatalf("queue lookup failure was hidden: %v", err)
	}
	if _, err := readStatus(context.Background(), &speaker); err != nil {
		t.Fatalf("display-only lookup failure must not block control status reads: %v", err)
	}
}

func TestPlayerNowPlayingUsesQueueTitleWithoutEmptyFields(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("full=%t", full), func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			pd := statusQueueTestPlayback()
			m.snapshot = &statusSnapshot{Player: pd, Data: statusResponse{Source: kefw2.SourceWiFi,
				Playback: &playbackStatus{State: pd.State, Track: statusTrack(pd)}}}
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.queue = newPlayerQueueUI()
			m.ui.queue.current = playerQueueUIState{Ready: true,
				Snapshot: &playerQueueSnapshot{rows: statusQueueTestRows()}}
			m.ui.fullNowPlaying = full
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
			view := ansi.Strip(m.View().Content)
			for _, absent := range []string{"Forsvar1", "Artist:", "Album:"} {
				if strings.Contains(view, absent) {
					t.Errorf("Now Playing displayed %q", absent)
				}
			}
			if !strings.Contains(view, "Track: Techtopia Update Forsvarsteknologi") {
				t.Fatal("Now Playing did not use the descriptive queue title")
			}
			if m.snapshot.Data.Playback.Track.Title != "Forsvar1" {
				t.Fatal("display enrichment mutated the confirmed control snapshot")
			}
			m.ui.queue.current.Generation++
			status := strings.Join(m.ui.nowPlayingStatus(m), "\n")
			if !strings.Contains(status, "Track: Forsvar1") {
				t.Fatal("Now Playing used queue metadata from a different speaker generation")
			}
		})
	}
}

func TestStatusQueueMetadataPreservesReportedValues(t *testing.T) {
	pd := statusQueueTestPlayback()
	rows := statusQueueTestRows()
	rows[1].MediaData.MetaData = kefw2.MediaMetaData{Artist: "Queue artist", Album: "Queue album"}
	track := &trackStatus{Title: pd.TrackRoles.Title, Artist: "Live artist", ImageURL: "live-art"}
	applyQueueTrack(track, pd, rows)
	if !reflect.DeepEqual(track, &trackStatus{
		Title: rows[1].Title, Artist: "Live artist", Album: "Queue album", ImageURL: "live-art",
	}) {
		t.Fatalf("queue metadata replaced reported fields: %+v", track)
	}
	pd.State = kefw2.PlayerStateStopped
	track = statusTrack(pd)
	applyQueueTrack(track, pd, rows)
	if track.Title != pd.TrackRoles.Title {
		t.Fatal("stopped playback acquired an unrelated queue title")
	}
}

func TestStatusWatchReusesQueueLookupForSameTrack(t *testing.T) {
	fixture, speaker := newCLIFixture(t)
	playing := func(id, title string) string {
		return `[{"state":"playing","trackRoles":{"path":"playlists:item/` + id + `","title":"` + title + `"},` +
			`"mediaRoles":{"path":"playlists:pq/getitems"}}]`
	}
	fixture.data["player:player/data"] = playing("42", "Forsvar1")
	queue, err := json.Marshal(kefw2.RowsResponse{RowsCount: 2, Rows: statusQueueTestRows()})
	if err != nil {
		t.Fatal(err)
	}
	fixture.rows["playlists:pq/getitems"] = string(queue)
	queueReads := 0
	fixture.onRequest = func(_ *cliFixture, r *http.Request) {
		if r.URL.Query().Get("path") == "playlists:pq/getitems" {
			queueReads++
		}
	}
	reader := &displayStatusReader{speaker: &speaker}
	var titles []string
	read := func() {
		t.Helper()
		snapshot, err := reader.read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		titles = append(titles, snapshot.Data.Playback.Track.Title)
	}
	read()
	read()
	if queueReads != 1 || titles[0] != titles[1] || titles[0] == "Forsvar1" {
		t.Fatalf("same track: queue reads=%d titles=%q", queueReads, titles)
	}
	fixture.mu.Lock()
	fixture.data["player:player/data"] = playing("7", "Other")
	fixture.mu.Unlock()
	read()
	if queueReads != 2 {
		t.Fatalf("track change did not re-resolve the queue: reads=%d", queueReads)
	}
}
