// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hilli/go-kef-w2/kefw2"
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

	// The active input's live profile wins over its stale stored copy, and
	// inputs sharing its profile ID report it too: the speaker stores the
	// live EQ for them when switching away.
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
	}{"M": {"wifi", 2}, "T": {"tv", 2}} {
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

const physicalSourcePath = "settings:/kef/play/physicalSource"

func setFixtureSource(f *cliFixture, source string) {
	f.data[physicalSourcePath] = `[{"type":"kefPhysicalSource","kefPhysicalSource":"` + source + `"}]`
}

func TestEQProfileBackupRereadsWhenInputChanges(t *testing.T) {
	// wifi stores a profile with its own ID, so it does not follow the live EQ
	// once tv is active.
	rows := defaultInputEQRows()
	rows["wifi"] = inputEQProfileJSON("Other", "o-id", 1)
	f, home, config := newInputEQFixture(t, rows)
	// Switch from wifi to tv right after the first live-profile read.
	switched := false
	f.onRequest = func(f *cliFixture, r *http.Request) {
		if !switched && r.URL.Query().Get("path") == "kef:eqProfile/v2" {
			switched = true
			setFixtureSource(f, "tv")
		}
	}
	backup := filepath.Join(home, "eq-backup.json")
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "backup", backup, "--json")
	settingsData(t, stdout, stderr, err, false)
	saved, err := readEQInputsBackup(backup)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ActiveSource != "tv" {
		t.Errorf("active source = %q, want tv", saved.ActiveSource)
	}
	for _, input := range saved.Inputs {
		var profile kefw2.EQProfileV2
		_ = json.Unmarshal(input.Profile, &profile)
		// The live profile (treble 2) belongs to tv now; wifi keeps its stored row.
		want := map[string]float32{"tv": 2, "wifi": 1, "usb": 0}[input.Source]
		if profile.TrebleAmount != want {
			t.Errorf("%s treble = %v, want %v", input.Source, profile.TrebleAmount, want)
		}
	}

	f.mu.Lock()
	f.onRequest = func(f *cliFixture, r *http.Request) {
		if r.URL.Query().Get("path") == "kef:eqProfile/v2" {
			if strings.Contains(f.data[physicalSourcePath], `"tv"`) {
				setFixtureSource(f, "wifi")
			} else {
				setFixtureSource(f, "tv")
			}
		}
	}
	f.mu.Unlock()
	_, stderr, err = runCLI(t, home, config, "config", "eq_profile", "backup", backup, "--force", "--json")
	if err == nil || !strings.Contains(stderr, "input changed") {
		t.Errorf("backup with a constantly changing input: err = %v, stderr = %q", err, stderr)
	}
}

func TestEQProfileRestoreStopsWhenInputChanges(t *testing.T) {
	f, home, config := newInputEQFixture(t, defaultInputEQRows())
	backup := filepath.Join(home, "eq-backup.json")
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "backup", backup, "--json")
	settingsData(t, stdout, stderr, err, false)

	rows := defaultInputEQRows()
	rows["usb"] = inputEQProfileJSON("", "", 1)
	f.mu.Lock()
	f.rows["settings:/kef/dedicatedEqProfiles"] = newInputEQRowsJSON(rows)
	f.data["kef:eqProfile/v2"] = `[{"type":"kefEqProfileV2","kefEqProfileV2":` + inputEQProfileJSON("Music", "m-id", 3) + `}]`
	// Source reads: start and end of the planning read, then one check before
	// each write (usb, then wifi). Switch to tv before the wifi check.
	sourceReads := 0
	f.onRequest = func(f *cliFixture, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Query().Get("path") == physicalSourcePath {
			if sourceReads++; sourceReads == 4 {
				setFixtureSource(f, "tv")
			}
		}
	}
	f.mu.Unlock()

	_, stderr, err = runCLI(t, home, config, "config", "eq_profile", "restore", backup, "--json")
	if err == nil || !strings.Contains(stderr, "already restored: usb") || !strings.Contains(stderr, "from wifi to tv") {
		t.Fatalf("err = %v, stderr = %q", err, stderr)
	}
	posts := f.postRequests()
	if len(posts) != 1 || posts[0].Path != "settings:/kef/dedicatedEqProfiles/usb" {
		t.Errorf("writes = %+v, want only the usb row before the input changed", posts)
	}
}

func TestEQProfileRefusesWritesOverriddenByLiveProfile(t *testing.T) {
	// wifi is active with the live profile Music (m-id, treble 2).
	f, home, config := newInputEQFixture(t, defaultInputEQRows())
	doc := savedEQProfile{Version: eqProfileDocumentVersion, Name: "Old Music", CapturedAt: sampleEQProfileTime(),
		ProfileName: "Music", Profile: json.RawMessage(inputEQProfileJSON("Music", "m-id", 0))}
	if err := writeSavedEQProfile(doc, false); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := runCLI(t, home, config, "config", "eq_profile", "load", "Old Music", "--source", "usb", "--json")
	if err == nil || !strings.Contains(stderr, "overwrite usb with the live EQ") {
		t.Errorf("load: err = %v, stderr = %q", err, stderr)
	}

	backupPath := filepath.Join(home, "eq-backup.json")
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "backup", backupPath, "--json")
	settingsData(t, stdout, stderr, err, false)
	backup, err := readEQInputsBackup(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	editBackup := func(trebles map[string]float64) {
		t.Helper()
		for i, input := range backup.Inputs {
			if treble, ok := trebles[input.Source]; ok {
				backup.Inputs[i].ProfileName = "Music"
				backup.Inputs[i].Profile = json.RawMessage(inputEQProfileJSON("Music", "m-id", treble))
			}
		}
		data, err := json.Marshal(backup)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(backupPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	editBackup(map[string]float64{"tv": 0})
	_, stderr, err = runCLI(t, home, config, "config", "eq_profile", "restore", backupPath, "--source", "tv", "--json")
	if err == nil || !strings.Contains(stderr, "overwrite tv with the live EQ") {
		t.Errorf("restore --source tv: err = %v, stderr = %q", err, stderr)
	}
	if posts := f.postRequests(); len(posts) != 0 {
		t.Fatalf("refused writes reached the speaker: %+v", posts)
	}

	// Restoring the active input too makes its backup profile the live one,
	// so inputs sharing it with the same settings are fine.
	editBackup(map[string]float64{"tv": 5, "wifi": 5})
	stdout, stderr, err = runCLI(t, home, config, "config", "eq_profile", "restore", backupPath, "--json")
	settingsData(t, stdout, stderr, err, false)
	if posts := f.postRequests(); len(posts) != 2 {
		t.Errorf("restore writes = %+v, want tv row and live wifi profile", posts)
	}
}

func TestEQProfileRestoreWritesInputLeavingTheLiveProfile(t *testing.T) {
	// wifi is live with Music (m-id, treble 2); tv stores an older Music copy
	// (treble 1), which is reported as the live EQ while it shares the ID.
	rows := defaultInputEQRows()
	rows["tv"] = inputEQProfileJSON("Music", "m-id", 1)
	f, home, config := newInputEQFixture(t, rows)
	backupPath := filepath.Join(home, "eq-backup.json")
	stdout, stderr, err := runCLI(t, home, config, "config", "eq_profile", "backup", backupPath, "--json")
	settingsData(t, stdout, stderr, err, false)
	backup, err := readEQInputsBackup(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	// Restore tv as Music treble 2 and give wifi another profile. tv then no
	// longer follows the live EQ, so its stored treble 1 must be replaced.
	for i, input := range backup.Inputs {
		if input.Source == "wifi" {
			backup.Inputs[i].ProfileName = "Other"
			backup.Inputs[i].Profile = json.RawMessage(inputEQProfileJSON("Other", "o-id", 3))
		}
	}
	data, err := json.Marshal(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backupPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err = runCLI(t, home, config, "config", "eq_profile", "restore", backupPath, "--json")
	settingsData(t, stdout, stderr, err, false)
	posts := f.postRequests()
	paths := make([]string, 0, len(posts))
	for _, post := range posts {
		paths = append(paths, post.Path)
	}
	if !slices.Contains(paths, "settings:/kef/dedicatedEqProfiles/tv") || !slices.Contains(paths, "kef:eqProfile/v2") {
		t.Errorf("restore writes = %v, want the tv row and the live wifi profile", paths)
	}
}
