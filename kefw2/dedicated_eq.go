// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package kefw2

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	pathDedicatedEQProfiles = "settings:/kef/dedicatedEqProfiles"
	dedicatedEQRowsPageSize = 20
)

// DedicatedEQProfile is the EQ profile the speaker stores for one input.
// The speaker applies it when that input is selected.
type DedicatedEQProfile struct {
	Source  Source          `json:"source"`
	Profile json.RawMessage `json:"profile"`
}

// GetDedicatedEQProfilesRaw returns the EQ profile stored for each input,
// preserving fields unknown to this library.
func (s *KEFSpeaker) GetDedicatedEQProfilesRaw(ctx context.Context) ([]DedicatedEQProfile, error) {
	profiles := make([]DedicatedEQProfile, 0)
	for {
		from := len(profiles)
		data, err := s.getRows(ctx, pathDedicatedEQProfiles, map[string]string{
			fieldRoles: roleAll,
			fieldFrom:  strconv.Itoa(from),
			fieldTo:    strconv.Itoa(from + dedicatedEQRowsPageSize - 1),
		})
		if err != nil {
			return nil, err
		}
		page, total, err := parseDedicatedEQRows(data)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, page...)
		if len(profiles) >= total {
			return profiles, nil
		}
		if len(page) == 0 {
			return nil, fmt.Errorf("%w: dedicated EQ rows ended at %d of %d", ErrInvalidJSONResponse, len(profiles), total)
		}
	}
}

// GetDedicatedEQProfileRaw returns the EQ profile stored for one input.
func (s *KEFSpeaker) GetDedicatedEQProfileRaw(ctx context.Context, source Source) (json.RawMessage, error) {
	path, err := dedicatedEQProfilePath(source)
	if err != nil {
		return nil, err
	}
	return parseRawEQProfileV2(s.getData(ctx, path))
}

// SetDedicatedEQProfileRaw stores a raw EQ profile for one input without
// selecting that input.
func (s *KEFSpeaker) SetDedicatedEQProfileRaw(ctx context.Context, source Source, profile json.RawMessage) error {
	path, err := dedicatedEQProfilePath(source)
	if err != nil {
		return err
	}
	return s.setEQProfileAt(ctx, path, profile)
}

func dedicatedEQProfilePath(source Source) (string, error) {
	name := string(source)
	if name == "" || source == SourceStandby || strings.ContainsAny(name, "/?#") {
		return "", fmt.Errorf("invalid EQ input %q", name)
	}
	return pathDedicatedEQProfiles + "/" + name, nil
}

func parseDedicatedEQRows(data []byte) ([]DedicatedEQProfile, int, error) {
	var response struct {
		RowsCount *int `json:"rowsCount"`
		Rows      []struct {
			Path  string `json:"path"`
			Value struct {
				Type    string          `json:"type"`
				Profile json.RawMessage `json:"kefEqProfileV2"`
			} `json:"value"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, 0, fmt.Errorf("%w: %w", ErrInvalidJSONResponse, err)
	}
	if response.RowsCount == nil {
		return nil, 0, fmt.Errorf("%w: missing dedicated EQ rowsCount", ErrInvalidJSONResponse)
	}
	profiles := make([]DedicatedEQProfile, 0, len(response.Rows))
	for _, row := range response.Rows {
		source, ok := strings.CutPrefix(row.Path, pathDedicatedEQProfiles+"/")
		if !ok || source == "" || strings.Contains(source, "/") {
			return nil, 0, fmt.Errorf("%w: unexpected dedicated EQ path %q", ErrInvalidJSONResponse, row.Path)
		}
		profile, err := typedEQProfileValue(row.Value.Type, row.Value.Profile)
		if err != nil {
			return nil, 0, fmt.Errorf("dedicated EQ profile for %s: %w", source, err)
		}
		profiles = append(profiles, DedicatedEQProfile{Source: Source(source), Profile: profile})
	}
	return profiles, *response.RowsCount, nil
}
