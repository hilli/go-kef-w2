// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hilli/go-kef-w2/kefw2"
)

const (
	eqInputsBackupKind = "eq_inputs_backup"
	// eqInputReadAttempts bounds how often a read is retried when the input
	// changes while the profiles are being read.
	eqInputReadAttempts = 3
	eqRestoreStatusDone = "restored"
)

var errEQInputChanged = errors.New("the speaker's input changed")

// inputEQProfile is the EQ profile an input uses. The speaker stores one
// profile per input and loads it when that input is selected. For the active
// input the live profile is authoritative: when switching away, the speaker
// stores it for that input and for every input with the same KEF Connect
// profile ID, so those inputs are reported with the live profile too.
type inputEQProfile struct {
	Source  kefw2.Source
	Profile json.RawMessage
	Info    kefw2.EQProfileV2
	Live    bool
	// Stored is the row the speaker stores for the input, before the live
	// profile is substituted for inputs that share its ID.
	Stored json.RawMessage
}

type inputEQProfileSummary struct {
	Source      string `json:"source"`
	ProfileName string `json:"profile_name"`
	ProfileID   string `json:"profile_id"`
	Active      bool   `json:"active"`
}

type eqInputsBackup struct {
	Version      int                  `json:"version"`
	Kind         string               `json:"kind"`
	CapturedAt   time.Time            `json:"captured_at"`
	Speaker      eqProfileOrigin      `json:"speaker,omitempty"`
	ActiveSource string               `json:"active_source"`
	Inputs       []eqInputsBackupItem `json:"inputs"`
}

type eqInputsBackupItem struct {
	Source      string          `json:"source"`
	ProfileName string          `json:"profile_name"`
	Profile     json.RawMessage `json:"profile"`
}

type eqInputRestoreResult struct {
	Source      string `json:"source"`
	ProfileName string `json:"profile_name"`
	Status      string `json:"status"`
	Live        bool   `json:"live"`
}

// readInputEQProfiles returns the current input and the EQ profile of every
// input. The input is checked again after reading, so the live profile is
// never attributed to an input that was switched away from meanwhile.
func readInputEQProfiles(ctx context.Context) (kefw2.Source, []inputEQProfile, error) {
	for range eqInputReadAttempts {
		active, profiles, err := readInputEQProfilesOnce(ctx)
		if err != nil {
			return "", nil, err
		}
		after, err := currentSpeaker.Source(ctx)
		if err != nil {
			return "", nil, fmt.Errorf("getting current source: %w", err)
		}
		if after == active {
			return active, profiles, nil
		}
	}
	return "", nil, fmt.Errorf("%w while reading EQ profiles; try again", errEQInputChanged)
}

func readInputEQProfilesOnce(ctx context.Context) (kefw2.Source, []inputEQProfile, error) {
	active, err := currentSpeaker.Source(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("getting current source: %w", err)
	}
	rows, err := currentSpeaker.GetDedicatedEQProfilesRaw(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("getting input EQ profiles: %w", err)
	}
	profiles := make([]inputEQProfile, 0, len(rows))
	for _, row := range rows {
		profile := inputEQProfile{Source: row.Source, Profile: row.Profile, Stored: row.Profile}
		if row.Source == active {
			if profile.Profile, err = currentSpeaker.GetEQProfileV2Raw(ctx); err != nil {
				return "", nil, fmt.Errorf("getting EQ profile: %w", err)
			}
			profile.Live = true
		}
		if err := json.Unmarshal(profile.Profile, &profile.Info); err != nil {
			return "", nil, fmt.Errorf("parsing %s EQ profile: %w", row.Source, err)
		}
		profiles = append(profiles, profile)
	}
	if live := liveInputEQProfile(profiles); live != nil && live.Info.ProfileID != "" {
		for i := range profiles {
			if !profiles[i].Live && profiles[i].Info.ProfileID == live.Info.ProfileID {
				profiles[i].Profile, profiles[i].Info = live.Profile, live.Info
			}
		}
	}
	return active, profiles, nil
}

func liveInputEQProfile(profiles []inputEQProfile) *inputEQProfile {
	for i := range profiles {
		if profiles[i].Live {
			return &profiles[i]
		}
	}
	return nil
}

// checkSharedLiveProfile refuses to store a profile for an inactive input
// when it has the live profile's KEF Connect ID but different settings: the
// speaker would replace it with the live EQ when switching away from the
// active input.
func checkSharedLiveProfile(active, target kefw2.Source, live, raw json.RawMessage) error {
	if target == active || live == nil {
		return nil
	}
	var liveInfo, info kefw2.EQProfileV2
	if err := json.Unmarshal(live, &liveInfo); err != nil {
		return fmt.Errorf("parsing live EQ profile: %w", err)
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return fmt.Errorf("parsing %s EQ profile: %w", target, err)
	}
	if info.ProfileID == "" || info.ProfileID != liveInfo.ProfileID || sameJSON(raw, live) {
		return nil
	}
	return fmt.Errorf("%s would get KEF Connect profile %q with settings that differ from the live EQ "+
		"of the active input %s, which uses the same profile; the speaker would overwrite %s with the live EQ "+
		"when switching away from %s. Select %s first, or apply the profile to %s",
		target, info.ProfileName, active, target, active, target, active)
}

func findInputEQProfile(profiles []inputEQProfile, source string) (inputEQProfile, error) {
	for _, profile := range profiles {
		if string(profile.Source) == source {
			return profile, nil
		}
	}
	names := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		names = append(names, string(profile.Source))
	}
	return inputEQProfile{}, fmt.Errorf("speaker has no EQ profile for input %q (inputs: %s)",
		source, strings.Join(names, ", "))
}

// selectNamedEQProfile finds the profile with the given KEF Connect name or ID
// among the profiles assigned to the speaker's inputs.
func selectNamedEQProfile(profiles []inputEQProfile, query string) (inputEQProfile, error) {
	var matches []inputEQProfile
	ids := map[string]bool{}
	for _, profile := range profiles {
		id, name := profile.Info.ProfileID, profile.Info.ProfileName
		if (id != "" && id == query) || (name != "" && strings.EqualFold(name, query)) {
			matches = append(matches, profile)
			ids[id] = true
		}
	}
	if len(matches) == 0 {
		var names []string
		for _, profile := range profiles {
			if name := profile.Info.ProfileName; name != "" && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return inputEQProfile{}, fmt.Errorf("no input uses EQ profile %q (named profiles: %s)",
			query, strings.Join(names, ", "))
	}
	if len(ids) > 1 {
		return inputEQProfile{}, fmt.Errorf("EQ profile name %q matches several profile IDs; use the profile ID or --source", query)
	}
	for _, match := range matches {
		if match.Live {
			return match, nil
		}
	}
	for _, match := range matches[1:] {
		if !sameJSON(match.Profile, matches[0].Profile) {
			return inputEQProfile{}, fmt.Errorf("inputs store different versions of EQ profile %q; use --source", query)
		}
	}
	return matches[0], nil
}

// writeInputEQProfile applies a profile to an input. The active input's live
// profile is written directly, because the speaker replaces that input's
// stored copy with the live profile when switching away. The write is refused
// if the input is no longer the one the caller planned for.
func writeInputEQProfile(ctx context.Context, active kefw2.Source, target kefw2.Source, raw json.RawMessage) (bool, error) {
	current, err := currentSpeaker.Source(ctx)
	if err != nil {
		return false, fmt.Errorf("getting current source: %w", err)
	}
	if current != active {
		return false, fmt.Errorf("%w from %s to %s; nothing was written for %s", errEQInputChanged, active, current, target)
	}
	if target == active {
		return true, currentSpeaker.SetEQProfileV2Raw(ctx, raw)
	}
	return false, currentSpeaker.SetDedicatedEQProfileRaw(ctx, target, raw)
}

func sameJSON(a, b json.RawMessage) bool {
	var left, right any
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && reflect.DeepEqual(left, right)
}

func backupInputEQProfiles(cmd *cobra.Command, path string, overwrite bool) (eqInputsBackup, error) {
	active, profiles, err := readInputEQProfiles(cmd.Context())
	if err != nil {
		return eqInputsBackup{}, err
	}
	backup := eqInputsBackup{
		Version: eqProfileDocumentVersion, Kind: eqInputsBackupKind, CapturedAt: time.Now().UTC(),
		Speaker:      eqProfileOrigin{Name: currentSpeaker.Name, Model: currentSpeaker.Model},
		ActiveSource: string(active), Inputs: make([]eqInputsBackupItem, 0, len(profiles)),
	}
	for _, profile := range profiles {
		backup.Inputs = append(backup.Inputs, eqInputsBackupItem{
			Source: string(profile.Source), ProfileName: profile.Info.ProfileName, Profile: profile.Profile,
		})
	}
	data, err := json.MarshalIndent(backup, "", "  ")
	if err != nil {
		return eqInputsBackup{}, fmt.Errorf("encoding EQ backup: %w", err)
	}
	if err := atomicWriteEQProfile(path, append(data, '\n'), overwrite, false); err != nil {
		return eqInputsBackup{}, err
	}
	return backup, nil
}

func readEQInputsBackup(path string) (eqInputsBackup, error) {
	data, err := os.ReadFile(path) //nolint:gosec // The user explicitly supplies the backup file.
	if err != nil {
		return eqInputsBackup{}, fmt.Errorf("reading EQ backup: %w", err)
	}
	var backup eqInputsBackup
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&backup); err != nil {
		return backup, fmt.Errorf("parsing EQ backup: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return backup, fmt.Errorf("parsing EQ backup: expected a single JSON object")
	}
	if backup.Version != eqProfileDocumentVersion || backup.Kind != eqInputsBackupKind {
		return backup, fmt.Errorf("unsupported EQ backup (version %d, kind %q)", backup.Version, backup.Kind)
	}
	seen := map[string]bool{}
	for i, input := range backup.Inputs {
		if input.Source == "" || seen[input.Source] {
			return backup, fmt.Errorf("EQ backup has a missing or duplicate input %q", input.Source)
		}
		seen[input.Source] = true
		profile, raw, err := decodeEQProfilePayload(input.Profile)
		if err != nil {
			return backup, fmt.Errorf("EQ backup input %s: %w", input.Source, err)
		}
		if profile.ProfileName != input.ProfileName {
			return backup, fmt.Errorf("EQ backup input %s: profile name does not match profile payload", input.Source)
		}
		backup.Inputs[i].Profile = raw
	}
	return backup, nil
}

func restoreInputEQProfiles(cmd *cobra.Command, path string, sources []string, dryRun bool) ([]eqInputRestoreResult, error) {
	backup, err := readEQInputsBackup(path)
	if err != nil {
		return nil, err
	}
	inputs, err := selectEQBackupInputs(backup, sources)
	if err != nil {
		return nil, err
	}
	active, current, err := readInputEQProfiles(cmd.Context())
	if err != nil {
		return nil, err
	}
	live := plannedLiveEQProfile(active, current, inputs)
	if err := checkRestoreConflicts(active, current, inputs, live); err != nil {
		return nil, err
	}
	results := make([]eqInputRestoreResult, 0, len(inputs))
	for _, input := range inputs {
		result := eqInputRestoreResult{Source: input.Source, ProfileName: input.ProfileName,
			Live: input.Source == string(active)}
		existing, err := findInputEQProfile(current, input.Source)
		switch {
		case err != nil:
			result.Status, result.Live = "unavailable", false
		case sameJSON(restoreBaseline(existing, live), input.Profile):
			result.Status = "unchanged"
		case dryRun:
			result.Status = "would_restore"
		default:
			if _, err := writeInputEQProfile(cmd.Context(), active, kefw2.Source(input.Source), input.Profile); err != nil {
				var restored []string
				for _, done := range results {
					if done.Status == eqRestoreStatusDone {
						restored = append(restored, done.Source)
					}
				}
				if len(restored) > 0 {
					return results, fmt.Errorf("restoring %s EQ profile (already restored: %s): %w",
						input.Source, strings.Join(restored, ", "), err)
				}
				return results, fmt.Errorf("restoring %s EQ profile: %w", input.Source, err)
			}
			result.Status = eqRestoreStatusDone
		}
		results = append(results, result)
	}
	return results, nil
}

// selectEQBackupInputs returns the backup entries for sources, or all
// entries when no sources are given.
func selectEQBackupInputs(backup eqInputsBackup, sources []string) ([]eqInputsBackupItem, error) {
	if len(sources) == 0 {
		return backup.Inputs, nil
	}
	var inputs []eqInputsBackupItem
	for _, source := range sources {
		index := slices.IndexFunc(backup.Inputs, func(item eqInputsBackupItem) bool { return item.Source == source })
		if index < 0 {
			return nil, fmt.Errorf("EQ backup has no profile for input %q", source)
		}
		if !slices.ContainsFunc(inputs, func(item eqInputsBackupItem) bool { return item.Source == source }) {
			inputs = append(inputs, backup.Inputs[index])
		}
	}
	return inputs, nil
}

// plannedLiveEQProfile returns the live profile after a restore: the
// backup's profile for the active input if that is restored, otherwise the
// current live profile.
func plannedLiveEQProfile(active kefw2.Source, current []inputEQProfile, inputs []eqInputsBackupItem) json.RawMessage {
	var live json.RawMessage
	if profile := liveInputEQProfile(current); profile != nil {
		live = profile.Profile
	}
	for _, input := range inputs {
		if input.Source == string(active) {
			live = input.Profile
		}
	}
	return live
}

// restoreBaseline is the profile an input ends up with if the restore does
// not write it: the live profile for the active input; for an inactive input
// its stored row, or the planned live profile if the row shares its ID,
// because the speaker stores the live EQ for it on switch-away.
func restoreBaseline(existing inputEQProfile, live json.RawMessage) json.RawMessage {
	if existing.Live || live == nil {
		return existing.Profile
	}
	var stored, planned kefw2.EQProfileV2
	if json.Unmarshal(existing.Stored, &stored) == nil && json.Unmarshal(live, &planned) == nil &&
		stored.ProfileID != "" && stored.ProfileID == planned.ProfileID {
		return live
	}
	return existing.Stored
}

// checkRestoreConflicts refuses a restore before anything is written if an
// inactive input would be overwritten with the planned live EQ on switch-away.
func checkRestoreConflicts(active kefw2.Source, current []inputEQProfile, inputs []eqInputsBackupItem, live json.RawMessage) error {
	for _, input := range inputs {
		existing, err := findInputEQProfile(current, input.Source)
		if err != nil || sameJSON(restoreBaseline(existing, live), input.Profile) {
			continue // Unavailable or unchanged inputs are not written.
		}
		if err := checkSharedLiveProfile(active, kefw2.Source(input.Source), live, input.Profile); err != nil {
			return fmt.Errorf("not restoring: %w", err)
		}
	}
	return nil
}

func inputEQSummaries(active kefw2.Source, profiles []inputEQProfile) []inputEQProfileSummary {
	items := make([]inputEQProfileSummary, 0, len(profiles))
	for _, profile := range profiles {
		items = append(items, inputEQProfileSummary{
			Source: string(profile.Source), ProfileName: profile.Info.ProfileName,
			ProfileID: profile.Info.ProfileID, Active: profile.Source == active,
		})
	}
	return items
}

var eqProfileInputsCmd = &cobra.Command{
	Use:   "inputs",
	Short: "List the EQ profile stored on the speaker for each input",
	Long: `List the EQ profile the speaker stores for each input. The speaker loads an
input's profile when that input is selected.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		active, profiles, err := readInputEQProfiles(cmd.Context())
		if err != nil {
			return err
		}
		items := inputEQSummaries(active, profiles)
		if jsonOutput(cmd) {
			return writeSpeakerJSON(cmd, struct {
				Items []inputEQProfileSummary `json:"items"`
			}{items})
		}
		for _, item := range items {
			name := item.ProfileName
			if name == "" {
				name = "(unnamed)"
			}
			marker := ""
			if item.Active {
				marker = "\t(active)"
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s%s\n", item.Source, name, item.ProfileID, marker); err != nil {
				return err
			}
		}
		return nil
	},
}

var eqProfileBackupCmd = &cobra.Command{
	Use:               "backup FILE",
	Short:             "Back up the EQ profiles of all inputs to a file",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: fileArgCompletion,
	RunE: func(cmd *cobra.Command, args []string) error {
		overwrite, _ := cmd.Flags().GetBool("force")
		backup, err := backupInputEQProfiles(cmd, args[0], overwrite)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			return writeSpeakerJSON(cmd, struct {
				actionResult
				Path   string                  `json:"path"`
				Inputs []inputEQProfileSummary `json:"inputs"`
			}{actionResult{"backup_eq_inputs", true}, args[0], backupSummaries(backup)})
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Backed up EQ profiles of %d inputs to %s\n", len(backup.Inputs), args[0])
		return err
	},
}

func backupSummaries(backup eqInputsBackup) []inputEQProfileSummary {
	items := make([]inputEQProfileSummary, 0, len(backup.Inputs))
	for _, input := range backup.Inputs {
		var info kefw2.EQProfileV2
		_ = json.Unmarshal(input.Profile, &info)
		items = append(items, inputEQProfileSummary{
			Source: input.Source, ProfileName: input.ProfileName, ProfileID: info.ProfileID,
			Active: input.Source == backup.ActiveSource,
		})
	}
	return items
}

var eqProfileRestoreCmd = &cobra.Command{
	Use:               "restore FILE",
	Short:             "Restore the EQ profiles of inputs from a backup file",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: fileArgCompletion,
	RunE: func(cmd *cobra.Command, args []string) error {
		sources, _ := cmd.Flags().GetStringSlice("source")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		results, err := restoreInputEQProfiles(cmd, args[0], sources, dryRun)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			accepted := slices.ContainsFunc(results, func(r eqInputRestoreResult) bool { return r.Status == eqRestoreStatusDone })
			return writeSpeakerJSON(cmd, struct {
				actionResult
				DryRun bool                   `json:"dry_run"`
				Items  []eqInputRestoreResult `json:"items"`
			}{actionResult{"restore_eq_inputs", accepted}, dryRun, results})
		}
		for _, result := range results {
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", result.Source, result.ProfileName,
				strings.ReplaceAll(result.Status, "_", " ")); err != nil {
				return err
			}
		}
		return nil
	},
}

// eqSourceCompletion lists the inputs that have their own EQ profile. Unlike
// SourceCompletion it omits "aux" (stored as analog) and "standby".
func eqSourceCompletion(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	sources, directive := SourceCompletion(cmd, args, toComplete)
	return slices.DeleteFunc(sources, func(source string) bool {
		return source == sourceAliasAux || source == string(kefw2.SourceStandby)
	}), directive
}

func fileArgCompletion(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

func init() {
	eqProfileBackupCmd.Flags().Bool("force", false, "Replace an existing backup file")
	eqProfileRestoreCmd.Flags().StringSlice("source", nil, "Restore only these inputs (repeatable)")
	eqProfileRestoreCmd.Flags().Bool("dry-run", false, "Show what would be restored without changing the speaker")
	_ = eqProfileRestoreCmd.RegisterFlagCompletionFunc("source", eqSourceCompletion)
	for _, cmd := range []*cobra.Command{eqProfileInputsCmd, eqProfileBackupCmd, eqProfileRestoreCmd} {
		addJSONFlag(cmd)
		eqProfileCmd.AddCommand(cmd)
	}
}
