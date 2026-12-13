// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func inputEQProfileJSON(name, id string, treble float64) string {
	return fmt.Sprintf(`{"audioPolarity":"normal","balance":0,"bassExtension":"standard","deskMode":false,`+
		`"deskModeSetting":-3,"highPassMode":false,"highPassModeFreq":95,"isExpertMode":false,"isKW1":false,`+
		`"phaseCorrection":true,"profileId":%q,"profileName":%q,"subEnableStereo":false,"subOutLPFreq":80,`+
		`"subwooferCount":0,"subwooferGain":0,"subwooferOut":true,"subwooferPolarity":"normal",`+
		`"subwooferPreset":"custom","trebleAmount":%v,"wallMode":false,"wallModeSetting":-3}`, id, name, treble)
}

// newInputEQFixture serves a speaker on wifi whose stored wifi row is stale
// (treble 1) compared to the live profile (treble 2).
func newInputEQFixture(t *testing.T, rows map[string]string) (*cliFixture, string, string) {
	t.Helper()
	home := setEQProfilesConfigHome(t)
	f, speaker := newCLIFixture(t)
	f.data["kef:eqProfile/v2"] = `[{"type":"kefEqProfileV2","kefEqProfileV2":` + inputEQProfileJSON("Music", "m-id", 2) + `}]`
	f.rows["settings:/kef/dedicatedEqProfiles"] = newInputEQRowsJSON(rows)
	return f, home, writeCLIConfig(t, home, speaker)
}

func defaultInputEQRows() map[string]string {
	return map[string]string{
		"tv":   inputEQProfileJSON("Cinema", "c-id", 0),
		"usb":  inputEQProfileJSON("", "", 0),
		"wifi": inputEQProfileJSON("Music", "m-id", 1),
	}
}

func TestEQProfileSaveSelectsInputProfile(t *testing.T) {
	rows := defaultInputEQRows()
	rows["tv"] = inputEQProfileJSON("Music", "m-id", 1)
	f, home, config := newInputEQFixture(t, rows)

	// The active input's live profile wins over its stale stored copy and
	// over other inputs that store the same profile.
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "save", "M", "--profile", "music", "--json")
	settingsData(t, stdout, stderr, err, false)
	stdout, stderr, err = runCLI(t, home, config, "config", "eq_profile", "save", "T", "--source", "tv", "--json")
	settingsData(t, stdout, stderr, err, false)
	if posts := f.postRequests(); len(posts) != 0 {
		t.Fatalf("saving changed speaker state: %+v", posts)
	}
	for name, want := range map[string]struct {
		source string
		treble float64
	}{"M": {"wifi", 2}, "T": {"tv", 1}} {
		doc, err := readSavedEQProfile(name)
		if err != nil {
			t.Fatal(err)
		}
		var profile struct{ TrebleAmount float64 }
		if err := json.Unmarshal(doc.Profile, &profile); err != nil {
			t.Fatal(err)
		}
		if doc.Source != want.source || profile.TrebleAmount != want.treble {
			t.Errorf("%s saved source %q treble %v, want %+v", name, doc.Source, profile.TrebleAmount, want)
		}
	}
}

func TestEQProfileSaveRejectsAmbiguousOrUnknownProfile(t *testing.T) {
	rows := defaultInputEQRows()
	rows["tv"] = inputEQProfileJSON("Music", "other-id", 0)
	_, home, config := newInputEQFixture(t, rows)
	for _, args := range [][]string{
		{"--profile", "Music"},
		{"--profile", "Missing"},
		{"--source", "optical"},
		{"--source", "tv", "--profile", "Cinema"},
	} {
		_, stderr, err := runCLI(t, home, config, append([]string{"config", "eq_profile", "save", "X", "--json"}, args...)...)
		if err == nil {
			t.Errorf("save %v succeeded, want error", args)
		}
		if strings.TrimSpace(stderr) == "" {
			t.Errorf("save %v: no diagnostic", args)
		}
	}
}

func TestEQProfileLoadToInput(t *testing.T) {
	f, home, config := newInputEQFixture(t, defaultInputEQRows())
	doc := savedEQProfile{Version: eqProfileDocumentVersion, Name: "Cinema", CapturedAt: sampleEQProfileTime(),
		ProfileName: "Cinema", Profile: json.RawMessage(inputEQProfileJSON("Cinema", "c-id", 0))}
	if err := writeSavedEQProfile(doc, false); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		source, path string
		live         bool
	}{
		{"usb", "settings:/kef/dedicatedEqProfiles/usb", false},
		{"wifi", "kef:eqProfile/v2", true},
	} {
		before := len(f.postRequests())
		stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "load", "Cinema", "--source", tc.source, "--json")
		data := settingsData(t, stdout, stderr, err, false)
		if data["source"] != tc.source || data["live"] != tc.live {
			t.Errorf("load to %s: %v", tc.source, data)
		}
		posts := f.postRequests()[before:]
		if len(posts) != 1 || posts[0].Path != tc.path {
			t.Errorf("load to %s wrote %+v, want %s", tc.source, posts, tc.path)
		}
	}
}

func TestEQProfileBackupRestore(t *testing.T) {
	f, home, config := newInputEQFixture(t, defaultInputEQRows())
	backup := filepath.Join(home, "eq-backup.json")
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "backup", backup, "--json")
	settingsData(t, stdout, stderr, err, false)

	// Change the speaker: the live wifi profile differs from the backup, tv
	// is unchanged, and usb is no longer available.
	rows := defaultInputEQRows()
	delete(rows, "usb")
	f.mu.Lock()
	f.rows["settings:/kef/dedicatedEqProfiles"] = newInputEQRowsJSON(rows)
	f.data["kef:eqProfile/v2"] = `[{"type":"kefEqProfileV2","kefEqProfileV2":` + inputEQProfileJSON("Music", "m-id", 3) + `}]`
	f.mu.Unlock()

	stdout, stderr, err = runCLI(t, home, config, "config", "eq_profile", "restore", backup, "--dry-run", "--json")
	data := settingsData(t, stdout, stderr, err, false)
	if data["accepted"] != false || len(f.postRequests()) != 0 {
		t.Fatalf("dry run changed speaker state: %v %+v", data, f.postRequests())
	}

	stdout, stderr, err = runCLI(t, home, config, "config", "eq_profile", "restore", backup, "--dry-run",
		"--source", "tv", "--json")
	data = settingsData(t, stdout, stderr, err, false)
	if items, _ := data["items"].([]any); len(items) != 1 {
		t.Fatalf("restore --source tv selected %v", data["items"])
	}

	stdout, stderr, err = runCLI(t, home, config, "config", "eq_profile", "restore", backup, "--json")
	data = settingsData(t, stdout, stderr, err, false)
	items, _ := data["items"].([]any)
	statuses := map[string]string{}
	for _, item := range items {
		entry, _ := item.(map[string]any)
		source, _ := entry["source"].(string)
		statuses[source], _ = entry["status"].(string)
	}
	if statuses["tv"] != "unchanged" || statuses["wifi"] != "restored" || statuses["usb"] != "unavailable" {
		t.Fatalf("restore statuses: %v", statuses)
	}
	posts := f.postRequests()
	if len(posts) != 1 || posts[0].Path != "kef:eqProfile/v2" {
		t.Fatalf("restore writes: %+v", posts)
	}

	if err := os.WriteFile(backup, []byte(`{"version":1,"kind":"other","inputs":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, home, config, "config", "eq_profile", "restore", backup, "--json"); err == nil {
		t.Error("restore accepted a file that is not an EQ inputs backup")
	}
}

func newInputEQRowsJSON(rows map[string]string) string {
	var items []string
	for _, source := range []string{"tv", "usb", "wifi"} {
		if profile, ok := rows[source]; ok {
			items = append(items, fmt.Sprintf(`{"path":"settings:/kef/dedicatedEqProfiles/%s",`+
				`"value":{"type":"kefEqProfileV2","kefEqProfileV2":%s}}`, source, profile))
		}
	}
	return fmt.Sprintf(`{"rowsCount":%d,"rows":[%s]}`, len(items), strings.Join(items, ","))
}
