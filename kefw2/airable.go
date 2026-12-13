package kefw2

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"weak"
)

// AirableClient handles communication with the Airable API on KEF speakers.
// It provides access to streaming services including Radio, Podcasts, UPnP media servers, and Tidal.
type AirableClient struct {
	Speaker    *KEFSpeaker
	HTTPClient *http.Client
	QueueID    string
	Cache      *RowsCache // Optional cache for rows data

	// Dynamically discovered base URLs for services
	RadioBaseURL   string // e.g., "airable:https://8448239770.airable.io"
	PodcastBaseURL string
}

// AirableClientOption configures an AirableClient.
type AirableClientOption func(*AirableClient)

// WithContext binds requests and dependent speaker operations to ctx for the
// lifetime of the configured HTTP transport. A nil context uses
// context.Background. Set custom transports using constructor options; replacing
// HTTPClient or its Transport after construction discards the bound context.
// Reapply WithContext(ctx) before use after such a replacement. Methods without
// an explicit context parameter require a separate client for each independently
// cancellable operation or session. Custom transports must honor request
// contexts to support cancellation.
func WithContext(ctx context.Context) AirableClientOption {
	if ctx == nil {
		ctx = context.Background()
	}
	return func(a *AirableClient) {
		a.bindContext(ctx, true)
	}
}

// airableContextTransport carries context without changing AirableClient's
// public struct layout.
type airableContextTransport struct {
	context    context.Context
	transport  http.RoundTripper
	contextSet bool
	// Identify the option's client without retaining it through reused transports.
	optionOwner weak.Pointer[AirableClient]
}

func (t *airableContextTransport) roundTripper() http.RoundTripper {
	if t.transport == nil {
		return http.DefaultTransport
	}
	return t.transport
}

func (t *airableContextTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.roundTripper().RoundTrip(req)
}

func (t *airableContextTransport) CloseIdleConnections() {
	if closer, ok := t.roundTripper().(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t *airableContextTransport) CancelRequest(req *http.Request) {
	if canceler, ok := t.roundTripper().(interface{ CancelRequest(*http.Request) }); ok {
		canceler.CancelRequest(req)
	}
}

func (a *AirableClient) bindContext(ctx context.Context, contextSet bool) {
	httpClient := *a.HTTPClient
	var owner weak.Pointer[AirableClient]
	if contextSet {
		owner = weak.Make(a)
	}
	if existing, ok := httpClient.Transport.(*airableContextTransport); ok {
		wrapped := *existing
		wrapped.context = ctx
		wrapped.contextSet = contextSet
		wrapped.optionOwner = owner
		httpClient.Transport = &wrapped
	} else {
		httpClient.Transport = &airableContextTransport{
			context: ctx, transport: httpClient.Transport, contextSet: contextSet, optionOwner: owner,
		}
	}
	a.HTTPClient = &httpClient
}

// WithCache enables caching with the given configuration.
func WithCache(config CacheConfig) AirableClientOption {
	return func(a *AirableClient) {
		a.Cache = NewRowsCache(config)
	}
}

// WithDefaultCache enables in-memory caching with default settings.
func WithDefaultCache() AirableClientOption {
	return func(a *AirableClient) {
		a.Cache = NewRowsCache(DefaultCacheConfig())
	}
}

// WithDiskCache enables disk-persisted caching with default settings.
// Uses os.UserCacheDir()/kefw2 for storage.
func WithDiskCache() AirableClientOption {
	return func(a *AirableClient) {
		a.Cache = NewRowsCache(DefaultDiskCacheConfig())
	}
}

// WithHTTPTimeout sets the HTTP client timeout for the Airable client.
// Default is 10 seconds. Use longer timeouts for operations like indexing large libraries.
func WithHTTPTimeout(timeout time.Duration) AirableClientOption {
	return func(a *AirableClient) {
		httpClient := *a.HTTPClient
		httpClient.Timeout = timeout
		a.HTTPClient = &httpClient
	}
}

// ContentItem represents a content item from the Airable API.
// Used across all services (radio, podcast, UPnP, Tidal).
type ContentItem struct {
	Title             string     `json:"title"`
	Type              string     `json:"type"` // "container", "audio", "query", etc.
	ID                string     `json:"id"`
	Path              string     `json:"path"`
	ContainerType     string     `json:"containerType,omitempty"`
	ContainerPlayable bool       `json:"containerPlayable,omitempty"`
	AudioType         string     `json:"audioType,omitempty"` // "audioBroadcast" for radio
	Icon              string     `json:"icon,omitempty"`
	LongDescription   string     `json:"longDescription,omitempty"`
	MediaData         *MediaData `json:"mediaData,omitempty"`
	Images            *ImageSet  `json:"images,omitempty"`
	Context           *Context   `json:"context,omitempty"`
	Value             *Value     `json:"value,omitempty"`
}

// MediaData contains audio resource information and metadata.
type MediaData struct {
	MetaData  MediaMetaData   `json:"metaData,omitempty"`
	Resources []MediaResource `json:"resources,omitempty"`
}

// MediaMetaData contains metadata about the media.
type MediaMetaData struct {
	Artist                  string `json:"artist,omitempty"`
	Album                   string `json:"album,omitempty"`
	Genre                   string `json:"genre,omitempty"`
	Composer                string `json:"composer,omitempty"`
	ServiceID               string `json:"serviceID,omitempty"` // "airableRadios", "UPnP", etc.
	Live                    bool   `json:"live,omitempty"`
	PlayLogicPath           string `json:"playLogicPath,omitempty"`
	ContentPlayContextPath  string `json:"contentPlayContextPath,omitempty"`
	PrePlayPath             string `json:"prePlayPath,omitempty"`
	MaximumRetryCount       int    `json:"maximumRetryCount,omitempty"`
	PlaybackStateChangePath string `json:"playbackStateChangePath,omitempty"` // For Airable podcasts/radio
	RadioStation            bool   `json:"radioStation,omitempty"`            // For Airable radio
}

// MediaResource represents a single audio stream resource.
type MediaResource struct {
	URI             string `json:"uri"`
	MimeType        string `json:"mimeType"`
	BitRate         int    `json:"bitRate,omitempty"`
	Codec           string `json:"codec,omitempty"`
	Duration        int    `json:"duration,omitempty"`        // milliseconds (UPnP)
	SampleFrequency int    `json:"sampleFrequency,omitempty"` // Hz (UPnP)
}

// ImageSet contains multiple image resolutions.
type ImageSet struct {
	Images []Image `json:"images"`
}

// Image represents a single image with dimensions.
type Image struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// Context contains context menu information.
type Context struct {
	Path          string `json:"path,omitempty"`
	Title         string `json:"title,omitempty"`
	Type          string `json:"type,omitempty"`
	ContainerType string `json:"containerType,omitempty"`
}

// Value represents a typed value (used in UPnP responses).
type Value struct {
	Type string `json:"type,omitempty"`
	I32  int    `json:"i32_,omitempty"`
}

// RowsResponse represents a response from the getRows API.
type RowsResponse struct {
	RowsCount    int           `json:"rowsCount"`
	RowsVersion  int           `json:"rowsVersion,omitempty"`
	Rows         []ContentItem `json:"rows"`
	RowsRedirect string        `json:"rowsRedirect,omitempty"`
	Roles        *ContentItem  `json:"roles,omitempty"`

	// countReported records whether a decoded response included rowsCount,
	// so a malformed body such as {} or null is not mistaken for an empty list.
	countReported bool
}

// UnmarshalJSON decodes a rows response and records whether rowsCount was present.
func (r *RowsResponse) UnmarshalJSON(data []byte) error {
	type plain RowsResponse
	var decoded struct {
		plain
		RowsCount *int `json:"rowsCount"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = RowsResponse(decoded.plain)
	if decoded.RowsCount != nil {
		r.RowsCount, r.countReported = *decoded.RowsCount, true
	}
	return nil
}

// SetDataResponse represents a response from the setData API.
type SetDataResponse struct {
	XClass string `json:"xclass,omitempty"`
	Result struct {
		Path string `json:"path,omitempty"`
	} `json:"result,omitempty"`
}

// NewAirableClient creates a new client for the Airable API.
func NewAirableClient(speaker *KEFSpeaker, opts ...AirableClientOption) *AirableClient {
	client := &AirableClient{
		Speaker: speaker,
		HTTPClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		QueueID: "{8b2c3eca-b4ce-4c6f-9f63-fc29928150f4}", // Default queue ID
	}

	var boundContext context.Context
	for _, opt := range opts {
		opt(client)
		if client.HTTPClient == nil {
			continue
		}
		transport, ok := client.HTTPClient.Transport.(*airableContextTransport)
		if !ok || !transport.contextSet || transport.optionOwner.Value() != client {
			continue
		}
		boundContext = transport.context
		httpClient := *client.HTTPClient
		wrapped := *transport
		wrapped.contextSet = false
		wrapped.optionOwner = weak.Pointer[AirableClient]{}
		httpClient.Transport = &wrapped
		client.HTTPClient = &httpClient
	}

	if boundContext != nil && client.HTTPClient != nil {
		client.bindContext(boundContext, false)
	}

	return client
}

// context also supports clients constructed directly with a struct literal.
func (a *AirableClient) context() context.Context {
	if a.HTTPClient != nil {
		if transport, ok := a.HTTPClient.Transport.(*airableContextTransport); ok && transport.context != nil {
			return transport.context
		}
	}
	return context.Background()
}

// Speaker methods translate some timeout errors, so retain the context error as
// well when the caller's context ended during a speaker request.
func airableSpeakerError(ctx context.Context, err error) error {
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			return errors.Join(err, ctxErr)
		}
	}
	return err
}

// SetQueueID sets a custom queue ID for event polling.
func (a *AirableClient) SetQueueID(queueID string) {
	a.QueueID = queueID
}

// GetRows retrieves content rows from the specified path.
// Results are cached if caching is enabled.
func (a *AirableClient) GetRows(path string, from, to int) (*RowsResponse, error) {
	ctx := a.context()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Build cache key including pagination
	cacheKey := fmt.Sprintf("rows:%s:%d:%d", path, from, to)

	// Check cache first
	if a.Cache != nil {
		if cached, ok := a.Cache.Get(cacheKey); ok {
			return cached, nil
		}
	}

	requestURL := fmt.Sprintf("http://%s/api/getRows?path=%s&roles=@all&from=%d&to=%d",
		a.Speaker.IPAddress, url.QueryEscape(path), from, to)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := a.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get rows: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	var rowsResp RowsResponse
	if err := json.Unmarshal(body, &rowsResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	// Cache the result
	if a.Cache != nil {
		a.Cache.Set(cacheKey, &rowsResp)
	}

	return &rowsResp, nil
}

// GetAllRows retrieves all content rows from the specified path by paginating.
// It dynamically determines batch size based on what the API returns (typically ~30).
// Results are cached if caching is enabled.
func (a *AirableClient) GetAllRows(path string) (*RowsResponse, error) {
	if err := a.context().Err(); err != nil {
		return nil, err
	}

	cacheKey := "all:" + path

	// Check cache first
	if a.Cache != nil {
		if cached, ok := a.Cache.Get(cacheKey); ok {
			return cached, nil
		}
	}

	// First request to get initial batch and total count
	// Request 100 but API typically returns ~30 max
	resp, err := a.GetRows(path, 0, 100)
	if err != nil {
		return nil, err
	}

	// If we got all rows, we're done
	if len(resp.Rows) >= resp.RowsCount {
		if a.Cache != nil {
			a.Cache.Set(cacheKey, resp)
		}
		return resp, nil
	}

	// Use actual returned count as batch size (API limits to ~30)
	batchSize := len(resp.Rows)
	if batchSize == 0 {
		return nil, fmt.Errorf("incomplete rows: expected %d rows but received none", resp.RowsCount)
	}

	// Paginate to get remaining rows
	allRows := resp.Rows
	for from := batchSize; from < resp.RowsCount; {
		to := min(from+batchSize, resp.RowsCount) - 1
		batch, err := a.GetRows(path, from, to)
		if err != nil {
			return nil, fmt.Errorf("fetching rows at offset %d: %w", from, err)
		}
		if len(batch.Rows) == 0 {
			return nil, fmt.Errorf("incomplete rows at offset %d: expected %d total rows", from, resp.RowsCount)
		}
		allRows = append(allRows, batch.Rows...)
		from += len(batch.Rows)
	}

	resp.Rows = allRows

	// Cache the complete result
	if a.Cache != nil {
		a.Cache.Set(cacheKey, resp)
	}

	return resp, nil
}

// SetData sends a setData request to the speaker API.
func (a *AirableClient) SetData(payload interface{}) (*SetDataResponse, error) {
	ctx := a.context()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal payload: %w", err)
	}

	requestURL := fmt.Sprintf("http://%s/api/setData", a.Speaker.IPAddress)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewBuffer(payloadJSON))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	// Only an explicit rejection is safe to retry through the authenticated API.
	if resp.StatusCode == http.StatusUnauthorized {
		body, err = a.Speaker.authenticatedSetData(req.Context(), payloadJSON)
		if err != nil {
			return nil, err
		}
	} else if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	var setDataResp SetDataResponse
	if err := json.Unmarshal(body, &setDataResp); err != nil {
		// Some setData calls return empty or non-JSON responses
		return &SetDataResponse{}, nil
	}

	return &setDataResp, nil
}

// GetData retrieves data from the specified path using the getData API.
// Returns the raw JSON response body.
func (a *AirableClient) GetData(path string) ([]byte, error) {
	requestURL := fmt.Sprintf("http://%s/api/getData?path=%s&roles=value",
		a.Speaker.IPAddress, url.QueryEscape(path))

	req, err := http.NewRequestWithContext(a.context(), http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := a.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get data: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	return body, nil
}

// ClearPlaylist clears the current playlist.
func (a *AirableClient) ClearPlaylist() error {
	payload := map[string]interface{}{
		fieldPath: "playlists:pl/clear",
		fieldRole: roleActivate,
		fieldValue: map[string]interface{}{
			fieldPlaylistID: 0,
		},
	}
	_, err := a.SetData(payload)
	return err
}

// PollEvents polls for events from the speaker.
func (a *AirableClient) PollEvents(timeout int) ([]interface{}, error) {
	requestURL := fmt.Sprintf("http://%s/api/event/pollQueue?queueId=%s&timeout=%d",
		a.Speaker.IPAddress, url.QueryEscape(a.QueueID), timeout)

	req, err := http.NewRequestWithContext(a.context(), http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := a.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to poll events: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read events: %w", err)
	}

	var events []interface{}
	if err := json.Unmarshal(body, &events); err != nil {
		return nil, fmt.Errorf("failed to parse events: %w", err)
	}

	return events, nil
}

// GetBestImage returns the URL of the best quality image available.
// Returns empty string if no images are available.
func (item *ContentItem) GetBestImage() string {
	if item.Images == nil || len(item.Images.Images) == 0 {
		return item.Icon
	}

	var best Image
	for _, img := range item.Images.Images {
		if img.Width > best.Width {
			best = img
		}
	}
	if best.URL != "" {
		return best.URL
	}
	return item.Icon
}

// GetThumbnail returns the URL of a small thumbnail image.
// Prefers images around 128px, falls back to icon or best available.
func (item *ContentItem) GetThumbnail() string {
	if item.Images == nil || len(item.Images.Images) == 0 {
		return item.Icon
	}

	// Look for an image close to 128px
	var best Image
	bestDiff := 10000
	for _, img := range item.Images.Images {
		diff := abs(img.Width - 128)
		if diff < bestDiff {
			bestDiff = diff
			best = img
		}
	}
	if best.URL != "" {
		return best.URL
	}
	return item.Icon
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// ========================================
// Tidal Methods (kept for future use)
// ========================================

// GetTidalMenu returns the top-level Tidal menu.
func (a *AirableClient) GetTidalMenu() (*RowsResponse, error) {
	return a.GetRows("ui:/airabletidal", 0, 19)
}

// SearchTidal performs a search on Tidal using form-based submission.
func (a *AirableClient) SearchTidal(query string) (*RowsResponse, error) {
	// Set the search query
	queryPayload := map[string]interface{}{
		fieldPath: "airable:form7:q",
		fieldRole: roleValue,
		fieldValue: map[string]string{
			fieldType:      typeNameString,
			typeNameString: query,
		},
	}
	if _, err := a.SetData(queryPayload); err != nil {
		return nil, fmt.Errorf("failed to set search query: %w", err)
	}

	// Submit the search
	submitPayload := map[string]interface{}{
		fieldPath:  "airable:form7:submit",
		fieldRole:  roleActivate,
		fieldValue: true,
	}
	resp, err := a.SetData(submitPayload)
	if err != nil {
		return nil, fmt.Errorf("failed to submit search: %w", err)
	}

	// Get the search results
	if resp.Result.Path != "" {
		return a.GetRows(resp.Result.Path, 0, 23)
	}

	return nil, fmt.Errorf("no search results path returned")
}

// parseDisplayPath splits a display path into segments, handling %2F escapes.
// Used by both radio and podcast browsing to handle paths like "by Genre/Jazz"
// where names containing "/" are escaped as "%2F".
func parseDisplayPath(path string) []string {
	if path == "" {
		return nil
	}

	// Use a placeholder for escaped slashes, split, then unescape
	const placeholder = "\x00"
	escaped := strings.ReplaceAll(path, "%2F", placeholder)
	segments := strings.Split(escaped, "/")

	// Unescape and clean up
	result := make([]string, 0, len(segments))
	for _, seg := range segments {
		seg = strings.ReplaceAll(seg, placeholder, "/")
		if seg != "" {
			result = append(result, seg)
		}
	}
	return result
}
