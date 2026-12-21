// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"bloomfx.dev/bloom"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/hilli/go-kef-w2/kefw2"
)

// playerTestRightPanes are the panes the right-hand slot can show.
var playerTestRightPanes = []string{ModeQueue, playerPaneDetails}

func playerTestArrangement(right string) playerArrangement {
	a := playerDefaultArrangement()
	if right != ModeQueue {
		a.Order[2] = right
		a.Width[right] = a.Width[ModeQueue]
		delete(a.Width, ModeQueue)
	}
	return a
}

func TestPlayerLayoutPersistenceAndInvalidFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "player-layout.yaml")
	for _, right := range playerTestRightPanes {
		want := playerTestArrangement(right)
		want.Order[0], want.Order[1] = want.Order[1], want.Order[0]
		want.Width["sources"] = 30
		if err := playerSaveLayout(path, want, false); err != nil {
			t.Fatal(err)
		}
		got, err := playerReadLayout(path)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s arrangement did not round-trip: %+v, %v", right, got, err)
		}
	}
	desk := playerDefaultArrangement()
	for _, invalid := range []string{
		"version: 99\nlayout: {}\n",
		"version: 2\nlayout:\n  order: [sources, sources, queue]\n  width: {sources: 20, discover: 42, queue: 30}\n",
		"version: 2\nlayout:\n  order: [sources, queue, details]\n  width: {sources: 20, queue: 42, details: 30}\n",
		"version: [\n",
	} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if err := playerSaveLayout(path, desk, false); err == nil {
			t.Fatal("invalid layout was silently overwritten")
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != invalid {
			t.Fatalf("invalid data changed: %q, %v", data, err)
		}
	}
	if err := playerSaveLayout(path, desk, true); err != nil {
		t.Fatalf("explicit reset failed: %v", err)
	}
}

func TestPlayerLayoutMigratesVersion1ListeningDesk(t *testing.T) {
	browser := `  discovery-browser:
    order: [sources, discover, details]
    width: {sources: 18, discover: 38, details: 40}
`
	desk := `  listening-desk:
    order: [discover, sources, queue]
    width: {sources: 24, discover: 42, queue: 33}
`
	carried := playerDefaultArrangement()
	carried.Order[0], carried.Order[1] = carried.Order[1], carried.Order[0]
	carried.Width[playerPaneSources], carried.Width[ModeQueue] = 24, 33
	for _, test := range []struct {
		name, layouts string
		want          playerArrangement
	}{
		{"listening-desk", browser + desk, carried},
		{"without-listening-desk", browser, playerDefaultArrangement()},
		{"invalid-listening-desk", strings.Replace(desk, "[discover, sources, queue]", "[sources, sources, queue]", 1),
			playerDefaultArrangement()},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "player-layout.yaml")
			if err := os.WriteFile(path, []byte("version: 1\nlayouts:\n"+test.layouts), 0600); err != nil {
				t.Fatal(err)
			}
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(dir, "kefw2.yaml"))
			m.addExtension(m.ui.extension())
			if m.ui.error != nil || !reflect.DeepEqual(m.ui.arrangement, test.want) {
				t.Fatalf("version 1 file loaded %+v %v, want %+v", m.ui.arrangement, m.ui.error, test.want)
			}
			for _, key := range []rune{'p', 'b'} {
				m.Update(tea.KeyPressMsg{Code: key})
			}
			test.want.BottomOrder[0], test.want.BottomOrder[1] = test.want.BottomOrder[1], test.want.BottomOrder[0]
			data, err := os.ReadFile(path)
			got, readErr := playerReadLayout(path)
			if err != nil || readErr != nil || !strings.HasPrefix(string(data), "version: 2\n") ||
				!reflect.DeepEqual(got, test.want) {
				t.Fatalf("saving did not rewrite the version 1 file: %q %v %v", data, err, readErr)
			}
		})
	}
}

func TestPlayerLayoutWriteFailureAndMoveCancel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blocker")
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	ui := newPlayerLayoutUI(filepath.Join(path, "kefw2.yaml"))
	before := playerCopyArrangement(ui.arrangement)
	ui.pane = "sources"
	ui.startMode("move")
	ui.adjust(1)
	ui.cancel()
	if !reflect.DeepEqual(ui.arrangement, before) {
		t.Fatal("cancel changed saved arrangement")
	}
	ui.startMode("resize")
	ui.adjust(1)
	ui.arrangement = playerCopyArrangement(ui.preview)
	ui.cancel()
	ui.save(false)
	if ui.error == nil {
		t.Fatal("write failure was not displayed")
	}
}

func TestPlayerPhysicalInputExternalAudioLabel(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	for _, source := range []kefw2.Source{
		kefw2.SourceTV, kefw2.SourceOptical, kefw2.SourceCoaxial, kefw2.SourceAux, kefw2.SourceUSB,
	} {
		m.snapshot = &statusSnapshot{Data: statusResponse{Source: source}}
		if !strings.Contains(m.View().Content, "INPUT "+string(source)+" / external audio") {
			t.Errorf("missing external audio label for %s", source)
		}
	}
	m.snapshot = &statusSnapshot{Data: statusResponse{Source: kefw2.SourceOptical, Playback: &playbackStatus{}}}
	if !strings.Contains(m.View().Content, "INPUT optical / external audio") {
		t.Error("physical input without track metadata did not show external audio")
	}
	m.snapshot = &statusSnapshot{Data: statusResponse{Source: kefw2.SourceWiFi}}
	if strings.Contains(m.View().Content, "external audio") {
		t.Error("Wi-Fi was mislabeled as external audio")
	}
}

func TestPlayerChooserFilterAndEscape(t *testing.T) {
	model := newPlayerModel(context.Background(), playerSelection{
		configured: []playerSpeaker{
			{Name: "Twin", Model: "LS60", IPAddress: "10.0.0.1"},
			{Name: "Twin", Model: "LSX", IPAddress: "10.0.0.2"},
			{Name: "Study", Model: "Q", IPAddress: "10.0.0.3"},
		}, choose: true,
	}, nil)
	for _, r := range "LSX" {
		model.handleChooserKey(tea.KeyPressMsg{Code: r})
	}

	if got := model.chooserMatches(); !reflect.DeepEqual(got, []int{1}) || model.chooserIndex != 1 {
		t.Fatalf("model filter: matches %v, index %d", got, model.chooserIndex)
	}
	lines, rows := playerChooserLines(model)
	if !reflect.DeepEqual(rows, []int{1}) || !strings.Contains(strings.Join(lines, "\n"), "10.0.0.2") {
		t.Fatalf("filtered chooser did not disambiguate IP: %v", lines)
	}
	model.handleChooserKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	if model.chooserOpen || model.target != nil {
		t.Fatal("cancel changed selected speaker")
	}
	model.openSpeakerChooser()
	for _, r := range "qS" {
		model.handleKey(tea.KeyPressMsg{Code: r})
	}
	if !model.chooserOpen || model.chooserFilter != "qS" {
		t.Fatal("printable shortcuts escaped the chooser")
	}
}

func TestPlayerLayoutsRenderAndKeepCollapsedPanesReachable(t *testing.T) {
	for _, right := range playerTestRightPanes {
		t.Run(right, func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.arrangement = playerTestArrangement(right)
			m.addExtension(m.ui.extension())
			for _, size := range []struct {
				w, h int
				want string
			}{
				{140, 40, "DISCOVER"}, {140, 24, "DISCOVER"}, {100, 30, "DISCOVER"},
				{80, 40, "DISCOVER"}, {80, 24, "DISCOVER"}, {59, 40, "Terminal too small"},
				{140, 17, "Terminal too small"}, {140, 1, "Terminal too small"},
			} {
				m.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
				view := m.View()
				if !strings.Contains(view.Content, size.want) {
					t.Fatalf("%dx%d missing %q in %q", size.w, size.h, size.want, view.Content)
				}
			}
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m.Update(tea.KeyPressMsg{Code: 'Q'})
			if !strings.Contains(m.View().Content, "QUEUE") {
				t.Fatal("collapsed queue is unreachable")
			}
			m.Update(tea.KeyPressMsg{Code: 'i'})
			if !strings.Contains(m.View().Content, "DETAILS") {
				t.Fatal("collapsed details is unreachable")
			}
		})
	}
}

func TestPlayerLayoutKeyboardPreviewAndZoom(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	before := playerCopyArrangement(m.ui.arrangement)
	for _, key := range []rune{'p', 'm'} {
		m.Update(tea.KeyPressMsg{Code: key})
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if reflect.DeepEqual(m.ui.preview.Order, before.Order) {
		t.Fatal("move preview did not change")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if !reflect.DeepEqual(m.ui.arrangement, before) {
		t.Fatal("escape committed preview")
	}
	m.Update(tea.KeyPressMsg{Code: 'z'})
	if !m.ui.zoomed {
		t.Fatal("zoom did not select the focused pane")
	}
	m.Update(tea.KeyPressMsg{Code: 'z'})
	if m.ui.zoomed || !reflect.DeepEqual(m.ui.arrangement, before) {
		t.Fatal("unzoom did not restore the arrangement")
	}
	if _, err := os.Stat(m.ui.path); !os.IsNotExist(err) {
		t.Fatal("canceled layout operation wrote a file")
	}
}

func TestPlayerLayoutResizeDuringDragCancels(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	view := m.View()
	rect, ok := m.ui.root.Frame().Rect("divider-sources")
	if !ok {
		t.Fatal("missing sources divider")
	}
	press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y + 1, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	move := tea.MouseMotionMsg{X: rect.Min.X + 5, Y: rect.Min.Y + 1, Button: tea.MouseLeft}
	m.View().OnMouse(move)
	m.Update(move)
	if m.ui.drag != "resize" {
		t.Fatalf("divider did not start resize: %q", m.ui.drag)
	}
	before := playerCopyArrangement(m.ui.arrangement)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	view = m.View()
	release := tea.MouseReleaseMsg{X: rect.Min.X + 5, Y: rect.Min.Y + 1, Button: tea.MouseLeft}
	view.OnMouse(release)
	m.Update(release)
	if !reflect.DeepEqual(m.ui.arrangement, before) {
		t.Fatal("resizing terminal committed an in-progress drag")
	}
	if _, err := os.Stat(m.ui.path); !os.IsNotExist(err) {
		t.Fatal("canceled drag wrote the layout")
	}
}

func TestPlayerSearchCapturesShortcutCharacters(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.addExtension(m.ui.extension())
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, key := range []tea.KeyPressMsg{
		{Code: 'q', Text: "q"}, {Code: 's', Text: "S", Mod: tea.ModShift},
		{Code: tea.KeySpace, Text: " "}, {Code: 'm', Text: "m"},
	} {
		m.Update(key)
	}
	if got := m.ui.search.Value(); got != "qS m" || !m.ui.searchActive || m.chooserOpen {
		t.Fatalf("shortcuts escaped the search field: value %q active %t chooser %t",
			got, m.ui.searchActive, m.chooserOpen)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.ui.searchActive || m.ui.search.Value() != "qS m" {
		t.Fatal("escape did not preserve the unsubmitted search text")
	}
}

func TestPlayerLayoutLostReleaseCancelsInsteadOfCommitting(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	view := m.View()
	rect, ok := m.ui.root.Frame().Rect("divider-sources")
	if !ok {
		t.Fatal("missing divider")
	}

	before := playerCopyArrangement(m.ui.arrangement)
	press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y + 1, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	move := tea.MouseMotionMsg{X: rect.Min.X + 8, Y: rect.Min.Y + 1, Button: tea.MouseLeft}
	m.View().OnMouse(move)
	m.Update(move)
	lost := tea.MouseMotionMsg{X: rect.Min.X + 8, Y: rect.Min.Y + 1, Button: tea.MouseNone}
	m.View().OnMouse(lost)
	m.Update(lost)
	if !reflect.DeepEqual(before, m.ui.arrangement) {
		t.Fatal("lost release committed resize")
	}
}

func TestPlayerDiscoveryRadioConfirmationCapturesTargetAndGeneration(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 7
	ui := newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	ui.discovery = newPlayerDiscoveryUI()
	ui.discovery.generation = 7
	request := playerDiscoveryRequestID{generation: 7, sequence: 4}
	ui.discovery.confirmation = &playerDiscoveryConfirmation{
		target: playerSpeaker{Name: "Living", IPAddress: "10.0.0.1"},
		action: "play radio", item: kefw2.ContentItem{Title: "Station"}, clearsQueue: true, request: request,
	}
	m.ui = ui
	m.addExtension(ui.extension())
	view := m.View()
	if !strings.Contains(view.Content, "Save the active queue") || !strings.Contains(view.Content, "10.0.0.1") {
		t.Fatalf("radio confirmation omitted target or recovery explanation: %q", view.Content)
	}
	_, command := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("confirmation produced %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok || scoped.generation != 7 {
		t.Fatalf("confirmation was not scoped: %#v", messages[0])
	}
	confirm, ok := scoped.message.(playerDiscoveryConfirmMsg)
	if !ok || !confirm.accept || confirm.generation != 7 || confirm.request != request {
		t.Fatalf("confirmation did not retain the target request: %#v", scoped.message)
	}
}

func TestPlayerCompactRadioConfirmationMouseRetainsRequest(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 7
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.ui.discovery.generation = 7
	request := playerDiscoveryRequestID{generation: 7, sequence: 4}
	m.ui.discovery.confirmation = &playerDiscoveryConfirmation{
		target: playerSpeaker{Name: "Living", IPAddress: "10.0.0.1"},
		action: "play radio", item: kefw2.ContentItem{Title: "Station"}, clearsQueue: true, request: request,
	}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	view := m.View()
	rect, ok := m.ui.root.Frame().Rect("discovery-confirm-yes")
	if !ok {
		t.Fatal("confirmation button not visible")
	}
	press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	command := m.View().OnMouse(tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("confirmation click produced %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok {
		t.Fatalf("confirmation was not scoped: %#v", messages[0])
	}
	confirmation, ok := scoped.message.(playerDiscoveryConfirmMsg)
	if !ok || !confirmation.accept || confirmation.request != request || confirmation.generation != 7 {
		t.Fatalf("confirmation click lost captured request: %#v", scoped.message)
	}
}

func TestPlayerConfirmationKeyboardNavigation(t *testing.T) {
	for _, kind := range []string{"radio", "queue"} {
		for _, test := range []struct {
			name   string
			keys   []tea.KeyPressMsg
			final  tea.KeyPressMsg
			accept bool
		}{
			{name: "default-cancel"},
			{name: "tab-confirm", keys: []tea.KeyPressMsg{{Code: tea.KeyTab}}, accept: true},
			{name: "shift-tab-confirm", keys: []tea.KeyPressMsg{{Code: tea.KeyTab, Mod: tea.ModShift}}, accept: true},
			{name: "tab-wrap-cancel", keys: []tea.KeyPressMsg{{Code: tea.KeyTab}, {Code: tea.KeyTab}}},
			{name: "left-confirm", keys: []tea.KeyPressMsg{{Code: tea.KeyLeft}}, accept: true},
			{name: "right-cancel", keys: []tea.KeyPressMsg{{Code: tea.KeyLeft}, {Code: tea.KeyRight}}},
			{name: "y-confirms", final: tea.KeyPressMsg{Code: 'y', Text: "y"}, accept: true},
			{name: "n-cancels", keys: []tea.KeyPressMsg{{Code: tea.KeyLeft}}, final: tea.KeyPressMsg{Code: 'n', Text: "n"}},
			{name: "escape-cancels", keys: []tea.KeyPressMsg{{Code: tea.KeyLeft}}, final: tea.KeyPressMsg{Code: tea.KeyEsc}},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				m := newPlayerModel(context.Background(), playerSelection{}, nil)
				m.generation = 7
				m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
				m.addExtension(m.ui.extension())
				request := playerDiscoveryRequestID{generation: 7, sequence: 4}
				snapshot := &playerQueueSnapshot{}
				if kind == "radio" {
					m.ui.discovery = newPlayerDiscoveryUI()
					m.ui.discovery.generation = 7
					m.ui.discovery.confirmation = &playerDiscoveryConfirmation{
						request: request, item: kefw2.ContentItem{Title: "Station"}, clearsQueue: true,
					}
				} else {
					m.ui.openQueueClear(playerQueueClearMsg{Generation: 7, Snapshot: snapshot})
					m.ui.searchActive = true
					m.ui.search.Focus()
				}
				m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
				if !strings.Contains(m.View().Content, ">[Cancel]") {
					t.Fatal("dialog did not visibly default to Cancel")
				}
				for _, key := range test.keys {
					_, command := m.Update(key)
					if messages := playerLayoutTestMessages(command); len(messages) != 0 {
						t.Fatalf("navigation dispatched an action: %#v", messages)
					}
				}
				label := ">[Cancel]"
				if len(test.keys) > 0 && (test.keys[len(test.keys)-1].Code == tea.KeyLeft ||
					test.name == "tab-confirm" || test.name == "shift-tab-confirm") {
					label = ">[Confirm]"
					if kind == "radio" {
						label = ">[Save & play]"
					}
				}
				if !strings.Contains(m.View().Content, label) {
					t.Fatalf("selected button %q was not visible", label)
				}
				final := test.final
				if final.Code == 0 {
					final = tea.KeyPressMsg{Code: tea.KeyEnter}
				}
				_, command := m.Update(final)
				messages := playerLayoutTestMessages(command)
				assertPlayerConfirmationMessages(t, m, messages, kind, test.accept, request, snapshot)
			})
		}
	}
}

func assertPlayerConfirmationMessages(t *testing.T, m *playerModel, messages []tea.Msg, kind string,
	accept bool, request playerDiscoveryRequestID, snapshot *playerQueueSnapshot,
) {
	t.Helper()
	if kind == "queue" && !accept {
		if len(messages) != 0 || m.ui.queueClear != nil {
			t.Fatal("Cancel dispatched a queue write or left the dialog open")
		}
		return
	}
	if len(messages) != 1 {
		t.Fatalf("activation produced %d messages", len(messages))
	}
	if kind == "radio" {
		scoped, ok := messages[0].(playerScopedMsg)
		if !ok || scoped.generation != 7 {
			t.Fatalf("confirmation lost generation: %#v", messages[0])
		}
		confirm, ok := scoped.message.(playerDiscoveryConfirmMsg)
		if !ok || confirm.request != request || confirm.accept != accept {
			t.Fatalf("wrong confirmation: %#v", scoped.message)
		}
		return
	}
	clearRequest, ok := messages[0].(playerQueueClearMsg)
	if !ok || !clearRequest.Confirmed || clearRequest.Generation != 7 || clearRequest.Snapshot != snapshot {
		t.Fatalf("queue confirmation lost snapshot: %#v", messages[0])
	}
}

func TestPlayerNewDiscoveryConfirmationResetsToCancel(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.addExtension(m.ui.extension())
	m.ui.discovery.confirmation = &playerDiscoveryConfirmation{}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !strings.Contains(m.View().Content, ">[Confirm]") {
		t.Fatal("Tab did not select Confirm")
	}
	m.ui.discovery.confirmation = &playerDiscoveryConfirmation{}
	if !strings.Contains(m.View().Content, ">[Cancel]") {
		t.Fatal("new confirmation inherited the previous Confirm selection")
	}
}

func playerLayoutTestMessages(command tea.Cmd) []tea.Msg {
	if command == nil {
		return nil
	}
	msg := command()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var messages []tea.Msg
		for _, next := range batch {
			messages = append(messages, playerLayoutTestMessages(next)...)
		}
		return messages
	}
	// Bloom's own layout-animation frame ticks are rendering, not player commands.
	if msg == nil || reflect.TypeOf(msg).PkgPath() == "bloomfx.dev/bloom" {
		return nil
	}
	return []tea.Msg{msg}
}

func TestPlayerQueueKeyboardUsesRenderedSnapshot(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 9
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.queue = newPlayerQueueUI()
	snapshot := &playerQueueSnapshot{rows: []kefw2.ContentItem{{Title: "one"}, {Title: "two"}}}
	m.ui.queue.current = playerQueueUIState{Generation: 9, Snapshot: snapshot, Ready: true}
	m.ui.pane = "queue"
	m.ui.focus.Set(ModeQueue)
	m.addExtension(m.ui.extension())
	_, command := m.Update(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("reorder produced %d messages", len(messages))
	}
	move, ok := messages[0].(playerQueueMoveMsg)
	if !ok || move.Generation != 9 || move.Snapshot != snapshot || move.From != 0 || move.To != 1 {
		t.Fatalf("reorder lost its rendered snapshot: %#v", messages[0])
	}
	m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	if m.ui.queueClear == nil || m.ui.queueClear.Confirmed {
		t.Fatal("clear did not request explicit confirmation")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.ui.queueClear != nil {
		t.Fatal("escape did not cancel queue clear")
	}
}

func TestPlayerQueueRecoverySeparatesAndHighlightsAvailableActions(t *testing.T) {
	for _, reviewReady := range []bool{false, true} {
		t.Run(fmt.Sprintf("review=%t", reviewReady), func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.generation = 9
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.queue = newPlayerQueueUI()
			snapshot := &playerQueueSnapshot{rows: []kefw2.ContentItem{{Title: "one"}, {Title: "two"}}}
			m.ui.queue.current = playerQueueUIState{
				Generation: 9, Snapshot: snapshot, Ready: true, Uncertain: true,
				ReviewReady: reviewReady, ReviewID: 42, Err: errPlayerQueueUncertain,
			}
			m.ui.pane, m.ui.zoomed = ModeQueue, true
			m.ui.focus.Set(ModeQueue)
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
			content := ansi.Strip(m.View().Content)
			for _, text := range []string{"QUEUE NEEDS REVIEW", "Reload and review order.", "[r Reload]", "[a Review OK]", "one"} {
				if !strings.Contains(content, text) {
					t.Fatalf("recovery omitted %q", text)
				}
			}
			recovery, recoveryOK := m.ui.root.Frame().Rect("queue-recovery")
			controls, controlsOK := m.ui.root.Frame().Rect("queue-controls")
			if !recoveryOK || !controlsOK || recovery.Dy() != 6 || controls.Dy() != 4 ||
				recovery.Max.Y > controls.Min.Y {
				t.Fatalf("recovery and controls are not separate frames: %v %v", recovery, controls)
			}
			reload := playerNodeCells(t, m, "queue-reload")[0]
			review := playerNodeCells(t, m, "queue-review")[0]
			if !playerSameColor(reload.Style.Bg, playerWarningColor) {
				t.Fatal("available Reload is not highlighted")
			}
			if playerSameColor(review.Style.Bg, playerSuccessColor) != reviewReady {
				t.Fatal("Review OK highlight does not match readback availability")
			}
			for _, id := range []bloom.ID{"queue-play", "queue-shuffle", "queue-repeat"} {
				if !playerSameColor(playerNodeCells(t, m, id)[0].Style.Fg, playerMutedColor) {
					t.Fatalf("disabled %s is not dimmed", id)
				}
			}
			assertPlayerQueueRecoveryClicks(t, m, reviewReady)
			m.ui.queue.current.Busy = true
			m.View()
			if playerSameColor(playerNodeCells(t, m, "queue-reload")[0].Style.Bg, playerWarningColor) ||
				playerSameColor(playerNodeCells(t, m, "queue-review")[0].Style.Bg, playerSuccessColor) {
				t.Fatal("busy recovery actions remain highlighted")
			}
			for _, id := range []bloom.ID{"queue-reload", "queue-review"} {
				command, _ := m.ui.root.Click(id)
				if messages := playerLayoutTestMessages(command); len(messages) != 0 {
					t.Fatalf("busy %s dispatched a request: %#v", id, messages)
				}
			}
		})
	}
}

func assertPlayerQueueRecoveryClicks(t *testing.T, m *playerModel, reviewReady bool) {
	t.Helper()
	reloadCmd, ok := m.ui.root.Click("queue-reload")
	messages := playerLayoutTestMessages(reloadCmd)
	if !ok || len(messages) != 1 || messages[0] != (playerQueueLoadMsg{Generation: 9}) {
		t.Fatalf("Reload lost its request: %#v", messages)
	}
	reviewCmd, ok := m.ui.root.Click("queue-review")
	messages = playerLayoutTestMessages(reviewCmd)
	if !ok || (!reviewReady && len(messages) != 0) ||
		(reviewReady && (len(messages) != 1 ||
			messages[0] != (playerQueueAcknowledgeMsg{Generation: 9, ReviewID: 42}))) {
		t.Fatalf("Review OK ignored readback availability: %#v", messages)
	}
}

func TestPlayerQueueRecoveryKeepsNavigationAndGlobalKeysAvailable(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprintf("busy=%t", busy), func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.queue = newPlayerQueueUI()
			m.ui.queue.current = playerQueueUIState{
				Generation: 9, Ready: true, Uncertain: true, Busy: busy, ReviewReady: true, ReviewID: 42,
				Snapshot: &playerQueueSnapshot{rows: []kefw2.ContentItem{{Title: "one"}, {Title: "two"}}},
			}
			m.ui.pane = ModeQueue
			m.ui.focus.Set(ModeQueue)
			m.addExtension(m.ui.extension())
			m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
			if m.ui.queueIndex != 1 {
				t.Fatal("paused queue swallowed navigation")
			}
			for _, key := range []tea.KeyPressMsg{
				{Code: tea.KeyEnter}, {Code: 'k', Mod: tea.ModCtrl}, {Code: 'j', Mod: tea.ModCtrl},
				{Code: tea.KeyDelete}, {Code: 'c'}, {Code: 'h'}, {Code: 't'},
			} {
				_, command := m.Update(key)
				if messages := playerLayoutTestMessages(command); len(messages) != 0 || m.ui.queueClear != nil {
					t.Fatalf("paused queue allowed an edit: %s, %#v", key.String(), messages)
				}
			}
			for _, key := range []rune{'r', 'a'} {
				_, command := m.Update(tea.KeyPressMsg{Code: key})
				messages := playerLayoutTestMessages(command)
				if busy && len(messages) != 0 || !busy && len(messages) != 1 {
					t.Fatalf("recovery key %c ignored availability: %#v", key, messages)
				}
			}
			m.Update(tea.KeyPressMsg{Code: '?'})
			if !m.ui.help {
				t.Fatal("paused queue swallowed help")
			}
			m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			if m.ui.help {
				t.Fatal("help could not be dismissed")
			}
			if m.ui.key(m, tea.KeyPressMsg{Code: 'q'}) {
				t.Fatal("paused queue swallowed the core quit key")
			}
		})
	}
}

func TestPlayerMuteKeyUsesCapturedGeneration(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 12
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.controls.state = playerControlsUIState{ready: true, epoch: 42, confirmed: &statusSnapshot{
		Data: statusResponse{Power: kefw2.SpeakerStatusOn, Source: kefw2.SourceWiFi},
	}}
	m.addExtension(m.ui.extension())
	_, command := m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m.ui.controls.state.epoch = 43
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("mute produced %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok || scoped.generation != 12 {
		t.Fatalf("mute was not scoped: %#v", messages[0])
	}
	mute, ok := scoped.message.(playerMuteRequest)
	if !ok || mute.generation != 12 || mute.epoch != 42 {
		t.Fatalf("mute lost generation: %#v", scoped.message)
	}
}

func TestPlayerSourceChooserVisibleBeforeKeyboardAndMouseSwitch(t *testing.T) {
	for _, test := range []struct {
		method string
		width  int
	}{
		{"keyboard", 80}, {"mouse", 80}, {"keyboard", 140}, {"mouse", 140},
	} {
		t.Run(fmt.Sprintf("%s-%d", test.method, test.width), func(t *testing.T) {
			target := playerSpeaker{Name: "Office", IPAddress: "office"}
			m := newPlayerModel(context.Background(), playerSelection{selected: &target}, nil)
			m.generation = 4
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.controls = newPlayerControlsUI()
			m.ui.controls.state.ready = true
			m.ui.controls.state.epoch = 42
			m.ui.controls.state.supportedSources = []kefw2.Source{kefw2.SourceWiFi}
			m.addExtension(m.ui.extension())
			height := 40
			if test.width == 80 {
				height = 24
			}
			m.Update(tea.WindowSizeMsg{Width: test.width, Height: height})
			_, command := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
			if len(playerLayoutTestMessages(command)) != 0 {
				t.Fatal("opening chooser dispatched an action")
			}
			view := m.View()
			if !strings.Contains(view.Content, "Choose input for Office (office)") {
				t.Fatalf("source chooser not visible: %q", view.Content)
			}
			if _, ok := m.ui.root.Frame().Rect("source-chooser"); !ok {
				t.Fatal("source chooser overlay not in rendered frame")
			}
			if test.method == "keyboard" {
				_, command = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			} else {
				rect, ok := m.ui.root.Frame().Rect("source-switch")
				if !ok {
					t.Fatal("source switch button not in rendered frame")
				}
				press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
				view.OnMouse(press)
				m.Update(press)
				command = m.View().OnMouse(tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft})
			}
			m.ui.controls.state.epoch = 43
			messages := playerLayoutTestMessages(command)
			if len(messages) != 1 {
				t.Fatalf("source switch produced %d messages", len(messages))
			}
			scoped, ok := messages[0].(playerScopedMsg)
			if !ok || scoped.generation != 4 {
				t.Fatalf("source switch was not scoped: %#v", messages[0])
			}
			if request, ok := scoped.message.(playerSourceRequest); !ok || request.source != kefw2.SourceWiFi ||
				request.epoch != 42 {
				t.Fatalf("wrong source request: %#v", scoped.message)
			}
		})
	}
}

func TestPlayerModalsHaveOpaqueBoundedFrames(t *testing.T) {
	for _, size := range []struct {
		width, height int
	}{
		{60, 18}, {80, 24}, {160, 44},
	} {
		for _, kind := range []string{"speaker", "source", "queue-clear", "discovery-confirm", "help", "pane-menu"} {
			t.Run(fmt.Sprintf("%s-%d", kind, size.width), func(t *testing.T) {
				target := playerSpeaker{Name: "Living", IPAddress: "10.0.0.1"}
				selection := playerSelection{selected: &target, configured: []playerSpeaker{target, {
					Name: "Office", IPAddress: "10.0.0.2",
				}}}
				m := newPlayerModel(context.Background(), selection, nil)
				m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
				m.ui.controls = newPlayerControlsUI()
				m.ui.controls.state = playerControlsUIState{ready: true, epoch: 1, supportedSources: []kefw2.Source{kefw2.SourceWiFi}}
				m.ui.queue = newPlayerQueueUI()
				m.ui.queue.current.Ready = true
				m.ui.discovery = newPlayerDiscoveryUI()
				m.addExtension(m.ui.extension())
				m.Update(tea.WindowSizeMsg{Width: size.width, Height: size.height})
				id := kind
				switch kind {
				case "speaker":
					id = "speaker-chooser"
					m.openSpeakerChooser()
				case "source":
					id = "source-chooser"
					m.ui.openSource()
				case "queue-clear":
					m.ui.openQueueClear(playerQueueClearMsg{})
				case "discovery-confirm":
					m.ui.discovery.confirmation = &playerDiscoveryConfirmation{
						action: "play radio", target: target, item: kefw2.ContentItem{Title: "Station"}, clearsQueue: true,
					}
				case "help":
					m.ui.help = true
				case "pane-menu":
					m.ui.menu = true
				}
				assertPlayerModalFrame(t, m, id, kind)
			})
		}
	}
}

func assertPlayerModalFrame(t *testing.T, m *playerModel, id, kind string) {
	t.Helper()
	view := m.View()
	rect, ok := m.ui.root.Frame().Rect(bloom.ID(id))
	if !ok {
		t.Fatalf("modal %q missing from frame", id)
	}
	lines := strings.Split(view.Content, "\n")
	if rect.Min.Y < 0 || rect.Max.Y > len(lines) || rect.Dx() < 3 || rect.Dy() < 3 {
		t.Fatalf("invalid modal bounds %v", rect)
	}
	cell := func(x, y int) string { return ansi.Strip(ansi.Cut(lines[y], x, x+1)) }
	if cell(rect.Min.X, rect.Min.Y) != "╭" || cell(rect.Max.X-1, rect.Min.Y) != "╮" {
		t.Fatalf("%s modal is not visibly bounded: %q", kind, ansi.Strip(lines[rect.Min.Y]))
	}
	for y := rect.Min.Y + 1; y < rect.Max.Y-1; y++ {
		if cell(rect.Min.X, y) != "│" || cell(rect.Max.X-1, y) != "│" {
			t.Fatalf("%s modal content blends with background: %q", kind, ansi.Strip(lines[y]))
		}
		cells := playerRenderedCells(lines[y])
		for x := rect.Min.X + 1; x < rect.Max.X-1; x++ {
			cell := cells[x]
			if cell.Style.Fg == nil || cell.Style.Bg == nil ||
				playerSameColor(cell.Style.Fg, cell.Style.Bg) {
				t.Fatalf("%s modal cell %d,%d lacks opaque contrasting colors: %#v", kind, x, y, cell)
			}
		}
	}
	rowID, want := "", ""
	switch kind {
	case "speaker":
		rowID, want = "speaker-1", strings.TrimSpace(playerChooserRow(m, 1))
	case "source":
		rowID, want = "source-0", "> wifi"
	}
	if rowID != "" {
		row, ok := m.ui.root.Frame().Rect(bloom.ID(rowID))
		if !ok {
			t.Fatalf("%s modal row missing", kind)
		}
		inside := ansi.Strip(ansi.Cut(lines[row.Min.Y], rect.Min.X+1, rect.Max.X-1))
		if strings.TrimSpace(inside) != want {
			t.Fatalf("%s modal contains background text: %q, want %q", kind, inside, want)
		}
	}
}

func TestPlayerSpeakerChooserFitsManySpeakersAtCompactHeight(t *testing.T) {
	var speakers []playerSpeaker
	for i := 0; i < 30; i++ {
		speakers = append(speakers, playerSpeaker{Name: fmt.Sprintf("Speaker %02d", i), IPAddress: fmt.Sprint(i)})
	}
	m := newPlayerModel(context.Background(), playerSelection{configured: speakers}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.openSpeakerChooser()
	m.chooserIndex = len(speakers) - 1
	content := m.View().Content
	rect, ok := m.ui.root.Frame().Rect("speaker-chooser")
	selected, selectedOK := m.ui.root.Frame().Rect("speaker-29")
	if !ok || !selectedOK || rect.Min.Y < 0 || rect.Max.Y > m.height || selected.Max.Y >= rect.Max.Y {
		t.Fatalf("selected speaker or modal frame clipped: modal %v selected %v", rect, selected)
	}
	if !strings.Contains(content, "Speaker 29") {
		t.Fatal("selected speaker was not visible")
	}
}

func TestPlayerSourceChooserClosesWhenReadinessEpochChanges(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.controls.state = playerControlsUIState{ready: true, epoch: 42, supportedSources: []kefw2.Source{kefw2.SourceWiFi}}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m.ui.controls.state.epoch = 43
	if strings.Contains(m.View().Content, "Choose input for") {
		t.Fatal("stale source chooser remained visible after readiness changed")
	}
	_, command := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ui.sourceOpen || len(playerLayoutTestMessages(command)) != 0 {
		t.Fatal("stale source chooser accepted a source request")
	}
}

func TestPlayerConfirmedControlReadbackDrivesStatus(t *testing.T) {
	h := newPlayerControlsUITestHarness(t)
	m := h.model
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = h.ui
	m.addExtension(m.ui.extension())
	h.send(tea.WindowSizeMsg{Width: 140, Height: 40})
	before := playerControlsUITestSnapshot(16)
	before.Data.Source = kefw2.SourceBluetooth
	h.status(before)
	h.maximum(40, nil)
	generation := m.generation
	h.send(playerSourceRequest{generation: generation, source: kefw2.SourceWiFi})
	call := h.call(t, "source")
	pending := ansi.Strip(m.View().Content)
	if !strings.Contains(pending, "INPUT bluetooth") || !strings.Contains(pending, "VOL 16/40") ||
		!strings.Contains(pending, "Pending:") {
		t.Fatalf("pending source did not preserve confirmed status: %q", pending)
	}
	after := playerControlsUITestSnapshot(16)
	after.Data.Playback.Track = &trackStatus{Title: "New track", Artist: "New artist"}
	call.reply <- playerControlsUITestReply{snapshot: after}
	h.until(t, func() bool {
		state := h.ui.State()
		return !state.pending && state.confirmed != nil && state.confirmed.Data.Source == kefw2.SourceWiFi
	})
	h.send(playerMuteRequest{generation: generation})
	h.call(t, "mute").reply <- playerControlsUITestReply{muted: true}
	h.until(t, func() bool { return !h.ui.State().pending && h.ui.State().muted })
	h.send(playerVolumeTargetRequest{generation: generation, target: 17, release: true})
	h.call(t, "volume").reply <- playerControlsUITestReply{confirmed: 17}
	h.until(t, func() bool { return h.ui.State().volume == 17 && !h.ui.State().volumePending })
	content := ansi.Strip(m.View().Content)
	for _, want := range []string{"INPUT wifi", "VOL 17", "MUTED", "Track: New track"} {
		if !strings.Contains(content, want) {
			t.Fatalf("confirmed control result %q not rendered without another event: %q", want, content)
		}
	}
	if m.snapshot.Data.Source != kefw2.SourceBluetooth || m.snapshot.Data.Volume != 16 || m.snapshot.Data.Muted {
		t.Fatal("test unexpectedly received a new core status event")
	}
	h.send(tea.WindowSizeMsg{Width: 140, Height: 40})
	h.ui.suspend()
	h.ui.reap()
	content = ansi.Strip(m.View().Content)
	if !strings.Contains(content, "INPUT wifi") || !strings.Contains(content, "VOL 17") || !strings.Contains(content, "MUTED") {
		t.Fatal("latest confirmed status disappeared after the controls session stopped")
	}
	m.generation++
	if strings.Contains(ansi.Strip(m.View().Content), "INPUT wifi") || strings.Contains(ansi.Strip(m.View().Content), "VOL 17") {
		t.Fatal("display leaked the previous generation's control snapshot")
	}
}

func TestPlayerCompactHeaderKeepsConnectionWithUnicodeName(t *testing.T) {
	target := playerSpeaker{Name: strings.Repeat("長い名前🎵", 16), IPAddress: "192.0.2.123", Configured: true}
	m := newPlayerModel(context.Background(), playerSelection{selected: &target}, nil)
	m.connection = playerReady
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	line := strings.Split(m.View().Content, "\n")[0]
	if !strings.Contains(line, " | Ready") || !strings.Contains(line, "[Queue]") {
		t.Fatalf("compact header lost connection state or actions: %q", line)
	}
}

func TestPlayerLongUnicodeSpeakerIdentityRemainsVisible(t *testing.T) {
	for _, test := range []struct {
		width, height int
		first, second string
	}{
		{60, 18, "192.0.2.11", "192.0.2.22"},
		{80, 24, "192.0.2.11", "192.0.2.22"},
		{60, 18, "2001:db8:abcd:1234:5678:9abc:def0:1111", "2001:db8:abcd:1234:5678:9abc:def0:2222"},
	} {
		t.Run(fmt.Sprintf("%dx%d-%s", test.width, test.height, test.first), func(t *testing.T) {
			assertPlayerLongUnicodeSpeakerIdentity(t, test.width, test.height, test.first, test.second)
		})
	}
}

func assertPlayerLongUnicodeSpeakerIdentity(t *testing.T, width, height int, firstIP, secondIP string) {
	t.Helper()
	name := strings.Repeat("同じ名前🎧", 20)
	first := playerSpeaker{Name: name, IPAddress: firstIP, Configured: true}
	second := playerSpeaker{Name: name, IPAddress: secondIP, Configured: true}
	m := newPlayerModel(context.Background(), playerSelection{selected: &first, configured: []playerSpeaker{first, second}}, nil)
	m.connection = playerReady
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.controls.state = playerControlsUIState{ready: true, epoch: 1}
	m.ui.queue = newPlayerQueueUI()
	m.ui.queue.current = playerQueueUIState{Ready: true, Target: second}
	m.ui.discovery = newPlayerDiscoveryUI()
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	header := strings.Split(m.View().Content, "\n")
	if !strings.Contains(strings.Join(header[:2], "\n"), first.IPAddress) || !strings.Contains(header[0], "Ready") {
		t.Fatalf("header lost target IP or connection state: %q", header[:2])
	}
	m.openSpeakerChooser()
	view := m.View()
	for index, want := range []string{first.IPAddress, second.IPAddress} {
		rect, ok := m.ui.root.Frame().Rect(bloom.ID(fmt.Sprintf("speaker-%d", index)))
		if !ok {
			t.Fatalf("speaker %d row missing", index)
		}
		line := strings.Split(view.Content, "\n")[rect.Min.Y]
		if !strings.Contains(ansi.Strip(ansi.Cut(line, rect.Min.X, rect.Max.X)), want) {
			t.Fatalf("chooser did not show speaker %d IP: %q", index, line)
		}
	}
	m.chooserOpen = false
	for _, test := range []struct {
		kind, id, ip string
	}{
		{"source", "source-chooser", first.IPAddress},
		{"queue", "queue-clear", second.IPAddress},
		{"radio", "discovery-confirm", first.IPAddress},
	} {
		t.Run(test.kind, func(t *testing.T) {
			switch test.kind {
			case "source":
				m.ui.openSource()
			case "queue":
				m.ui.openQueueClear(playerQueueClearMsg{})
			case "radio":
				m.ui.discovery.confirmation = &playerDiscoveryConfirmation{
					target: first, action: "play radio", item: kefw2.ContentItem{Title: "Station"}, clearsQueue: true,
				}
			}
			view := m.View()
			rect, ok := m.ui.root.Frame().Rect(bloom.ID(test.id))
			if !ok {
				t.Fatalf("modal %s missing", test.id)
			}
			lines := strings.Split(view.Content, "\n")
			var content []string
			for y := rect.Min.Y; y < rect.Max.Y; y++ {
				content = append(content, ansi.Strip(ansi.Cut(lines[y], rect.Min.X, rect.Max.X)))
			}
			if !strings.Contains(strings.Join(content, "\n"), test.ip) {
				t.Fatalf("%s confirmation lost target IP: %q", test.kind, content)
			}
			m.ui.sourceOpen, m.ui.queueClear, m.ui.discovery.confirmation = false, nil, nil
		})
	}
}

func TestPlayerCompactDockShowsConfirmedPowerTrackAndProgress(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 8
	m.snapshot = &statusSnapshot{Data: statusResponse{Source: kefw2.SourceOptical}}
	confirmed := playerControlsUITestSnapshot(28)
	confirmed.Data.Power = kefw2.SpeakerStatusOn
	confirmed.Data.Playback.Track = &trackStatus{Title: "Current track", Artist: "Artist", Album: "Album"}
	confirmed.Player.MediaRoles.Title = "Transport"
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.controls.active = &playerControlsUISession{generation: m.generation}
	m.ui.controls.state = playerControlsUIState{ready: true, confirmed: &confirmed, volume: 28, volumeKnown: true}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	content := m.View().Content
	for _, want := range []string{"POWER " + string(kefw2.SpeakerStatusOn), "Track: Current track", "Progress: 0:01/1:40"} {
		if !strings.Contains(content, want) {
			t.Fatalf("compact dock missing %q in %q", want, content)
		}
	}
}

func TestPlayerBottomPanesSeparatePlaybackAndVolume(t *testing.T) {
	for _, size := range [][2]int{{60, 18}, {80, 24}, {140, 40}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.generation = 7
			confirmed := playerControlsUITestSnapshot(28)
			confirmed.Data.Playback.Track = &trackStatus{Title: "Current track", Artist: "Artist", Album: "Album"}
			m.snapshot = &confirmed
			maximum := 70
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.controls = newPlayerControlsUI()
			m.ui.controls.active = &playerControlsUISession{generation: 7}
			m.ui.controls.state = playerControlsUIState{
				ready: true, epoch: 42, confirmed: &confirmed, volume: 28, volumeKnown: true,
				mutedKnown: true, maximum: &maximum,
			}
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			view := m.View()
			now, nowOK := m.ui.root.Frame().Rect("now-playing-pane")
			volume, volumeOK := m.ui.root.Frame().Rect("volume-pane")
			if !nowOK || !volumeOK || now.Max.X > volume.Min.X || now.Min.Y != volume.Min.Y ||
				now.Max.Y != volume.Max.Y || now.Dy() < 6 {
				t.Fatalf("bottom panes are not distinct side-by-side frames: now=%v volume=%v", now, volume)
			}
			for _, test := range []struct {
				id   string
				pane string
			}{
				{"title-now-playing", "now"}, {"previous", "now"}, {"play-pause", "now"},
				{"transport-next", "now"}, {"seek-back", "now"}, {"seek-next", "now"},
				{"title-volume", "volume"}, {"volume", "volume"}, {"mute", "volume"},
			} {
				rect, ok := m.ui.root.Frame().Rect(bloom.ID(test.id))
				parent := now
				if test.pane == "volume" {
					parent = volume
				}
				if !ok || rect.Dx() == 0 || rect.Dy() == 0 || !rect.In(parent) {
					t.Errorf("%s is not fully visible in %s pane: %v", test.id, test.pane, rect)
				}
			}
			content := ansi.Strip(view.Content)
			for _, label := range []string{"NOW PLAYING", "VOLUME", "Track: Current track", "VOL 28/70"} {
				if !strings.Contains(content, label) {
					t.Errorf("bottom panes omitted %q:\n%s", label, content)
				}
			}
		})
	}
}

func TestPlayerBottomPaneFocusAndKeyboardVolume(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 7
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.controls.state = playerControlsUIState{ready: true, epoch: 42}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.ui.searchActive = true
	m.ui.search.Focus()
	m.View()
	click, ok := m.ui.root.Click("title-now-playing")
	if !ok || len(playerLayoutTestMessages(click)) != 0 || !m.ui.focus.Is("play-pause") || m.ui.searchActive {
		t.Fatal("clicking Now Playing did not focus its controls")
	}
	m.View()
	if !playerSameColor(playerNodeCells(t, m, "title-now-playing")[0].Style.Fg, playerAccentColor) {
		t.Fatal("the focused Now Playing pane was not highlighted")
	}
	m.ui.focus.Set("seek-next")
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.ui.focus.Is("mute") {
		t.Fatal("Tab did not move from playback controls to volume controls")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.ui.focus.Is("volume") {
		t.Fatal("Tab did not focus the volume slider")
	}
	m.View()
	if !playerSameColor(playerNodeCells(t, m, "title-volume")[0].Style.Fg, playerAccentColor) ||
		playerSameColor(playerNodeCells(t, m, "title-now-playing")[0].Style.Fg, playerAccentColor) ||
		playerSameColor(playerNodeCells(t, m, "title-discover")[0].Style.Fg, playerAccentColor) {
		t.Fatal("the focused volume pane was not uniquely highlighted")
	}
	volumePane, _ := m.ui.root.Frame().Rect("volume-pane")
	line := strings.Split(m.View().Content, "\n")[volumePane.Min.Y]
	border := playerRenderedCells(line)[volumePane.Min.X]
	if border.Content != "╭" || !playerSameColor(border.Style.Fg, playerAccentColor) {
		t.Fatal("the focused volume pane did not receive the active border")
	}
	_, command := m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("focused slider emitted %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok || scoped.generation != 7 {
		t.Fatalf("volume action lost its speaker generation: %#v", messages[0])
	}
	request, ok := scoped.message.(playerVolumeKeyRequest)
	if !ok || request.epoch != 42 || request.key != "right" {
		t.Fatalf("volume action lost its readiness epoch or direction: %#v", scoped.message)
	}
}

func TestPlayerBottomPanesDoNotShowPreviousSpeaker(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 8
	current := playerControlsUITestSnapshot(16)
	current.Data.Source = kefw2.SourceBluetooth
	m.snapshot = &current
	old := playerControlsUITestSnapshot(99)
	old.Data.Muted = true
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.controls.active = &playerControlsUISession{generation: 7}
	m.ui.controls.state = playerControlsUIState{
		ready: true, confirmed: &old, volume: 99, volumeKnown: true, muted: true, mutedKnown: true,
	}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	content := ansi.Strip(m.View().Content)
	if !strings.Contains(content, "INPUT bluetooth") || !strings.Contains(content, "VOL 16") ||
		strings.Contains(content, "VOL 99") || strings.Contains(content, "MUTED") {
		t.Fatalf("previous speaker state leaked into the bottom panes:\n%s", content)
	}
}

func TestPlayerBottomPanePrioritizesStaleStatus(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	snapshot := playerControlsUITestSnapshot(28)
	snapshot.Data.Playback.Track = &trackStatus{Title: "Track", Artist: "Artist", Album: "Album"}
	m.snapshot = &snapshot
	m.readErr = errors.New("status unavailable")
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 18})
	content := ansi.Strip(m.View().Content)
	if !strings.Contains(content, "STALE: status unavailable") {
		t.Fatalf("stale speaker status was hidden at minimum size:\n%s", content)
	}
}

func TestPlayerVolumePaneShowsFailuresAndActions(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.controls.state = playerControlsUIState{
		epoch: 42, volumeErr: errors.New("volume failed"), volumeCanRetry: true, maximumErr: errors.New("maximum failed"),
	}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 18})
	content := ansi.Strip(m.View().Content)
	if !strings.Contains(content, "Volume error:") || !strings.Contains(content, "failed") ||
		!strings.Contains(content, "Max unknown; no increase") {
		t.Fatalf("volume failure was not visible: %s", content)
	}
	pane, _ := m.ui.root.Frame().Rect("volume-pane")
	for _, id := range []string{"mute", "volume-retry", "volume-dismiss"} {
		rect, ok := m.ui.root.Frame().Rect(bloom.ID(id))
		if !ok || rect.Dx() == 0 || !rect.In(pane) {
			t.Errorf("%s was not visible in the volume pane: %v", id, rect)
		}
	}
	m.ui.focus.Set("volume")
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.ui.focus.Is("volume-retry") {
		t.Fatal("Tab did not reach volume retry")
	}
	_, command := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("volume retry emitted %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok {
		t.Fatalf("retry was not scoped: %#v", messages[0])
	}
	if retry, ok := scoped.message.(playerVolumeRetryRequest); !ok || retry.epoch != 42 {
		t.Fatalf("retry did not retain the readiness epoch: %#v", scoped.message)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.ui.focus.Is("volume-dismiss") {
		t.Fatal("Tab did not reach volume dismiss")
	}
	_, command = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	messages = playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("volume dismiss emitted %d messages", len(messages))
	}
	scoped, ok = messages[0].(playerScopedMsg)
	if !ok {
		t.Fatalf("dismiss was not scoped: %#v", messages[0])
	}
	if dismiss, ok := scoped.message.(playerVolumeDismissRequest); !ok || dismiss.epoch != 42 {
		t.Fatalf("dismiss did not retain the readiness epoch: %#v", scoped.message)
	}
}

func TestPlayerEventDisconnectWarningIsVisibleAndSanitized(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.addExtension(m.ui.extension())
	position, duration := 10, 100
	m.snapshot = &statusSnapshot{Data: statusResponse{Source: kefw2.SourceWiFi, Playback: &playbackStatus{
		State: "playing", PositionMS: &position, DurationMS: &duration,
		Track: &trackStatus{Title: "Track", Artist: "Artist", Album: "Album"},
	}}}
	m.eventErr = errors.New("connection lost\x1b]8;;https://example.invalid/untrusted\x1b\\link\x1b]8;;\x1b\\")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	content := ansi.Strip(m.View().Content)
	if !strings.Contains(content, "Events disconnected; polling:") || !strings.Contains(content, "lostlink") ||
		strings.Contains(content, "example.invalid/untrusted") {
		t.Fatalf("event disconnect warning missing or unsafe:\n%s", content)
	}
	if strings.Index(content, "Events disconnected; polling:") > strings.Index(content, "INPUT ") {
		t.Fatal("event disconnect warning appeared after optional playback metadata")
	}
}

func TestPlayerVolumeIsUnknownUntilRead(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	if content := m.View().Content; !strings.Contains(content, "VOL --") || strings.Contains(content, "VOL 0") {
		t.Fatalf("unknown volume was presented as a confirmed zero: %q", content)
	}
	m.ui.controls.state.volumeKnown = true
	if content := m.View().Content; !strings.Contains(content, "VOL 0") {
		t.Fatalf("confirmed zero volume was not displayed: %q", content)
	}
}

func TestPlayerVolumeSliderUsesConfirmedValueWhenMaximumIsUnknown(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.controls.state = playerControlsUIState{volume: 30, volumeKnown: true}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	content := m.View().Content
	if !strings.Contains(content, "VOL 30") || !strings.Contains(content, strings.Repeat("━", 50)) {
		t.Fatalf("slider did not reflect the confirmed volume with an unknown maximum: %q", content)
	}
}

func TestPlayerSanitizesSpeakerAndMediaText(t *testing.T) {
	const unsafe = "Name\x1b]8;;https://example.invalid/untrusted\x1b\\link\x1b]8;;\x1b\\\nnext"
	target := playerSpeaker{Name: unsafe, IPAddress: "127.0.0.1"}
	m := newPlayerModel(context.Background(), playerSelection{selected: &target}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.ui.discovery = newPlayerDiscoveryUI()
	m.ui.discovery.state.page.items = []kefw2.ContentItem{{Title: unsafe}}
	m.ui.queue = newPlayerQueueUI()
	m.ui.queue.current.Snapshot = &playerQueueSnapshot{rows: []kefw2.ContentItem{{Title: unsafe}}}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	content := m.View().Content
	if strings.Contains(content, "example.invalid/untrusted") || strings.Contains(content, "\x1b]8;") {
		t.Fatalf("speaker or media text retained an untrusted terminal hyperlink: %q", content)
	}
	if !strings.Contains(content, "Namelink next") {
		t.Fatalf("sanitized speaker and media text is missing: %q", content)
	}
}

func TestPlayerVolumeSliderUsesVisibleTrackAndFlushesRelease(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 12
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	maximum := 70
	m.ui.controls.state = playerControlsUIState{ready: true, epoch: 42, volume: 20, volumeKnown: true, maximum: &maximum}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.ui.searchActive = true
	m.ui.search.Focus()
	view := m.View()
	rect, ok := m.ui.root.Frame().Rect("volume")
	if !ok || rect.Dx() != 50 {
		t.Fatalf("unexpected slider track: %v, %t", rect, ok)
	}
	press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
	initial := playerLayoutTestMessages(view.OnMouse(press))
	m.Update(press)
	if m.ui.searchActive || !m.ui.focus.Is("volume") {
		t.Fatal("using the slider did not leave search mode and focus volume")
	}
	m.ui.controls.state.epoch = 43
	release := tea.MouseReleaseMsg{X: rect.Max.X - 1, Y: rect.Min.Y, Button: tea.MouseLeft}
	final := playerLayoutTestMessages(m.View().OnMouse(release))
	m.Update(release)
	if len(initial) != 1 || len(final) != 1 {
		t.Fatalf("slider sent unexpected targets: initial=%#v final=%#v", initial, final)
	}
	first := initial[0].(playerScopedMsg).message.(playerVolumeSliderRequest)
	last := final[0].(playerScopedMsg).message.(playerVolumeSliderRequest)
	if first.x != 0 || first.width != 50 || first.release || last.x != 49 || last.width != 50 || !last.release ||
		first.epoch != 42 || last.epoch != 42 {
		t.Fatalf("slider targets: first=%+v last=%+v", first, last)
	}
}

func TestPlayerSplitterResizesAdjacentPanes(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	view := m.View()
	beforeDiscover, _ := m.ui.root.Frame().Rect("title-discover")
	beforeQueue, _ := m.ui.root.Frame().Rect("title-queue")
	divider, ok := m.ui.root.Frame().Rect("divider-discover")
	if !ok {
		t.Fatal("missing divider")
	}
	press := tea.MouseClickMsg{X: divider.Min.X, Y: divider.Min.Y + 1, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	motion := tea.MouseMotionMsg{X: divider.Min.X + 5, Y: divider.Min.Y + 1, Button: tea.MouseLeft}
	m.View().OnMouse(motion)
	m.Update(motion)
	release := tea.MouseReleaseMsg{X: divider.Min.X + 5, Y: divider.Min.Y + 1, Button: tea.MouseLeft}
	m.View().OnMouse(release)
	m.Update(release)
	m.View()
	afterDiscover, _ := m.ui.root.Frame().Rect("title-discover")
	afterQueue, _ := m.ui.root.Frame().Rect("title-queue")
	if afterDiscover.Dx() != beforeDiscover.Dx()+5 || afterQueue.Dx() != beforeQueue.Dx()-5 {
		t.Fatalf("splitter did not resize neighbors: before %v/%v after %v/%v",
			beforeDiscover, beforeQueue, afterDiscover, afterQueue)
	}
}

func TestPlayerFilteredChooserMouseSelectsExactSpeaker(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{
		choose: true, configured: []playerSpeaker{
			{Name: "Twin", Model: "LS60", IPAddress: "10.0.0.1"},
			{Name: "Twin", Model: "LSX", IPAddress: "10.0.0.2"},
		},
	}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	for _, r := range "10.0.0.2" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	view := m.View()
	rect, ok := m.ui.root.Frame().Rect("speaker-1")
	if !ok {
		t.Fatal("filtered speaker row missing")
	}
	press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	release := tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
	messages := playerLayoutTestMessages(m.View().OnMouse(release))
	if len(messages) != 1 {
		t.Fatalf("chooser click produced %d messages", len(messages))
	}
	choice, ok := messages[0].(playerChooseSpeakerMsg)
	if !ok || choice.index != 1 {
		t.Fatalf("chooser selected the wrong duplicate: %#v", messages[0])
	}
}

func TestPlayerWidePaneMouseActionsRemainVisible(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.queue = newPlayerQueueUI()
	m.ui.discovery = newPlayerDiscoveryUI()
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.View()
	for _, id := range []string{"queue-repeat", "queue-shuffle", "discovery-action-[Favs]", "discovery-action-[>]"} {
		rect, ok := m.ui.root.Frame().Rect(bloom.ID(id))
		if !ok || rect.Dx() == 0 || rect.Dy() == 0 {
			t.Errorf("mouse action %s is clipped: %v, %t", id, rect, ok)
		}
	}
}

func TestPlayerResetRestoresDefaultArrangement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "player-layout.yaml")
	saved := playerTestArrangement(playerPaneDetails)
	saved.Width[playerPaneSources] = 30
	if err := playerSaveLayout(path, saved, false); err != nil {
		t.Fatal(err)
	}
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(dir, "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	m.Update(tea.KeyPressMsg{Code: 'R', Text: "R"})
	got, err := playerReadLayout(path)
	if err != nil || !reflect.DeepEqual(got, playerDefaultArrangement()) {
		t.Fatalf("reset did not restore the default arrangement: %+v %v", got, err)
	}
}

func TestPlayerTitleDragDocksAndPersists(t *testing.T) {
	dir := t.TempDir()
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(dir, "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	view := m.View()
	source, sourceOK := m.ui.root.Frame().Rect("title-sources")
	target, targetOK := m.ui.root.Frame().Rect("title-queue")
	if !sourceOK || !targetOK {
		t.Fatal("pane titles unavailable")
	}
	press := tea.MouseClickMsg{X: source.Min.X + 1, Y: source.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	motion := tea.MouseMotionMsg{X: target.Min.X + 1, Y: target.Min.Y, Button: tea.MouseLeft}
	m.View().OnMouse(motion)
	m.Update(motion)
	if m.ui.preview.Order[2] != playerPaneSources {
		t.Fatalf("dock preview did not move pane: %v", m.ui.preview.Order)
	}
	release := tea.MouseReleaseMsg{X: target.Min.X + 1, Y: target.Min.Y, Button: tea.MouseLeft}
	m.View().OnMouse(release)
	m.Update(release)
	saved, err := playerReadLayout(filepath.Join(dir, "player-layout.yaml"))
	if err != nil || saved.Order[2] != playerPaneSources {
		t.Fatalf("dock was not saved: %+v, %v", saved, err)
	}
}

func TestPlayerTitleDragStaysAtTargetAcrossFrames(t *testing.T) {
	for _, right := range playerTestRightPanes {
		t.Run(right, func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.arrangement = playerTestArrangement(right)
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
			view := m.View()
			source, _ := m.ui.root.Frame().Rect("title-sources")
			target, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + m.ui.arrangement.Order[2]))
			press := tea.MouseClickMsg{X: source.Min.X + 1, Y: source.Min.Y, Button: tea.MouseLeft}
			view.OnMouse(press)
			m.Update(press)
			for _, dx := range []int{1, target.Dx() - 3, target.Dx() - 2, target.Dx() - 1} {
				motion := tea.MouseMotionMsg{X: target.Min.X + dx, Y: target.Min.Y, Button: tea.MouseLeft}
				m.View().OnMouse(motion)
				m.Update(motion)
				if len(m.ui.preview.Order) != 3 || m.ui.preview.Order[2] != playerPaneSources {
					t.Fatalf("drag moved away from its original target across frames: %v", m.ui.preview.Order)
				}
			}
			release := tea.MouseReleaseMsg{X: target.Max.X - 1, Y: target.Min.Y, Button: tea.MouseLeft}
			m.View().OnMouse(release)
			m.Update(release)
			if m.ui.arrangement.Order[2] != playerPaneSources {
				t.Fatalf("drop did not commit the intended target: %v", m.ui.arrangement.Order)
			}
		})
	}
}

func TestPlayerBottomTitlesDragAndPersist(t *testing.T) {
	dir := t.TempDir()
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(dir, "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	settle := playerLayoutTestClock(m)
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	view := m.View()
	source, _ := m.ui.root.Frame().Rect("title-now-playing")
	target, _ := m.ui.root.Frame().Rect("title-volume")
	press := tea.MouseClickMsg{X: source.Min.X + 1, Y: source.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	for _, dx := range []int{1, 2, 3} {
		motion := tea.MouseMotionMsg{X: target.Min.X + dx, Y: target.Min.Y, Button: tea.MouseLeft}
		m.View().OnMouse(motion)
		m.Update(motion)
	}
	release := tea.MouseReleaseMsg{X: target.Min.X + 3, Y: target.Min.Y, Button: tea.MouseLeft}
	m.View().OnMouse(release)
	m.Update(release)
	settle()
	now, _ := m.ui.root.Frame().Rect("now-playing-pane")
	volume, _ := m.ui.root.Frame().Rect("volume-pane")
	if volume.Min.X >= now.Min.X {
		t.Fatal("bottom pane headers did not drag to reorder")
	}
	m.ui = newPlayerLayoutUI(filepath.Join(dir, "kefw2.yaml"))
	m.ui.controls = newPlayerControlsUI()
	m.View()
	now, _ = m.ui.root.Frame().Rect("now-playing-pane")
	volume, _ = m.ui.root.Frame().Rect("volume-pane")
	if volume.Min.X >= now.Min.X || m.ui.error != nil {
		t.Fatalf("bottom pane order was not restored: %v", m.ui.error)
	}
}

func TestPlayerPaneDragCancellation(t *testing.T) {
	for _, bottom := range []bool{false, true} {
		for _, cancel := range []string{"return", "outside-row", "escape", "blur", "resize", "help", "lost-release"} {
			t.Run(fmt.Sprintf("bottom=%t/%s", bottom, cancel), func(t *testing.T) {
				m := newPlayerModel(context.Background(), playerSelection{}, nil)
				m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
				m.ui.controls = newPlayerControlsUI()
				m.addExtension(m.ui.extension())
				m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
				m.View()
				before := playerCopyArrangement(m.ui.arrangement)
				from, to, outside := "sources", m.ui.arrangement.Order[2], playerBottomVolume
				if bottom {
					from, to, outside = playerBottomNowPlaying, playerBottomVolume, "sources"
				}
				source, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + from))
				target, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + to))
				otherRow, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + outside))
				m.ui.searchActive = true
				m.ui.search.Focus()
				playerLayoutDragTestMouse(t, m, tea.MouseClickMsg{X: source.Min.X + 1, Y: source.Min.Y, Button: tea.MouseLeft})
				playerLayoutDragTestMouse(t, m, tea.MouseMotionMsg{X: target.Min.X + 1, Y: target.Min.Y, Button: tea.MouseLeft})
				if reflect.DeepEqual(m.ui.preview, before) || m.ui.searchActive {
					t.Fatal("drag did not preview a move or leave search mode")
				}
				drop := target.Min
				switch cancel {
				case "return":
					drop = source.Min
				case "outside-row":
					drop = otherRow.Min
				case "escape":
					m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
				case "blur":
					m.Update(tea.BlurMsg{})
				case "resize":
					m.Update(tea.WindowSizeMsg{Width: 150, Height: 42})
				case "help":
					m.Update(tea.KeyPressMsg{Code: '?'})
				case "lost-release":
					playerLayoutDragTestMouse(t, m, tea.MouseMotionMsg{X: drop.X, Y: drop.Y, Button: tea.MouseNone})
				}
				playerLayoutDragTestMouse(t, m, tea.MouseReleaseMsg{X: drop.X + 1, Y: drop.Y, Button: tea.MouseLeft})
				if !reflect.DeepEqual(m.ui.arrangement, before) || m.ui.drag != "" {
					t.Fatalf("canceled drag changed arrangement: %+v", m.ui.arrangement)
				}
				if _, err := os.Stat(m.ui.path); !os.IsNotExist(err) {
					t.Fatalf("canceled drag wrote the layout: %v", err)
				}
			})
		}
	}
}

func TestPlayerPaneDragInResponsiveLayouts(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	settle := playerLayoutTestClock(m)
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	view := m.View()
	if !view.ReportFocus || view.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("view does not request drag and focus events: %+v", view)
	}
	from, to := playerPaneSources, playerPaneDiscover
	source, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + from))
	target, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + to))
	playerLayoutDragTestMouse(t, m, tea.MouseClickMsg{X: source.Min.X + 1, Y: source.Min.Y, Button: tea.MouseLeft})
	for _, dx := range []int{1, 2, 3} {
		playerLayoutDragTestMouse(t, m, tea.MouseMotionMsg{X: target.Min.X + dx, Y: target.Min.Y + 2, Button: tea.MouseLeft})
	}
	playerLayoutDragTestMouse(t, m, tea.MouseReleaseMsg{X: target.Min.X + 3, Y: target.Min.Y + 2, Button: tea.MouseLeft})
	settle()
	moved, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + from))
	other, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + to))
	if moved.Min.X <= other.Min.X {
		t.Fatal("responsive layout ignored the reordered visible panes")
	}
	saved, err := playerReadLayout(m.ui.path)
	if err != nil || !reflect.DeepEqual(saved, m.ui.arrangement) {
		t.Fatalf("responsive drag was not saved: %+v %v", saved, err)
	}
}

func TestPlayerResponsiveDeskReorderedAlternatePanesFillRow(t *testing.T) {
	for _, pane := range []string{ModeQueue, playerPaneDetails} {
		t.Run(pane, func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			m.ui.pane = pane
			m.ui.arrangement.Order = []string{ModeQueue, playerPaneDiscover, playerPaneSources}
			m.View()
			main, mainOK := m.ui.root.Frame().Rect(bloom.ID("pane-" + pane))
			source, sourceOK := m.ui.root.Frame().Rect("pane-sources")
			if !mainOK || !sourceOK || main.Min.X != 0 || source.Max.X != m.width ||
				main.Dx()+source.Dx()+1 != m.width {
				t.Fatalf("reordered alternate pane does not fill the row: %v %v", main, source)
			}
		})
	}
}

func TestPlayerAlternatePaneTitlesDragUsingDockSlot(t *testing.T) {
	for _, right := range playerTestRightPanes {
		t.Run(right, func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.arrangement = playerTestArrangement(right)
			settle := playerLayoutTestClock(m)
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
			pane := playerPaneDetails
			if right == playerPaneDetails {
				pane = ModeQueue
			}
			m.ui.pane = pane
			slot := m.ui.arrangement.Order[2]
			m.View()
			source, _ := m.ui.root.Frame().Rect(bloom.ID("title-" + pane))
			target, _ := m.ui.root.Frame().Rect("title-sources")
			playerLayoutDragTestMouse(t, m, tea.MouseClickMsg{X: source.Min.X + 1, Y: source.Min.Y, Button: tea.MouseLeft})
			playerLayoutDragTestMouse(t, m, tea.MouseMotionMsg{X: target.Min.X + 1, Y: target.Min.Y + 2, Button: tea.MouseLeft})
			playerLayoutDragTestMouse(t, m, tea.MouseReleaseMsg{X: target.Min.X + 1, Y: target.Min.Y + 2, Button: tea.MouseLeft})
			settle()
			moved, _ := m.ui.root.Frame().Rect(bloom.ID("pane-" + pane))
			if m.ui.arrangement.Order[0] != slot || moved.Min.X != 0 {
				t.Fatalf("alternate pane did not move its dock slot: %+v %v", m.ui.arrangement, moved)
			}
		})
	}
}

func TestPlayerPaneDropGlidesUnlessReducedMotion(t *testing.T) {
	for _, reduced := range []bool{false, true} {
		t.Run(fmt.Sprintf("reduced=%t", reduced), func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			now := time.Unix(1, 0)
			m.ui.root = bloom.New(bloom.WithFocus(&m.ui.focus), bloom.WithClock(func() time.Time { return now }))
			m.ui.reduced = reduced
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
			m.View()
			start, _ := m.ui.root.Frame().Rect("pane-sources")
			source, _ := m.ui.root.Frame().Rect("title-sources")
			target, _ := m.ui.root.Frame().Rect("title-discover")
			playerLayoutDragTestMouse(t, m, tea.MouseClickMsg{X: source.Min.X + 1, Y: source.Min.Y, Button: tea.MouseLeft})
			playerLayoutDragTestMouse(t, m, tea.MouseMotionMsg{X: target.Min.X + 2, Y: target.Min.Y, Button: tea.MouseLeft})
			playerLayoutDragTestMouse(t, m, tea.MouseReleaseMsg{X: target.Min.X + 2, Y: target.Min.Y, Button: tea.MouseLeft})
			m.View()
			now = now.Add(5 * time.Second)
			m.View()
			end, _ := m.ui.root.Frame().Rect("pane-sources")
			if end.Min.X <= start.Min.X {
				t.Fatalf("sources pane was not reordered: %v -> %v", start, end)
			}
			// Reorder back and sample mid-glide.
			source, _ = m.ui.root.Frame().Rect("title-sources")
			target, _ = m.ui.root.Frame().Rect(bloom.ID("title-" + m.ui.arrangement.Order[0]))
			playerLayoutDragTestMouse(t, m, tea.MouseClickMsg{X: source.Min.X + 1, Y: source.Min.Y, Button: tea.MouseLeft})
			playerLayoutDragTestMouse(t, m, tea.MouseMotionMsg{X: target.Min.X + 2, Y: target.Min.Y, Button: tea.MouseLeft})
			playerLayoutDragTestMouse(t, m, tea.MouseReleaseMsg{X: target.Min.X + 2, Y: target.Min.Y, Button: tea.MouseLeft})
			m.View()
			now = now.Add(40 * time.Millisecond)
			m.View()
			mid, _ := m.ui.root.Frame().Rect("pane-sources")
			gliding := mid.Min.X > start.Min.X && mid.Min.X < end.Min.X
			if gliding == reduced {
				t.Fatalf("reduced=%t but mid-drop sources pane at %v (from %v to %v)", reduced, mid, end, start)
			}
			now = now.Add(210 * time.Millisecond)
			m.View()
			settled, _ := m.ui.root.Frame().Rect("pane-sources")
			if settled.Min.X-start.Min.X > max(1, (end.Min.X-start.Min.X)/30) {
				t.Fatalf("pane reflow did not settle within 250ms: %v -> %v", end, settled)
			}
		})
	}
}

func TestPlayerResponsiveDividerResizesVisibleNeighbors(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.ui.pane = ModeQueue
	before := playerCopyArrangement(m.ui.arrangement)
	m.View()
	divider, _ := m.ui.root.Frame().Rect("divider-sources")
	playerLayoutDragTestMouse(t, m, tea.MouseClickMsg{X: divider.Min.X, Y: divider.Min.Y + 1, Button: tea.MouseLeft})
	playerLayoutDragTestMouse(t, m, tea.MouseMotionMsg{X: divider.Min.X + 5, Y: divider.Min.Y + 1, Button: tea.MouseLeft})
	playerLayoutDragTestMouse(t, m, tea.MouseReleaseMsg{X: divider.Min.X + 5, Y: divider.Min.Y + 1, Button: tea.MouseLeft})
	if m.ui.arrangement.Width[playerPaneSources] != before.Width[playerPaneSources]+5 ||
		m.ui.arrangement.Width[ModeQueue] != before.Width[ModeQueue]-5 ||
		m.ui.arrangement.Width[playerPaneDiscover] != before.Width[playerPaneDiscover] {
		t.Fatalf("divider resized a hidden pane: %+v", m.ui.arrangement)
	}
}

// playerLayoutTestClock gives the layout root a controllable clock and returns
// a settle function that draws past Bloom's pane glide animation.
func playerLayoutTestClock(m *playerModel) func() {
	now := time.Unix(1, 0)
	m.ui.root = bloom.New(bloom.WithFocus(&m.ui.focus), bloom.WithClock(func() time.Time { return now }))
	return func() {
		m.View()
		now = now.Add(5 * time.Second)
		m.View()
	}
}

func playerLayoutDragTestMouse(t *testing.T, m *playerModel, msg tea.MouseMsg) {
	t.Helper()
	messages := playerLayoutTestMessages(m.View().OnMouse(msg))
	_, command := m.Update(msg)
	messages = append(messages, playerLayoutTestMessages(command)...)
	if len(messages) != 0 {
		t.Fatalf("layout drag emitted commands: %#v", messages)
	}
}

func TestPlayerBottomOrderDefaultsAndValidation(t *testing.T) {
	withoutBottom := `version: 2
layout:
  order: [sources, discover, queue]
  width: {sources: 18, discover: 42, queue: 32}
`
	path := filepath.Join(t.TempDir(), "player-layout.yaml")
	if err := os.WriteFile(path, []byte(withoutBottom), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := playerReadLayout(path)
	if err != nil || !reflect.DeepEqual(got, playerDefaultArrangement()) {
		t.Fatalf("missing bottom order did not load the default: %+v %v", got, err)
	}
	for _, order := range []string{"[]", "[volume, volume]", "[volume, discover]", "[now-playing, volume, sources]"} {
		t.Run(order, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "player-layout.yaml")
			invalid := strings.Replace(withoutBottom, "  order:", "  bottom_order: "+order+"\n  order:", 1)
			if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
				t.Fatal(err)
			}
			if err := playerSaveLayout(path, playerDefaultArrangement(), false); err == nil {
				t.Fatal("invalid bottom order was silently overwritten")
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != invalid {
				t.Fatalf("invalid layout changed: %q %v", data, err)
			}
		})
	}
}

func TestPlayerUncertaintyNoticeSurvivesSessionReset(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(playerNoticeMsg{target: playerSpeaker{Name: "Office", IPAddress: "10.0.0.2"}, action: "play"})
	m.extensions[0].reset(m)
	content := m.View().Content
	if !strings.Contains(content, "UNCERTAIN") || !strings.Contains(content, "Office") ||
		!strings.Contains(content, "10.0.0.2") {
		t.Fatalf("notice lost its old target after reset: %q", content)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if len(m.ui.notices) != 0 {
		t.Fatal("escape did not dismiss uncertainty notice")
	}
}

func TestPlayerSpeakerChooserRestoresPriorFocus(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{
		configured: []playerSpeaker{{Name: "Living", IPAddress: "10.0.0.1"}},
	}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.ui.focus.Set(playerPaneDiscover)
	m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	view := m.View()
	row, ok := m.ui.root.Frame().Rect("speaker-0")
	if !ok {
		t.Fatal("chooser row missing")
	}
	press := tea.MouseClickMsg{X: row.Min.X, Y: row.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	if !m.ui.focus.Is("speaker-0") {
		t.Fatal("chooser did not acquire modal focus")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.chooserOpen || !m.ui.focus.Is(playerPaneDiscover) {
		t.Fatal("chooser did not restore previous focus")
	}
}

func TestPlayerSearchTabsToServiceSelector(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 4
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.ui.discovery.generation = 4
	m.addExtension(m.ui.extension())
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.ui.searchActive || !m.ui.focus.Is("service-radio") {
		t.Fatal("Tab did not leave search and focus service selector")
	}
	_, command := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("service activation produced %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok || scoped.generation != 4 {
		t.Fatalf("service activation was not scoped: %#v", messages[0])
	}
	service, ok := scoped.message.(playerDiscoveryServiceMsg)
	if !ok || service.service != playerDiscoveryRadio || service.generation != 4 {
		t.Fatalf("wrong service activation: %#v", scoped.message)
	}
}

func TestPlayerQueuePodcastNameAndButtonSpacing(t *testing.T) {
	items := []kefw2.ContentItem{
		{Title: "Episode", MediaData: &kefw2.MediaData{
			MetaData: kefw2.MediaMetaData{ServiceID: "airablePodcasts", Album: "Show"},
		}},
		{Title: "Unknown show"},
		{Title: "Author only", MediaData: &kefw2.MediaData{
			MetaData: kefw2.MediaMetaData{ServiceID: "airablePodcasts", Artist: "Publisher"},
		}},
		{Title: "Music track", MediaData: &kefw2.MediaData{
			MetaData: kefw2.MediaMetaData{ServiceID: "UPnP", Album: "Music album"},
		}},
	}
	for _, recovery := range []bool{false, true} {
		t.Run(fmt.Sprintf("recovery=%t", recovery), func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.queue = newPlayerQueueUI()
			snapshot := &playerQueueSnapshot{rows: clonePlayerQueueItems(items)}
			m.ui.queue.current = playerQueueUIState{Snapshot: snapshot, Ready: true, Uncertain: recovery}
			m.ui.pane = ModeQueue
			m.ui.focus.Set(ModeQueue)
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
			content := ansi.Strip(m.View().Content)
			if !strings.Contains(content, "Show: Episode") {
				t.Error("queue did not show the podcast name before the episode title")
			}
			for _, unexpected := range []string{"Publisher:", "Music album:"} {
				if strings.Contains(content, unexpected) {
					t.Errorf("queue guessed a podcast name from %q", unexpected)
				}
			}
			for _, title := range []string{"Unknown show", "Author only", "Music track"} {
				if !strings.Contains(content, title) {
					t.Errorf("queue lost an existing title: %s", title)
				}
			}
			frame := m.ui.root.Frame()
			controls, hasControls := frame.Rect("queue-controls")
			spacer, hasSpacer := frame.Rect("queue-list-spacer")
			first, hasFirst := frame.Rect("queue-row-0")
			if !hasControls || !hasSpacer || !hasFirst || spacer.Dy() != 1 ||
				spacer.Min.Y != controls.Max.Y || first.Min.Y != spacer.Max.Y {
				t.Error("queue needs one blank row between the buttons and episodes")
			}
			if !reflect.DeepEqual(snapshot.rows, items) {
				t.Error("queue formatting changed the underlying item metadata")
			}
		})
	}
}

func TestPlayerQueueDragUsesDisplayedSnapshot(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 9
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.queue = newPlayerQueueUI()
	snapshot := &playerQueueSnapshot{rows: []kefw2.ContentItem{{Title: "one"}, {Title: "two"}, {Title: "three"}}}
	m.ui.queue.current = playerQueueUIState{Generation: 9, Snapshot: snapshot, Ready: true}
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	view := m.View()
	grip, gripOK := m.ui.root.Frame().Rect("queue-grip-0")
	destination, rowOK := m.ui.root.Frame().Rect("queue-row-2")
	if !gripOK || !rowOK {
		t.Fatal("queue drag targets not visible")
	}
	press := tea.MouseClickMsg{X: grip.Min.X, Y: grip.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	motion := tea.MouseMotionMsg{X: destination.Min.X, Y: destination.Min.Y, Button: tea.MouseLeft}
	m.View().OnMouse(motion)
	m.Update(motion)
	release := tea.MouseReleaseMsg{X: destination.Min.X, Y: destination.Min.Y, Button: tea.MouseLeft}
	messages := playerLayoutTestMessages(m.View().OnMouse(release))
	if len(messages) != 1 {
		t.Fatalf("queue drag produced %d messages", len(messages))
	}
	move, ok := messages[0].(playerQueueMoveMsg)
	if !ok || move.Generation != 9 || move.Snapshot != snapshot || move.From != 0 || move.To != 1 {
		t.Fatalf("queue drag lost displayed snapshot: %#v", messages[0])
	}
}

func TestPlayerDiscoveryFailureVisibleAtCompactAndWideSizes(t *testing.T) {
	for _, width := range []int{80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.discovery = newPlayerDiscoveryUI()
			m.ui.discovery.action = &playerDiscoveryActionStatus{
				action: "play podcast", target: playerSpeaker{Name: strings.Repeat("Long name", 12)},
				err: fmt.Errorf("resolving episode details: %w", errors.New("HTTP 404: episode not found")),
			}
			m.addExtension(m.ui.extension())
			height := 44
			if width == 80 {
				height = 24
			}
			m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			content := m.View().Content
			if !strings.Contains(content, "FAILED: play podcast") || !strings.Contains(content, "HTTP 404") {
				t.Fatalf("failure or cause was clipped at width %d: %q", width, content)
			}
			m.ui.discovery.action.uncertain = true
			if !strings.Contains(m.View().Content, "UNCERTAIN: play podcast") {
				t.Fatal("possibly dispatched failure did not show uncertainty")
			}
		})
	}
}

func TestPlayerDiscoveryOfflineDisablesWritesButAllowsFavoritesRead(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.ui.discovery.selection = 0
	m.ui.discovery.state.page.items = []kefw2.ContentItem{{Title: "Station", Type: kefw2.ContentTypeAudio}}
	m.ui.pane, m.ui.zoomed = playerPaneDiscover, true
	m.ui.focus.Set(playerPaneDiscover)
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	view := m.View()
	if !strings.Contains(view.Content, "Writes disabled: awaiting fresh speaker status") {
		t.Fatalf("offline discovery did not explain disabled writes: %q", view.Content)
	}
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: 'f', Text: "f"}, {Code: 'F', Text: "F"}} {
		_, command := m.Update(key)
		if len(playerLayoutTestMessages(command)) != 0 {
			t.Fatalf("offline discovery accepted %q", key.String())
		}
	}
	for _, id := range []string{"discovery-action-[+Fav]", "discovery-action-[Open/Play]"} {
		rect, ok := m.ui.root.Frame().Rect(bloom.ID(id))
		if !ok {
			t.Fatalf("action %s not visible", id)
		}
		press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
		view.OnMouse(press)
		m.Update(press)
		command := m.View().OnMouse(tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft})
		if len(playerLayoutTestMessages(command)) != 0 {
			t.Fatalf("offline mouse action %s sent a request", id)
		}
	}
	_, command := m.Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		focus := m.ui.focus.Current()
		t.Fatalf("favorites read produced %d messages (focus=%q pane=%q)", len(messages), focus, m.ui.pane)
	}
	if scoped, ok := messages[0].(playerScopedMsg); !ok {
		t.Fatalf("favorites read was not scoped: %#v", messages[0])
	} else if _, ok := scoped.message.(playerDiscoveryFavoritesMsg); !ok {
		t.Fatalf("wrong favorites read: %#v", scoped.message)
	}
}

func TestPlayerQueueOfflineDisablesWritesAndKeepsReload(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.queue = newPlayerQueueUI()
	m.ui.queue.current = playerQueueUIState{Snapshot: &playerQueueSnapshot{
		rows: []kefw2.ContentItem{{Title: "Track"}},
	}, ModeKnown: true}
	m.ui.pane, m.ui.zoomed = ModeQueue, true
	m.ui.focus.Set(ModeQueue)
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	view := m.View()
	if !strings.Contains(view.Content, "Writes disabled: awaiting fresh speaker status") {
		t.Fatalf("offline queue did not explain disabled writes: %q", view.Content)
	}
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: 'h', Text: "h"}, {Code: 'c', Text: "c"}} {
		_, command := m.Update(key)
		if len(playerLayoutTestMessages(command)) != 0 || m.ui.queueClear != nil {
			t.Fatalf("offline queue accepted %q", key.String())
		}
	}
	rect, ok := m.ui.root.Frame().Rect("queue-shuffle")
	if !ok {
		t.Fatal("shuffle action not visible")
	}
	press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	command := m.View().OnMouse(tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft})
	if len(playerLayoutTestMessages(command)) != 0 {
		t.Fatal("offline mouse shuffle sent a request")
	}
	_, command = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("queue reload produced %d messages", len(messages))
	}
	if _, ok := messages[0].(playerQueueLoadMsg); !ok {
		t.Fatalf("wrong queue reload request: %#v", messages[0])
	}
}

func TestPlayerQueueModeRequestsCaptureReadinessEpoch(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.queue = newPlayerQueueUI()
	m.ui.queue.current = playerQueueUIState{Generation: 3, Ready: true, ReadyEpoch: 42, ModeKnown: true}
	m.ui.pane, m.ui.zoomed = ModeQueue, true
	m.ui.focus.Set(ModeQueue)
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	_, keyCommand := m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	view := m.View()
	rect, ok := m.ui.root.Frame().Rect("queue-repeat")
	if !ok {
		t.Fatal("repeat action not visible")
	}
	press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	mouseCommand := m.View().OnMouse(tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft})
	m.ui.queue.current.ReadyEpoch = 43
	keyMessages, mouseMessages := playerLayoutTestMessages(keyCommand), playerLayoutTestMessages(mouseCommand)
	if len(keyMessages) != 1 || len(mouseMessages) != 1 {
		t.Fatalf("mode actions produced %d keyboard and %d mouse messages", len(keyMessages), len(mouseMessages))
	}
	shuffle, ok := keyMessages[0].(playerQueueShuffleMsg)
	if !ok || shuffle.ReadyEpoch != 42 {
		t.Fatalf("shuffle did not capture readiness epoch: %#v", keyMessages[0])
	}
	repeat, ok := mouseMessages[0].(playerQueueRepeatMsg)
	if !ok || repeat.ReadyEpoch != 42 {
		t.Fatalf("repeat did not capture readiness epoch: %#v", mouseMessages[0])
	}
}

func TestPlayerDiscoveryUPnPCapabilitiesAreVisible(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.ui.discovery.service = playerDiscoveryUPnP
	m.ui.zoomed = true
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	content := ansi.Strip(m.View().Content)
	for _, want := range []string{"play via Queue · no favorites", "build a UPnP index first", "[Library]"} {
		if !strings.Contains(content, want) {
			t.Fatalf("UPnP capability %q not visible in %q", want, content)
		}
	}
}

func TestPlayerDiscoveryUPnPDisablesUnsupportedActions(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 3
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.ui.discovery.service, m.ui.discovery.generation = playerDiscoveryUPnP, 3
	m.ui.discovery.hasTarget = true
	m.ui.discovery.session, m.ui.discovery.writeContext = context.Background(), context.Background()
	m.ui.discovery.writePermit = &playerDiscoveryUIWritePermit{active: true}
	m.ui.discovery.selection = 0
	m.ui.discovery.state = playerDiscoveryState{
		request: playerDiscoveryRequestID{generation: 3, sequence: 2},
		page: playerDiscoveryPage{items: []kefw2.ContentItem{{
			Title: "Track", Type: kefw2.ContentTypeAudio, Path: "upnp:/track/1",
		}}},
	}
	m.ui.pane = playerPaneDiscover
	m.ui.focus.Set(playerPaneDiscover)
	m.ui.zoomed = true
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	for _, key := range []tea.KeyPressMsg{
		{Code: tea.KeyEnter}, {Code: 'f', Text: "f"}, {Code: 'F', Text: "F"},
		{Code: 'v', Text: "v"}, {Code: '/', Text: "/"},
	} {
		_, command := m.Update(key)
		if len(playerLayoutTestMessages(command)) != 0 || m.ui.searchActive {
			t.Fatalf("unsupported UPnP action %q sent a request or opened search", key.String())
		}
	}
	view := m.View()
	for _, id := range []string{"discovery-action-[Open/Play]", "discovery-action-[Favs]"} {
		rect, ok := m.ui.root.Frame().Rect(bloom.ID(id))
		if !ok {
			t.Fatalf("missing action %s", id)
		}
		command := view.OnMouse(tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft})
		if len(playerLayoutTestMessages(command)) != 0 {
			t.Fatalf("disabled action %s sent a request", id)
		}
	}
	_, command := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("enqueue produced %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok {
		t.Fatalf("enqueue was not scoped: %#v", messages[0])
	}
	if _, ok := scoped.message.(playerDiscoveryEnqueueMsg); !ok {
		t.Fatalf("wrong enqueue request: %#v", scoped.message)
	}
}

func TestPlayerDiscoveryDoesNotOfferEnqueueWithoutPlayableSelection(t *testing.T) {
	for _, service := range []playerDiscoveryService{playerDiscoveryRadio, playerDiscoveryPodcast} {
		t.Run(string(service), func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.generation = 3
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.discovery = newPlayerDiscoveryUI()
			m.ui.discovery.service, m.ui.discovery.generation = service, 3
			m.ui.discovery.selection = 0
			m.ui.discovery.state = playerDiscoveryState{
				request: playerDiscoveryRequestID{generation: 3, sequence: 2},
				page:    playerDiscoveryPage{items: []kefw2.ContentItem{{Title: "Result", Type: kefw2.ContentTypeAudio}}},
			}
			m.ui.pane = playerPaneDiscover
			m.ui.focus.Set(playerPaneDiscover)
			m.ui.zoomed = true
			m.addExtension(m.ui.extension())
			m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
			view := m.View()
			rect, ok := m.ui.root.Frame().Rect("discovery-action-[e Queue -]")
			if !ok {
				t.Fatal("disabled queue action was not shown")
			}
			press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
			release := tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
			click := view.OnMouse(press)
			m.Update(press)
			clickRelease := m.View().OnMouse(release)
			m.Update(release)
			_, key := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
			if len(playerLayoutTestMessages(click)) != 0 || len(playerLayoutTestMessages(clickRelease)) != 0 ||
				len(playerLayoutTestMessages(key)) != 0 {
				t.Fatal("unsupported enqueue action sent a request")
			}
		})
	}
}

func playerPodcastLayoutTestModel(t *testing.T) *playerModel {
	t.Helper()
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 3
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	ui := m.ui.discovery
	ui.service, ui.generation = playerDiscoveryPodcast, m.generation
	ui.hasTarget = true
	ui.session, ui.writeContext = context.Background(), context.Background()
	ui.writePermit = &playerDiscoveryUIWritePermit{active: true}
	ui.selection = 0
	ui.history = []playerDiscoveryLocation{{}}
	ui.state = playerDiscoveryState{
		request:    playerDiscoveryRequestID{generation: m.generation, sequence: 2},
		hasRequest: true, hasPage: true, status: playerDiscoveryReady,
		page: playerDiscoveryPage{
			title: "The podcast being browsed", items: []kefw2.ContentItem{playerDiscoveryTestPodcastEpisode()},
		},
	}
	m.ui.pane = playerPaneDiscover
	m.ui.focus.Set(playerPaneDiscover)
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	return m
}

func TestPlayerDiscoveryPodcastTitleAndEpisodeSpacing(t *testing.T) {
	m := playerPodcastLayoutTestModel(t)
	content := ansi.Strip(m.View().Content)
	if !strings.Contains(content, "Podcast: The podcast being browsed") {
		t.Fatal("podcast title is not visible above the episodes")
	}
	frame := m.ui.root.Frame()
	back, hasBack := frame.Rect("discovery-action-[b Back]")
	spacer, hasSpacer := frame.Rect("discovery-list-spacer")
	title, hasTitle := frame.Rect("discovery-location")
	episode, hasEpisode := frame.Rect("discovery-row-0")
	if !hasBack || !hasSpacer || !hasTitle || !hasEpisode || spacer.Dy() != 1 ||
		spacer.Min.Y != back.Max.Y || title.Min.Y != spacer.Max.Y || episode.Min.Y != title.Max.Y {
		t.Fatal("expected buttons, a blank row, the podcast title, then episodes")
	}
}

func TestPlayerDiscoveryPodcastActionsFromKeyboardMouseAndPalette(t *testing.T) {
	for _, action := range []string{"enqueue", "back"} {
		for _, input := range []string{"key", "backspace", "mouse", "palette"} {
			t.Run(action+"/"+input, func(t *testing.T) {
				m := playerPodcastLayoutTestModel(t)
				var command tea.Cmd
				switch input {
				case "key", "backspace":
					key := tea.KeyPressMsg{Code: 'e', Text: "e"}
					if action == "back" {
						key = tea.KeyPressMsg{Code: 'b', Text: "b"}
						if input == "backspace" {
							key = tea.KeyPressMsg{Code: tea.KeyBackspace}
						}
					}
					_, command = m.Update(key)
				case "mouse":
					label := "[e Queue]"
					if action == "back" {
						label = "[b Back]"
					}
					view := m.View()
					rect, ok := m.ui.root.Frame().Rect(bloom.ID("discovery-action-" + label))
					if !ok {
						t.Fatalf("missing action %s", label)
					}
					press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
					release := tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
					view.OnMouse(press)
					m.Update(press)
					command = m.View().OnMouse(release)
					m.Update(release)
				case "palette":
					m.ui.activatePalette(m, action)
					command = m.ui.takeOutbound()
				}
				messages := playerLayoutTestMessages(command)
				if len(messages) != 1 {
					t.Fatalf("action produced %d messages", len(messages))
				}
				scoped, ok := messages[0].(playerScopedMsg)
				if !ok || scoped.generation != m.generation {
					t.Fatal("action was not scoped to the current speaker")
				}
				switch message := scoped.message.(type) {
				case playerDiscoveryEnqueueMsg:
					if action != "enqueue" || message.index != 0 || message.request != m.ui.discovery.state.request {
						t.Fatal("enqueue did not capture the selected episode and current request")
					}
				case playerDiscoveryBackMsg:
					if action != "back" || message.request != m.ui.discovery.state.request {
						t.Fatal("Back did not capture the current request")
					}
				default:
					t.Fatalf("unexpected action: %#v", message)
				}
			})
		}
	}
}

func TestPlayerDiscoveryPodcastShortcutsDoNotInterruptSearch(t *testing.T) {
	m := playerPodcastLayoutTestModel(t)
	m.ui.searchActive = true
	m.ui.search.Focus()
	for _, key := range []tea.KeyPressMsg{
		{Code: 'e', Text: "e"}, {Code: 'b', Text: "b"}, {Code: tea.KeyBackspace},
	} {
		_, command := m.Update(key)
		for _, message := range playerLayoutTestMessages(command) {
			if _, scoped := message.(playerScopedMsg); scoped {
				t.Fatal("typing in search sent a discovery action")
			}
		}
	}
	if m.ui.search.Value() != "e" {
		t.Fatalf("podcast shortcuts interrupted search text: %q", m.ui.search.Value())
	}
}

func TestPlayerPlayableRadioContainerEnterRequestsPlay(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 3
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.ui.discovery.generation = 3
	m.ui.discovery.hasTarget = true
	m.ui.discovery.session, m.ui.discovery.writeContext = context.Background(), context.Background()
	m.ui.discovery.writePermit = &playerDiscoveryUIWritePermit{active: true}
	m.ui.discovery.selection = 0
	request := playerDiscoveryRequestID{generation: 3, sequence: 2}
	m.ui.discovery.state = playerDiscoveryState{
		request: request, hasRequest: true, hasPage: true, status: playerDiscoveryReady,
		page: playerDiscoveryPage{items: []kefw2.ContentItem{{
			Title: "Radio", Type: kefw2.ContentTypeContainer, ContainerPlayable: true, AudioType: "audioBroadcast",
		}}},
	}
	m.addExtension(m.ui.extension())
	_, command := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("activation produced %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok {
		t.Fatalf("activation was not scoped: %#v", messages[0])
	}
	play, ok := scoped.message.(playerDiscoveryPlayMsg)
	if !ok || play.generation != 3 || play.request != request || play.index != 0 {
		t.Fatalf("playable station was browsed instead of played: %#v", scoped.message)
	}
}

func TestPlayerDiscoveryRetryTargetsFailedRequest(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.generation = 3
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.ui.discovery.generation, m.ui.discovery.hasTarget = 3, true
	m.ui.discovery.session = context.Background()
	request := playerDiscoveryRequestID{generation: 3, sequence: 2}
	m.ui.discovery.state = playerDiscoveryState{request: request, hasRequest: true, status: playerDiscoveryError}
	m.ui.discovery.lastRead = &playerDiscoveryUIRetry{request: request}
	m.addExtension(m.ui.extension())
	_, command := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	messages := playerLayoutTestMessages(command)
	if len(messages) != 1 {
		t.Fatalf("retry produced %d messages", len(messages))
	}
	scoped, ok := messages[0].(playerScopedMsg)
	if !ok {
		t.Fatalf("retry was not scoped: %#v", messages[0])
	}
	retry, ok := scoped.message.(playerDiscoveryRetryMsg)
	if !ok || retry.generation != 3 || retry.request != request {
		t.Fatalf("retry did not retain failed request: %#v", scoped.message)
	}
}

func TestPlayerRightPaneToggleBetweenQueueAndDetailsPersists(t *testing.T) {
	dir := t.TempDir()
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(dir, "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	width := m.ui.arrangement.Width[ModeQueue]
	for _, want := range []string{playerPaneDetails, ModeQueue} {
		m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
		m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
		if m.ui.pane != want {
			t.Fatalf("right pane did not switch to %s", want)
		}
		reloaded := newPlayerLayoutUI(filepath.Join(dir, "kefw2.yaml"))
		if reloaded.error != nil || reloaded.arrangement.Order[2] != want || reloaded.arrangement.Width[want] != width {
			t.Fatalf("right pane %s was not restored with its width: %+v, %v", want, reloaded.arrangement, reloaded.error)
		}
	}
}

func TestPlayerQueueKeyReturnsToDiscoverOnlyWhenDetailsIsDocked(t *testing.T) {
	for _, right := range playerTestRightPanes {
		t.Run(right, func(t *testing.T) {
			m := newPlayerModel(context.Background(), playerSelection{}, nil)
			m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
			m.ui.arrangement = playerTestArrangement(right)
			m.addExtension(m.ui.extension())
			m.Update(tea.KeyPressMsg{Code: 'Q', Text: "Q"})
			m.Update(tea.KeyPressMsg{Code: 'Q', Text: "Q"})
			want := ModeQueue
			if right == playerPaneDetails {
				want = playerPaneDiscover
			}
			if m.ui.pane != want {
				t.Fatalf("second Q focused %q, want %q", m.ui.pane, want)
			}
		})
	}
}

func TestPlayerLayoutOperationsNeverDispatchSpeakerActions(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	mutations := 0
	m.addExtension(playerExtension{update: func(_ *playerModel, msg tea.Msg) (tea.Cmd, bool) {
		switch msg.(type) {
		case playerMuteRequest, playerTransportRequest, playerSourceRequest, playerVolumeSliderRequest,
			playerQueuePlayMsg, playerQueueMoveMsg, playerQueueRemoveMsg, playerQueueClearMsg,
			playerDiscoveryPlayMsg, playerDiscoveryFavoriteMsg, playerDiscoveryEnqueueMsg:
			mutations++
		}
		return nil, false
	}})
	keys := []tea.KeyPressMsg{
		{Code: 'p', Text: "p"}, {Code: 'm', Text: "m"}, {Code: tea.KeyLeft}, {Code: tea.KeyEnter},
		{Code: 'z', Text: "z"}, {Code: 'z', Text: "z"},
		{Code: 'p', Text: "p"}, {Code: 'r', Text: "r"}, {Code: tea.KeyRight}, {Code: tea.KeyEsc},
	}
	for _, key := range keys {
		_, command := m.Update(key)
		for _, msg := range playerLayoutTestMessages(command) {
			m.Update(msg)
		}
	}
	if mutations != 0 {
		t.Fatalf("layout operations dispatched %d speaker mutations", mutations)
	}
}

func TestPlayerOpeningChooserCancelsActiveSplitterDrag(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{
		configured: []playerSpeaker{{Name: "Living", IPAddress: "10.0.0.1"}},
	}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	view := m.View()
	divider, ok := m.ui.root.Frame().Rect("divider-sources")
	if !ok {
		t.Fatal("missing divider")
	}
	before := playerCopyArrangement(m.ui.arrangement)
	press := tea.MouseClickMsg{X: divider.Min.X, Y: divider.Min.Y + 1, Button: tea.MouseLeft}
	view.OnMouse(press)
	m.Update(press)
	motion := tea.MouseMotionMsg{X: divider.Min.X + 5, Y: divider.Min.Y + 1, Button: tea.MouseLeft}
	m.View().OnMouse(motion)
	m.Update(motion)
	m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	release := tea.MouseReleaseMsg{X: divider.Min.X + 5, Y: divider.Min.Y + 1, Button: tea.MouseLeft}
	m.View().OnMouse(release)
	m.Update(release)
	if !m.chooserOpen || !reflect.DeepEqual(before, m.ui.arrangement) {
		t.Fatal("opening chooser committed an in-progress resize")
	}
}

func TestPlayerQueueModeKeysIgnoredWhileModeUnknown(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.queue = newPlayerQueueUI()
	m.ui.queue.current = playerQueueUIState{Generation: 3, Ready: true, ReadyEpoch: 42}
	m.ui.pane = ModeQueue
	m.ui.focus.Set(ModeQueue)
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, key := range []rune{'h', 't'} {
		_, command := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
		for _, msg := range playerLayoutTestMessages(command) {
			switch msg.(type) {
			case playerQueueShuffleMsg, playerQueueRepeatMsg:
				t.Fatalf("%c sent %#v while mode unknown", key, msg)
			}
		}
	}
}

func TestPlayerSearchAcceptsPaste(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.discovery = newPlayerDiscoveryUI()
	m.addExtension(m.ui.extension())
	pastes := 0
	m.addExtension(playerExtension{update: func(_ *playerModel, msg tea.Msg) (tea.Cmd, bool) {
		if _, ok := msg.(tea.PasteMsg); ok {
			pastes++
		}
		return nil, false
	}})
	m.Update(tea.PasteMsg{Content: "ignored"})
	if m.ui.search.Value() != "" || pastes != 1 {
		t.Fatalf("inactive search consumed paste: value %q, later extensions saw %d", m.ui.search.Value(), pastes)
	}
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m.Update(tea.PasteMsg{Content: "bba"})
	if got := m.ui.search.Value(); got != "abba" || !m.ui.searchActive {
		t.Fatalf("pasted search = %q, active %t", got, m.ui.searchActive)
	}
	m.ui.help = true
	m.Update(tea.PasteMsg{Content: "!"})
	if got := m.ui.search.Value(); got != "abba" {
		t.Fatalf("paste reached search behind a dialog: %q", got)
	}
}

func TestPlayerZoomFollowsFocusedPane(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.addExtension(m.ui.extension())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(tea.KeyPressMsg{Code: 'z'})
	if view := m.View().Content; !strings.Contains(view, "DISCOVER") || strings.Contains(view, "QUEUE") {
		t.Fatal("zoom did not show only Discover")
	}
	m.Update(tea.KeyPressMsg{Code: 'Q'})
	if view := m.View().Content; !m.ui.zoomed || m.ui.pane != ModeQueue ||
		!strings.Contains(view, "QUEUE") || strings.Contains(view, "DISCOVER") {
		t.Fatalf("zoom did not follow focus to Queue (pane %q)", m.ui.pane)
	}
}

func TestPlayerSavedWidthsThatOverflowUseCompactPanes(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.arrangement.Width[playerPaneSources] = 80
	m.addExtension(m.ui.extension())
	for _, width := range []int{120, 155} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		view := ansi.Strip(m.View().Content)
		for _, line := range strings.Split(view, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatalf("%d columns: line overflows (%d): %q", width, ansi.StringWidth(line), line)
			}
		}
		if !strings.Contains(view, "SOURCES") || !strings.Contains(view, "DISCOVER") || strings.Contains(view, "QUEUE") {
			t.Fatalf("%d columns: compact fallback did not show Sources and Discover only", width)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 156, Height: 40})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "QUEUE") {
		t.Fatal("arrangement that fits exactly did not show all panes")
	}
}

func TestPlayerQueueBusyOrUncertainKeepsNavigationAndGlobalKeys(t *testing.T) {
	for i, state := range []playerQueueUIState{
		{Generation: 3, Ready: true, Busy: true, Loading: true},
		{Generation: 3, Ready: true, Uncertain: true},
		{Generation: 3},
	} {
		m := newPlayerModel(context.Background(), playerSelection{}, nil)
		m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
		m.ui.queue = newPlayerQueueUI()
		state.Items = []kefw2.ContentItem{{Title: "A"}, {Title: "B"}}
		m.ui.queue.current = state
		m.ui.pane = ModeQueue
		m.ui.focus.Set(ModeQueue)
		m.addExtension(m.ui.extension())
		m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
		m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		if m.ui.queueIndex != 1 {
			t.Fatalf("case %d: j did not move selection", i)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
		if m.ui.queueClear != nil {
			t.Fatalf("case %d: clear opened while queue unavailable", i)
		}
		m.Update(tea.KeyPressMsg{Code: 'S', Text: "S", Mod: tea.ModShift})
		if !m.chooserOpen {
			t.Fatalf("case %d: global speaker shortcut was swallowed", i)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		_, command := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
		quit := false
		for _, msg := range playerLayoutTestMessages(command) {
			if _, ok := msg.(tea.QuitMsg); ok {
				quit = true
			}
		}
		if !quit {
			t.Fatalf("case %d: q did not quit", i)
		}
	}
}

func TestPlayerHiddenQueueIgnoresQueueKeys(t *testing.T) {
	m := newPlayerModel(context.Background(), playerSelection{}, nil)
	m.ui = newPlayerLayoutUI(filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.queue = newPlayerQueueUI()
	m.ui.queue.current = playerQueueUIState{
		Generation: 3, Ready: true, ReadyEpoch: 1, ModeKnown: true,
		Snapshot: &playerQueueSnapshot{}, Items: []kefw2.ContentItem{{Title: "A"}, {Title: "B"}},
	}
	m.ui.pane = ModeQueue
	m.ui.focus.Set(ModeQueue)
	m.addExtension(m.ui.extension())
	queueMessages := func(key tea.KeyPressMsg) int {
		_, command := m.Update(key)
		count := 0
		for _, msg := range playerLayoutTestMessages(command) {
			switch msg.(type) {
			case playerQueueRemoveMsg, playerQueuePlayMsg, playerQueueMoveMsg:
				count++
			}
		}
		return count
	}
	m.Update(tea.WindowSizeMsg{Width: 59, Height: 24})
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyDelete}, {Code: tea.KeyEnter}, {Code: 'j', Mod: tea.ModCtrl}} {
		if queueMessages(key) != 0 {
			t.Fatalf("%s acted on the hidden queue", key.String())
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if queueMessages(tea.KeyPressMsg{Code: tea.KeyDelete}) != 1 {
		t.Fatal("Delete did not act on the visible queue")
	}
}
