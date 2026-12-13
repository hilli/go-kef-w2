// Copyright (c) 2026 Jens Hilligsøe. Licensed under the MIT license.

package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"gopkg.in/yaml.v3"
)

const playerLayoutVersion = 2

// playerLayoutVersionV1 stored one arrangement per retired layout name. Its
// Listening Desk arrangement carries over; the file is rewritten on save.
const playerLayoutVersionV1 = 1

type playerArrangement struct {
	Order       []string       `yaml:"order"`
	Width       map[string]int `yaml:"width"`
	BottomOrder []string       `yaml:"bottom_order,omitempty"`
}

type playerLayoutFile struct {
	Version int               `yaml:"version"`
	Layout  playerArrangement `yaml:"layout"`
}

func playerDefaultArrangement() playerArrangement {
	return playerArrangement{Order: []string{playerPaneSources, playerPaneDiscover, ModeQueue}, Width: map[string]int{
		playerPaneSources: 18, playerPaneDiscover: 42, ModeQueue: 32,
	}, BottomOrder: []string{playerBottomNowPlaying, playerBottomVolume}}
}

func playerCopyArrangement(a playerArrangement) playerArrangement {
	b := playerArrangement{
		Order: slices.Clone(a.Order), Width: make(map[string]int, len(a.Width)),
		BottomOrder: slices.Clone(a.BottomOrder),
	}
	for name, width := range a.Width {
		b.Width[name] = width
	}
	return b
}

// playerValidateArrangement accepts Sources, Discover and one right-hand pane,
// which shows either the queue or details.
func playerValidateArrangement(a playerArrangement) error {
	if a.BottomOrder != nil && (len(a.BottomOrder) != 2 ||
		!slices.Contains(a.BottomOrder, playerBottomNowPlaying) || !slices.Contains(a.BottomOrder, playerBottomVolume)) {
		return errors.New("invalid bottom pane order")
	}
	expected := playerDefaultArrangement()
	if slices.Contains(a.Order, playerPaneDetails) {
		expected.Width[playerPaneDetails] = expected.Width[ModeQueue]
		delete(expected.Width, ModeQueue)
	}
	if len(a.Order) != len(expected.Order) || len(a.Width) != len(expected.Order) {
		return errors.New("invalid pane count")
	}
	seen := make(map[string]bool)
	for _, id := range a.Order {
		if _, ok := expected.Width[id]; !ok || seen[id] {
			return fmt.Errorf("invalid or duplicate pane %q", id)
		}
		seen[id] = true
		if a.Width[id] < playerPaneMinimum(id) || a.Width[id] > 1000 {
			return fmt.Errorf("invalid width for pane %q", id)
		}
	}
	return nil
}

func playerPaneMinimum(id string) int {
	if id == playerPaneDiscover {
		return playerDefaultArrangement().Width[id]
	}
	return 8
}

// playerReadLayout returns the saved arrangement, or the default when no
// current file exists.
func playerReadLayout(path string) (playerArrangement, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path derives from the user-selected config file.
	if errors.Is(err, os.ErrNotExist) {
		return playerDefaultArrangement(), nil
	}
	if err != nil {
		return playerArrangement{}, err
	}
	var version struct {
		Version int `yaml:"version"`
	}
	if err := yaml.Unmarshal(data, &version); err == nil && version.Version == playerLayoutVersionV1 {
		return playerMigrateLayoutV1(data), nil
	}
	var file playerLayoutFile
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		return playerArrangement{}, fmt.Errorf("invalid player layout: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return playerArrangement{}, fmt.Errorf("invalid player layout: multiple documents")
	}
	if file.Version != playerLayoutVersion {
		return playerArrangement{}, fmt.Errorf("unsupported player layout version %d", file.Version)
	}
	if err := playerValidateArrangement(file.Layout); err != nil {
		return playerArrangement{}, fmt.Errorf("invalid player layout: %w", err)
	}
	if file.Layout.BottomOrder == nil {
		file.Layout.BottomOrder = playerDefaultArrangement().BottomOrder
	}
	return file.Layout, nil
}

// playerMigrateLayoutV1 keeps a valid Listening Desk arrangement from a
// version 1 file and otherwise falls back to the default.
func playerMigrateLayoutV1(data []byte) playerArrangement {
	var file struct {
		Layouts map[string]playerArrangement `yaml:"layouts"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		return playerDefaultArrangement()
	}
	desk, ok := file.Layouts["listening-desk"]
	if !ok || playerValidateArrangement(desk) != nil {
		return playerDefaultArrangement()
	}
	if desk.BottomOrder == nil {
		desk.BottomOrder = playerDefaultArrangement().BottomOrder
	}
	return desk
}

// playerSaveLayout replaces only a valid or obsolete file. A bad or future
// file stays untouched until the user explicitly chooses Reset.
func playerSaveLayout(path string, arrangement playerArrangement, resetInvalid bool) error {
	if err := playerValidateArrangement(arrangement); err != nil {
		return err
	}
	if _, err := playerReadLayout(path); err != nil {
		var pathErr *os.PathError
		if !resetInvalid || errors.As(err, &pathErr) {
			return err
		}
	}
	file := playerLayoutFile{Version: playerLayoutVersion, Layout: playerCopyArrangement(arrangement)}
	data, err := yaml.Marshal(file)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".player-layout-*.yaml")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, path)
}
