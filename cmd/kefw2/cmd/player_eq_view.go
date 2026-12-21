// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"fmt"
	"math"
	"reflect"
	"strings"

	"bloomfx.dev/bloom"
	"bloomfx.dev/bloom/on"
	tea "charm.land/bubbletea/v2"
)

func (ui *playerLayoutUI) openEQ(m *playerModel) {
	if ui.eq == nil || ui.eq.opened {
		return
	}
	ui.closeSettings()
	ui.cancelPointerInteractions()
	ui.search.Blur()
	ui.searchActive = false
	e := ui.eq
	e.epoch++
	e.opened, e.busy, e.reload = true, false, true
	e.rows, e.draft, e.err, e.note = nil, nil, nil, ""
	e.index, e.generation, e.source = 0, m.generation, ""
	e.target = playerSpeaker{}
	if m.target != nil {
		e.target = *m.target
	}
	ui.focus.Push("eq")
	ui.focus.Set("eq-reload")
	ui.send(playerEQRequest{generation: m.generation, epoch: e.epoch})
}

func (ui *playerLayoutUI) closeEQ() {
	if ui.eq == nil || !ui.eq.opened {
		return
	}
	if ui.eq.cancel != nil {
		ui.eq.cancel()
	}
	ui.eq.epoch++
	ui.eq.opened, ui.eq.busy = false, false
	ui.eq.draft = nil
	ui.focus.Pop()
}

func (ui *playerLayoutUI) eqKey(m *playerModel, key tea.KeyPressMsg) bool {
	e := ui.eq
	switch key.String() {
	case KeyCtrlC:
		return false
	case KeyEsc:
		ui.closeEQ()
	case "up", "k", playerLayoutKeyShiftTab:
		e.index = (e.index + len(e.rows) + 2) % (len(e.rows) + 3)
	case playerKeyDown, "j", playerLayoutKeyTab:
		e.index = (e.index + 1) % (len(e.rows) + 3)
	case watchKeyLeft, "h", "-":
		e.adjust(e.index, -1, nil)
	case playerKeyRight, "l", "+", "=":
		e.adjust(e.index, 1, nil)
	case "a", "ctrl+enter":
		ui.send(playerEQRequest{generation: m.generation, epoch: e.epoch, apply: true})
	case "r":
		if !e.busy {
			ui.send(playerEQRequest{generation: m.generation, epoch: e.epoch})
		}
	case KeyEnter, playerEQSpace:
		switch e.index {
		case len(e.rows):
			ui.send(playerEQRequest{generation: m.generation, epoch: e.epoch, apply: true})
		case len(e.rows) + 1:
			if !e.busy {
				ui.send(playerEQRequest{generation: m.generation, epoch: e.epoch})
			}
		case len(e.rows) + 2:
			ui.closeEQ()
		default:
			if e.index < len(e.rows) && (e.rows[e.index].Type == playerEQBool || e.rows[e.index].Type == playerEQString) {
				e.adjust(e.index, 1, nil)
			}
		}
	}
	if e.opened {
		ui.focus.Set(e.focusID())
	}
	return true
}

func (e *playerEQUI) focusID() bloom.ID {
	if e.index < len(e.rows) {
		return bloom.ID("eq-row-" + e.rows[e.index].Name)
	}
	return []bloom.ID{"eq-apply", "eq-reload", "eq-cancel"}[min(2, max(0, e.index-len(e.rows)))]
}

func (ui *playerLayoutUI) eqView(m *playerModel) bloom.Child {
	e := ui.eq
	epoch, generation := e.epoch, m.generation
	message := e.note
	if e.busy {
		message = "Working... Edits apply only when Apply is selected."
	}
	if e.err != nil {
		message = e.err.Error()
	}
	title := fmt.Sprintf("Equalizer / %s / %s", e.target.Name, e.source)
	children := []bloom.Child{
		bloom.Fixed(1, bloom.Text(watchText(title)).Style(playerTitleStyle(true)).Truncate()),
		bloom.Fixed(1, playerHintStyleText("Draft edits; only changed settings are sent on Apply.")),
		bloom.Fixed(1, nil),
	}
	visible := max(1, min(len(e.rows), m.height-11))
	start := min(max(0, e.index-visible+1), max(0, len(e.rows)-visible))
	if len(e.rows) == 0 {
		children = append(children, bloom.Fixed(1, bloom.Text("No supported EQ settings loaded.")))
	}
	for index := start; index < len(e.rows) && index < start+visible; index++ {
		children = append(children, bloom.Fixed(1, ui.eqRow(m, index)))
	}
	children = append(children, bloom.Fill(bloom.Text("")))
	description := ""
	if e.index < len(e.rows) {
		row := e.rows[e.index]
		description = row.Description
		if !e.editable(e.index) && !e.busy && !e.reload {
			description = "Read-only, unsupported, or disabled by its parent setting. " + description
		}
	}
	children = append(children,
		bloom.Fixed(1, playerHintStyleText(watchText(description))),
		bloom.Fixed(1, bloom.Text(watchText(message)).Style(playerHintStyle.Foreground(playerWarningColor)).Truncate().
			ID("eq-status")),
	)
	button := func(id bloom.ID, label string, index int, enabled bool, action func()) bloom.Child {
		return bloom.Fixed(len(label)+3, bloom.Text(label).Style(playerButtonStyle(e.index == index, enabled)).
			ID(id).Focusable().On(on.Click(func() tea.Cmd {
			if e.opened && e.epoch == epoch && m.generation == generation && enabled {
				e.index = index
				action()
			}
			return ui.takeOutbound()
		})))
	}
	children = append(children, bloom.Fixed(1, bloom.Row(
		button("eq-apply", "[a Apply]", len(e.rows), !e.busy && !e.reload && len(e.changes()) > 0, func() {
			ui.send(playerEQRequest{generation: generation, epoch: epoch, apply: true})
		}),
		button("eq-reload", "[r Reload]", len(e.rows)+1, !e.busy, func() {
			ui.send(playerEQRequest{generation: generation, epoch: epoch})
		}),
		button("eq-cancel", "[Cancel]", len(e.rows)+2, true, ui.closeEQ),
	)), bloom.Fixed(1, playerHintStyleText("Arrows/Tab select; Left/Right adjust; Esc closes.")))
	return bloom.Column(children...)
}

func (ui *playerLayoutUI) eqRow(m *playerModel, index int) bloom.Child {
	e := ui.eq
	row := e.rows[index]
	rowID := bloom.ID("eq-row-" + row.Name)
	epoch, generation := e.epoch, m.generation
	enabled := e.editable(index)
	label := row.Title
	for _, field := range playerEQFields {
		if field.name == row.Name {
			label = field.label
		}
	}
	if !reflect.DeepEqual(e.value(row), row.Value) {
		label += " *"
	}
	marker := "  "
	if e.index == index {
		marker = "> "
	}
	selectRow := func() bool {
		if !e.opened || e.epoch != epoch || m.generation != generation {
			return false
		}
		e.index = index
		ui.focus.Set(rowID)
		return true
	}
	button := func(id bloom.ID, text string, direction int) bloom.Child {
		return bloom.Fixed(4, bloom.Text(text).Style(playerButtonStyle(e.index == index, enabled)).
			ID(id).On(on.Click(func() tea.Cmd {
			if selectRow() {
				e.adjust(index, direction, nil)
			}
			return nil
		})))
	}
	labelWidth := max(12, min(22, (m.width-10)/3))
	parts := []bloom.Child{
		bloom.Fixed(labelWidth, bloom.Text(marker+label).Style(playerSelectionStyle(e.index == index, true)).Truncate()),
		button(bloom.ID("eq-minus-"+row.Name), "[-]", -1),
	}
	if row.Type == playerEQDouble || row.Type == playerEQInt {
		width := max(4, min(14, m.width-labelWidth-36))
		number, _ := playerEQNumber(e.value(row))
		filled := 0
		if row.Range != nil && row.Range.Max > row.Range.Min {
			filled = max(0, min(width, int(math.Round((number-row.Range.Min)/(row.Range.Max-row.Range.Min)*float64(width)))))
		}
		setPosition := func(event on.Event) tea.Cmd {
			if selectRow() && event.W > 1 {
				fraction := max(0, min(1, float64(event.X)/float64(event.W-1)))
				e.adjust(index, 0, &fraction)
			}
			return nil
		}
		parts = append(parts, bloom.Fixed(width+1, bloom.Text(strings.Repeat("=", filled)+strings.Repeat("-", width-filled)).
			Style(playerButtonStyle(e.index == index, enabled)).ID(bloom.ID("eq-slider-"+row.Name)).
			On(on.ClickAt(setPosition), on.Drag(setPosition))))
	} else {
		value := fmt.Sprint(e.value(row))
		if row.Type == playerEQBool {
			value = "Off"
			if e.value(row) == true {
				value = "On"
			}
		}
		parts = append(parts, bloom.Fixed(15, bloom.Text(watchText(value)).Style(playerButtonStyle(e.index == index, enabled)).
			Truncate().ID(bloom.ID("eq-value-"+row.Name)).On(on.Click(func() tea.Cmd {
			if selectRow() {
				e.adjust(index, 1, nil)
			}
			return nil
		}))))
	}
	parts = append(parts, button(bloom.ID("eq-plus-"+row.Name), "[+]", 1))
	if row.Type == playerEQDouble || row.Type == playerEQInt {
		parts = append(parts, bloom.Fill(bloom.Text(watchText(fmt.Sprintf("%v %s", e.value(row), row.Unit))).Truncate()))
	}
	return bloom.Row(parts...).ID(rowID).Focusable().On(on.Click(func() tea.Cmd {
		selectRow()
		return nil
	}))
}
