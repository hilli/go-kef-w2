// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package kefw2

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Rows as returned by an LS60 for settings:/kef/dsp/v2 (trimmed).
var eqSettingRows = map[string]string{
	"trebleAmount": `{"path":"settings:/kef/dsp/v2/trebleAmount","title":"Treble Amount","valueUnit":"dB",` +
		`"modifiable":true,"value":{"double_":2,"type":"double_"},"defaultValue":{"double_":0,"type":"double_"},` +
		`"descriptor":{"range":{"min":-3,"max":3,"step":0.25},"format":"range"}}`,
	"subwooferCount": `{"path":"settings:/kef/dsp/v2/subwooferCount","modifiable":true,` +
		`"value":{"type":"i32_","i32_":1},"descriptor":{"range":{"min":0,"max":2,"step":1},"format":"range"}}`,
	"subwooferOut": `{"path":"settings:/kef/dsp/v2/subwooferOut","modifiable":true,` +
		`"value":{"bool_":true,"type":"bool_"},"descriptor":{"format":"boolean"}}`,
	"bassExtension": `{"path":"settings:/kef/dsp/v2/bassExtension","modifiable":true,` +
		`"value":{"string_":"extra","type":"string_"},` +
		`"descriptor":{"stringList":["standard","extra","less"],"format":"stringList"}}`,
	"isCalibrated": `{"path":"settings:/kef/dsp/v2/isCalibrated","modifiable":false,` +
		`"value":{"bool_":false,"type":"bool_"}}`,
	"supportedDspValues": `{"path":"settings:/kef/dsp/v2/supportedDspValues",` +
		`"value":{"dspValues":[{"name":"balance","hostlinkId":1}],"type":"dspValues"}}`,
}

var eqSettingOrder = []string{"bassExtension", "isCalibrated", "subwooferCount", "subwooferOut", "supportedDspValues", "trebleAmount"}

// eqSettingsServer serves eqSettingRows and records setData bodies.
func eqSettingsServer(t *testing.T, writes *[]string) *KEFSpeaker {
	t.Helper()
	server := mockSpeakerServer(t, map[string]http.HandlerFunc{
		"/api/getRows": func(w http.ResponseWriter, _ *http.Request) {
			rows := make([]string, 0, len(eqSettingOrder))
			for _, name := range eqSettingOrder {
				rows = append(rows, eqSettingRows[name])
			}
			_, _ = io.WriteString(w, `{"rowsCount":6,"rows":[`+strings.Join(rows, ",")+`]}`)
		},
		"/api/getData": func(w http.ResponseWriter, r *http.Request) {
			name := strings.TrimPrefix(r.URL.Query().Get("path"), pathEQSettings+"/")
			if r.URL.Query().Get("roles") != "@all" || eqSettingRows[name] == "" {
				http.Error(w, `{"error":"invalidPath"}`, http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, eqSettingRows[name])
		},
		"/api/setData": func(_ http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			*writes = append(*writes, string(body))
		},
	})
	t.Cleanup(server.Close)
	return &KEFSpeaker{IPAddress: extractIPFromURL(server.URL)}
}

func TestGetEQSettings(t *testing.T) {
	var writes []string
	speaker := eqSettingsServer(t, &writes)
	settings, err := speaker.GetEQSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(settings) != 5 {
		t.Fatalf("got %d settings, want 5 (dspValues entry skipped): %+v", len(settings), settings)
	}
	byName := map[string]EQSetting{}
	for _, setting := range settings {
		byName[setting.Name] = setting
	}
	treble := byName["trebleAmount"]
	if treble.Value != 2.0 || treble.Default != 0.0 || treble.Unit != "dB" || treble.Range == nil || treble.Range.Step != 0.25 {
		t.Errorf("trebleAmount = %+v", treble)
	}
	if byName["subwooferCount"].Value != 1 || byName["subwooferOut"].Value != true {
		t.Errorf("typed values = %+v / %+v", byName["subwooferCount"], byName["subwooferOut"])
	}
	if got := byName["bassExtension"].Options; len(got) != 3 {
		t.Errorf("bassExtension options = %v", got)
	}
}

func TestSetEQSetting(t *testing.T) {
	tests := []struct {
		name, field string
		value       any
		wantBody    string // empty means the write must be rejected
	}{
		{"double", "trebleAmount", 1.25, `{"double_":1.25,"type":"double_"}`},
		{"int as double", "trebleAmount", -3, `{"double_":-3,"type":"double_"}`},
		{"whole float as int", "subwooferCount", 2.0, `{"i32_":2,"type":"i32_"}`},
		{"bool", "subwooferOut", false, `{"bool_":false,"type":"bool_"}`},
		{"option", "bassExtension", "less", `{"string_":"less","type":"string_"}`},
		{"above range", "trebleAmount", 3.25, ""},
		{"off step", "trebleAmount", 1.1, ""},
		{"fraction for int", "subwooferCount", 1.5, ""},
		{"wrong type", "subwooferOut", "off", ""},
		{"unknown option", "bassExtension", "more", ""},
		{"read-only", "isCalibrated", true, ""},
		{"unsupported type", "supportedDspValues", "x", ""},
		{"unknown setting", "nope", 1, ""},
		{"path injection", "../eqProfile", 1, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var writes []string
			speaker := eqSettingsServer(t, &writes)
			err := speaker.SetEQSetting(context.Background(), tt.field, tt.value)
			if tt.wantBody == "" {
				if err == nil || len(writes) != 0 {
					t.Fatalf("err = %v, writes = %v; want rejection without writing", err, writes)
				}
				return
			}
			if err != nil || len(writes) != 1 {
				t.Fatalf("err = %v, writes = %v", err, writes)
			}
			var request struct {
				Path  string          `json:"path"`
				Value json.RawMessage `json:"value"`
			}
			if err := json.Unmarshal([]byte(writes[0]), &request); err != nil {
				t.Fatal(err)
			}
			if request.Path != pathEQSettings+"/"+tt.field || string(request.Value) != tt.wantBody {
				t.Errorf("wrote %s = %s, want %s", request.Path, request.Value, tt.wantBody)
			}
		})
	}
}

func TestSetEQSettings_ValidatesBeforeWriting(t *testing.T) {
	var writes []string
	speaker := eqSettingsServer(t, &writes)
	err := speaker.SetEQSettings(context.Background(), map[string]any{"subwooferOut": false, "trebleAmount": 9.0})
	if err == nil || len(writes) != 0 {
		t.Fatalf("err = %v, writes = %v; want no writes when any value is invalid", err, writes)
	}

	err = speaker.SetEQSettings(context.Background(), map[string]any{"trebleAmount": 0.5, "subwooferCount": 0, "subwooferOut": false})
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(writes))
	for _, body := range writes {
		var request struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal([]byte(body), &request)
		paths = append(paths, strings.TrimPrefix(request.Path, pathEQSettings+"/"))
	}
	if strings.Join(paths, ",") != "subwooferCount,subwooferOut,trebleAmount" {
		t.Errorf("write order = %v, want name order", paths)
	}
}
