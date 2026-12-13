// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/hilli/go-kef-w2/kefw2"
)

type playerEQHTTPFixture struct {
	mu     sync.Mutex
	treble float64
	phase  bool
	writes map[string]map[string]any
}

func (f *playerEQHTTPFixture) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/api/getData":
		switch r.URL.Query().Get("path") {
		case "settings:/kef/play/physicalSource":
			_, _ = io.WriteString(w, `[{"type":"kefPhysicalSource","kefPhysicalSource":"wifi"}]`)
		case "settings:/kef/host/speakerStatus":
			_, _ = io.WriteString(w, `[{"type":"kefSpeakerStatus","kefSpeakerStatus":"powerOn"}]`)
		default:
			http.Error(w, "unexpected getData path", http.StatusBadRequest)
		}
	case "/api/getRows":
		if r.URL.Query().Get("path") != "settings:/kef/dsp/v2" || r.URL.Query().Get("roles") != "@all" {
			http.Error(w, "expected EQ descriptors", http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, `{"rowsCount":3,"rows":[
				{"path":"settings:/kef/dsp/v2/trebleAmount","modifiable":true,
				"value":{"type":"double_","double_":%g},"valueUnit":"dB",
				"descriptor":{"range":{"min":-3,"max":3,"step":0.25},"format":"range"}},
				{"path":"settings:/kef/dsp/v2/phaseCorrection","modifiable":true,
				"value":{"type":"bool_","bool_":%t},"descriptor":{"format":"boolean"}},
				{"path":"settings:/kef/dsp/v2/profileId","modifiable":true,
				"value":{"type":"string_","string_":"do-not-overwrite"}}
			]}`, f.treble, f.phase)
	case "/api/setData":
		var body struct {
			Path  string         `json:"path"`
			Value map[string]any `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch body.Path {
		case "settings:/kef/dsp/v2/trebleAmount":
			value, ok := body.Value["double_"].(float64)
			if !ok || body.Value["type"] != "double_" {
				http.Error(w, "expected typed double", http.StatusBadRequest)
				return
			}
			f.treble = value
		case "settings:/kef/dsp/v2/phaseCorrection":
			value, ok := body.Value["bool_"].(bool)
			if !ok || body.Value["type"] != "bool_" {
				http.Error(w, "expected typed boolean", http.StatusBadRequest)
				return
			}
			f.phase = value
		default:
			http.Error(w, "unexpected EQ or playback write", http.StatusBadRequest)
			return
		}
		f.writes[body.Path] = body.Value
	default:
		http.NotFound(w, r)
	}
}

func TestPlayerEQSpeakerHTTPIntegration(t *testing.T) {
	f := &playerEQHTTPFixture{writes: make(map[string]map[string]any)}
	server := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	defer server.Close()
	m, _ := playerEQTestModel(t, playerListeningDesk)
	m.ui.eq.factory = func(playerSpeaker) playerEQClient {
		return &kefw2.KEFSpeaker{IPAddress: strings.TrimPrefix(server.URL, "http://")}
	}
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'E', Text: "E"})
	if m.ui.eq.err != nil || len(m.ui.eq.rows) != 2 || len(f.writes) != 0 {
		t.Fatalf("HTTP load: %v, rows %+v, writes %+v", m.ui.eq.err, m.ui.eq.rows, f.writes)
	}
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	playerEQTestKey(t, m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	f.mu.Lock()
	defer f.mu.Unlock()
	want := map[string]map[string]any{
		"settings:/kef/dsp/v2/trebleAmount":    {"type": "double_", "double_": .25},
		"settings:/kef/dsp/v2/phaseCorrection": {"type": "bool_", "bool_": true},
	}
	if m.ui.eq.err != nil || m.ui.eq.note != "Applied and confirmed." || !reflect.DeepEqual(f.writes, want) {
		t.Fatalf("HTTP Apply: %v / %s / %+v", m.ui.eq.err, m.ui.eq.note, f.writes)
	}
}
