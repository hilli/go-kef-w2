// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/hilli/go-kef-w2/kefw2"
)

type playerEQFake struct {
	mu     sync.Mutex
	source kefw2.Source
	rows   []kefw2.EQSetting
	writes []map[string]any
	setErr error
	ignore bool
	set    func(context.Context) error
}

func playerEQTestSettings() []kefw2.EQSetting {
	return []kefw2.EQSetting{
		{Name: "trebleAmount", Type: playerEQDouble, Value: float64(0), Modifiable: true, Unit: "dB",
			Range: &kefw2.EQSettingRange{Min: -3, Max: 3, Step: .25}},
		{Name: "bassExtension", Type: playerEQString, Value: "standard", Modifiable: true,
			Options: []string{"standard", "extra", "less"}},
		{Name: "balance", Type: playerEQInt, Value: 0, Modifiable: true,
			Range: &kefw2.EQSettingRange{Min: -30, Max: 30, Step: 1}},
		{Name: playerEQDesk, Type: playerEQBool, Value: false, Modifiable: true},
		{Name: "deskModeSetting", Type: playerEQDouble, Value: -3.5, Modifiable: true,
			Range: &kefw2.EQSettingRange{Min: -10, Max: 0, Step: .5}},
		{Name: playerEQWall, Type: playerEQBool, Value: true, Modifiable: true},
		{Name: "wallModeSetting", Type: playerEQDouble, Value: float64(-3), Modifiable: true,
			Range: &kefw2.EQSettingRange{Min: -10, Max: 0, Step: .5}},
		{Name: "phaseCorrection", Type: playerEQBool, Value: false, Modifiable: true},
		{Name: playerEQSub, Type: playerEQBool, Value: false, Modifiable: true},
		{Name: "subwooferGain", Type: playerEQInt, Value: 0, Modifiable: true,
			Range: &kefw2.EQSettingRange{Min: -10, Max: 10, Step: 1}},
		{Name: "profileId", Type: playerEQString, Value: "hidden-profile", Modifiable: true},
		{Name: "highPassModeFreq", Type: playerEQDouble, Value: float64(95), Modifiable: true},
	}
}

func (f *playerEQFake) Source(ctx context.Context) (kefw2.Source, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.source, ctx.Err()
}

func (f *playerEQFake) SpeakerState(ctx context.Context) (kefw2.SpeakerStatus, error) {
	return kefw2.SpeakerStatusOn, ctx.Err()
}

func (f *playerEQFake) GetEQSettings(ctx context.Context) ([]kefw2.EQSetting, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.rows), ctx.Err()
}

func (f *playerEQFake) SetEQSettings(ctx context.Context, values map[string]any) error {
	if f.set != nil {
		if err := f.set(ctx); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	record := make(map[string]any)
	for name, value := range values {
		record[name] = value
		for i := range f.rows {
			if f.rows[i].Name == name && !f.ignore {
				f.rows[i].Value = value
			}
		}
	}
	f.writes = append(f.writes, record)
	return f.setErr
}

func playerEQTestModel(t *testing.T, layout string) (*playerModel, *playerEQFake) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	target := playerSpeaker{Name: "Living", IPAddress: "speaker-a"}
	m := newPlayerModel(ctx, layout, playerSelection{}, nil)
	m.target, m.generation, m.connection = &target, 7, playerReady
	m.session = &fakePlayerSession{ctx: ctx, stop: cancel}
	m.mutations = newPlayerMutationGate()
	m.snapshot = &statusSnapshot{Data: statusResponse{Source: kefw2.SourceWiFi, Power: kefw2.SpeakerStatusOn}}
	m.ui = newPlayerLayoutUI(layout, filepath.Join(t.TempDir(), "kefw2.yaml"))
	m.ui.eq = newPlayerEQUI()
	fake := &playerEQFake{source: kefw2.SourceWiFi, rows: playerEQTestSettings()}
	m.ui.eq.factory = func(got playerSpeaker) playerEQClient {
		if got != target {
			return &playerEQFake{source: kefw2.SourceStandby}
		}
		return fake
	}
	m.addExtension(m.ui.extension())
	m.addExtension(m.ui.eq.extension())
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	t.Cleanup(func() {
		cancel()
		for _, done := range m.ui.eq.extension().stop(m) {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("EQ worker did not stop")
			}
		}
	})
	return m, fake
}

func playerEQTestPump(t *testing.T, m *playerModel, command tea.Cmd) {
	t.Helper()
	for _, message := range playerLayoutTestMessages(command) {
		switch message.(type) {
		case playerEQRequest, playerEQResult, playerNoticeMsg:
			_, next := m.Update(message)
			playerEQTestPump(t, m, next)
		}
	}
}

func playerEQTestOpen(t *testing.T, m *playerModel) {
	t.Helper()
	m.ui.openEQ(m)
	playerEQTestPump(t, m, m.ui.takeOutbound())
	if m.ui.eq.err != nil || len(m.ui.eq.rows) != len(playerEQFields) {
		t.Fatalf("opening EQ failed: %v, %d controls", m.ui.eq.err, len(m.ui.eq.rows))
	}
}

func playerEQTestKey(t *testing.T, m *playerModel, key tea.KeyPressMsg) {
	t.Helper()
	_, command := m.Update(key)
	playerEQTestPump(t, m, command)
}

func TestPlayerEQDraftUsesConstraintsAndCancelDoesNotWrite(t *testing.T) {
	m, fake := playerEQTestModel(t, playerListeningDesk)
	playerEQTestOpen(t, m)
	e := m.ui.eq
	for range 30 {
		playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	}
	if e.changes()["trebleAmount"] != float64(3) {
		t.Fatal("treble did not use the reported range and .25 dB steps")
	}
	e.index = 1
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	if e.changes()["bassExtension"] != "extra" {
		t.Fatal("bass extension did not cycle the reported options")
	}
	e.index = 4
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	if _, changed := e.changes()["deskModeSetting"]; changed {
		t.Fatal("disabled desk compensation level was editable")
	}
	e.index = 3
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeySpace})
	e.index = 4
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	if e.changes()["deskModeSetting"] != float64(-3) {
		t.Fatal("enabled desk level did not use the .5 dB step")
	}
	view := ansi.Strip(m.View().Content)
	if strings.Contains(view, "hidden-profile") || strings.Contains(view, "highPassModeFreq") {
		t.Fatal("advanced or metadata settings leaked into the EQ dialog")
	}
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if e.opened || len(fake.writes) != 0 || !m.ui.focus.Is(playerPaneDiscover) {
		t.Fatal("Cancel wrote EQ, failed to close, or lost the prior focus")
	}
}

func TestPlayerEQApplyWritesOnlyDraftAndConfirms(t *testing.T) {
	m, fake := playerEQTestModel(t, playerDiscoveryBrowser)
	playerEQTestOpen(t, m)
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if len(fake.writes) != 1 || !reflect.DeepEqual(fake.writes[0], map[string]any{"trebleAmount": .25}) ||
		m.ui.eq.note != "Applied and confirmed." || len(m.ui.eq.changes()) != 0 {
		t.Fatalf("EQ Apply was not a minimal confirmed edit: %+v, %+v", fake.writes, m.ui.eq)
	}
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if len(fake.writes) != 1 {
		t.Fatal("unchanged EQ was resent")
	}
}

func TestPlayerEQReadOnlyAndMalformedControls(t *testing.T) {
	for _, mode := range []string{"read-only", "missing-range", "bad-step", "bad-range", "fractional-integer"} {
		t.Run(mode, func(t *testing.T) {
			row := playerEQTestSettings()[0]
			switch mode {
			case "read-only":
				row.Modifiable = false
			case "missing-range":
				row.Range = nil
			case "bad-step":
				row.Range.Step = 0
			case "bad-range":
				row.Range.Max = math.NaN()
			case "fractional-integer":
				row.Type = playerEQInt
			}
			e := &playerEQUI{rows: []kefw2.EQSetting{row}, draft: make(map[string]any)}
			e.adjust(0, 1, nil)
			if e.editable(0) || len(e.changes()) != 0 {
				t.Fatal("an unsupported or read-only descriptor was editable")
			}
		})
	}
}

func TestPlayerEQReloadAndSettingsEntry(t *testing.T) {
	m, fake := playerEQTestModel(t, playerListeningDesk)
	m.ui.openSettings()
	m.ui.activateSetting(m, 5)
	playerEQTestPump(t, m, m.ui.takeOutbound())
	if !m.ui.eq.opened || m.ui.settings {
		t.Fatal("Settings did not open EQ exclusively")
	}
	m.ui.eq.adjust(0, 1, nil)
	fake.rows[0].Value = float64(-1)
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'r', Text: "r"})
	if len(m.ui.eq.changes()) != 0 || m.ui.eq.rows[0].Value != float64(-1) || len(fake.writes) != 0 {
		t.Fatal("Reload did not discard drafts and read current EQ without writes")
	}
	m.ui.closeEQ()
	m.ui.searchActive = true
	m.ui.search.Focus()
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'E', Text: "E"})
	if m.ui.eq.opened || m.ui.search.Value() != "E" {
		t.Fatal("EQ shortcut stole input from a text field")
	}
	m.ui.searchActive = false
	m.ui.search.Blur()
	m.ui.setFullNowPlaying(true)
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'E', Text: "E"})
	if !m.ui.eq.opened || !m.ui.fullNowPlaying {
		t.Fatal("EQ was not available over full-screen Now Playing")
	}
}

func TestPlayerEQApplyFailureRequiresExplicitReload(t *testing.T) {
	for _, mode := range []string{"external-change", "input-change", "partial-error", "unconfirmed"} {
		t.Run(mode, func(t *testing.T) {
			m, fake := playerEQTestModel(t, playerListeningDesk)
			playerEQTestOpen(t, m)
			m.ui.eq.adjust(0, 1, nil)
			switch mode {
			case "external-change":
				fake.rows[0].Value = float64(1)
			case "input-change":
				fake.source = kefw2.SourceOptical
			case "partial-error":
				fake.setErr = errors.New("connection lost after write")
			case "unconfirmed":
				fake.ignore = true
			}
			playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'a', Text: "a"})
			if m.ui.eq.err == nil || !m.ui.eq.reload {
				t.Fatal("failed or conflicting EQ was presented as applied")
			}
			writes := len(fake.writes)
			if (mode == "external-change" || mode == "input-change") && writes != 0 {
				t.Fatal("conflicting input or externally changed EQ was overwritten")
			}
			playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'a', Text: "a"})
			if len(fake.writes) != writes {
				t.Fatal("uncertain EQ was automatically retried")
			}
		})
	}
}

func TestPlayerEQQueuedApplyIsCanceledOnStatusLoss(t *testing.T) {
	for _, mode := range []string{"offline", "input", "event-stream"} {
		t.Run(mode, func(t *testing.T) {
			m, fake := playerEQTestModel(t, playerListeningDesk)
			playerEQTestOpen(t, m)
			m.ui.eq.adjust(0, 1, nil)
			ticket := m.mutations.reserve()
			defer ticket.release()
			command := m.ui.eq.start(m, true)
			update := watchUpdate{kind: playerStatusUnavailableUpdate, err: errors.New("offline")}
			switch mode {
			case "input":
				snapshot := *m.snapshot
				snapshot.Data.Source = kefw2.SourceOptical
				update = watchUpdate{kind: watchSnapshotUpdate, snapshot: snapshot}
			case "event-stream":
				update.kind = playerEventConnectionUpdate
			}
			m.Update(playerScopedMsg{generation: m.generation, message: update})
			if m.ui.eq.busy || !m.ui.eq.reload {
				m.ui.closeEQ()
				t.Fatal("status loss did not revoke queued EQ edits")
			}
			playerEQTestPump(t, m, command)
			if len(fake.writes) != 0 || !m.ui.eq.reload {
				t.Fatal("queued EQ write survived loss of fresh speaker status")
			}
		})
	}
}

func TestPlayerEQClosedApplyKeepsNoticeOnCapturedSpeaker(t *testing.T) {
	m, fake := playerEQTestModel(t, playerListeningDesk)
	playerEQTestOpen(t, m)
	started := make(chan struct{})
	fake.set = func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() }
	m.ui.eq.adjust(0, 1, nil)
	command := m.ui.eq.start(m, true)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("EQ Apply did not start")
	}
	old := *m.target
	m.ui.closeEQ()
	m.generation++
	other := playerSpeaker{Name: "Other", IPAddress: "speaker-b"}
	m.target = &other
	playerEQTestPump(t, m, command)
	if len(m.ui.notices) != 1 || m.ui.notices[0].target != old || m.ui.eq.opened {
		t.Fatal("late EQ result changed the new speaker or lost its uncertainty notice")
	}
}

func TestPlayerEQModalMouseKeyboardAndCompactLayout(t *testing.T) {
	for _, layout := range []string{playerListeningDesk, playerDiscoveryBrowser} {
		t.Run(layout, func(t *testing.T) {
			m, fake := playerEQTestModel(t, layout)
			playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'E', Text: "E"})
			if !m.ui.eq.opened || m.ui.eq.err != nil {
				t.Fatal("E did not open and load the equalizer")
			}
			for _, size := range [][2]int{{100, 30}, {60, 18}} {
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				view := m.View()
				for _, id := range []string{"eq-apply", "eq-reload", "eq-cancel", "eq-plus-trebleAmount"} {
					rect, ok := m.ui.root.Frame().Rect(id)
					if !ok || rect.Dy() != 1 || rect.Min.Y < 0 || rect.Max.Y > size[1] {
						t.Fatalf("EQ control %s clipped at %v", id, size)
					}
				}
				rect, _ := m.ui.root.Frame().Rect("eq-plus-trebleAmount")
				press := tea.MouseClickMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
				release := tea.MouseReleaseMsg{X: rect.Min.X, Y: rect.Min.Y, Button: tea.MouseLeft}
				playerEQTestPump(t, m, view.OnMouse(press))
				m.Update(press)
				playerEQTestPump(t, m, m.View().OnMouse(release))
				m.Update(release)
			}
			if m.ui.eq.changes()["trebleAmount"] != .5 || len(fake.writes) != 0 {
				t.Fatal("mouse adjustment did not remain a local stepped draft")
			}
			m.View()
			slider, _ := m.ui.root.Frame().Rect("eq-slider-trebleAmount")
			for _, message := range []tea.MouseMsg{
				tea.MouseClickMsg{X: slider.Min.X, Y: slider.Min.Y, Button: tea.MouseLeft},
				tea.MouseMotionMsg{X: slider.Max.X - 1, Y: slider.Min.Y, Button: tea.MouseLeft},
				tea.MouseReleaseMsg{X: slider.Max.X - 1, Y: slider.Min.Y, Button: tea.MouseLeft},
			} {
				playerEQTestPump(t, m, m.View().OnMouse(message))
				m.Update(message)
			}
			if m.ui.eq.changes()["trebleAmount"] != float64(3) || len(fake.writes) != 0 {
				t.Fatal("dragging the EQ slider did not create a clamped local draft")
			}
			m.ui.closeEQ()
			m.ui.activatePalette(m, "eq")
			playerEQTestPump(t, m, m.ui.takeOutbound())
			if !m.ui.eq.opened {
				t.Fatal("command palette did not open EQ")
			}
		})
	}
}
