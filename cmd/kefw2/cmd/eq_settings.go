// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/hilli/go-kef-w2/kefw2"
)

const (
	eqSettingCompletionTimeout = 2 * time.Second
	// Ranges with more steps than this are completed with their bounds only.
	maxEQSettingCompletionValues = 200
	eqSettingStepTolerance       = 1e-9
)

type eqSettingChange struct {
	Name      string `json:"name"`
	Previous  any    `json:"previous"`
	Requested any    `json:"requested"`
	Value     any    `json:"value"`
}

var eqProfileGetCmd = &cobra.Command{
	Use:   "get [SETTING]",
	Short: "Show the individual settings of the live EQ profile",
	Long: `Show the individual settings of the live EQ profile with the values the
speaker accepts. Use 'set' to change them one at a time.`,
	Args:              cobra.MaximumNArgs(1),
	ValidArgsFunction: eqSettingNameCompletion,
	RunE: func(cmd *cobra.Command, args []string) error {
		settings, err := currentSpeaker.GetEQSettings(cmd.Context())
		if err != nil {
			return fmt.Errorf("getting EQ settings: %w", err)
		}
		if len(args) == 1 {
			setting, err := findEQSetting(settings, args[0])
			if err != nil {
				return err
			}
			settings = []kefw2.EQSetting{setting}
		}
		if jsonOutput(cmd) {
			return writeSpeakerJSON(cmd, struct {
				Items []kefw2.EQSetting `json:"items"`
			}{settings})
		}
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprintln(w, "SETTING\tVALUE\tALLOWED"); err != nil {
			return err
		}
		for _, setting := range settings {
			value := formatEQSettingValue(setting.Value)
			if setting.Unit != "" {
				value += " " + setting.Unit
			}
			if _, err := fmt.Fprintf(w, "%s\t%s\t%s\n", setting.Name, value, eqSettingConstraints(setting)); err != nil {
				return err
			}
		}
		return w.Flush()
	},
}

var eqProfileSetCmd = &cobra.Command{
	Use:   "set SETTING=VALUE...",
	Short: "Change individual settings of the live EQ profile",
	Long: `Change individual settings of the live EQ profile without resending the rest
of the profile, so changes made elsewhere (e.g. in KEF Connect) are kept.

Values are checked against the ranges and options the speaker reports; see
'kefw2 config eq_profile get'. All values are checked before anything is
written. The change applies at once and the speaker stores it for the current
input when another input is selected.

Setting profileId or profileName only renames the live EQ; it does not load
another KEF Connect profile.`,
	Example: `  kefw2 config eq_profile set trebleAmount=1.5
  kefw2 config eq_profile set subwooferOut=false subwooferCount=0`,
	Args:              cobra.MinimumNArgs(1),
	ValidArgsFunction: eqSettingAssignmentCompletion,
	RunE: func(cmd *cobra.Command, args []string) error {
		changes, err := setEQSettings(cmd.Context(), args)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			return writeSpeakerJSON(cmd, struct {
				actionResult
				Items []eqSettingChange `json:"items"`
			}{actionResult{"set_eq_settings", len(changes) > 0}, changes})
		}
		if len(changes) == 0 {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "EQ settings already have these values")
			return err
		}
		for _, change := range changes {
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s -> %s\n", change.Name,
				formatEQSettingValue(change.Previous), formatEQSettingValue(change.Value)); err != nil {
				return err
			}
		}
		return nil
	},
}

// setEQSettings applies NAME=VALUE assignments that differ from the speaker's
// current values and returns them with the values read back afterwards.
func setEQSettings(ctx context.Context, args []string) ([]eqSettingChange, error) {
	settings, err := currentSpeaker.GetEQSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting EQ settings: %w", err)
	}
	values := map[string]any{}
	changes := make([]eqSettingChange, 0, len(args))
	for _, arg := range args {
		name, raw, ok := strings.Cut(arg, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("invalid assignment %q: use SETTING=VALUE", arg)
		}
		if _, dup := values[name]; dup {
			return nil, fmt.Errorf("EQ setting %s is given more than once", name)
		}
		setting, err := findEQSetting(settings, name)
		if err != nil {
			return nil, err
		}
		if !setting.Modifiable {
			return nil, fmt.Errorf("%w: %s is read-only", kefw2.ErrEQSettingNotWritable, name)
		}
		value, err := parseEQSettingValue(setting, raw)
		if err != nil {
			return nil, err
		}
		values[name] = value
		if !sameEQSettingValue(setting.Value, value) {
			changes = append(changes, eqSettingChange{Name: name, Previous: setting.Value, Requested: value})
		}
	}
	if len(changes) == 0 {
		return changes, nil
	}
	pending := make(map[string]any, len(changes))
	for _, change := range changes {
		pending[change.Name] = change.Requested
	}
	if err := currentSpeaker.SetEQSettings(ctx, pending); err != nil {
		return nil, err
	}
	after, err := currentSpeaker.GetEQSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading EQ settings back: %w", err)
	}
	for i := range changes {
		if setting, err := findEQSetting(after, changes[i].Name); err == nil {
			changes[i].Value = setting.Value
		}
	}
	return changes, nil
}

func findEQSetting(settings []kefw2.EQSetting, name string) (kefw2.EQSetting, error) {
	index := slices.IndexFunc(settings, func(setting kefw2.EQSetting) bool { return setting.Name == name })
	if index < 0 {
		return kefw2.EQSetting{}, fmt.Errorf("unknown EQ setting %q; see 'kefw2 config eq_profile get'", name)
	}
	return settings[index], nil
}

// parseEQSettingValue converts command-line text to the Go type of the
// setting's current value. Range and option checks are left to the library.
func parseEQSettingValue(setting kefw2.EQSetting, raw string) (any, error) {
	switch setting.Value.(type) {
	case float64:
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("EQ setting %s needs %s, got %q", setting.Name, eqSettingNumberHint(setting, "a number"), raw)
		}
		return v, nil
	case int:
		v, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("EQ setting %s needs %s, got %q", setting.Name, eqSettingNumberHint(setting, "a whole number"), raw)
		}
		return v, nil
	case bool:
		switch strings.ToLower(raw) {
		case "true", "on", "yes", "1":
			return true, nil
		case "false", "off", "no", "0":
			return false, nil
		}
		return nil, fmt.Errorf("EQ setting %s needs true or false, got %q", setting.Name, raw)
	case string:
		return raw, nil
	}
	return nil, fmt.Errorf("%w: %s", kefw2.ErrEQSettingNotWritable, setting.Name)
}

// eqSettingNumberHint describes the numbers a setting accepts, e.g.
// "a number from -3 to 3 in steps of 0.25".
func eqSettingNumberHint(setting kefw2.EQSetting, kind string) string {
	if setting.Range == nil {
		return kind
	}
	hint := fmt.Sprintf("%s from %s to %s", kind,
		formatEQSettingValue(setting.Range.Min), formatEQSettingValue(setting.Range.Max))
	if setting.Range.Step > 0 {
		hint += " in steps of " + formatEQSettingValue(setting.Range.Step)
	}
	return hint
}

// eqSettingRangeValues lists the values of a numeric range in ascending
// order, or only its bounds when the range has no step or too many steps.
func eqSettingRangeValues(r *kefw2.EQSettingRange) []string {
	if r == nil || r.Max < r.Min {
		return nil
	}
	steps := math.Inf(1)
	if r.Step > 0 {
		// Round down, so a range that does not end on a step (0..1.1 step
		// 0.3) stops at the last value inside it.
		steps = math.Floor((r.Max-r.Min)/r.Step + eqSettingStepTolerance)
	}
	if steps > maxEQSettingCompletionValues {
		return []string{formatEQSettingValue(r.Min), formatEQSettingValue(r.Max)}
	}
	scale := math.Pow10(max(decimalPlaces(r.Min), decimalPlaces(r.Step)))
	values := make([]string, 0, int(steps)+1)
	for i := 0.0; i <= steps; i++ {
		// Multiply rather than accumulate, and round to the precision of the
		// range, so float errors do not show up as 0.8999999999999999.
		values = append(values, formatEQSettingValue(math.Round((r.Min+i*r.Step)*scale)/scale))
	}
	return values
}

func decimalPlaces(v float64) int {
	_, fraction, found := strings.Cut(strconv.FormatFloat(v, 'f', -1, 64), ".")
	if !found {
		return 0
	}
	return len(fraction)
}

func sameEQSettingValue(current, requested any) bool {
	if a, ok := current.(float64); ok {
		b, ok := requested.(float64)
		return ok && a == b
	}
	return current == requested
}

func formatEQSettingValue(value any) string {
	if v, ok := value.(float64); ok {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return fmt.Sprint(value)
}

func eqSettingConstraints(setting kefw2.EQSetting) string {
	switch {
	case !setting.Modifiable:
		return "read-only"
	case setting.Range != nil:
		text := formatEQSettingValue(setting.Range.Min) + ".." + formatEQSettingValue(setting.Range.Max)
		if setting.Range.Step > 0 {
			text += " step " + formatEQSettingValue(setting.Range.Step)
		}
		return text
	case len(setting.Options) > 0:
		return strings.Join(setting.Options, "|")
	}
	if _, ok := setting.Value.(bool); ok {
		return "true|false"
	}
	return ""
}

func completionEQSettings(modifiableOnly bool) []kefw2.EQSetting {
	if currentSpeaker == nil || currentSpeaker.IPAddress == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), eqSettingCompletionTimeout)
	defer cancel()
	settings, err := currentSpeaker.GetEQSettings(ctx)
	if err != nil {
		return nil
	}
	if !modifiableOnly {
		return settings
	}
	return slices.DeleteFunc(settings, func(setting kefw2.EQSetting) bool { return !setting.Modifiable })
}

func eqSettingNameCompletion(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names := []string{}
	for _, setting := range completionEQSettings(false) {
		names = append(names, setting.Name)
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

func eqSettingAssignmentCompletion(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	settings := completionEQSettings(true)
	name, _, hasValue := strings.Cut(toComplete, "=")
	if !hasValue {
		completions := []string{}
		for _, setting := range settings {
			if !slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, setting.Name+"=") }) {
				completions = append(completions, setting.Name+"=")
			}
		}
		return completions, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
	}
	setting, err := findEQSetting(settings, name)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	options := setting.Options
	directive := cobra.ShellCompDirectiveNoFileComp
	switch setting.Value.(type) {
	case bool:
		options = []string{"true", "false"}
	case float64, int:
		options = eqSettingRangeValues(setting.Range)
		// Keep numeric order; shells would otherwise sort "-10" before "-2".
		directive |= cobra.ShellCompDirectiveKeepOrder
	}
	completions := make([]string, 0, len(options))
	for _, option := range options {
		completions = append(completions, name+"="+option)
	}
	return completions, directive
}

func init() {
	for _, cmd := range []*cobra.Command{eqProfileGetCmd, eqProfileSetCmd} {
		addJSONFlag(cmd)
		eqProfileCmd.AddCommand(cmd)
	}
}
