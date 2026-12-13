// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hilli/go-kef-w2/kefw2"
)

func newEQSettingsFixture(t *testing.T) (*cliFixture, string, string) {
	t.Helper()
	f, speaker := newCLIFixture(t)
	f.rows["settings:/kef/dsp/v2"] = `{"rowsCount":5,"rows":[` +
		`{"path":"settings:/kef/dsp/v2/trebleAmount","valueUnit":"dB","modifiable":true,` +
		`"value":{"type":"double_","double_":2},"descriptor":{"range":{"min":-3,"max":3,"step":0.25}}},` +
		`{"path":"settings:/kef/dsp/v2/subwooferCount","modifiable":true,` +
		`"value":{"type":"i32_","i32_":1},"descriptor":{"range":{"min":0,"max":2,"step":1}}},` +
		`{"path":"settings:/kef/dsp/v2/subwooferOut","modifiable":true,"value":{"type":"bool_","bool_":true}},` +
		`{"path":"settings:/kef/dsp/v2/bassExtension","modifiable":true,"value":{"type":"string_","string_":"extra"},` +
		`"descriptor":{"stringList":["standard","extra","less"]}},` +
		`{"path":"settings:/kef/dsp/v2/isCalibrated","modifiable":false,"value":{"type":"bool_","bool_":false}}]}`
	home := t.TempDir()
	return f, home, writeCLIConfig(t, home, speaker)
}

func TestEQProfileGetJSON(t *testing.T) {
	f, home, config := newEQSettingsFixture(t)
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "get", "trebleAmount", "--json")
	data := settingsData(t, stdout, stderr, err, false)
	items, _ := data["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", data)
	}
	item := items[0].(map[string]any)
	if item["name"] != "trebleAmount" || item["value"] != 2.0 || item["unit"] != "dB" {
		t.Errorf("item = %v", item)
	}
	if _, _, err := runCLI(t, home, config, "config", "eq_profile", "get", "treble", "--json"); err == nil {
		t.Error("unknown setting name succeeded")
	}
	stdout, stderr, err = runCLI(t, home, config, "config", "eq_profile", "get", "isCalibrated")
	if err != nil || stderr != "" {
		t.Fatalf("get: %v; stderr=%q", err, stderr)
	}
	if lines := strings.Split(strings.TrimSpace(stdout), "\n"); len(lines) != 2 ||
		strings.Join(strings.Fields(lines[0]), " ") != "SETTING VALUE ALLOWED" ||
		strings.Join(strings.Fields(lines[1]), " ") != "isCalibrated false read-only" {
		t.Errorf("table output = %q", stdout)
	}
	if posts := f.postRequests(); len(posts) != 0 {
		t.Errorf("get wrote to the speaker: %+v", posts)
	}
}

func TestEQProfileSetWritesOnlyChangedSettings(t *testing.T) {
	f, home, config := newEQSettingsFixture(t)
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "set",
		"trebleAmount=1.5", "subwooferCount=0", "subwooferOut=off", "bassExtension=extra", "--json")
	data := settingsData(t, stdout, stderr, err, false)
	if data["action"] != "set_eq_settings" || data["accepted"] != true {
		t.Fatalf("data = %v", data)
	}
	items, _ := data["items"].([]any)
	if len(items) != 3 {
		t.Errorf("items = %v, want the three changed settings", items)
	}

	writes := map[string]string{}
	for _, post := range f.postRequests() {
		writes[strings.TrimPrefix(post.Path, "settings:/kef/dsp/v2/")] = string(*post.Value)
	}
	want := map[string]string{
		"subwooferCount": `{"i32_":0,"type":"i32_"}`,
		"subwooferOut":   `{"bool_":false,"type":"bool_"}`,
		"trebleAmount":   `{"double_":1.5,"type":"double_"}`,
	}
	if !reflect.DeepEqual(writes, want) {
		t.Errorf("writes = %v, want %v", writes, want)
	}
}

func TestEQProfileSetNoChange(t *testing.T) {
	f, home, config := newEQSettingsFixture(t)
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "set", "trebleAmount=2", "--json")
	data := settingsData(t, stdout, stderr, err, false)
	if data["accepted"] != false {
		t.Errorf("data = %v, want accepted:false", data)
	}
	if posts := f.postRequests(); len(posts) != 0 {
		t.Errorf("unchanged value was written: %+v", posts)
	}
}

func TestEQProfileSetRejectsInvalidInput(t *testing.T) {
	for _, args := range [][]string{
		{"trebleAmount=3.5"},
		{"trebleAmount=1.1"},
		{"trebleAmount=loud"},
		{"subwooferCount=1.5"},
		{"subwooferOut=maybe"},
		{"bassExtension=more"},
		{"isCalibrated=false"},
		{"treble=1"},
		{"trebleAmount"},
		{"trebleAmount=1", "trebleAmount=1.5"},
		{"subwooferOut=false", "trebleAmount=9"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f, home, config := newEQSettingsFixture(t)
			cliArgs := append([]string{"config", "eq_profile", "set"}, args...)
			stdout, _, err := runCLI(t, home, config, append(cliArgs, "--json")...)
			if err == nil {
				t.Fatalf("succeeded: %s", stdout)
			}
			if posts := f.postRequests(); len(posts) != 0 {
				t.Errorf("invalid input was written: %+v", posts)
			}
			var response map[string]any
			if json.Unmarshal([]byte(stdout), &response) == nil {
				t.Errorf("failure printed a JSON result: %s", stdout)
			}
		})
	}
}

func TestEQSettingRangeValues(t *testing.T) {
	treble := eqSettingRangeValues(&kefw2.EQSettingRange{Min: -3, Max: 3, Step: 0.25})
	if len(treble) != 25 || treble[0] != "-3" || treble[13] != "0.25" || treble[24] != "3" {
		t.Errorf("treble values = %v", treble)
	}
	if got := eqSettingRangeValues(&kefw2.EQSettingRange{Min: 0, Max: 1.1, Step: 0.3}); !reflect.DeepEqual(got,
		[]string{"0", "0.3", "0.6", "0.9"}) {
		t.Errorf("unaligned range values = %v, want only values within the range", got)
	}
	for _, r := range []*kefw2.EQSettingRange{{Min: 0, Max: 100}, {Min: 0, Max: 1000, Step: 1}} {
		if got := eqSettingRangeValues(r); !reflect.DeepEqual(got, []string{formatEQSettingValue(r.Min), formatEQSettingValue(r.Max)}) {
			t.Errorf("range %+v = %v, want only its bounds", r, got)
		}
	}
}

func TestEQProfileSetNumberErrorShowsRange(t *testing.T) {
	_, home, config := newEQSettingsFixture(t)
	_, stderr, err := runCLI(t, home, config, "config", "eq_profile", "set", "trebleAmount=")
	if err == nil || !strings.Contains(stderr, "a number from -3 to 3 in steps of 0.25") {
		t.Errorf("err = %v, stderr = %q", err, stderr)
	}
}

func TestEQSettingCompletion(t *testing.T) {
	_, home, config := newEQSettingsFixture(t)
	complete := func(args ...string) []string {
		t.Helper()
		stdout, stderr, err := runCLI(t, home, config, append([]string{"__complete", "config", "eq_profile"}, args...)...)
		if err != nil {
			t.Fatalf("completion %v: %v; stderr=%q", args, err, stderr)
		}
		var values []string
		for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
			if !strings.HasPrefix(line, ":") {
				values = append(values, line)
			}
		}
		return values
	}
	// get reads any setting; set only offers settings that can be changed.
	if got := complete("get", ""); !slices.Contains(got, "isCalibrated") || !slices.Contains(got, "trebleAmount") {
		t.Errorf("get completions = %v, want read-only settings included", got)
	}
	if got := complete("set", ""); slices.Contains(got, "isCalibrated=") || !slices.Contains(got, "trebleAmount=") {
		t.Errorf("set completions = %v, want only modifiable settings", got)
	}
	if got := complete("set", "subwooferCount="); !reflect.DeepEqual(got,
		[]string{"subwooferCount=0", "subwooferCount=1", "subwooferCount=2"}) {
		t.Errorf("value completions = %v", got)
	}
}
