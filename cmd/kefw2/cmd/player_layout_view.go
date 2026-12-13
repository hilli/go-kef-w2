// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"fmt"
	"strings"
	"time"

	"bloomfx.dev/bloom"
	"bloomfx.dev/bloom/anim"
	"bloomfx.dev/bloom/fx"
	"bloomfx.dev/bloom/on"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/hilli/go-kef-w2/kefw2"
)

func (ui *playerLayoutUI) confirmedSnapshot(m *playerModel) *statusSnapshot {
	if ui.controls == nil {
		return m.snapshot
	}
	matches := ui.hasControlSession && ui.controlGeneration == m.generation
	if session := ui.controls.active; session != nil {
		matches = session.generation == m.generation
	}
	if matches {
		if snapshot := ui.controls.State().confirmed; snapshot != nil {
			return snapshot
		}
	}
	return m.snapshot
}

func playerModal(content bloom.Child) bloom.Child {
	style := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).
		BorderForeground(playerAccentColor).Background(playerSurfaceColor).Padding(0, 1)
	return bloom.Transition(1, bloom.Box(style, content),
		playerSurfaceColors{foreground: playerTextColor, background: playerSurfaceColor})
}

func playerModalLayer(id string, content bloom.Child) bloom.LayerNode {
	return bloom.Layer(playerModal(content)).ID(id).Modal().
		Backdrop(fx.Recolor{Fg: playerMutedColor, Bg: playerSurfaceColor, Amount: 0.65}).
		Shadow(2, 1, fx.Recolor{Fg: playerBorderColor, Bg: playerSurfaceColor}).
		Anchor(bloom.Center, bloom.Center)
}

func playerStatusRows(lines []string) int {
	rows := 0
	for _, line := range lines {
		rows += strings.Count(line, "\n") + 1
	}
	return rows
}

func (ui *playerLayoutUI) workspaceHeader(m *playerModel) []bloom.Child {
	header := "KEF PLAYER"
	var headerExtra []string
	if m.target != nil {
		header = playerSpeakerHeader(m)
	}
	if m.target != nil {
		connection := " | " + string(m.connection)
		width := max(0, m.width-28-ansi.StringWidth(connection))
		if ansi.StringWidth(header) > width {
			target := *m.target
			if m.speakerInfo != nil && m.speakerInfo.Name != "" {
				target.Name = m.speakerInfo.Name
			}
			prefix := "Speaker: "
			tail := ""
			if !target.Configured {
				tail = " [session-only]"
			}
			identity := playerIdentityLines(prefix, target, width, tail)
			header = identity[0]
			if len(identity) > 1 {
				headerExtra = playerAddressLines(watchText(target.IPAddress), m.width)
			}
		}
		header += connection
	}
	speaker := bloom.Text(header).Style(playerButtonStyle(ui.focus.Is(playerFocusSpeaker), true)).
		ID(playerFocusSpeaker).Focusable().On(on.Click(func() tea.Cmd {
		ui.cancel()
		return func() tea.Msg { return playerOpenChooserMsg{} }
	}))
	headerRow := bloom.Row(bloom.Fill(speaker),
		bloom.Fixed(8, bloom.Text("[Queue]").Style(playerButtonStyle(ui.focus.Is("queue-open"), true)).ID("queue-open").Focusable().On(on.Click(func() tea.Cmd {
			ui.toggleQueue()
			return nil
		}))),
		bloom.Fixed(10, bloom.Text("[Settings]").Style(playerButtonStyle(ui.focus.Is("settings-open"), true)).ID("settings-open").Focusable().On(on.Click(func() tea.Cmd {
			ui.openSettings()
			return nil
		}))),
		bloom.Fixed(10, bloom.Text("[Commands]").Style(playerButtonStyle(ui.focus.Is("commands-open"), true)).ID("commands-open").Focusable().On(on.Click(func() tea.Cmd {
			ui.openPalette()
			return ui.takeOutbound()
		}))),
	)
	children := []bloom.Child{bloom.Fixed(1, headerRow)}
	for _, line := range headerExtra {
		children = append(children, bloom.Fixed(1, bloom.Text(line)))
	}
	if ui.layout == playerDiscoveryBrowser && ui.discovery != nil {
		children = append(children, bloom.Fixed(1, ui.discoverySearch()))
	}
	return children
}

func (ui *playerLayoutUI) workspaceView(m *playerModel, status []string, state playerControlsUIState) bloom.Child {
	if ui.fullNowPlaying {
		now := ui.transportView(m, status, state, false)
		return bloom.Column(bloom.Fill(now).ID(playerNowPlayingScope).Scope())
	}
	if m.width < 60 || m.height < 18 {
		return ui.smallView(m, status)
	}
	metadataWidth := m.width - playerBottomVolumeWidth(m.width) - 2
	showArtwork := ui.artwork.image != nil && m.height >= 24 &&
		metadataWidth >= 32+playerArtworkWidth+playerArtworkGap
	if showArtwork {
		metadataWidth -= playerArtworkWidth + playerArtworkGap
	}
	dockStatus := ui.transportStatus(metadataWidth, status, state)
	if !ui.artwork.retryAt.IsZero() {
		dockStatus = append(dockStatus, "Cover art unavailable")
	}
	statusRows := playerStatusRows(dockStatus)
	volumeRows := playerStatusRows(playerVolumeProblems(state, playerBottomVolumeWidth(m.width)-2))
	maxDockHeight := max(7, m.height/3)
	if state.err != nil || state.volumeErr != nil || state.maximumErr != nil || ui.controlReason != "" {
		maxDockHeight = max(maxDockHeight, m.height/2)
	}
	minDockHeight := 6
	if showArtwork {
		minDockHeight = 8
	}
	dockHeight := max(minDockHeight, min(maxDockHeight, max(statusRows+2, volumeRows+4)+2))
	dock := ui.transportView(m, dockStatus, state, showArtwork)
	help := playerHint("Tab focus · / search · Ctrl+P commands · ? help · q quit").
		ID("help-open").Focusable().On(on.Click(func() tea.Cmd {
		ui.openHelp()
		return nil
	}))
	children := append(ui.workspaceHeader(m), bloom.Fill(ui.panes(m)), bloom.Fixed(dockHeight, dock), bloom.Fixed(1, help))
	return bloom.Column(children...)
}

func playerPlaybackStatus(snapshot *statusSnapshot) []string {
	if snapshot == nil {
		return []string{"Waiting for speaker status"}
	}
	source := string(snapshot.Data.Source)
	switch snapshot.Data.Source {
	case kefw2.SourceTV, kefw2.SourceOptical, kefw2.SourceCoaxial, kefw2.SourceAux, kefw2.SourceUSB:
		if snapshot.Data.Playback == nil || snapshot.Data.Playback.Track == nil {
			source += " / external audio"
		}
	}
	power := string(snapshot.Data.Power)
	if power == "" {
		power = "unknown"
	}
	status := []string{fmt.Sprintf("INPUT %s | POWER %s", source, power)}
	var playback, progress, track string
	var metadata []string
	for _, line := range appendWatchPlayback(nil, snapshot) {
		switch {
		case strings.HasPrefix(line, "Playback: "):
			playback = line
		case strings.HasPrefix(line, "Progress: "):
			progress = line
		case strings.HasPrefix(line, "Track: "):
			track = line
		default:
			metadata = append(metadata, line)
		}
	}
	if track != "" {
		status = append(status, track)
	}
	switch {
	case playback != "" && progress != "":
		status = append(status, playback+" | "+progress)
	case playback != "":
		status = append(status, playback)
	case progress != "":
		status = append(status, progress)
	}
	return append(status, metadata...)
}

func (ui *playerLayoutUI) nowPlayingStatus(m *playerModel) []string {
	snapshot := ui.confirmedSnapshot(m)
	if snapshot != nil && snapshot.Data.Source == kefw2.SourceWiFi && ui.queue != nil {
		queue := ui.queue.current
		if queue.Generation == m.generation && queue.Ready && !queue.Busy && !queue.Loading &&
			!queue.Uncertain && queue.Err == nil && queue.Snapshot != nil {
			display := playerControlsCopySnapshot(*snapshot)
			if display.Data.Playback != nil {
				applyQueueTrack(display.Data.Playback.Track, display.Player, queue.Snapshot.rows)
			}
			snapshot = &display
		}
	}
	status := playerPlaybackStatus(snapshot)
	if m.readErr != nil {
		age := ""
		if !m.lastSuccess.IsZero() {
			age = fmt.Sprintf(" (%s old)", time.Since(m.lastSuccess).Round(time.Second))
		}
		status = append([]string{"STALE" + age + ": " + m.readErr.Error()}, status...)
	}
	if m.eventErr != nil {
		status = append([]string{"Events disconnected; polling: " + m.eventErr.Error()}, status...)
	}
	if ui.error != nil {
		detail := " | p then R to reset"
		if ui.invalid {
			detail = " | p then R replaces the invalid layout file"
		}
		status = append([]string{"LAYOUT ERROR: " + ui.error.Error() + detail}, status...)
	}
	if len(ui.notices) > 0 {
		notice := ui.notices[0]
		line := fmt.Sprintf("UNCERTAIN %s %s: %s: %v | Esc dismiss (%d)",
			notice.target.IPAddress, notice.target.Name, notice.action, notice.err, len(ui.notices))
		status = append([]string{line}, status...)
	}
	for i := range status {
		status[i] = watchText(status[i])
	}
	return status
}

//nolint:gocyclo // Composes the independent overlays and status states.
func (ui *playerLayoutUI) view(m *playerModel) tea.View {
	if m.width < 1 || m.height < 1 {
		return tea.View{AltScreen: true}
	}
	content := ui.workspaceView(m, ui.nowPlayingStatus(m), ui.controlsStateForView(m))
	if ui.help {
		text := "PLAYER HELP\nTab / Shift+Tab: focus · Alt+1/2/3: panes\n" +
			"S: speaker · s: input · /: search · Q: queue · i: details\n" +
			"n: full-screen Now Playing · n/Esc: return to layout\n" +
			"+/-: volume · m: mute · Space: play/pause · X: stop · [ ]: previous/next · , .: seek\n" +
			"p: pane menu (b swaps bottom panes) · z: zoom · arrows: navigate\n" +
			"Queue: Ctrl+k up · Ctrl+j down · Enter play · Del remove\n" +
			"Queue recovery: r reload · review order · a acknowledge\n" +
			"Settings: Ctrl+, or click Settings · speaker/input, library, layout\n" +
			"E: equalizer · arrows adjust · a apply · Esc discard/close\n" +
			"Commands: Ctrl+Shift+P (enhanced terminals) · Ctrl+P fallback\n" +
			"Discover: e queue podcast/UPnP · b/Backspace back\n" +
			"UPnP: u use server · I build/refresh index · x cancel indexing\n" +
			"Drag :: titles within a row · Esc: cancel · q: quit"
		content = bloom.Overlay(content, playerModalLayer("help", bloom.Text(text)))
	}
	if ui.menu {
		menu := ui.paneMenu()
		content = bloom.Overlay(content, playerModalLayer("pane-menu", menu))
	}
	if ui.settings {
		height := 12
		if ui.settingsLibrary {
			height = min(20, m.height-2)
		}
		content = bloom.Overlay(content, playerModalLayer("settings", ui.settingsView(m)).
			Size(min(72, m.width-2), min(height, m.height-2)))
	}
	if ui.palette {
		content = bloom.Overlay(content, playerModalLayer("command-palette", ui.paletteView(m)).
			Size(min(72, m.width-2), min(15, m.height-2)))
	}
	if ui.eq != nil && ui.eq.opened {
		content = bloom.Overlay(content, playerModalLayer("eq", ui.eqView(m)).
			Size(min(76, m.width-2), min(22, m.height-2)))
	}
	if ui.sourceOpen && ui.controls != nil && ui.sourceEpoch == ui.controls.State().epoch {
		content = bloom.Overlay(content, playerModalLayer("source-chooser", ui.sourceChooser(m)))
	}
	if ui.queueClear != nil && (ui.queue == nil || ui.queue.state().Ready) {
		lines := []string{"Clear the active queue?"}
		if ui.queue != nil {
			state := ui.queue.state()
			lines = playerIdentityLines("Clear the active queue on ", state.Target, max(1, m.width-4), "?")
		}
		request := *ui.queueClear
		var dialogChildren []bloom.Child
		for _, line := range lines {
			dialogChildren = append(dialogChildren, bloom.Fixed(1, bloom.Text(line)))
		}
		dialogChildren = append(dialogChildren,
			bloom.Fixed(1, bloom.Row(
				bloom.Fixed(12, bloom.Text(playerConfirmationLabel("Confirm", ui.queueConfirmAccept)).
					Style(playerButtonStyle(ui.queueConfirmAccept, true)).ID("queue-clear-confirm").On(on.Click(func() tea.Cmd {
					ui.closeQueueClear()
					request.Confirmed = true
					return playerMessage(request)
				}))),
				bloom.Fill(bloom.Text(playerConfirmationLabel("Cancel", !ui.queueConfirmAccept)).
					Style(playerButtonStyle(!ui.queueConfirmAccept, true)).ID("queue-clear-cancel").On(on.Click(func() tea.Cmd {
					ui.closeQueueClear()
					return nil
				}))),
			)),
			bloom.Fixed(1, playerHint("Tab/←/→ select · Enter activate · y confirm · n/Esc cancel")))
		dialog := bloom.Column(dialogChildren...)
		content = bloom.Overlay(content, playerModalLayer("queue-clear", dialog))
	}
	if ui.discovery != nil {
		ui.syncDiscoveryConfirmation()
		if confirmation := ui.discovery.presentation().confirmation; confirmation != nil {
			p := ui.discovery.presentation()
			dialogChildren := []bloom.Child{
				bloom.Fixed(1, bloom.Text(fmt.Sprintf("%s: %s",
					watchText(confirmation.action), watchText(confirmation.item.Title)))),
			}
			for _, line := range playerIdentityLines("Target: ", confirmation.target, max(1, m.width-4), "") {
				dialogChildren = append(dialogChildren, bloom.Fixed(1, bloom.Text(line)))
			}
			if confirmation.clearsQueue {
				dialogChildren = append(dialogChildren,
					bloom.Fixed(1, bloom.Text("Save the active queue before radio; Stop restores it without playing.")))
			}
			confirmLabel := "Confirm"
			if confirmation.clearsQueue {
				confirmLabel = "Save & play"
			}
			dialogChildren = append(dialogChildren,
				bloom.Fixed(1, bloom.Row(
					bloom.Fixed(16, bloom.Text(playerConfirmationLabel(confirmLabel, ui.discoveryAccept)).
						Style(playerButtonStyle(ui.discoveryAccept, true)).ID("discovery-confirm-yes").On(on.Click(func() tea.Cmd {
						return playerScopedCmd(p.generation, playerMessage(playerDiscoveryConfirmMsg{
							generation: p.generation, request: confirmation.request, accept: true,
						}))
					}))),
					bloom.Fill(bloom.Text(playerConfirmationLabel("Cancel", !ui.discoveryAccept)).
						Style(playerButtonStyle(!ui.discoveryAccept, true)).ID("discovery-confirm-no").On(on.Click(func() tea.Cmd {
						return playerScopedCmd(p.generation, playerMessage(playerDiscoveryConfirmMsg{
							generation: p.generation, request: confirmation.request,
						}))
					}))),
				)),
				bloom.Fixed(1, playerHint("Tab/←/→ select · Enter activate · y confirm · n/Esc cancel")))
			dialog := bloom.Column(dialogChildren...)
			content = bloom.Overlay(content, playerModalLayer("discovery-confirm", dialog))
		}
	}
	if m.chooserOpen {
		lines, rows := playerChooserLines(m)
		children := make([]bloom.Child, 0, len(lines))
		for i, line := range lines {
			node := bloom.Text(watchText(line))
			if i >= 2 && i-2 < len(rows) {
				index := rows[i-2]
				node = node.Style(playerSelectionStyle(index == m.chooserIndex, true)).
					ID(fmt.Sprintf("speaker-%d", index)).Focusable().On(on.Click(func() tea.Cmd {
					return func() tea.Msg { return playerChooseSpeakerMsg{index: index} }
				}))
			}
			children = append(children, bloom.Fixed(1, node))
		}
		dialog := bloom.Column(children...)
		content = bloom.Overlay(content, playerModalLayer("speaker-chooser", dialog))
	}
	view := ui.root.View(m.width, m.height, bloom.Transition(1, content,
		playerSurfaceColors{foreground: playerTextColor, background: playerSurfaceColor}))
	view.AltScreen = true
	view.ReportFocus = true
	view.KeyboardEnhancements.ReportAlternateKeys = true
	ui.placeArtwork(m, &view)
	return view
}

//nolint:gocyclo // Responsive presets and reachable collapsed panes are distinct.
func (ui *playerLayoutUI) panes(m *playerModel) bloom.Child {
	arrangement := ui.arrangementView()
	order := arrangement.Order
	if ui.zoom != "" {
		return ui.framedPane(m, ui.zoom)
	}
	if m.width < 90 {
		pane := ui.pane
		if pane == "" {
			pane = playerPaneDiscover
		}
		return ui.framedPane(m, pane)
	}
	if m.width < 120 {
		switch {
		case ui.layout == playerListeningDesk:
			pane := ui.pane
			if pane != ModeQueue && pane != playerPaneDetails {
				pane = playerPaneDiscover
			}
			main := ui.layoutPane(pane)
			filtered := make([]string, 0, 2)
			for _, id := range order {
				if id == playerPaneSources || id == main {
					filtered = append(filtered, id)
				}
			}
			order = filtered
		case ui.pane == playerPaneSources || ui.pane == ModeQueue:
			return ui.framedPane(m, ui.pane)
		default:
			filtered := make([]string, 0, 2)
			for _, id := range order {
				if id != playerPaneSources {
					filtered = append(filtered, id)
				}
			}
			order = filtered
		}
	}
	var children []bloom.Child
	for i, id := range order {
		if i > 0 {
			children = append(children, bloom.Fixed(1, ui.divider(m, order[i-1], id)))
		}
		visible := id
		if ui.layout == playerDiscoveryBrowser && id == playerPaneDetails && ui.pane == ModeQueue {
			visible = ModeQueue
		}
		if ui.layout == playerDiscoveryBrowser && id == ModeQueue && ui.pane == playerPaneDetails {
			visible = playerPaneDetails
		}
		if ui.layout == playerListeningDesk && id == ModeQueue && ui.pane == playerPaneDetails {
			visible = playerPaneDetails
		}
		if m.width < 120 && ui.layout == playerDiscoveryBrowser && id == ModeQueue {
			visible = playerPaneDetails
		}
		pane := ui.framedPane(m, visible)
		if id == playerPaneDiscover || (m.width < 120 && ui.layout == playerListeningDesk && id != playerPaneSources) {
			minimum := arrangement.Width[id]
			if m.width < 120 {
				minimum = 38
			}
			children = append(children, ui.dockSlot(id, bloom.Fill(pane).Min(minimum)))
		} else {
			width := arrangement.Width[id]
			if m.width < 120 {
				width = min(width, m.width/2)
				if id == playerPaneSources {
					width = min(width, m.width/3)
				}
			}
			children = append(children, ui.dockSlot(id, bloom.Fixed(width, pane).Min(8)))
		}
	}
	return bloom.Row(children...)
}

// dockSlot uses Bloom layout animation so reordered panes glide into place.
// Splitter drags stay unanimated so the divider follows the pointer exactly.
func (ui *playerLayoutUI) dockSlot(id string, slot bloom.SlotNode) bloom.SlotNode {
	slot = slot.ID("slot-" + id)
	if ui.reduced || ui.drag == playerLayoutResize {
		return slot
	}
	return slot.Animate(anim.Spring(24, 1))
}

func (ui *playerLayoutUI) framedPane(m *playerModel, pane string) bloom.Child {
	return bloom.Box(playerFrameStyle(ui.paneActive(pane)), ui.paneView(m, pane)).ID("pane-" + pane)
}

func (ui *playerLayoutUI) paneView(m *playerModel, pane string) bloom.Child {
	var content string
	switch pane {
	case playerPaneSources:
		return ui.sourcesView(m)
	case playerPaneDiscover:
		if ui.discovery != nil {
			return ui.discoveryView(m)
		}
		content = "Radio · Podcasts · UPnP\n\n/ search"
	case playerPaneDetails:
		if ui.discovery != nil {
			content = ui.discoveryDetails()
		} else {
			content = "Select a result to inspect details"
		}
	case ModeQueue:
		if ui.queue != nil {
			return ui.queueView(m)
		}
		content = "Speaker queue\n\nQ: open queue"
	}
	return bloom.Column(
		bloom.Fixed(1, ui.title(m, pane)),
		bloom.Fill(bloom.Text(content).ID(pane).Focusable().On(on.Click(func() tea.Cmd {
			ui.pane = pane
			return nil
		}))),
	)
}
