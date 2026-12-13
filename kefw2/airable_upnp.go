package kefw2

import (
	"encoding/json"
	"fmt"
	"strings"
)

// UPnP/DLNA media server methods for the AirableClient.
// Access local media servers like Plex, Sonos, etc.

// GetMediaServers returns the list of available UPnP/DLNA media servers.
// Entry point: ui:/upnp.
func (a *AirableClient) GetMediaServers() (*RowsResponse, error) {
	return a.GetRows("ui:/upnp", 0, 19)
}

// BrowseMediaServer browses the root of a media server.
// serverPath should be in format: upnp:/uuid:{uuid}?itemType=server.
func (a *AirableClient) BrowseMediaServer(serverPath string) (*RowsResponse, error) {
	return a.GetRows(serverPath, 0, 50)
}

// BrowseContainer browses a container (folder/album) on a media server.
// containerPath should be in format: upnp:/uuid:{uuid}/{containerID}?itemType=container.
func (a *AirableClient) BrowseContainer(containerPath string) (*RowsResponse, error) {
	return a.GetRows(containerPath, 0, 100)
}

// BrowseContainerAll browses a container and fetches ALL items with pagination.
// Use this for interactive browsing where the full list is needed.
func (a *AirableClient) BrowseContainerAll(containerPath string) (*RowsResponse, error) {
	return a.GetAllRows(containerPath)
}

// BrowseContainerPaged browses a container with pagination.
func (a *AirableClient) BrowseContainerPaged(containerPath string, from, to int) (*RowsResponse, error) {
	return a.GetRows(containerPath, from, to)
}

// SearchMediaServers searches across all media servers.
// Uses the built-in UPnP search functionality.
func (a *AirableClient) SearchMediaServers(query string, searchFields ...string) (*RowsResponse, error) {
	// Default search fields
	fields := "artist,album,title"
	if len(searchFields) > 0 {
		fields = ""
		for i, f := range searchFields {
			if i > 0 {
				fields += ","
			}
			fields += f
		}
	}

	// The search path format from HAR: upnp:searchOnServers?search=artist,album,title
	// Then we need to submit the search query
	searchPath := fmt.Sprintf("upnp:searchOnServers?search=%s", fields)

	// First get the search form
	resp, err := a.GetRows(searchPath, 0, 19)
	if err != nil {
		return nil, fmt.Errorf("failed to get search form: %w", err)
	}

	// TODO: Implement form-based search submission for UPnP
	// For now, return the search menu which may contain search input
	_ = query // Will be used in form submission

	return resp, nil
}

// GetPlayQueue returns a complete, fresh play queue, bypassing the browsing
// cache. It rejects changes in count or version while paging. If the speaker
// omits versions, same-count changes cannot be detected. The queue may still
// change immediately after the final page.
func (a *AirableClient) GetPlayQueue() (*RowsResponse, error) {
	uncached := *a
	uncached.Cache = nil
	const path = "playlists:pq/getitems"
	resp, err := uncached.GetRows(path, 0, 32766)
	if err != nil {
		return nil, err
	}
	if !resp.countReported {
		return nil, fmt.Errorf("invalid queue response: missing rowsCount")
	}
	if resp.RowsRedirect != "" || resp.RowsCount < 0 || len(resp.Rows) > resp.RowsCount {
		return nil, fmt.Errorf("invalid queue response: count=%d rows=%d redirect=%q",
			resp.RowsCount, len(resp.Rows), resp.RowsRedirect)
	}
	if len(resp.Rows) == resp.RowsCount {
		return resp, nil
	}
	batchSize := len(resp.Rows)
	if batchSize == 0 {
		return nil, fmt.Errorf("incomplete queue: expected %d rows but received none", resp.RowsCount)
	}

	allRows := resp.Rows
	for from := batchSize; from < resp.RowsCount; {
		pageSize := min(batchSize, resp.RowsCount-from)
		batch, err := uncached.GetRows(path, from, from+pageSize-1)
		if err != nil {
			return nil, fmt.Errorf("fetching queue at offset %d: %w", from, err)
		}
		if batch.RowsCount != resp.RowsCount || batch.RowsVersion != resp.RowsVersion {
			return nil, fmt.Errorf("queue changed while paging at offset %d (count %d to %d, version %d to %d)",
				from, resp.RowsCount, batch.RowsCount, resp.RowsVersion, batch.RowsVersion)
		}
		if batch.RowsRedirect != "" || len(batch.Rows) == 0 || len(batch.Rows) > pageSize {
			return nil, fmt.Errorf("invalid queue page at offset %d: received %d rows (requested at most %d)",
				from, len(batch.Rows), pageSize)
		}
		allRows = append(allRows, batch.Rows...)
		from += len(batch.Rows)
	}
	resp.Rows = allRows
	return resp, nil
}

// PlayUPnPContainer plays all tracks from a container (album/folder).
// This follows the pattern: clear playlist → add all items → play from index 0.
func (a *AirableClient) PlayUPnPContainer(containerPath string) error {
	// Get the container contents
	resp, err := a.BrowseContainer(containerPath)
	if err != nil {
		return fmt.Errorf("failed to browse container: %w", err)
	}

	// Filter to only audio tracks
	var tracks []ContentItem
	for _, item := range resp.Rows {
		if item.Type == ContentTypeAudio {
			tracks = append(tracks, item)
		}
	}

	if len(tracks) == 0 {
		return fmt.Errorf("no audio tracks found in container")
	}

	return a.PlayUPnPTracks(tracks)
}

// PlayUPnPTracks plays a list of UPnP tracks using playlist-based playback.
// Pattern: clear playlist → add items via pl/addexternalitems → play from player:player/control.
func (a *AirableClient) PlayUPnPTracks(tracks []ContentItem) error {
	if len(tracks) == 0 {
		return fmt.Errorf("no tracks provided")
	}
	ctx := a.context()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("preparing tracks for playlist: %w", err)
	}

	// Step 1: Clear the playlist
	if err := a.ClearPlaylist(); err != nil {
		return fmt.Errorf("failed to clear playlist: %w", err)
	}

	// Step 2: Add tracks to playlist
	items := make([]map[string]interface{}, len(tracks))
	for i, track := range tracks {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("preparing tracks for playlist: %w", err)
		}
		// Build nsdkRoles as JSON string (this is how the API expects it)
		nsdkRoles := buildUPnPTrackRoles(&track)
		nsdkRolesJSON, err := json.Marshal(nsdkRoles)
		if err != nil {
			return fmt.Errorf("failed to marshal track roles: %w", err)
		}
		items[i] = map[string]interface{}{
			"nsdkRoles": string(nsdkRolesJSON),
		}
	}

	addPayload := map[string]interface{}{
		fieldPath: "playlists:pl/addexternalitems",
		fieldRole: roleActivate,
		fieldValue: map[string]interface{}{
			fieldItems:      items,
			fieldPlaylistID: "0",
			"mode":          "append",
		},
	}

	if _, err := a.SetData(addPayload); err != nil {
		return fmt.Errorf("failed to add tracks to playlist: %w", err)
	}

	// Step 3: Play from the playlist
	firstTrack := tracks[0]
	trackRoles := buildUPnPTrackRoles(&firstTrack)

	playPayload := map[string]interface{}{
		fieldPath: pathPlayerControl,
		fieldRole: roleActivate,
		fieldValue: map[string]interface{}{
			"trackRoles": trackRoles,
			fieldType:    "itemInContainer",
			"index":      0,
			fieldControl: controlPlay,
			fieldMediaRoles: map[string]interface{}{
				fieldType:          ContentTypeContainer,
				fieldContainerType: containerTypeNone,
				fieldTitle:         "PlayQueue tracks",
				"mediaData": map[string]interface{}{
					fieldMetaData: map[string]interface{}{
						"playLogicPath": "playlists:playlogic",
					},
				},
				fieldPath: "playlists:pq/getitems",
			},
		},
	}

	if _, err := a.SetData(playPayload); err != nil {
		return fmt.Errorf("failed to play tracks: %w", err)
	}

	return nil
}

// buildUPnPTrackRoles constructs the track roles for UPnP playback.
func buildUPnPTrackRoles(track *ContentItem) map[string]interface{} {
	roles := map[string]interface{}{
		fieldPath:  track.Path,
		fieldTitle: track.Title,
		fieldType:  track.Type,
	}

	if track.Icon != "" {
		roles["icon"] = track.Icon
	}

	// Add media data
	if track.MediaData != nil {
		mediaData := map[string]interface{}{}

		// Metadata - preserve original serviceID if available, default to UPnP for local content
		serviceID := "UPnP"
		if track.MediaData.MetaData.ServiceID != "" {
			serviceID = track.MediaData.MetaData.ServiceID
		}
		metaData := map[string]interface{}{
			"serviceID": serviceID,
		}
		if track.MediaData.MetaData.Artist != "" {
			metaData["artist"] = track.MediaData.MetaData.Artist
		}
		if track.MediaData.MetaData.Album != "" {
			metaData["album"] = track.MediaData.MetaData.Album
		}
		if track.MediaData.MetaData.Genre != "" {
			metaData["genre"] = track.MediaData.MetaData.Genre
		}
		if track.MediaData.MetaData.Composer != "" {
			metaData["composer"] = track.MediaData.MetaData.Composer
		}
		// Airable-specific metadata for radio/podcast content
		if track.MediaData.MetaData.Live {
			metaData["live"] = true
		}
		if track.MediaData.MetaData.ContentPlayContextPath != "" {
			metaData["contentPlayContextPath"] = track.MediaData.MetaData.ContentPlayContextPath
		}
		if track.MediaData.MetaData.PrePlayPath != "" {
			metaData["prePlayPath"] = track.MediaData.MetaData.PrePlayPath
		}
		if track.MediaData.MetaData.MaximumRetryCount > 0 {
			metaData["maximumRetryCount"] = track.MediaData.MetaData.MaximumRetryCount
		}
		mediaData[fieldMetaData] = metaData

		// Resources
		if len(track.MediaData.Resources) > 0 {
			resources := make([]map[string]interface{}, len(track.MediaData.Resources))
			for i, res := range track.MediaData.Resources {
				resources[i] = map[string]interface{}{
					"uri":      res.URI,
					"mimeType": res.MimeType,
				}
				if res.BitRate > 0 {
					resources[i]["bitRate"] = res.BitRate
				}
				if res.Duration > 0 {
					resources[i]["duration"] = res.Duration
				}
				if res.SampleFrequency > 0 {
					resources[i]["sampleFrequency"] = res.SampleFrequency
				}
			}
			mediaData["resources"] = resources
		}

		roles["mediaData"] = mediaData
	}

	// Add context
	if track.Context != nil {
		roles["context"] = map[string]interface{}{
			fieldType:          track.Context.Type,
			fieldTitle:         track.Context.Title,
			fieldContainerType: track.Context.ContainerType,
			fieldPath:          track.Context.Path,
		}
	}

	return roles
}

// PlayUPnPTrack plays a single UPnP track.
func (a *AirableClient) PlayUPnPTrack(track *ContentItem) error {
	return a.PlayUPnPTracks([]ContentItem{*track})
}

// PlayUPnPByPath plays content from a UPnP path.
// If it's a container, plays all tracks. If it's a track, plays that track.
func (a *AirableClient) PlayUPnPByPath(path string) error {
	resp, err := a.GetRows(path, 0, 100)
	if err != nil {
		return fmt.Errorf("failed to get content: %w", err)
	}

	// If we got tracks, play them
	var tracks []ContentItem
	for _, item := range resp.Rows {
		if item.Type == ContentTypeAudio {
			tracks = append(tracks, item)
		}
	}

	if len(tracks) > 0 {
		return a.PlayUPnPTracks(tracks)
	}

	// If the path itself is a track (check roles)
	if resp.Roles != nil && resp.Roles.Type == ContentTypeAudio {
		return a.PlayUPnPTrack(resp.Roles)
	}

	return fmt.Errorf("no playable content found at path: %s", path)
}

// GetMediaServerByName finds a UPnP media server by its display name.
// Skips "Search" entries (type="query").
func (a *AirableClient) GetMediaServerByName(name string) (*ContentItem, error) {
	resp, err := a.GetMediaServers()
	if err != nil {
		return nil, fmt.Errorf("failed to get media servers: %w", err)
	}

	for _, item := range resp.Rows {
		if item.Type == "query" {
			continue // Skip search entries
		}
		if item.Title == name {
			return &item, nil
		}
	}
	return nil, fmt.Errorf("media server not found: %s", name)
}

// BrowseUPnPByDisplayPath browses using human-readable title-based paths.
// displayPath: "Music/Albums/Abbey Road" (segments separated by /)
// serverPath: API path of the server to start from (e.g., from config).
//
//	If empty and displayPath is empty, returns the server list.
//	If empty and displayPath is non-empty, returns error.
func (a *AirableClient) BrowseUPnPByDisplayPath(displayPath string, serverPath string) (*RowsResponse, error) {
	// If no display path, return contents of serverPath (or server list)
	if displayPath == "" {
		if serverPath == "" {
			return a.GetMediaServers()
		}
		return a.BrowseContainer(serverPath)
	}

	// Need a server path to browse display paths
	if serverPath == "" {
		return nil, fmt.Errorf("no default server configured; set with: kefw2 config upnp server default <name>")
	}

	// Parse display path into segments (handle escaped slashes)
	segments := splitUPnPDisplayPath(displayPath)

	// Start from server root
	currentPath := serverPath

	// Navigate through each segment
	for _, segment := range segments {
		resp, err := a.BrowseContainer(currentPath)
		if err != nil {
			return nil, fmt.Errorf("failed to browse %s: %w", currentPath, err)
		}

		// Find matching item by title
		found := false
		for _, item := range resp.Rows {
			if item.Title == segment {
				currentPath = item.Path
				found = true
				break
			}
		}

		if !found {
			return nil, fmt.Errorf("path segment not found: %s", segment)
		}
	}

	// Return contents of final path
	return a.BrowseContainer(currentPath)
}

// BrowseUPnPByDisplayPathAll is like BrowseUPnPByDisplayPath but fetches ALL items.
// Use this for interactive browsing where the full list is needed.
func (a *AirableClient) BrowseUPnPByDisplayPathAll(displayPath string, serverPath string) (*RowsResponse, error) {
	// If no display path, return contents of serverPath (or server list)
	if displayPath == "" {
		if serverPath == "" {
			return a.GetMediaServers()
		}
		return a.BrowseContainerAll(serverPath)
	}

	// Need a server path to browse display paths
	if serverPath == "" {
		return nil, fmt.Errorf("no default server configured; set with: kefw2 config upnp server default <name>")
	}

	// Parse display path into segments (handle escaped slashes)
	segments := splitUPnPDisplayPath(displayPath)

	// Start from server root
	currentPath := serverPath

	// Navigate through each segment (use All for each level to find all items)
	for _, segment := range segments {
		resp, err := a.BrowseContainerAll(currentPath)
		if err != nil {
			return nil, fmt.Errorf("failed to browse %s: %w", currentPath, err)
		}

		// Find matching item by title
		found := false
		for _, item := range resp.Rows {
			if item.Title == segment {
				currentPath = item.Path
				found = true
				break
			}
		}

		if !found {
			return nil, fmt.Errorf("path segment not found: %s", segment)
		}
	}

	// Return contents of final path
	return a.BrowseContainerAll(currentPath)
}

// GetContainerTracksRecursive returns all audio tracks from a container, recursively.
// It traverses sub-containers (albums within an artist folder, etc.) to find all tracks.
func (a *AirableClient) GetContainerTracksRecursive(containerPath string) ([]ContentItem, error) {
	return a.getContainerTracksRecursive(containerPath, make(map[string]bool))
}

// Keep playback in server row order, including interleaved tracks and folders.
func (a *AirableClient) getContainerTracksRecursive(containerPath string, active map[string]bool) ([]ContentItem, error) {
	if containerPath == "" {
		return nil, fmt.Errorf("empty UPnP container path")
	}
	if active[containerPath] {
		return nil, fmt.Errorf("UPnP container cycle at %q", containerPath)
	}
	active[containerPath] = true
	defer delete(active, containerPath)
	resp, err := a.BrowseContainerAll(containerPath)
	if err != nil {
		return nil, err
	}
	if resp.Roles != nil && resp.Roles.Type == ContentTypeAudio {
		if resp.Roles.Path == "" {
			return nil, fmt.Errorf("audio track at %q is missing its API path", containerPath)
		}
		return []ContentItem{*resp.Roles}, nil
	}
	var tracks []ContentItem
	for _, item := range resp.Rows {
		if err := a.context().Err(); err != nil {
			return nil, err
		}
		switch item.Type {
		case ContentTypeAudio:
			if item.Path == "" {
				return nil, fmt.Errorf("audio track %q in %q is missing its API path", item.Title, containerPath)
			}
			tracks = append(tracks, item)
		case ContentTypeContainer:
			subTracks, err := a.getContainerTracksRecursive(item.Path, active)
			if err != nil {
				return nil, fmt.Errorf("failed to scan container %q: %w", item.Path, err)
			}
			tracks = append(tracks, subTracks...)
		}
	}
	return tracks, nil
}

// splitUPnPDisplayPath splits a display path into segments, handling escaped slashes.
func splitUPnPDisplayPath(path string) []string {
	if path == "" {
		return nil
	}

	// Replace escaped slashes with placeholder, split, then restore
	const placeholder = "\x00SLASH\x00"
	escaped := strings.ReplaceAll(path, "%2F", placeholder)
	parts := strings.Split(escaped, "/")

	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		// Restore escaped slashes
		segment := strings.ReplaceAll(part, placeholder, "/")
		segments = append(segments, segment)
	}
	return segments
}

// IndexProgress is a callback for reporting indexing progress.
type IndexProgress func(containersScanned, tracksFound int, currentContainer string)

// indexState holds mutable state during recursive indexing.
type indexState struct {
	containersScanned int
	tracksFound       int
	active            map[string]bool
}

// GetAllServerTracks returns ALL audio tracks from a server, recursively scanning all containers.
// The optional progress callback is called periodically to report progress.
func (a *AirableClient) GetAllServerTracks(serverPath string, progress IndexProgress) ([]ContentItem, error) {
	state := &indexState{active: make(map[string]bool)}
	return a.getAllTracksRecursive(serverPath, progress, state)
}

// getAllTracksRecursive is the internal recursive function for getting all tracks.
func (a *AirableClient) getAllTracksRecursive(containerPath string, progress IndexProgress, state *indexState) ([]ContentItem, error) {
	if containerPath == "" {
		return nil, fmt.Errorf("empty UPnP container path")
	}
	if state.active[containerPath] {
		return nil, fmt.Errorf("UPnP container cycle at %q", containerPath)
	}
	state.active[containerPath] = true
	defer delete(state.active, containerPath)
	resp, err := a.BrowseContainerAll(containerPath)
	if err != nil {
		return nil, err
	}
	if resp.Roles != nil && resp.Roles.Type == ContentTypeAudio {
		if resp.Roles.Path == "" {
			return nil, fmt.Errorf("audio track at %q is missing its API path", containerPath)
		}
		return []ContentItem{*resp.Roles}, nil
	}

	state.containersScanned++
	var tracks []ContentItem
	var subContainers []ContentItem

	// Get container title for progress reporting
	containerTitle := ""
	if resp.Roles != nil {
		containerTitle = resp.Roles.Title
	}

	for _, item := range resp.Rows {
		if err := a.context().Err(); err != nil {
			return nil, err
		}
		switch item.Type {
		case ContentTypeAudio:
			if item.Path == "" {
				return nil, fmt.Errorf("audio track %q in %q is missing its API path", item.Title, containerPath)
			}
			tracks = append(tracks, item)
		case ContentTypeContainer:
			subContainers = append(subContainers, item)
		}
	}

	// Update track count and report progress
	state.tracksFound += len(tracks)
	if progress != nil {
		progress(state.containersScanned, state.tracksFound, containerTitle)
	}
	if err := a.context().Err(); err != nil {
		return nil, err
	}

	// Recurse into sub-containers
	for _, container := range subContainers {
		subTracks, err := a.getAllTracksRecursive(container.Path, progress, state)
		if err != nil {
			return nil, fmt.Errorf("failed to scan container %q: %w", container.Path, err)
		}
		tracks = append(tracks, subTracks...)
	}

	return tracks, nil
}
