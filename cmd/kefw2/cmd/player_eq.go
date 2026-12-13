// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/hilli/go-kef-w2/kefw2"
)

type playerEQClient interface {
	Source(context.Context) (kefw2.Source, error)
	SpeakerState(context.Context) (kefw2.SpeakerStatus, error)
	GetEQSettings(context.Context) ([]kefw2.EQSetting, error)
	SetEQSettings(context.Context, map[string]any) error
}

const (
	playerEQDesk   = "deskMode"
	playerEQWall   = "wallMode"
	playerEQSub    = "subwooferOut"
	playerEQBool   = "bool_"
	playerEQString = "string_"
	playerEQDouble = "double_"
	playerEQInt    = "i32_"
	playerEQSpace  = "space"
)

var playerEQFields = []struct{ name, label, parent string }{
	{"trebleAmount", "Treble", ""},
	{"bassExtension", "Bass extension", ""},
	{"balance", "Balance", ""},
	{playerEQDesk, "Desk compensation", ""},
	{"deskModeSetting", "Desk level", playerEQDesk},
	{playerEQWall, "Wall compensation", ""},
	{"wallModeSetting", "Wall level", playerEQWall},
	{"phaseCorrection", "Phase correction", ""},
	{playerEQSub, "Subwoofer output", ""},
	{"subwooferGain", "Subwoofer gain", playerEQSub},
}

type playerEQRequest struct {
	generation, epoch uint64
	apply             bool
}

type playerEQResult struct {
	generation, epoch uint64
	target            playerSpeaker
	source            kefw2.Source
	rows              []kefw2.EQSetting
	apply, sent       bool
	err               error
}

type playerEQWorker struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type playerEQUI struct {
	opened, busy, reload bool
	suspended            bool
	generation, epoch    uint64
	source               kefw2.Source
	target               playerSpeaker
	rows                 []kefw2.EQSetting
	draft                map[string]any
	index                int
	err                  error
	note                 string
	cancel               context.CancelFunc
	workers              []*playerEQWorker
	factory              func(playerSpeaker) playerEQClient
}

func newPlayerEQUI() *playerEQUI {
	return &playerEQUI{factory: func(target playerSpeaker) playerEQClient { return target.newSpeaker() }}
}

func (e *playerEQUI) extension() playerExtension {
	return playerExtension{update: e.update, reset: func(m *playerModel) {
		m.ui.closeEQ()
		e.suspended = false
	}, stop: func(*playerModel) []<-chan struct{} {
		done := make([]<-chan struct{}, 0, len(e.workers))
		for _, worker := range e.workers {
			worker.cancel()
			done = append(done, worker.done)
		}
		return done
	}}
}

func playerEQReady(m *playerModel) bool {
	return m.target != nil && m.session != nil && m.session.context().Err() == nil &&
		m.connection == playerReady && m.readErr == nil && m.snapshot != nil &&
		m.snapshot.Data.Power == kefw2.SpeakerStatusOn &&
		m.snapshot.Data.Source != "" && m.snapshot.Data.Source != kefw2.SourceStandby
}

func (e *playerEQUI) update(m *playerModel, message tea.Msg) (tea.Cmd, bool) {
	switch msg := message.(type) {
	case playerEQRequest:
		if !e.opened || msg.generation != m.generation || msg.epoch != e.epoch || e.busy {
			return nil, true
		}
		return e.start(m, msg.apply), true
	case playerEQResult:
		return e.accept(m, msg), true
	case watchUpdate:
		switch msg.kind {
		case watchSnapshotUpdate:
			e.suspended = msg.err != nil
		case playerStatusUnavailableUpdate, playerEventConnectionUpdate:
			if msg.err != nil {
				e.suspended = true
			}
		}
		e.reconcile(m)
	case playerSessionStoppedMsg, playerSessionFailure:
		e.suspended = true
		e.reconcile(m)
	}
	return nil, false
}

func (e *playerEQUI) reconcile(m *playerModel) {
	if !e.opened || (!e.suspended && playerEQReady(m) && (e.source == "" || e.source == m.snapshot.Data.Source)) {
		return
	}
	if e.cancel != nil {
		e.cancel()
	}
	e.epoch++
	e.busy, e.reload = false, true
	e.err = errors.New("speaker or input changed, or status is stale; reload before editing EQ")
}

func (e *playerEQUI) prune() {
	e.workers = slices.DeleteFunc(e.workers, func(worker *playerEQWorker) bool {
		select {
		case <-worker.done:
			return true
		default:
			return false
		}
	})
}

func (e *playerEQUI) start(m *playerModel, apply bool) tea.Cmd {
	e.prune()
	if e.suspended || !playerEQReady(m) {
		e.err, e.reload = errors.New("waiting for fresh status from a powered-on speaker"), true
		return nil
	}
	if len(e.workers) >= 2 {
		e.err = errors.New("previous EQ requests are still stopping; reload shortly")
		return nil
	}
	changes := e.changes()
	if apply && (e.reload || len(changes) == 0) {
		return nil
	}
	var ticket *playerMutationTicket
	if apply {
		if m.mutations == nil {
			e.err = errors.New("speaker mutation coordinator is unavailable")
			return nil
		}
		ticket = m.mutations.reserve()
	}
	e.epoch++
	e.generation, e.target = m.generation, *m.target
	if !apply {
		e.source = m.snapshot.Data.Source
	}
	e.busy, e.err, e.note = true, nil, ""
	ctx, cancel := context.WithCancel(m.session.context())
	e.cancel = cancel
	worker := &playerEQWorker{cancel: cancel, done: make(chan struct{})}
	e.workers = append(e.workers, worker)
	result := playerEQResult{generation: m.generation, epoch: e.epoch, target: e.target, source: e.source, apply: apply}
	baseline, factory := slices.Clone(e.rows), e.factory
	messages := make(chan tea.Msg, 1)
	go func() {
		defer close(worker.done)
		defer cancel()
		if ticket != nil {
			defer ticket.release()
			if result.err = ticket.wait(ctx); result.err != nil {
				messages <- result
				return
			}
		}
		client := factory(result.target)
		if apply {
			result.rows, result.sent, result.err = playerEQApply(ctx, client, result.source, baseline, changes)
		} else {
			result.rows, result.err = playerEQRead(ctx, client, result.source)
		}
		messages <- result
	}()
	return func() tea.Msg { return <-messages }
}

func (e *playerEQUI) accept(m *playerModel, result playerEQResult) tea.Cmd {
	current := e.opened && e.generation == result.generation && m.generation == result.generation &&
		e.epoch == result.epoch && e.source == result.source
	if !current {
		if result.sent {
			return playerMessage(playerNoticeMsg{target: result.target, action: "apply EQ (" + string(result.source) + ")",
				err: errors.New("EQ may have changed before the dialog or speaker session closed; review before retrying")})
		}
		return nil
	}
	e.busy = false
	e.err = result.err
	if result.err != nil {
		e.reload = true
		if result.sent {
			e.err = fmt.Errorf("EQ may be partly applied; reload to review before retrying: %w", result.err)
		}
		return nil
	}
	e.rows = nil
	for _, field := range playerEQFields {
		for _, row := range result.rows {
			if row.Name == field.name {
				e.rows = append(e.rows, row)
			}
		}
	}
	e.draft, e.reload = make(map[string]any), false
	e.index = min(e.index, len(e.rows))
	m.ui.focus.Set(e.focusID())
	e.note = "Edits stay local until Apply."
	if result.apply {
		e.note = "Applied and confirmed."
	}
	return nil
}

func playerEQCheckInput(ctx context.Context, client playerEQClient, source kefw2.Source) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := client.Source(ctx)
	if err != nil {
		return fmt.Errorf("reading EQ input: %w", err)
	}
	if current != source {
		return errors.New("active input changed; reload EQ")
	}
	power, err := client.SpeakerState(ctx)
	if err != nil {
		return fmt.Errorf("reading EQ power state: %w", err)
	}
	if power != kefw2.SpeakerStatusOn {
		return errors.New("speaker is not powered on")
	}
	return nil
}

func playerEQRead(ctx context.Context, client playerEQClient, source kefw2.Source) ([]kefw2.EQSetting, error) {
	if err := playerEQCheckInput(ctx, client, source); err != nil {
		return nil, err
	}
	rows, err := client.GetEQSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading EQ settings: %w", err)
	}
	seen := make(map[string]bool)
	for _, row := range rows {
		if seen[row.Name] {
			return nil, fmt.Errorf("speaker returned duplicate EQ setting %q", row.Name)
		}
		seen[row.Name] = true
	}
	if err := playerEQCheckInput(ctx, client, source); err != nil {
		return nil, err
	}
	return rows, nil
}

func playerEQApply(
	ctx context.Context, client playerEQClient, source kefw2.Source, baseline []kefw2.EQSetting, changes map[string]any,
) ([]kefw2.EQSetting, bool, error) {
	rows, err := playerEQRead(ctx, client, source)
	if err != nil {
		return nil, false, err
	}
	for name := range changes {
		old := slices.IndexFunc(baseline, func(row kefw2.EQSetting) bool { return row.Name == name })
		now := slices.IndexFunc(rows, func(row kefw2.EQSetting) bool { return row.Name == name })
		if old < 0 || now < 0 || !reflect.DeepEqual(baseline[old].Value, rows[now].Value) {
			return nil, false, fmt.Errorf("EQ %s changed externally; reload before applying", name)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if err := client.SetEQSettings(ctx, changes); err != nil {
		return nil, true, err
	}
	rows, err = playerEQRead(ctx, client, source)
	if err != nil {
		return nil, true, err
	}
	for name, value := range changes {
		i := slices.IndexFunc(rows, func(row kefw2.EQSetting) bool { return row.Name == name })
		if i < 0 || !reflect.DeepEqual(rows[i].Value, value) {
			return nil, true, fmt.Errorf("speaker did not confirm EQ %s", name)
		}
	}
	return rows, true, nil
}

func (e *playerEQUI) value(row kefw2.EQSetting) any {
	if value, ok := e.draft[row.Name]; ok {
		return value
	}
	return row.Value
}

func (e *playerEQUI) changes() map[string]any {
	changes := make(map[string]any)
	for _, row := range e.rows {
		if value, ok := e.draft[row.Name]; ok && !reflect.DeepEqual(value, row.Value) {
			changes[row.Name] = value
		}
	}
	return changes
}

func playerEQNumber(value any) (float64, bool) {
	switch value := value.(type) {
	case float64:
		return value, !math.IsNaN(value) && !math.IsInf(value, 0)
	case int:
		return float64(value), true
	default:
		return 0, false
	}
}

func (e *playerEQUI) editable(index int) bool {
	if e.busy || e.reload || index < 0 || index >= len(e.rows) || !e.rows[index].Modifiable {
		return false
	}
	row := e.rows[index]
	for _, field := range playerEQFields {
		if field.name == row.Name && field.parent != "" {
			i := slices.IndexFunc(e.rows, func(parent kefw2.EQSetting) bool { return parent.Name == field.parent })
			if i < 0 || e.value(e.rows[i]) != true {
				return false
			}
		}
	}
	switch row.Type {
	case playerEQBool:
		_, ok := e.value(row).(bool)
		return ok
	case playerEQString:
		value, ok := e.value(row).(string)
		return ok && len(row.Options) > 0 && slices.Contains(row.Options, value)
	case playerEQDouble, playerEQInt:
		return playerEQNumericEditable(row, e.value(row))
	}
	return false
}

func playerEQNumericEditable(row kefw2.EQSetting, value any) bool {
	number, ok := playerEQNumber(value)
	r := row.Range
	if !ok || r == nil || !(r.Min < r.Max) || !(r.Step > 0) ||
		math.IsInf(r.Min, 0) || math.IsInf(r.Max, 0) || math.IsInf(r.Step, 0) ||
		number < r.Min || number > r.Max {
		return false
	}
	return row.Type != playerEQInt || (r.Min == math.Trunc(r.Min) &&
		r.Max == math.Trunc(r.Max) && r.Step == math.Trunc(r.Step))
}

func (e *playerEQUI) adjust(index, direction int, fraction *float64) {
	if !e.editable(index) {
		return
	}
	e.index = index
	row := e.rows[index]
	value := e.value(row)
	switch row.Type {
	case playerEQBool:
		value = !value.(bool)
	case playerEQString:
		i := slices.Index(row.Options, value.(string))
		value = row.Options[(i+direction+len(row.Options))%len(row.Options)]
	case playerEQDouble, playerEQInt:
		number, _ := playerEQNumber(value)
		r := row.Range
		next := number + float64(direction)*r.Step
		if fraction != nil {
			next = r.Min + *fraction*(r.Max-r.Min)
		}
		next = max(r.Min, min(r.Max, r.Min+math.Round((next-r.Min)/r.Step)*r.Step))
		value = next
		if row.Type == playerEQInt {
			value = int(math.Round(next))
		}
	}
	e.draft[row.Name] = value
	e.note = "Draft changed; Apply to hear it."
}
