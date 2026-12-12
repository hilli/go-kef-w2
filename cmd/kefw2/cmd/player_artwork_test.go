// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/hilli/go-kef-w2/kefw2"
)

func testPlayerArtworkModel(t *testing.T, layout string) *playerModel {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	model := newPlayerModel(ctx, layout, playerSelection{}, nil)
	model.ui = newPlayerLayoutUI(layout, filepath.Join(t.TempDir(), "kefw2.yaml"))
	model.ui.reduced = true
	model.addExtension(model.ui.extension())
	model.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return model
}

func testPlayerArtworkStatus(m *playerModel, title, url string) tea.Cmd {
	snapshot := statusSnapshot{Data: statusResponse{
		Power: kefw2.SpeakerStatusOn, Source: kefw2.SourceWiFi,
		Playback: &playbackStatus{State: kefw2.PlayerStatePlaying, Track: &trackStatus{Title: title, ImageURL: url}},
	}}
	_, cmd := m.Update(playerScopedMsg{generation: m.generation, message: watchUpdate{
		kind: watchSnapshotUpdate, snapshot: snapshot,
	}})
	return cmd
}

func TestPlayerArtworkFetchChangesWithTrack(t *testing.T) {
	var requests atomic.Int32
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.RGBA{R: 255, A: 255})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		if err := png.Encode(w, picture); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	m := testPlayerArtworkModel(t, playerListeningDesk)
	first := testPlayerArtworkStatus(m, "First", server.URL)()
	m.Update(first)
	if view := m.View(); len(view.Images) != 1 || view.Images[0].Image.Bounds() != picture.Bounds() {
		t.Fatal("current track artwork did not reach the view")
	}
	if cmd := testPlayerArtworkStatus(m, "First", server.URL); cmd != nil {
		t.Fatal("repeated status refetched artwork")
	}
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 36})
	if requests.Load() != 1 || len(m.View().Images) != 1 {
		t.Fatal("resizing did not reuse the artwork")
	}

	next := testPlayerArtworkStatus(m, "Next", server.URL)
	m.Update(first)
	if len(m.View().Images) != 0 {
		t.Fatal("a late result restored the previous track's cover")
	}
	m.Update(next())
	if requests.Load() != 2 || len(m.View().Images) != 1 {
		t.Fatal("new track reusing the URL did not load artwork")
	}
	m.Update(playerScopedMsg{generation: m.generation, message: watchUpdate{
		kind: playerStatusUnavailableUpdate, err: errors.New("offline"),
	}})
	if len(m.View().Images) != 0 {
		t.Fatal("stale playback showed old artwork")
	}
}

func TestPlayerArtworkSpeakerSwitchCancelsAndRejectsLateResult(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		close(started)
		<-req.Context().Done()
		close(canceled)
	}))
	defer server.Close()
	m := testPlayerArtworkModel(t, playerListeningDesk)
	factory := &fakePlayerFactory{autoFinish: true}
	m.sessionMaker = factory.newSession
	t.Cleanup(func() {
		if err := m.shutdown(); err != nil {
			t.Error(err)
		}
	})
	originalGeneration := m.generation
	fetch := testPlayerArtworkStatus(m, "Old speaker", server.URL)
	results := make(chan tea.Msg, 1)
	go func() { results <- fetch() }()
	receiveWatch(t, started)
	m.selectSpeaker(playerSpeaker{IPAddress: "new-speaker"}, false)
	receiveWatch(t, canceled)
	m.Update(receiveWatch(t, results))
	newFetch := testPlayerArtworkStatus(m, "Same URL", server.URL)
	if newFetch == nil {
		t.Fatal("new speaker could not request artwork again")
	}
	m.Update(playerScopedMsg{generation: originalGeneration, message: playerArtworkResult{
		request: m.ui.artwork.request, image: image.NewRGBA(image.Rect(0, 0, 2, 2)),
	}})
	if len(m.View().Images) != 0 {
		t.Fatal("late image from the retired speaker reached the new view")
	}
}

func TestPlayerArtworkReportsFailureAndRetriesOnStatus(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	m := testPlayerArtworkModel(t, playerListeningDesk)
	m.Update(testPlayerArtworkStatus(m, "Track", server.URL)())
	view := m.View()
	if len(view.Images) != 0 || !strings.Contains(ansi.Strip(view.Content), "Cover art unavailable") {
		t.Fatal("failed download did not leave an artwork-unavailable text view")
	}
	if cmd := testPlayerArtworkStatus(m, "Track", server.URL); cmd != nil {
		t.Fatal("status update bypassed the artwork retry delay")
	}
	m.ui.artwork.retryAt = time.Now().Add(-time.Second)
	if cmd := testPlayerArtworkStatus(m, "Track", server.URL); cmd == nil {
		t.Fatal("a fresh status did not retry artwork after the delay")
	}
}

func TestPlayerArtworkStaysInNowPlaying(t *testing.T) {
	for _, layout := range []string{playerListeningDesk, playerDiscoveryBrowser} {
		t.Run(layout, func(t *testing.T) {
			m := testPlayerArtworkModel(t, layout)
			m.ui.controls = newPlayerControlsUI()
			m.snapshot = &statusSnapshot{Data: statusResponse{Source: kefw2.SourceWiFi, Power: kefw2.SpeakerStatusOn,
				Playback: &playbackStatus{Track: &trackStatus{Title: "A track"}}}}
			m.ui.artwork.image = image.NewRGBA(image.Rect(0, 0, 2, 2))
			first := m.View()
			if len(first.Images) != 1 {
				t.Fatal("wide layout did not show cover art")
			}
			m.ui.swapBottomPanes()
			view := m.View()
			if len(view.Images) != 1 || view.Images[0].X <= first.Images[0].X {
				t.Fatal("cover art did not follow Now Playing when the panes were swapped")
			}
			art := view.Images[0]
			rect := image.Rect(art.X, art.Y, art.X+art.Width, art.Y+art.Height)
			frame := m.ui.root.Frame()
			now, _ := frame.Rect(playerBottomNowPlaying + "-pane")
			metadata, _ := frame.Rect("transport")
			control, _ := frame.Rect(playerFocusPlayPause)
			title, _ := frame.Rect("title-" + playerBottomNowPlaying)
			if !rect.In(now.Inset(1)) || rect.Overlaps(metadata) || rect.Overlaps(control) || rect.Overlaps(title) ||
				!strings.Contains(ansi.Strip(view.Content), "Track: A track") {
				t.Fatalf("artwork %v overlapped text or controls in Now Playing %v", rect, now)
			}
			m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
			if len(m.View().Images) != 0 {
				t.Fatal("cover art drew over a modal")
			}
			m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			if len(m.View().Images) != 1 {
				t.Fatal("closing the modal did not restore cover art")
			}
			m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
			view = m.View()
			if len(view.Images) != 0 || !strings.Contains(ansi.Strip(view.Content), "Track: A track") {
				t.Fatal("narrow display did not fall back to metadata")
			}
		})
	}
}

func TestPlayerFullNowPlayingEnlargesArtworkAndRestoresLayout(t *testing.T) {
	for _, layout := range []string{playerListeningDesk, playerDiscoveryBrowser} {
		t.Run(layout, func(t *testing.T) {
			m := testPlayerArtworkModel(t, layout)
			m.ui.controls = newPlayerControlsUI()
			testPlayerArtworkStatus(m, "A track", "")
			picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
			m.ui.artwork.image = picture
			m.ui.focus.Set(playerPaneDiscover)
			m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
			original := m.View()
			if len(original.Images) != 1 {
				t.Fatal("docked Now Playing has no artwork")
			}

			toggle := tea.KeyPressMsg{Code: 'n', Text: "n"}
			escape := tea.KeyPressMsg{Code: tea.KeyEsc}
			m.Update(toggle)
			full := m.View()
			if len(full.Images) != 1 || full.Images[0].Image != picture ||
				full.Images[0].Height <= original.Images[0].Height ||
				full.Images[0].Width <= original.Images[0].Width {
				t.Fatalf("full screen did not make room for the same cover: %v", full.Images)
			}
			content := ansi.Strip(full.Content)
			for _, label := range []string{"Track: A track", "VOL 0", "n/Esc back"} {
				if !strings.Contains(content, label) {
					t.Fatalf("full screen missing %q:\n%s", label, content)
				}
			}
			if _, ok := m.ui.root.Frame().Rect("pane-discover"); ok {
				t.Fatal("Discover was still visible in full-screen Now Playing")
			}

			m.Update(tea.WindowSizeMsg{Width: 48, Height: 20})
			checkFullNowPlayingArtworkBounds(t, m)
			m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
			if len(m.View().Images) != 0 {
				t.Fatal("full-screen artwork drew over Help")
			}
			m.Update(escape)
			if len(m.View().Images) != 1 {
				t.Fatal("closing Help did not return to full-screen artwork")
			}

			m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			m.Update(escape)
			restored := m.View()
			if restored.Content != original.Content || len(restored.Images) != 1 ||
				restored.Images[0].Height != original.Images[0].Height ||
				!m.ui.focus.Is(playerPaneDiscover) {
				t.Fatal("Esc did not restore the zoomed layout and its focus")
			}
		})
	}
}

func checkFullNowPlayingArtworkBounds(t *testing.T, m *playerModel) {
	t.Helper()
	full := m.View()
	if len(full.Images) != 1 {
		t.Fatal("full screen lost artwork after resize")
	}
	art := full.Images[0]
	rect := image.Rect(art.X, art.Y, art.X+art.Width, art.Y+art.Height)
	if !rect.In(image.Rect(0, 0, m.width, m.height)) {
		t.Fatalf("resized full-screen art %v did not fit the screen", rect)
	}
	frame := m.ui.root.Frame()
	for _, id := range []string{"transport", playerNowPlayingToggle, playerFocusPlayPause} {
		if bounds, ok := frame.Rect(id); !ok || rect.Overlaps(bounds) {
			t.Fatalf("resize hid %s or overlapped it with artwork %v", id, rect)
		}
	}
}

func TestPlayerFullNowPlayingSupportsMouseAndKeyboardControlsWithoutArt(t *testing.T) {
	m := testPlayerArtworkModel(t, playerListeningDesk)
	m.ui.controls = newPlayerControlsUI()
	testPlayerArtworkStatus(m, "No artwork", "")
	m.snapshot.Player.Controls.Previous = true
	m.ui.controls.state = playerControlsUIState{ready: true, confirmed: m.snapshot}

	view := m.View()
	button, ok := m.ui.root.Frame().Rect(playerNowPlayingToggle)
	if !ok {
		t.Fatal("Now Playing has no expand button")
	}
	press := tea.MouseClickMsg{X: button.Min.X, Y: button.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	m.View().OnMouse(tea.MouseReleaseMsg{X: press.X, Y: press.Y, Button: press.Button})
	view = m.View()
	if len(view.Images) != 0 || !strings.Contains(ansi.Strip(view.Content), "Track: No artwork") ||
		!strings.Contains(ansi.Strip(view.Content), "[n Back]") {
		t.Fatal("click did not open a usable full-screen view without artwork")
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	messages := playerLayoutTestMessages(cmd)
	if len(messages) != 1 {
		t.Fatalf("Tab and Enter did not activate a visible playback control: %v", messages)
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok {
		t.Fatalf("playback request was not scoped: %#v", messages[0])
	}
	if request, ok := scoped.message.(playerTransportRequest); !ok || request.action != playerControlPrevious {
		t.Fatalf("Tab and Enter activated the wrong control: %#v", scoped.message)
	}

	_, cmd = m.Update(tea.KeyPressMsg{Code: '+', Text: "+"})
	messages = playerLayoutTestMessages(cmd)
	if len(messages) != 1 {
		t.Fatalf("volume shortcut did not dispatch a request: %v", messages)
	}
	scoped, ok = messages[0].(playerScopedMsg)
	if !ok {
		t.Fatalf("volume request was not scoped: %#v", messages[0])
	}
	if request, ok := scoped.message.(playerVolumeKeyRequest); !ok || request.key != "+" {
		t.Fatalf("wrong volume command: %#v", scoped.message)
	}

	m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if !strings.Contains(ansi.Strip(m.View().Content), "[n Full]") {
		t.Fatal("n did not return to the dock")
	}
}

func TestPlayerArtworkRendersToTerminal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
		draw.Draw(picture, picture.Bounds(), image.NewUniform(color.RGBA{R: 255, A: 255}), image.Point{}, draw.Src)
		if err := png.Encode(w, picture); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	for _, tt := range []struct {
		protocol tea.ImageProtocol
		marker   string
	}{
		{tea.ImageProtocolKitty, "a=T;iVBORw0KGgo"},
		{tea.ImageProtocolHalfBlocks, "▀"},
	} {
		t.Run(tt.protocol.String(), func(t *testing.T) {
			m := testPlayerArtworkModel(t, playerListeningDesk)
			output := &watchTestOutput{writes: make(chan string, 64)}
			program := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(output), tea.WithWindowSize(100, 30),
				tea.WithColorProfile(colorprofile.TrueColor), tea.WithImageProtocol(tt.protocol), tea.WithoutSignalHandler())
			done := make(chan error, 1)
			go func() { _, err := program.Run(); done <- err }()
			t.Cleanup(func() {
				program.Quit()
				if err := receiveWatch(t, done); err != nil {
					t.Error(err)
				}
			})
			program.Send(playerScopedMsg{message: watchUpdate{
				kind: watchSnapshotUpdate, snapshot: statusSnapshot{Data: statusResponse{
					Power: kefw2.SpeakerStatusOn, Source: kefw2.SourceWiFi,
					Playback: &playbackStatus{Track: &trackStatus{Title: "Terminal artwork", ImageURL: server.URL}},
				}},
			}})
			output.waitSince(t, 0, tt.marker)
		})
	}
}
