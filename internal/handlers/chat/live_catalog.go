package chat

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	json "encoding/json/v2"

	"golang.org/x/sync/singleflight"

	"9router/proxy/internal/handlers/shared"
	"9router/proxy/internal/models"
	"9router/proxy/internal/providers"
)

// Live model discovery for /v1/models, ported from the upstream
// LIVE_MODEL_RESOLVERS in src/app/api/v1/models/route.js.
//
// Upstream prefers a provider's live catalog over the static registry when a
// connection exists and no explicit enabledModels are configured, which is why
// `kiro` publishes `auto`/`minimax-m2.1` variants that are not in the registry
// and `grok-cli` publishes only the model its account may use.

const (
	liveCatalogTTL       = 5 * time.Minute
	liveCatalogNegTTL    = 60 * time.Second
	liveCatalogFastHTTP  = 10 * time.Second
	kiroCatalogHTTP      = 30 * time.Second
	kiroDefaultRegion    = "us-east-1"
	kiroDefaultContext   = 200_000
	grokCLIBaseURL       = "https://cli-chat-proxy.grok.com/v1"
	grokCLIVersion       = providers.GrokCLIVersion
	grokCLIUserAgent     = providers.GrokCLIUserAgent
	grokCLIIdentifier    = providers.GrokCLIClientIdentifier
	grokCLIDefaultModel  = "grok-build"
	grokCLIDefaultCtxLen = 500_000
	grokCLIDefaultMaxOut = 64_000
)

// Endpoints are variables so tests can point the resolvers at a local server.
var (
	kiroCatalogBaseURL = "https://q.%s.amazonaws.com"
	grokCLICatalogURL  = grokCLIBaseURL + "/models"
)

// LiveCapabilities is the capability block a live resolver can publish
// alongside a model. Kiro does (upstream buildVariants emits
// {thinking, agentic} per synthetic variant); grok-cli does not.
type LiveCapabilities struct {
	Thinking bool `json:"thinking"`
	Agentic  bool `json:"agentic"`

	// A catalogue may also state the model's real windows and effort levels.
	// Carrying them here lets the listing publish the provider's own numbers,
	// so no client has to hard-code an override for a model the provider
	// already describes.
	Vision             bool     `json:"vision,omitempty"`
	ContextWindow      int      `json:"contextWindow,omitempty"`
	MaxOutput          int      `json:"maxOutput,omitempty"`
	ThinkingLevels     []string `json:"thinkingLevels,omitempty"`
	ThinkingDefault    string   `json:"thinkingDefault,omitempty"`
	ThinkingCanDisable bool     `json:"thinkingCanDisable,omitempty"`
}

// LiveModel is one entry of a provider's live catalog.
type LiveModel struct {
	ID            string
	Name          string
	ContextLength int
	MaxOutput     int
	Capabilities  *LiveCapabilities
	// CompletionChat is Mistral's capabilities.completion_chat flag. Nil means
	// the feed did not state one; false marks an embedding/OCR/speech model
	// that must not appear in the Vibe chat catalog.
	CompletionChat *bool
	// LimitsAuthoritative marks a catalogue whose ContextLength/MaxOutput are
	// the provider's own numbers for this exact model, not a best guess. They
	// then outrank the static substring table, which only knows model families
	// and would otherwise report a neighbouring model's window.
	LimitsAuthoritative bool
	// Formats is the lane contract the feed itself declared for this model
	// (OpenCode's api + recommended_api). Nil means the feed stated no lane,
	// so routing keeps the static tables.
	Formats *providers.ModelFormats
}

type liveCatalogEntry struct {
	expiresAt time.Time
	models    []LiveModel
}

var liveCatalogStore = struct {
	mu         sync.RWMutex
	entries    map[string]liveCatalogEntry
	refreshing map[string]bool
}{entries: make(map[string]liveCatalogEntry), refreshing: make(map[string]bool)}

// liveCatalogFlight collapses concurrent discoveries for the same credential
// into one upstream call. Without it, N clients hitting /v1/models while the
// cache is cold would each fan out to the provider API (kiro, grok-cli, custom
// node) before the first result populates the cache.
var liveCatalogFlight singleflight.Group

// pinnedEnabledModels adopts upstream #782: a connection with a pinned model
// list already publishes exactly that list, so a live catalog adds nothing.
func pinnedEnabledModels(cd *shared.ConnectionData) bool {
	if cd == nil || cd.ProviderSpecificData == nil {
		return false
	}
	switch v := cd.ProviderSpecificData["enabledModels"].(type) {
	case []any:
		return len(v) > 0
	case []string:
		return len(v) > 0
	}
	return false
}

// PrewarmLiveCatalogs warms the live catalog cache for every active connection
// before the first client asks /v1/models. It is exported so the app startup
// hook can run it in the background.
//
// In this build resolveLiveCatalog is cache-only (see below), so prewarming
// hydrates the in-memory map from the persisted KV copy — no provider fetch.
func (h *ChatHandler) PrewarmLiveCatalogs(ctx context.Context) {
	if h == nil || h.Repo == nil || ctx == nil {
		return
	}
	conns, err := h.Repo.GetProviderConnections("", false)
	if err != nil {
		return
	}
	for _, conn := range conns {
		if conn == nil || conn.IsActive == 0 {
			continue
		}
		var connData shared.ConnectionData
		if conn.Data != "" {
			_ = json.Unmarshal([]byte(conn.Data), &connData)
		}
		h.resolveLiveCatalog(ctx, conn, &connData, conn.Provider)
	}
}

// resolveLiveCatalog returns the live catalog for a provider connection from
// the cache layers ONLY — the in-memory store, then the KV copy written by the
// last refresh (dashboard sync or the daily background job). It NEVER fetches:
// a slow or dead provider must not stall /v1/models, which previously waited
// out the full 30s kiro timeout on every request after the 5-minute cache
// expired. A provider whose catalog has never been refreshed falls back to
// the static registry in the caller.
//
// Deliberate divergence from upstream (LIVE_MODEL_RESOLVERS in
// src/app/api/v1/models/route.js), which fetches in the request path: this
// build moves discovery to POST /api/models/live-catalog/refresh and
// StartBackgroundLiveCatalogRefresh.
// Pinned connections (upstream d329f9f4): a connection with pinned models
// already publishes exactly that list, so a live catalog cannot add anything —
// and fetching it once per combo leaf is what made /v1/models take minutes at
// thousands of connections.
// pinnedEnabledModels reports whether the operator pinned a model list on the
// connection.
func (h *ChatHandler) resolveLiveCatalog(ctx context.Context, conn *models.ProviderConnection, connData *shared.ConnectionData, providerID string) []LiveModel {
	if conn == nil || connData == nil {
		return nil
	}
	if pinnedEnabledModels(connData) {
		return nil
	}
	if !hasLiveCatalogResolver(providerID) {
		return nil
	}
	accessToken := connData.AccessToken
	if accessToken == "" {
		accessToken = connData.APIKey
	}
	if accessToken == "" && providerID != "opencode" && providerID != "oc" {
		return nil
	}

	cacheKey := liveCatalogKey(providerID, conn, connData)
	if cached, ok := liveCatalogCached(cacheKey); ok {
		return cached
	}
	persisted := h.loadPersistedLiveCatalog(conn.ID)
	if len(persisted) == 0 {
		return nil
	}
	liveCatalogStoreModels(cacheKey, persisted)
	// Upstream publishes formats/token limits from live discovery at store
	// time; keep that feature under the cache-only divergence.
	publishLiveModelFormats(providerID, persisted)
	publishLiveTokenLimits(providerID, persisted)
	return persisted
}

func liveCatalogKey(providerID string, conn *models.ProviderConnection, connData *shared.ConnectionData) string {
	seed := providerID
	if psd := connData.ProviderSpecificData; psd != nil {
		if s, _ := psd["profileArn"].(string); s != "" {
			seed += "|" + s
		} else if s, _ := psd["clientId"].(string); s != "" {
			seed += "|" + s
		}
	}
	if seed == providerID {
		seed += "|" + conn.ID + "|" + liveCatalogRefreshToken(conn) + "|" + connData.AccessToken + "|" + connData.APIKey
	}
	return seed
}

// liveCatalogRefreshToken reads the OAuth refresh token straight from the
// connection blob — ConnectionData only carries the access token.
func liveCatalogRefreshToken(conn *models.ProviderConnection) string {
	if conn == nil || conn.Data == "" {
		return ""
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(conn.Data), &raw); err != nil {
		return ""
	}
	value, _ := raw["refreshToken"].(string)
	return value
}

func liveCatalogCached(key string) ([]LiveModel, bool) {
	liveCatalogStore.mu.RLock()
	defer liveCatalogStore.mu.RUnlock()
	entry, ok := liveCatalogStore.entries[key]
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	return entry.models, true
}

func liveCatalogStoreModels(key string, discovered []LiveModel) {
	liveCatalogStore.mu.Lock()
	defer liveCatalogStore.mu.Unlock()
	liveCatalogStore.entries[key] = liveCatalogEntry{expiresAt: time.Now().Add(liveCatalogTTL), models: discovered}
}

func liveCatalogStoreNegative(key string) {
	liveCatalogStore.mu.Lock()
	defer liveCatalogStore.mu.Unlock()
	liveCatalogStore.entries[key] = liveCatalogEntry{expiresAt: time.Now().Add(liveCatalogNegTTL)}
}

// liveCatalogStale returns the last good catalog whose TTL has passed. Unlike
// liveCatalogCached it ignores the negative cache, so a failed refresh never
// replaces a catalog we already served.
func liveCatalogStale(key string) ([]LiveModel, bool) {
	liveCatalogStore.mu.RLock()
	defer liveCatalogStore.mu.RUnlock()
	entry, ok := liveCatalogStore.entries[key]
	if !ok || len(entry.models) == 0 || time.Now().Before(entry.expiresAt) {
		return nil, false
	}
	return entry.models, true
}

// liveCatalogStartRefresh claims a single background refresh per cache key.
// It returns false when another refresh is already in flight.
func liveCatalogStartRefresh(key string) bool {
	liveCatalogStore.mu.Lock()
	defer liveCatalogStore.mu.Unlock()
	if liveCatalogStore.refreshing[key] {
		return false
	}
	liveCatalogStore.refreshing[key] = true
	return true
}

func (h *ChatHandler) refreshLiveCatalog(ctx context.Context, key, providerID string, fetch func(context.Context, string) []LiveModel, token string, conn *models.ProviderConnection) {
	defer func() {
		liveCatalogStore.mu.Lock()
		delete(liveCatalogStore.refreshing, key)
		liveCatalogStore.mu.Unlock()
	}()
	discovered := fetch(ctx, token)
	if len(discovered) == 0 && liveCatalogRefreshToken(conn) != "" {
		if refreshed, _, err := h.forceRefreshOAuthToken(conn.ID); err == nil && refreshed != "" {
			discovered = fetch(ctx, refreshed)
		}
	}
	if len(discovered) > 0 {
		liveCatalogStoreModels(key, discovered)
		publishLiveModelFormats(providerID, discovered)
	}
}

// publishLiveModelFormats registers every lane contract a feed declared for
// this provider. Feeds are per-credential, but the lane declaration is a
// property of the model on that provider, so one successful catalog refresh
// is enough to route later requests for other connections too.
func publishLiveModelFormats(providerID string, models []LiveModel) {
	declared := make(map[string]providers.ModelFormats)
	for _, model := range models {
		if model.Formats == nil {
			continue
		}
		declared[model.ID] = *model.Formats
	}
	if len(declared) == 0 {
		return
	}
	providers.SetDynamicModelFormats(providerID, declared)
}

// publishLiveTokenLimits routes a live catalogue's own windows into the
// capability chain.
//
// A feed marks the entries whose ContextLength/MaxOutput are the provider's
// own figures for that exact model (LimitsAuthoritative); a resolver's best
// guess is not published, so a static table keeps answering it. Publishing
// replaces the provider's previous live entry, which is what makes the pin
// self-heal: a model the feed stops listing loses its entry on the next pass,
// and the static chain answers again — the OmniRoute reconciler's
// "drop a stale auto pin" half, without a stored override to remove.
//
// The operator's own declarations still win: GetCapabilitiesDetailForModel
// writes a custom row's limits at step 1 and stamps a manual
// ModelCapsOverride last, and both sit ahead of this table.
//
// shortcut: a fetch that returns nothing is recorded as a failure (the negative
// cache) rather than as discovery reporting no window, so a feed that
// legitimately empties keeps its previous pin until it lists something again.
// A genuine failure keeping the last good number is the right trade; upgrade
// only if a provider starts serving an empty catalog as a real state.
func publishLiveTokenLimits(providerID string, discovered []LiveModel) {
	limits := make(map[string][2]int, len(discovered))
	for _, model := range discovered {
		if !model.LimitsAuthoritative {
			continue
		}
		if model.ContextLength <= 0 && model.MaxOutput <= 0 {
			continue
		}
		limits[model.ID] = [2]int{model.ContextLength, model.MaxOutput}
	}
	providers.RegisterLiveProviderTokenLimits(providerID, limits)
}

// declaredModelFormats reads a feed entry's lane declaration. OpenCode states
// `api` (a map keyed by lane name) plus `recommended_api`; the general models
// feed carries the same two keys. Only the three conversation lanes this
// gateway routes translate: chat-completions, responses, and messages. A
// declared single lane wins the target; a multi-lane model keeps the
// recommended one as target and every translated lane as supported.
func declaredModelFormats(entry map[string]any) *providers.ModelFormats {
	lanes := map[string]string{}
	if api, ok := entry["api"].(map[string]any); ok {
		for name := range api {
			if lane, ok := laneFormat(name); ok {
				lanes[lane] = name
			}
		}
	}
	if recommended, ok := entry["recommended_api"].(string); ok {
		if lane, ok1 := laneFormat(recommended); ok1 {
			lanes[lane] = recommended
		}
	}
	if len(lanes) == 0 {
		return nil
	}
	supported := make([]string, 0, len(lanes))
	for lane := range lanes {
		supported = append(supported, lane)
	}
	slices.Sort(supported)
	target := supported[0]
	if recommended, ok := entry["recommended_api"].(string); ok {
		if lane, ok1 := laneFormat(recommended); ok1 {
			target = lane
		}
	}
	return &providers.ModelFormats{TargetFormat: target, SupportedFormats: supported}
}

func laneFormat(name string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "chat-completions", "chat_completions", "openai":
		return providers.FormatOpenAI, true
	case "responses", "openai-responses":
		return providers.FormatOpenAIResponses, true
	case "messages":
		return providers.FormatClaude, true
	}
	return "", false
}

// InvalidateLiveCatalog purges cached live catalog entries for a provider.
// If providerID is empty, it purges all cached entries.
func InvalidateLiveCatalog(providerID string) {
	liveCatalogStore.mu.Lock()
	defer liveCatalogStore.mu.Unlock()
	if providerID == "" {
		liveCatalogStore.entries = make(map[string]liveCatalogEntry)
		liveCatalogStore.refreshing = make(map[string]bool)
		return
	}
	prefix := providerID + "|"
	for k := range liveCatalogStore.entries {
		if k == providerID || strings.HasPrefix(k, prefix) {
			delete(liveCatalogStore.entries, k)
			delete(liveCatalogStore.refreshing, k)
		}
	}
}
