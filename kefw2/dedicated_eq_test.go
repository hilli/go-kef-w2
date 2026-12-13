// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package kefw2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
)

func dedicatedEQRow(source, profileName string) string {
	return fmt.Sprintf(`{"path":"settings:/kef/dedicatedEqProfiles/%s","title":%q,`+
		`"value":{"type":"kefEqProfileV2","kefEqProfileV2":{"profileName":%q,"futureField":1}}}`,
		source, source, profileName)
}

func TestGetDedicatedEQProfilesRaw_Paginates(t *testing.T) {
	rows := []string{dedicatedEQRow("analog", "Music"), dedicatedEQRow("tv", "Cinema"), dedicatedEQRow("wifi", "")}
	server := mockSpeakerServer(t, map[string]http.HandlerFunc{
		"/api/getRows": func(w http.ResponseWriter, r *http.Request) {
			query := r.URL.Query()
			if query.Get("path") != pathDedicatedEQProfiles || query.Get("roles") != "@all" {
				t.Errorf("query = %v", query)
			}
			from, _ := strconv.Atoi(query.Get("from"))
			// Return at most two rows per page to exercise pagination.
			end := min(from+2, len(rows))
			page := "[]"
			if from < end {
				page = "[" + rows[from]
				for _, row := range rows[from+1 : end] {
					page += "," + row
				}
				page += "]"
			}
			_, _ = fmt.Fprintf(w, `{"rowsCount":%d,"rows":%s}`, len(rows), page)
		},
	})
	defer server.Close()

	speaker := &KEFSpeaker{IPAddress: extractIPFromURL(server.URL)}
	profiles, err := speaker.GetDedicatedEQProfilesRaw(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 3 || profiles[1].Source != "tv" {
		t.Fatalf("profiles = %+v", profiles)
	}
	if string(profiles[1].Profile) != `{"profileName":"Cinema","futureField":1}` {
		t.Errorf("profile = %s, want unknown fields preserved", profiles[1].Profile)
	}
}

func TestGetDedicatedEQProfilesRaw_RejectsShortRows(t *testing.T) {
	server := mockSpeakerServer(t, map[string]http.HandlerFunc{
		"/api/getRows": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"rowsCount":2,"rows":[]}`))
		},
	})
	defer server.Close()

	speaker := &KEFSpeaker{IPAddress: extractIPFromURL(server.URL)}
	if _, err := speaker.GetDedicatedEQProfilesRaw(context.Background()); err == nil {
		t.Fatal("expected an error when the speaker returns fewer rows than rowsCount")
	}
}

func TestSetDedicatedEQProfileRaw(t *testing.T) {
	server := mockSpeakerServer(t, map[string]http.HandlerFunc{
		"/api/setData": func(_ http.ResponseWriter, r *http.Request) {
			var request struct {
				Path  string `json:"path"`
				Role  string `json:"role"`
				Value struct {
					Type    string          `json:"type"`
					Profile json.RawMessage `json:"kefEqProfileV2"`
				} `json:"value"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decoding request: %v", err)
			}
			if request.Path != "settings:/kef/dedicatedEqProfiles/tv" || request.Role != "value" ||
				request.Value.Type != "kefEqProfileV2" || string(request.Value.Profile) != `{"profileName":"Cinema"}` {
				t.Errorf("request = %+v (profile %s)", request, request.Value.Profile)
			}
		},
	})
	defer server.Close()

	speaker := &KEFSpeaker{IPAddress: extractIPFromURL(server.URL)}
	if err := speaker.SetDedicatedEQProfileRaw(context.Background(), "tv", json.RawMessage(`{"profileName":"Cinema"}`)); err != nil {
		t.Fatal(err)
	}
	for _, source := range []Source{"", SourceStandby, "tv/../x"} {
		if err := speaker.SetDedicatedEQProfileRaw(context.Background(), source, json.RawMessage(`{}`)); err == nil {
			t.Errorf("SetDedicatedEQProfileRaw(%q) succeeded, want error", source)
		}
	}
}
