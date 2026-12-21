// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"fmt"
	"strings"

	"bloomfx.dev/bloom"
	"bloomfx.dev/bloom/on"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/hilli/go-kef-w2/kefw2"
)

const (
	playerBottomNowPlaying = "now-playing"
	playerBottomVolume     = "volume"
	playerNowPlayingKey    = "n"
	playerNowPlayingScope  = "fullscreen-now-playing"
	playerNowPlayingToggle = "now-playing-toggle"
)

func (ui *playerLayoutUI) bottomFocus() string {
	switch ui.focus.Current() {
	case bloom.ID(playerControlPrevious), playerFocusPlayPause, playerFocusStop, "transport-next", "seek-back", "seek-next",
		"controls-dismiss", playerNowPlayingToggle:
		return playerBottomNowPlaying
	case "mute", "volume", "volume-retry", "volume-dismiss":
		return playerBottomVolume
	default:
		return ""
	}
}

func (ui *playerLayoutUI) focusBottom(id bloom.ID) {
	ui.search.Blur()
	ui.searchActive = false
	ui.focus.Set(id)
}

func (ui *playerLayoutUI) bottomTitle(m *playerModel, pane, label string, focus bloom.ID) bloom.Child {
	style := playerTitleStyle(ui.bottomFocus() == pane)
	if ui.drag == playerLayoutMove && ui.dragPane == pane {
		label = "MOVE " + label
	}
	return bloom.Text(":: "+label).Style(style).Truncate().ID(bloom.ID("title-"+pane)).Focusable().On(
		on.Click(func() tea.Cmd { ui.focusBottom(focus); return nil }),
		on.Drag(func(event on.Event) tea.Cmd { return ui.dragTitle(m, pane, event) }),
	)
}

func (ui *playerLayoutUI) bottomRow(now, volume bloom.Child, volumeWidth int) bloom.Child {
	nowSlot := ui.dockSlot(playerBottomNowPlaying, bloom.Fill(ui.bottomFrame(playerBottomNowPlaying, now)))
	volumeSlot := ui.dockSlot(playerBottomVolume, bloom.Fixed(volumeWidth, ui.bottomFrame(playerBottomVolume, volume)))
	if ui.arrangementView().BottomOrder[0] == playerBottomVolume {
		return bloom.Row(volumeSlot, nowSlot)
	}
	return bloom.Row(nowSlot, volumeSlot)
}

func (ui *playerLayoutUI) bottomFrame(pane string, content bloom.Child) bloom.Child {
	return bloom.Box(playerFrameStyle(ui.bottomFocus() == pane), content).ID(bloom.ID(pane + "-pane"))
}

func (ui *playerLayoutUI) controlsStateForView(m *playerModel) playerControlsUIState {
	if ui.controls == nil {
		return playerControlsUIState{}
	}
	if session := ui.controls.active; session != nil {
		if session.generation != m.generation {
			return playerControlsUIState{}
		}
	} else if ui.hasControlSession && ui.controlGeneration != m.generation {
		return playerControlsUIState{}
	}
	return ui.controls.State()
}

func playerBottomVolumeWidth(width int) int {
	return min(52, max(24, width/3+6))
}

func (ui *playerLayoutUI) transportStatus(width int, status []string, state playerControlsUIState) []string {
	var problems []string
	if state.err != nil {
		problems = append(problems, "Control error: "+state.err.Error()+" (D dismiss)")
	}
	if ui.controlReason != "" {
		problems = append(problems, "Control unavailable: "+ui.controlReason)
	}
	if state.pending {
		problems = append(problems, "Pending: "+state.pendingAction)
	}
	if len(status) > 0 && strings.HasPrefix(status[0], "UNCERTAIN") {
		status = append(append([]string{status[0]}, problems...), status[1:]...)
	} else {
		status = append(problems, status...)
	}
	for i := range status {
		status[i] = watchText(status[i])
		if playerProblemLine(status[i]) {
			status[i] = ansi.Wordwrap(status[i], max(1, width), "")
		}
	}
	return status
}

func playerVolumeProblems(state playerControlsUIState, width int) []string {
	var problems []string
	if state.volumeErr != nil {
		problems = append(problems, "Volume error: "+state.volumeErr.Error())
	}
	if state.maximumErr != nil {
		problems = append(problems, "Max unknown; no increase")
	}
	for i := range problems {
		problems[i] = ansi.Wordwrap(watchText(problems[i]), max(1, width), "")
	}
	return problems
}

func (ui *playerLayoutUI) transportView(m *playerModel, status []string, state playerControlsUIState, showArtwork bool) bloom.Child {
	volumeWidth := playerBottomVolumeWidth(m.width)
	nowWidth := m.width - volumeWidth - 2
	var now []bloom.Child
	if ui.fullNowPlaying {
		nowWidth = m.width - 2
		now = ui.fullNowPlayingContent(m, status, state)
	} else {
		now = ui.nowPlayingDockContent(m, status, showArtwork)
	}
	if ui.controls != nil {
		playback, volume := ui.transportControls(m, state, nowWidth, volumeWidth)
		now = append(now, bloom.Fixed(1, playback))
		if !ui.fullNowPlaying {
			return ui.bottomRow(bloom.Column(now...), volume, volumeWidth)
		}
	}
	if ui.fullNowPlaying {
		return ui.bottomFrame(playerBottomNowPlaying, bloom.Column(now...))
	}
	volume := bloom.Column(bloom.Fixed(1, ui.bottomTitle(m, playerBottomVolume, "VOLUME", "volume")),
		bloom.Fill(bloom.Text("Volume unavailable")))
	return ui.bottomRow(bloom.Column(now...), volume, volumeWidth)
}

func (ui *playerLayoutUI) nowPlayingDockContent(m *playerModel, status []string, showArtwork bool) []bloom.Child {
	var metadata bloom.Child = playerStatusText(status).ID("transport")
	if showArtwork {
		metadata = bloom.Row(
			bloom.Fill(metadata),
			bloom.Fixed(playerArtworkWidth, bloom.Text("").ID(playerArtworkSlot)),
		).Gap(playerArtworkGap)
	}
	return []bloom.Child{
		bloom.Fixed(1, bloom.Row(
			bloom.Fill(ui.bottomTitle(m, playerBottomNowPlaying, "NOW PLAYING", playerFocusPlayPause)),
			ui.nowPlayingToggleButton("[n Full]"),
		)),
		bloom.Fill(metadata),
	}
}

func (ui *playerLayoutUI) nowPlayingToggleButton(label string) bloom.Child {
	return bloom.Fixed(ansi.StringWidth(label), bloom.Text(label).
		Style(playerButtonStyle(ui.focus.Is(playerNowPlayingToggle), true)).
		ID(playerNowPlayingToggle).Focusable().On(on.Click(func() tea.Cmd {
		ui.setFullNowPlaying(!ui.fullNowPlaying)
		return nil
	})))
}

func (ui *playerLayoutUI) fullNowPlayingContent(m *playerModel, status []string, state playerControlsUIState) []bloom.Child {
	width := m.width - 2
	title := "NOW PLAYING"
	if m.target != nil {
		title += " | " + playerSpeakerHeader(m)
	}
	children := []bloom.Child{bloom.Fixed(1, bloom.Row(
		bloom.Fill(bloom.Text(title).Style(playerTitleStyle(true)).Truncate()),
		ui.nowPlayingToggleButton("[n Back]"),
	))}
	status = ui.transportStatus(width, status, state)
	// The border, title and keyboard hint reserve four rows.
	fixedHeight := 4
	if ui.controls != nil {
		fixedHeight++
		status = append(status, playerVolumeLabel(state, ui.confirmedSnapshot(m)))
		status = append(status, playerVolumeProblems(state, width)...)
	}
	statusHeight := min(playerStatusRows(status), max(3, m.height/3))
	if ui.artwork.image != nil && width >= playerArtworkWidth && m.height-fixedHeight-statusHeight >= playerArtworkMinHeight {
		children = append(children,
			bloom.Fill(bloom.Text("").ID(playerArtworkSlot)),
			bloom.Fixed(statusHeight, playerStatusText(status).ID("transport")))
	} else {
		if !ui.artwork.retryAt.IsZero() {
			status = append(status, "Cover art unavailable")
		}
		children = append(children, bloom.Fill(playerStatusText(status).ID("transport")))
	}
	return append(children, bloom.Fixed(1, playerHint("n/Esc back · Space play/pause · X stop · +/- volume · ? help")))
}

func (ui *playerLayoutUI) transportControls(
	m *playerModel, state playerControlsUIState, nowWidth, volumeWidth int,
) (bloom.Child, bloom.Child) {
	generation, epoch := m.generation, state.epoch
	buttonWidth := 0
	control := func(id bloom.ID, label string, message tea.Msg, action playerControlAction) bloom.Child {
		reason := ""
		if !state.ready || state.confirmed == nil {
			reason = "speaker status unavailable"
		} else if err := playerControlUnavailable(*state.confirmed, action); err != nil {
			reason = err.Error()
		}
		if reason != "" {
			label = strings.TrimSuffix(label, "]") + "×]"
		}
		width := ansi.StringWidth(label)
		buttonWidth += width
		return bloom.Fixed(width, bloom.Text(label).
			Style(playerButtonStyle(ui.focus.Is(id), reason == "")).ID(id).Focusable().On(on.Click(func() tea.Cmd {
			ui.focusBottom(id)
			if reason != "" {
				ui.controlReason = reason
				return nil
			}
			return playerScopedCmd(generation, playerMessage(message))
		})))
	}
	button := func(id bloom.ID, label string, message tea.Msg) bloom.Child {
		width := ansi.StringWidth(label)
		buttonWidth += width
		return bloom.Fixed(width, bloom.Text(label).
			Style(playerButtonStyle(ui.focus.Is(id), true)).ID(id).Focusable().On(on.Click(func() tea.Cmd {
			ui.focusBottom(id)
			return playerScopedCmd(generation, playerMessage(message))
		})))
	}
	playLabel, seekBack, seekNext := "[Play/Pause]", "[Seek-]", "[Seek+]"
	if nowWidth < 35 {
		playLabel = "[Play]"
		seekBack, seekNext = "[<10s]", "[10s>]"
	}
	var playbackButtons []bloom.Child
	if state.err != nil {
		playbackButtons = append(playbackButtons, button("controls-dismiss", "[Dismiss]",
			playerControlDismissErrorRequest{generation: generation, epoch: epoch}))
	}
	playbackButtons = append(playbackButtons,
		control(bloom.ID(playerControlPrevious), "[<<]", playerTransportRequest{generation: generation, epoch: epoch, action: playerControlPrevious}, playerControlPrevious),
		control(playerFocusPlayPause, playLabel, playerTransportRequest{generation: generation, epoch: epoch, action: playerControlPlayPause}, playerControlPlayPause),
		control(playerFocusStop, "[Stop]", playerTransportRequest{generation: generation, epoch: epoch, action: playerControlStop}, playerControlStop),
		control("transport-next", "[>>]", playerTransportRequest{generation: generation, epoch: epoch, action: playerControlNext}, playerControlNext),
		control("seek-back", seekBack, playerTransportRequest{generation: generation, epoch: epoch, action: playerControlSeekBackward}, playerControlSeekBackward),
		control("seek-next", seekNext, playerTransportRequest{generation: generation, epoch: epoch, action: playerControlSeekForward}, playerControlSeekForward),
	)
	gap := 0
	if nowWidth >= buttonWidth+len(playbackButtons)-1 {
		gap = 1
	}
	playback := bloom.Row(playbackButtons...).Gap(gap)
	if ui.fullNowPlaying {
		return playback, nil
	}
	return playback, ui.volumeView(m, state, volumeWidth, control, button)
}

func playerVolumeValue(state playerControlsUIState, snapshot *statusSnapshot) (int, bool) {
	if !state.volumeKnown && snapshot != nil {
		return snapshot.Data.Volume, true
	}
	return state.volume, state.volumeKnown
}

func playerVolumeLabel(state playerControlsUIState, snapshot *statusSnapshot) string {
	label := "VOL --"
	if value, known := playerVolumeValue(state, snapshot); known {
		label = fmt.Sprintf("VOL %d", value)
	}
	if state.maximum != nil {
		label += fmt.Sprintf("/%d", min(100, max(0, *state.maximum)))
	}
	if (snapshot != nil && snapshot.Data.Muted) || (snapshot == nil && state.mutedKnown && state.muted) {
		label += " MUTED"
	}
	if state.volumePending {
		label += fmt.Sprintf(" → %d", state.sliderTarget)
	}
	return label
}

func (ui *playerLayoutUI) volumeView(
	m *playerModel, state playerControlsUIState, paneWidth int,
	control func(bloom.ID, string, tea.Msg, playerControlAction) bloom.Child,
	button func(bloom.ID, string, tea.Msg) bloom.Child,
) bloom.Child {
	generation, epoch := m.generation, state.epoch
	snapshot := ui.confirmedSnapshot(m)
	value, _ := playerVolumeValue(state, snapshot)
	if state.volumePending {
		value = state.sliderTarget
	}
	maximum := value
	if state.maximum != nil {
		maximum = min(100, max(0, *state.maximum))
	}
	width := max(1, min(50, paneWidth-2))
	filled := 0
	if maximum > 0 {
		filled = max(0, min(width, value*width/maximum))
	}
	track := ui.volumeSlider(m, state, width, filled)
	marker := " "
	if ui.focus.Is("volume") {
		marker = ">"
	}
	volume := marker + playerVolumeLabel(state, snapshot)
	problems := playerVolumeProblems(state, paneWidth-2)
	buttons := []bloom.Child{control("mute", "[Mute]",
		playerMuteRequest{generation: generation, epoch: epoch}, playerControlMute)}
	if state.volumeCanRetry {
		buttons = append(buttons, button("volume-retry", "[Retry]",
			playerVolumeRetryRequest{generation: generation, epoch: epoch}))
	}
	if state.volumeErr != nil {
		buttons = append(buttons, button("volume-dismiss", "[Dismiss]",
			playerVolumeDismissRequest{generation: generation, epoch: epoch}))
	}
	return bloom.Column(
		bloom.Fixed(1, ui.bottomTitle(m, playerBottomVolume, "VOLUME", "volume")),
		bloom.Fixed(1, bloom.Text(volume).Truncate()),
		bloom.Fixed(1, track),
		bloom.Fill(bloom.Text(strings.Join(problems, "\n")).Style(playerHintStyle.Foreground(playerWarningColor))),
		bloom.Fixed(1, bloom.Row(buttons...)),
	)
}

func (ui *playerLayoutUI) volumeSlider(m *playerModel, state playerControlsUIState, width, filled int) bloom.Child {
	generation, epoch := m.generation, state.epoch
	return bloom.Text(playerButtonStyle(false, state.ready).Render(strings.Repeat("━", filled))+
		playerHintStyle.Render(strings.Repeat("─", width-filled))).
		Style(playerSelectionStyle(ui.focus.Is("volume"), true)).
		ID("volume").Focusable().On(
		on.ClickAt(func(event on.Event) tea.Cmd {
			if ui.sliderBlocked {
				return nil
			}
			if ui.sliderSuppressClick {
				ui.sliderSuppressClick = false
				return nil
			}
			ui.focusBottom("volume")
			return playerScopedCmd(generation, playerMessage(playerVolumeSliderRequest{
				generation: generation, epoch: epoch, x: event.X, width: event.W, release: true,
			}))
		}),
		on.Drag(func(event on.Event) tea.Cmd {
			if event.Msg == nil || ui.pointerModal(m) || ui.sliderBlocked {
				ui.sliderDragging = false
				return nil
			}
			if event.Done {
				if _, ok := event.Msg.(tea.MouseReleaseMsg); !ok {
					ui.sliderDragging = false
					return nil
				}
			}
			if !ui.sliderDragging {
				ui.sliderEpoch = epoch
			}
			ui.focusBottom("volume")
			ui.sliderDragging = !event.Done
			if event.Done {
				ui.sliderSuppressClick = true
			}
			return playerScopedCmd(generation, playerMessage(playerVolumeSliderRequest{
				generation: generation, epoch: ui.sliderEpoch, x: event.X, width: event.W, release: event.Done,
			}))
		}),
		on.Scroll(func(_, dy int) tea.Cmd {
			ui.focusBottom("volume")
			key := "-"
			if dy < 0 {
				key = "+"
			}
			return playerScopedCmd(generation, playerMessage(playerVolumeKeyRequest{generation: generation, epoch: epoch, key: key}))
		}),
	)
}

func (ui *playerLayoutUI) sourceChooser(m *playerModel) bloom.Child {
	generation := m.generation
	epoch := ui.sourceEpoch
	lines := []string{"Choose input"}
	if m.target != nil {
		lines = playerIdentityLines("Choose input for ", *m.target, max(1, m.width-4), "")
	}
	var children []bloom.Child
	for _, line := range lines {
		children = append(children, bloom.Fixed(1, bloom.Text(line)))
	}
	ready := ui.controls.State().ready
	if !ready {
		children = append(children, bloom.Fixed(1, bloom.Text("Writes disabled: awaiting fresh speaker status")))
	}
	for index, choice := range ui.sources() {
		i := index
		marker := "  "
		if i == ui.sourceIndex {
			marker = "> "
		}
		line := marker + string(choice.source)
		if choice.source == kefw2.SourceStandby {
			line = marker + "Off / Standby"
		}
		if !choice.enabled {
			line += " — unsupported or availability unknown for this model"
		}
		children = append(children, bloom.Fixed(1, bloom.Text(line).Style(playerSelectionStyle(i == ui.sourceIndex, true)).
			ID(bloom.ID(fmt.Sprintf("source-%d", i))).Focusable().
			On(on.Click(func() tea.Cmd { ui.sourceIndex = i; return nil }))))
	}
	children = append(children, bloom.Fixed(1, bloom.Text("[Switch]   Enter switch · Esc cancel").
		ID("source-switch").Focusable().On(on.Click(func() tea.Cmd {
		choices := ui.sources()
		if !ready || ui.sourceIndex < 0 || ui.sourceIndex >= len(choices) || !choices[ui.sourceIndex].enabled {
			return nil
		}
		source := choices[ui.sourceIndex].source
		ui.sourceOpen = false
		ui.focus.Pop()
		return playerScopedCmd(generation, playerMessage(playerSourceRequest{generation: generation, epoch: epoch, source: source}))
	}))))
	return bloom.Column(children...)
}
