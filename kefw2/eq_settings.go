// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package kefw2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	pathEQSettings       = "settings:/kef/dsp/v2"
	eqSettingsPageSize   = 50
	eqSettingStepEpsilon = 1e-9
)

// ErrEQSettingNotWritable is returned when an EQ setting is read-only or has a
// value type this library cannot write.
var ErrEQSettingNotWritable = errors.New("EQ setting is not writable")

// EQSettingRange is the numeric range the speaker accepts for an EQ setting.
type EQSettingRange struct {
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	Step float64 `json:"step,omitempty"`
}

// EQSetting is one field of the active EQ profile, as exposed individually by
// the speaker under settings:/kef/dsp/v2. Value and Default are float64, int,
// bool or string, matching Type.
type EQSetting struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Unit        string          `json:"unit,omitempty"`
	Type        string          `json:"type"`
	Value       any             `json:"value"`
	Default     any             `json:"default,omitempty"`
	Modifiable  bool            `json:"modifiable"`
	Range       *EQSettingRange `json:"range,omitempty"`
	Options     []string        `json:"options,omitempty"`
}

// GetEQSettings returns the individually addressable fields of the active EQ
// profile, including the ranges and options the speaker accepts.
// Entries with value types other than numbers, booleans and strings are omitted.
func (s *KEFSpeaker) GetEQSettings(ctx context.Context) ([]EQSetting, error) {
	settings := make([]EQSetting, 0)
	seen := 0
	for {
		data, err := s.getRows(ctx, pathEQSettings, map[string]string{
			fieldRoles: roleAll,
			fieldFrom:  strconv.Itoa(seen),
			fieldTo:    strconv.Itoa(seen + eqSettingsPageSize - 1),
		})
		if err != nil {
			return nil, err
		}
		var response struct {
			RowsCount *int              `json:"rowsCount"`
			Rows      []json.RawMessage `json:"rows"`
		}
		if err := json.Unmarshal(data, &response); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidJSONResponse, err)
		}
		if response.RowsCount == nil {
			return nil, fmt.Errorf("%w: missing EQ settings rowsCount", ErrInvalidJSONResponse)
		}
		for _, row := range response.Rows {
			setting, err := parseEQSetting(row)
			if errors.Is(err, errUnsupportedEQSettingType) {
				continue
			}
			if err != nil {
				return nil, err
			}
			settings = append(settings, setting)
		}
		seen += len(response.Rows)
		if seen >= *response.RowsCount {
			return settings, nil
		}
		if len(response.Rows) == 0 {
			return nil, fmt.Errorf("%w: EQ settings rows ended at %d of %d",
				ErrInvalidJSONResponse, seen, *response.RowsCount)
		}
	}
}

// GetEQSetting returns one field of the active EQ profile, such as
// "trebleAmount" or "subwooferOut".
func (s *KEFSpeaker) GetEQSetting(ctx context.Context, name string) (EQSetting, error) {
	path, err := eqSettingPath(name)
	if err != nil {
		return EQSetting{}, err
	}
	data, err := s.doRequest(ctx, requestConfig{
		method: http.MethodGet,
		path:   "getData",
		params: url.Values{fieldPath: {path}, fieldRoles: {roleAll}},
	})
	if err != nil {
		return EQSetting{}, err
	}
	setting, err := parseEQSetting(data)
	if errors.Is(err, errUnsupportedEQSettingType) {
		return setting, fmt.Errorf("%w: %w", ErrEQSettingNotWritable, err)
	}
	return setting, err
}

// SetEQSetting changes one field of the active EQ profile without resending
// the rest of the profile. The value is checked against the type, range, step
// and options the speaker reports. The change applies to the live EQ at once;
// the speaker stores it for the current input when that input is switched away.
//
// Writing profileId or profileName only relabels the live EQ; it does not
// load the settings of another KEF Connect profile.
func (s *KEFSpeaker) SetEQSetting(ctx context.Context, name string, value any) error {
	setting, err := s.GetEQSetting(ctx, name)
	if err != nil {
		return err
	}
	typed, err := setting.normalize(value)
	if err != nil {
		return err
	}
	return s.setTypedValue(ctx, pathEQSettings+"/"+setting.Name, typed)
}

// SetEQSettings changes several fields of the active EQ profile. All values
// are validated before anything is written, and fields are written in name
// order. The speaker has no transaction for this: if a write fails, the error
// lists the fields already applied.
func (s *KEFSpeaker) SetEQSettings(ctx context.Context, values map[string]any) error {
	if len(values) == 0 {
		return nil
	}
	settings, err := s.GetEQSettings(ctx)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)

	typed := make([]any, len(names))
	for i, name := range names {
		if _, err := eqSettingPath(name); err != nil {
			return err
		}
		index := slices.IndexFunc(settings, func(setting EQSetting) bool { return setting.Name == name })
		if index < 0 {
			return fmt.Errorf("unknown EQ setting %q", name)
		}
		if typed[i], err = settings[index].normalize(values[name]); err != nil {
			return err
		}
	}
	for i, name := range names {
		if err := s.setTypedValue(ctx, pathEQSettings+"/"+name, typed[i]); err != nil {
			if i == 0 {
				return fmt.Errorf("setting EQ %s: %w", name, err)
			}
			return fmt.Errorf("setting EQ %s (already applied: %s): %w", name, strings.Join(names[:i], ", "), err)
		}
	}
	return nil
}

func eqSettingPath(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "/?#") {
		return "", fmt.Errorf("invalid EQ setting name %q", name)
	}
	return pathEQSettings + "/" + name, nil
}

var errUnsupportedEQSettingType = errors.New("unsupported EQ setting type")

func parseEQSetting(data []byte) (EQSetting, error) {
	var row struct {
		Path         string          `json:"path"`
		Title        string          `json:"title"`
		Description  string          `json:"description"`
		Unit         string          `json:"valueUnit"`
		Modifiable   bool            `json:"modifiable"`
		Value        json.RawMessage `json:"value"`
		DefaultValue json.RawMessage `json:"defaultValue"`
		Descriptor   struct {
			Format     string          `json:"format"`
			Range      *EQSettingRange `json:"range"`
			StringList []string        `json:"stringList"`
		} `json:"descriptor"`
	}
	if err := json.Unmarshal(data, &row); err != nil {
		return EQSetting{}, fmt.Errorf("%w: %w", ErrInvalidJSONResponse, err)
	}
	name, ok := strings.CutPrefix(row.Path, pathEQSettings+"/")
	if !ok || name == "" || strings.Contains(name, "/") {
		return EQSetting{}, fmt.Errorf("%w: unexpected EQ setting path %q", ErrInvalidJSONResponse, row.Path)
	}
	setting := EQSetting{
		Name: name, Title: row.Title, Description: row.Description, Unit: row.Unit,
		Modifiable: row.Modifiable, Range: row.Descriptor.Range, Options: row.Descriptor.StringList,
	}
	var err error
	if setting.Type, setting.Value, err = decodeEQSettingValue(row.Value); err != nil {
		return setting, fmt.Errorf("EQ setting %s: %w", name, err)
	}
	if len(row.DefaultValue) > 0 {
		if _, setting.Default, err = decodeEQSettingValue(row.DefaultValue); err != nil {
			return setting, fmt.Errorf("EQ setting %s default: %w", name, err)
		}
	}
	return setting, nil
}

func decodeEQSettingValue(data json.RawMessage) (string, any, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrInvalidJSONResponse, err)
	}
	var typeName string
	if err := json.Unmarshal(fields[fieldType], &typeName); err != nil || typeName == "" {
		return "", nil, fmt.Errorf("%w: missing value type", ErrInvalidJSONResponse)
	}
	raw, ok := fields[typeName]
	if !ok {
		return typeName, nil, fmt.Errorf("%w: missing %s value", ErrInvalidJSONResponse, typeName)
	}
	var err error
	switch typeName {
	case typeNameDouble:
		var v float64
		err = json.Unmarshal(raw, &v)
		return typeName, v, wrapInvalidJSON(err)
	case typeNameI32:
		var v int32
		err = json.Unmarshal(raw, &v)
		return typeName, int(v), wrapInvalidJSON(err)
	case typeNameBool:
		var v bool
		err = json.Unmarshal(raw, &v)
		return typeName, v, wrapInvalidJSON(err)
	case typeNameString:
		var v string
		err = json.Unmarshal(raw, &v)
		return typeName, v, wrapInvalidJSON(err)
	}
	return typeName, nil, fmt.Errorf("%w %q", errUnsupportedEQSettingType, typeName)
}

func wrapInvalidJSON(err error) error {
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidJSONResponse, err)
	}
	return nil
}

// normalize converts value to the Go type setTypedValue sends as this
// setting's speaker type, and checks it against the speaker's constraints.
func (e EQSetting) normalize(value any) (any, error) {
	if !e.Modifiable {
		return nil, fmt.Errorf("%w: %s is read-only", ErrEQSettingNotWritable, e.Name)
	}
	switch e.Type {
	case typeNameDouble, typeNameI32:
		number, ok := eqNumber(value)
		if !ok {
			return nil, fmt.Errorf("EQ setting %s needs a number, got %T", e.Name, value)
		}
		if e.Type == typeNameI32 && (number != math.Trunc(number) || number < math.MinInt32 || number > math.MaxInt32) {
			return nil, fmt.Errorf("EQ setting %s needs a whole number, got %v", e.Name, number)
		}
		if err := e.checkRange(number); err != nil {
			return nil, err
		}
		if e.Type == typeNameI32 {
			return int(number), nil
		}
		return number, nil
	case typeNameBool:
		v, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("EQ setting %s needs a boolean, got %T", e.Name, value)
		}
		return v, nil
	case typeNameString:
		v, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("EQ setting %s needs a string, got %T", e.Name, value)
		}
		if len(e.Options) > 0 && !slices.Contains(e.Options, v) {
			return nil, fmt.Errorf("EQ setting %s must be one of %s, got %q", e.Name, strings.Join(e.Options, ", "), v)
		}
		return v, nil
	}
	return nil, fmt.Errorf("%w: %s has type %q", ErrEQSettingNotWritable, e.Name, e.Type)
}

func (e EQSetting) checkRange(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("EQ setting %s needs a finite number", e.Name)
	}
	if e.Range == nil {
		return nil
	}
	if v < e.Range.Min || v > e.Range.Max {
		return fmt.Errorf("EQ setting %s must be between %v and %v, got %v", e.Name, e.Range.Min, e.Range.Max, v)
	}
	if e.Range.Step > 0 {
		steps := (v - e.Range.Min) / e.Range.Step
		if math.Abs(steps-math.Round(steps)) > eqSettingStepEpsilon {
			return fmt.Errorf("EQ setting %s must be a multiple of %v from %v, got %v",
				e.Name, e.Range.Step, e.Range.Min, v)
		}
	}
	return nil
}

func eqNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}
