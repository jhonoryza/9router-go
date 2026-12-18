<script lang="ts">
  import { untrack } from 'svelte'
  import {
    api,
    type CreateConnectionPayload,
    type FreebuffSessionStatusResponse,
    type ProviderConnection,
    type ProviderNode,
    type ProxyPool,
    type Settings
  } from '../../api/client'
  import { PROVIDER_CATALOG, type ProviderCatalogItem } from '../../lib/providers'
  import ClaudeCacheTtl from '../quota/ClaudeCacheTtl.svelte'
  import { PROVIDER_ID_TO_ALIAS } from '../../lib/models'
  import { emailPrivacy, formatEmailLabel } from '../../lib/privacy'
  import AddConnectionModal from './AddConnectionModal.svelte'
  import ProviderModelsSection from './ProviderModelsSection.svelte'
  import ProviderConnectionsCard from './ProviderConnectionsCard.svelte'
  import ProviderDetailHeader from './ProviderDetailHeader.svelte'
  import ProviderNoticeBanners from './ProviderNoticeBanners.svelte'
  import CompatibleNodeCard from './CompatibleNodeCard.svelte'
  import ProviderNoAuthProxyCard from './ProviderNoAuthProxyCard.svelte'
  import ProviderRiskNoticeModal from './ProviderRiskNoticeModal.svelte'
  import ProviderOAuthModal from './ProviderOAuthModal.svelte'
  import type { ProviderNodeLimitsPatch } from '../../api/client'
  import ProviderHeaderOverridesModal from './ProviderHeaderOverridesModal.svelte'
  import FreePiConnectModal from './FreePiConnectModal.svelte'
  import FreePiAdBanner from './FreePiAdBanner.svelte'
  import EditCompatibleNodeModal from './EditCompatibleNodeModal.svelte'
  import ExportKeysModal from './ExportKeysModal.svelte'
  import ShareProviderModal from './ShareProviderModal.svelte'
  import FreebuffSessionBanner from './FreebuffSessionBanner.svelte'
  import FreebuffAdBanner from './FreebuffAdBanner.svelte'

  interface Props {
    providerId: string
    connections: ProviderConnection[]
    providerNodes: ProviderNode[]
    onBack: () => void
    onRefresh: () => void
    /** Called with the new id after a URL-suffix rename moves this node. */
    onSelectProvider?: (id: string) => void
  }

  let {
    providerId,
    connections = [],
    providerNodes = [],
    onBack,
    onRefresh,
    onSelectProvider
  }: Props = $props()

  // Catalog & Node resolution
  let selectedCatalogItem = $derived<ProviderCatalogItem | undefined>(
    PROVIDER_CATALOG.find((p) => p.id === providerId)
  )
  let selectedNode = $derived<ProviderNode | undefined>(
    providerNodes.find((n) => n.id === providerId)
  )
  let providerName = $derived(selectedNode?.name || selectedCatalogItem?.name || providerId)
  let providerColor = $derived(selectedCatalogItem?.color || '#f59e0b')
  let providerWebsite = $derived(
    selectedCatalogItem?.notice?.apiKeyUrl ||
      selectedCatalogItem?.notice?.signupUrl ||
      selectedCatalogItem?.website ||
      (providerId === 'antigravity' ? 'https://antigravity.google' : '')
  )
  // Upstream parity: "Get API Key" when the notice links straight to a key
  // page, otherwise "Sign up / Learn more".
  let providerWebsiteLabel = $derived(
    selectedCatalogItem?.notice?.apiKeyUrl ? 'Get API Key' : 'Sign up / Learn more'
  )
  let providerNoticeText = $derived(selectedCatalogItem?.notice?.text || '')
  let providerNoticeApiKeyUrl = $derived(selectedCatalogItem?.notice?.apiKeyUrl || '')
  let isOAuth = $derived(selectedCatalogItem?.category === 'oauth')
  // Upstream parity: providers with authModes ["apikey","oauth"] offer both an
  // OAuth login and a manual API Key button (data-driven, category-independent
  // so freeTier kimchi is covered too — mirrors upstream hasDualAuthModes).
  let authModes = $derived(selectedCatalogItem?.authModes || [])
  let hasDualAuthModes = $derived(
    !selectedNode && authModes.includes('oauth') && authModes.includes('apikey')
  )
  // Upstream per-provider button labels ([id]/page.js).
  let oauthButtonLabel = $derived(
    providerId === 'xai' ? 'Grok Build OAuth' : providerId === 'kimi' ? 'Kimi Coding OAuth' : 'OAuth'
  )
  let apiKeyButtonLabel = $derived(
    providerId === 'xai'
      ? 'xAI API Key'
      : providerId === 'kimi'
        ? 'Kimi API Key'
        : providerId === 'qoder'
          ? 'PAT'
          : 'API Key'
  )
  // Upstream parity: only the explicit noAuth flag hides the Connections card
  // ([id]/page.js isFreeNoAuth = !!FREE_PROVIDERS[id]?.noAuth). Category "free"
  // is NOT equivalent — kiro/gemini-cli are free with noAuth:false and still
  // need their Connect/OAuth + API Key buttons.
  let isNoAuth = $derived(selectedCatalogItem?.noAuth === true)

  // Filtered connections for this provider, sorted by priority ASC
  let providerConnections = $derived(
    connections
      .filter((c) => c.provider === providerId)
      .sort((a, b) => (a.priority ?? 999999) - (b.priority ?? 999999))
  )
  let isProviderAllDisabled = $derived(
    providerConnections.length > 0 && providerConnections.every((c) => c.isActive === 0)
  )
  let isProviderActive = $derived(providerConnections.some((c) => c.isActive === 1))
  let isLeaseProvider = $derived(providerId === 'minimax-code' || providerId === 'minimax-code-global')


  // Risk notice is driven by the connection's auth type (OAuth / subscription
  // providers) and the upstream registry notice text — never by a hardcoded
  // provider id such as `antigravity`.
  let hasRiskNotice = $derived(
    providerConnections.some((c) => c.authType === 'oauth') ||
    Boolean(selectedCatalogItem?.notice?.text?.includes('RISK_NOTICE'))
  )

  // MiniMax Code lease auth: the connection borrows the desktop app's sign-in
  // over its local broker, so there is no browser login and no stored refresh
  // token. Only the two MiniMax Code lanes have that broker.

  // Free provider proxy & rotation state
  let freeProxyPoolId = $state('none')
  let freeRotateStrategy = $state<'none' | 'round-robin' | 'random'>('none')
  let isSavingFreeProxy = $state(false)
  let savedFreeProxy = $state(false)


  // Storage alias
  let storageAlias = $derived(
    selectedNode?.id || selectedCatalogItem?.alias || PROVIDER_ID_TO_ALIAS[providerId] || providerId
  )


  async function handleToggleProvider(targetActive: boolean) {
    try {
      await Promise.allSettled(
        providerConnections.map((c) => api.updateConnection(c.id, { isActive: targetActive ? 1 : 0 }))
      )
      onRefresh()
    } catch (err) {
      alert(`Toggle provider failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }
  // Upstream parity: compatible-node detection drives the details card,
  // bottom Add button, models section, and edit-node modal.
  let isOpenAICompatibleNode = $derived(!!selectedNode && selectedNode.type === 'openai-compatible')
  let isAnthropicCompatibleNode = $derived(!!selectedNode && selectedNode.type === 'anthropic-compatible')
  let isCompatibleNode = $derived(isOpenAICompatibleNode || isAnthropicCompatibleNode)
  let isResponsesNode = $derived(selectedNode?.apiType === 'responses')


  // Both lists as the toolbar's row shape. The registered grid maps
  // registry + custom models; the compatible list maps custom + legacy
  // alias rows.
  //
  // Caps come from GET /api/models/caps, which resolves BOTH branches: the
  // static registry catalog for a registered provider, and the custom rows
  // a compatible node carries (model_caps.go customModelCaps — a node with
  // only imported models has no static catalog, so that path publishes the
  // saved flags and the capability registry's own resolution). The row's
  // static caps are the fallback for a model the endpoint has not answered
  // yet, so the chips never read all-false on a model that does have them.
  let registeredRows = $derived<ModelRowView[]>(
    allAvailableModels.map((m) => {
      const caps = modelCaps[m.id] ?? m.caps
      return {
        id: m.id,
        name: m.name,
        source: m.isCustom ? 'custom' : 'registry',
        caps: {
          vision: !!caps?.vision,
          reasoning: !!caps?.reasoning,
          search: !!caps?.search,
          free: !!caps?.free,
          jailbreak: !!caps?.jailbreak,
        },
        thinkingLevels: modelCaps[m.id]?.thinkingLevels ?? [],
        deprecated: deprecationFor(providerId, m.id) !== null,
        disabled: disabledModelIds.includes(m.id),
        testStatus: modelTestStatuses[m.id],
        latencyMs: modelTestLatency[m.id],
      }
    })
  )

  let compatibleRowViews = $derived<ModelRowView[]>(
    compatibleRows.map((r) => {
      // A custom row's saved flags arrive through the same caps endpoint;
      // a legacy alias row has no saved block, so the capability registry's
      // own id-based resolution is the only source left.
      const caps = modelCaps[r.id]
      return {
        id: r.id,
        source: r.source,
        caps: {
          vision: !!caps?.vision,
          reasoning: !!caps?.reasoning,
          search: !!caps?.search,
          free: !!caps?.free,
          jailbreak: !!caps?.jailbreak,
        },
        thinkingLevels: caps?.thinkingLevels ?? [],
        deprecated: deprecationFor(providerId, r.id) !== null,
        // The disabledModels KV scope is keyed by the node's storage alias,
        // which for a compatible node is the node id — the same key the
        // registered branch uses. The gate itself already hides these rows
        // from /v1/models (see models_list.go appendConnectionModels); this
        // flag is what makes them selectable and filterable in the UI.
        disabled: disabledModelIds.includes(r.id),
        testStatus: compatibleTestResults[r.id],
        latencyMs: compatibleTestLatency[r.id],
        addedAt: r.addedAt,
      }
    })
  )

  // The list the toolbar filters and both grids render. Registered providers
  // and compatible nodes now share the same rule: the full row set is
  // filtered, and a disabled row stays visible only while the operator is
  // asking to see disabled or unavailable ones.
  let toolbarRows = $derived<ModelRowView[]>(isCompatibleNode ? compatibleRowViews : registeredRows)
  let filteredRows = $derived(applyModelListFilter(toolbarRows, modelListFilter))
  // The grid iterates in the toolbar's order — a Set would silently fall
  // back to registry order and the A–Z / Z–A pick would do nothing. The
  // grid keeps its own membership rule (visible = not disabled) unless the
  // operator asked to see the unusable ones, and still iterates ModelItem
  // because its template reads isCustom and the static caps.
  let gridModels = $derived<ModelItem[]>(
    filteredRows
      .map((r) => allAvailableModels.find((m) => m.id === r.id))
      .filter(
        (m): m is ModelItem =>
          !!m &&
          (modelListFilter.status.disabled ||
            modelListFilter.status.unavailable ||
            !disabledModelIds.includes(m.id))
      )
  )
  let currentSelection = $derived(selectionState(selectedModelIds, filteredRows))
  // Which capabilities the current rows actually carry, so the chips can
  // hide the ones that would empty the list. Computed from toolbarRows —
  // the unfiltered set — so turning a chip on never makes its siblings
  // disappear mid-interaction.
  let availableCaps = $derived({
    thinking: toolbarRows.some((r) => r.caps.reasoning || r.thinkingLevels.length > 0),
    vision: toolbarRows.some((r) => r.caps.vision),
    search: toolbarRows.some((r) => r.caps.search),
    free: toolbarRows.some((r) => r.caps.free),
    jailbreak: toolbarRows.some((r) => r.caps.jailbreak),
  })
  let selectedRowsHaveCustom = $derived(
    toolbarRows.some((r) => selectedModelIds.has(r.id) && r.source !== 'registry')
  )
  // Suggested free models from the provider's public catalog (upstream parity).
  let suggestedModels = $state<SuggestedModel[]>([])
  let suggestedNotAdded = $derived(
    suggestedModels.filter(
      (m) =>
        !builtInModels.some((b) => b.id === m.id) &&
        !providerCustomModels.some((c) => c.id === m.id)
    )
  )
  let allDisabled = $derived(
    allAvailableModels.length > 0 && disabledModelIds.length >= allAvailableModels.length
  )
  let isSyncingModels = $state(false)
  let isRefreshingLiveCatalog = $state(false)
  // hasLiveCatalogResolver mirrors the backend resolver set
  // (chat.hasLiveCatalogResolver): kiro, grok-cli, and compatible nodes.
  let hasLiveCatalogResolver = $derived(
    providerId === 'kiro' ||
      providerId === 'grok-cli' ||
      providerId.startsWith('openai-compatible-') ||
      providerId.startsWith('anthropic-compatible-') ||
      providerId.startsWith('custom-embedding-'),
  )

  async function handleRefreshLiveCatalog() {
    if (isRefreshingLiveCatalog) return
    const pid = providerId
    isRefreshingLiveCatalog = true
    try {
      await api.refreshLiveCatalog(pid)
      if (pid !== providerId) return
      // The published list is read from the persisted catalog on the next
      // request; re-fetch the view's model data so it reflects the refresh.
      const modelsData = await fetchProviderModelsData(providerId, storageAlias)
      customModels = modelsData.customModels
      notifyCustomModelsChanged()
    } catch (err) {
      if (pid === providerId) alert(err instanceof Error ? err.message : 'Live catalog refresh failed')
    } finally {
      if (pid === providerId) isRefreshingLiveCatalog = false
    }
  }
  let modelDeprecationCount = $state(0)

  // Capabilities + thinking levels are resolved server-side (GET /api/models/caps):
  // the catalog ships as a static bundle, but caps depend on the provider
  // registry, the capability tables and the synced models.dev catalog.
  let modelCaps = $state<Record<string, ModelCaps>>({})
  // Options for the per-provider "Thinking:" picker: compatible nodes always
  // offer auto/off/on even with no model capability metadata, and built-in
  // providers include "off" whenever at least one model can disable thinking.
  let providerThinkingLevels = $derived.by(() =>
    computeProviderThinkingOptions({
      modelThinkingLevels: toolbarRows.map((r) => r.thinkingLevels),
      isCompatibleNode,
      currentMode: thinkingLevel,
    }),
  )
  // A picked level only applies to a model that actually supports it, so the
  // displayed id and the copied id never carry a level the provider rejects
  // or a switch mode like auto/off/on.
  function resolveThinkingSuffix(modelId: string): string | null {
    return resolveProviderThinkingSuffix(thinkingLevel, modelCaps[modelId]?.thinkingLevels)
  }
  // Compatible nodes (upstream CompatibleModelsSection): rows = custom models
  // + legacy aliases, both keyed by the node row id; display = node prefix.
  let modelAliases = $state<Record<string, string>>({})
  let newCompatibleModel = $state('')
  let isAddingCompatibleModel = $state(false)
  let isImportingCompatibleModels = $state(false)
  let isImportingLiveCatalogModels = $state(false)
  let compatibleTesting = $state<Record<string, boolean>>({})
  let compatibleTestResults = $state<Record<string, ModelTestStatus>>({})
  let compatibleTestErrors = $state<Record<string, string | null>>({})
  let compatibleTestLatency = $state<Record<string, number>>({})
  let compatibleTestAllRunning = $state(false)
  let isRemovingCompatibleModels = $state(false)
  let canImportCompatible = $derived(providerConnections.some((c) => c.isActive !== 0))

  // Staging panel for "Import from /models": the fetched catalog lives here,
  // not in the active list, until the operator adds a chip. Both import
  // buttons (compatible nodes and the live-catalog providers) share it.
  let showImportPreview = $state(false)
  let isImportPreviewLoading = $state(false)
  let importPreviewModels = $state<ImportPreviewModel[]>([])
  let importPreviewSearch = $state('')
  let importPreviewActiveIds = $derived(
    buildImportPreviewActiveIds(
      compatibleRows.map((r) => r.id),
      providerCustomModels.map((c) => c.id),
      builtInModels.map((b) => b.id),
    )
  )
  let importPreviewTestStatuses = $state<Record<string, ModelTestStatus>>({})
  let importPreviewTestErrors = $state<Record<string, string | null>>({})
  let importPreviewTestLatency = $state<Record<string, number | undefined>>({})
  let isImportPreviewTesting = $state(false)

  function closeImportPreview() {
    showImportPreview = false
    importPreviewSearch = ''
    importPreviewModels = []
    importPreviewTestStatuses = {}
    importPreviewTestErrors = {}
    importPreviewTestLatency = {}
    isImportPreviewTesting = false
  }

  async function openImportPreview(freeOnly = false) {
    if (isImportPreviewLoading) return
    const active = providerConnections.find((c) => c.isActive !== 0)
    if (!active) return
    // Open first, fill second. The panel appears on the click, showing its
    // loading state, instead of the button sitting inert for the length of an
    // upstream fetch (2.6 s for a 460-model catalogue). isImportPreviewLoading
    // drives that state, and the fetch below replaces it with chips.
    isImportPreviewLoading = true
    showImportPreview = true
    try {
      const res = await api.getConnectionModels(active.id)
      const models = res.models || []
      if (models.length === 0) {
        closeImportPreview()
        alert('No models returned from /models.')
        return
      }
      const list: typeof importPreviewModels = []
      for (const m of models) {
        const modelId = typeof m === 'string' ? m : (m.id || m.name || m.model || '')
        if (!modelId) continue
        const providerFree =
          typeof m === 'object' && m !== null && 'isFree' in m && m.isFree === true
        if (freeOnly && !isFreeTierModelId(modelId) && !providerFree) continue
        let caps =
          typeof m === 'object' && m !== null && 'capabilities' in m && m.capabilities
            ? ({ ...(m.capabilities as { vision?: boolean; reasoning?: boolean; free?: boolean }) })
            : undefined
        // Qoder does not suffix free models with "-free"; its catalog carries
        // an is_free flag instead. Carry it into caps so the staged add writes
        // the flag /api/models/caps uses for the Free badge.
        if (providerFree) {
          if (caps) caps.free = true
          else caps = { free: true }
        }
        const obj = typeof m === 'object' && m !== null ? m : ({} as Record<string, unknown>)
        const ctxLen =
          typeof obj.context_length === 'number' ? obj.context_length
          : typeof obj.contextLength === 'number' ? obj.contextLength
          : undefined
        const maxOut =
          typeof obj.max_completion_tokens === 'number' ? obj.max_completion_tokens
          : typeof obj.maxOutputTokens === 'number' ? obj.maxOutputTokens
          : undefined
        list.push({
          id: modelId,
          contextWindow: ctxLen || undefined,
          maxOutput: maxOut || undefined,
          ...(caps ? { caps } : {}),
        })
      }
      list.sort((a, b) => a.id.localeCompare(b.id, undefined, { sensitivity: 'base' }))
      importPreviewModels = list
    } catch (err) {
      closeImportPreview()
      alert(err instanceof Error ? err.message : 'Failed to fetch models')
    } finally {
      isImportPreviewLoading = false
    }
  }

  // A chip add writes the same row the old import-all path wrote: the kind is
  // inferred from the id, and the endpoint-reported limits travel with it so
  // /v1/models keeps publishing them after the row outlives the panel.
  async function handlePreviewAdd(modelId: string) {
    const meta = importPreviewModels.find((m) => m.id === modelId)
    try {
      await api.saveCustomModel(customModelKeyFor(storageAlias, modelId), {
        id: modelId,
        providerAlias: storageAlias,
        type: inferModelKind(modelId),
        ...(meta?.caps ? { caps: meta.caps } : {}),
        ...(meta?.contextWindow ? { contextWindow: meta.contextWindow } : {}),
        ...(meta?.maxOutput ? { maxOutput: meta.maxOutput } : {}),
      })
      await refreshCompatibleModels()
      notifyCustomModelsChanged()
    } catch (err) {
      alert(err instanceof Error ? err.message : 'Failed to add model')
    }
  }

  async function handlePreviewRemove(modelId: string) {
    const row = compatibleRows.find((r) => r.id === modelId)
    try {
      if (row?.source === 'legacyAlias' && row.alias) {
        await api.deleteModelAlias(row.alias)
      } else {
        await api.deleteCustomModel(customModelKeyFor(storageAlias, modelId, row?.kind))
        await pruneDeletedFromDisabled([modelId])
      }
      await refreshCompatibleModels()
      notifyCustomModelsChanged()
    } catch (err) {
      alert(`Failed to remove model: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  // Bulk add for the filtered set: one request for the whole list so a refused
  // id cannot stop the ones after it, and the response names what landed. Each
  // entry carries the same caps and limits a single chip add forwards, or the
  // bulk path would store rows the rest of the gateway cannot size while the
  // one-by-one path sized them correctly.
  async function handlePreviewAddAll(modelIds: string[]) {
    if (isImportPreviewLoading || modelIds.length === 0) return
    isImportPreviewLoading = true
    try {
      const byId = new Map(importPreviewModels.map((m) => [m.id, m]))
      const out = await api.saveCustomModelsBulk({
        providerAlias: storageAlias,
        models: modelIds.map((id) => {
          const meta = byId.get(id)
          return {
            id,
            type: inferModelKind(id),
            ...(meta?.caps?.vision ? { vision: true } : {}),
            ...(meta?.caps?.reasoning ? { reasoning: true } : {}),
            ...(meta?.contextWindow ? { contextWindow: meta.contextWindow } : {}),
            ...(meta?.maxOutput ? { maxOutput: meta.maxOutput } : {}),
          }
        }),
      })
      await refreshCompatibleModels()
      notifyCustomModelsChanged()
      if (out.skipped.length > 0) {
        alert(
          `Added ${out.added.length} of ${modelIds.length}.\n\nNot added:\n` +
            out.skipped.map((s) => `${s.id} — ${s.reason}`).join('\n'),
        )
      }
    } catch (err) {
      alert(err instanceof Error ? err.message : 'Failed to add models')
    } finally {
      isImportPreviewLoading = false
    }
  }

  // Bulk remove for the filtered set. Each id is its own row (or legacy alias),
  // so the deletes are collected and reported together rather than aborting on
  // the first failure.
  async function handlePreviewRemoveAll(modelIds: string[]) {
    if (isImportPreviewLoading || modelIds.length === 0) return
    if (!confirm(`Remove ${modelIds.length} model(s) from ${displayAlias()}? This cannot be undone.`)) return
    isImportPreviewLoading = true
    const failures: string[] = []
    try {
      for (const id of modelIds) {
        const row = compatibleRows.find((r) => r.id === id)
        try {
          if (row?.source === 'legacyAlias' && row.alias) {
            await api.deleteModelAlias(row.alias)
          } else {
            await api.deleteCustomModel(customModelKeyFor(storageAlias, id, row?.kind))
          }
        } catch (err) {
          failures.push(`${id} — ${err instanceof Error ? err.message : String(err)}`)
        }
      }
      await pruneDeletedFromDisabled(
        compatibleRows.filter((r) => r.source === 'custom' && modelIds.includes(r.id)).map((r) => r.id)
      )
      await refreshCompatibleModels()
      notifyCustomModelsChanged()
      if (failures.length > 0) {
        alert(`Removed ${modelIds.length - failures.length} of ${modelIds.length}.\n\nNot removed:\n` + failures.join('\n'))
      }
    } finally {
      isImportPreviewLoading = false
    }
  }

  // Batch probe for the panel's selection. Bounded like Test all
  // (COMPATIBLE_TEST_CONCURRENCY): each probe is a real completion that
  // consumes account quota, so this does not fan out per selected chip.
  async function handlePreviewTestSelected(modelIds: string[]) {
    if (isImportPreviewTesting || modelIds.length === 0) return
    const pid = providerId
    isImportPreviewTesting = true
    try {
      let cursor = 0
      const workers = Array.from({ length: Math.min(COMPATIBLE_TEST_CONCURRENCY, modelIds.length) }, async () => {
        while (cursor < modelIds.length && pid === providerId) {
          await handlePreviewTest(modelIds[cursor++])
        }
      })
      await Promise.allSettled(workers)
    } finally {
      if (pid === providerId) isImportPreviewTesting = false
    }
  }

  // Same probe as the row-level Test button, but the verdict is stored in the
  // panel's own maps so it survives a chip moving between state A and B.
  async function handlePreviewTest(modelId: string) {
    if (importPreviewTestStatuses[modelId] === 'testing') return
    const pid = providerId
    importPreviewTestStatuses[modelId] = 'testing'
    importPreviewTestErrors[modelId] = null
    try {
      const res = await api.testModel(`${storageAlias}/${modelId}`)
      if (pid !== providerId) return
      if (res.latencyMs !== undefined) importPreviewTestLatency[modelId] = res.latencyMs
      const verdict = parseModelTestVerdict(res)
      importPreviewTestStatuses[modelId] = verdict.status
      importPreviewTestErrors[modelId] = verdict.error
    } catch (err) {
      if (pid !== providerId) return
      importPreviewTestStatuses[modelId] = 'error'
      importPreviewTestErrors[modelId] = err instanceof Error ? err.message : 'Model test failed'
    }
  }

  // Settings & Strategies
  let settings = $state<Settings | null>(null)

  // Proxy Pools
  let proxyPools = $state<ProxyPool[]>([])
  let activeProxyPools = $derived(proxyPools.filter((p) => p.isActive))


  // Modals state
  let showRiskNoticeModal = $state(false)
  let isAuthorizingFreebuff = $state(false)
  let authRequest = $state<{ kind: 'oauth' | 'freebuff'; n: number }>({ kind: 'oauth', n: 0 })

  function requestAuth(kind: 'oauth' | 'freebuff' = 'oauth') {
    authRequest = { kind, n: authRequest.n + 1 }
  }

  // The OAuth row a reconnect renews. Cleared as soon as the modal closes so
  // the next ordinary login does not inherit it and silently become a
  // reconnect of a row nobody selected.
  let reconnectConnectionId = $state<string | null>(null)

  function handleOAuthConnected() {
    reconnectConnectionId = null
    onRefresh()
  }


  let showAddKeyModal = $state(false)
  let addConnectionError = $state('')

  let showEditNodeModal = $state(false)
  let showExportKeysModal = $state(false)
  let showShareProviderModal = $state(false)
  // Everything the Share modal can offer in a multi-provider set: the custom
  // nodes (which carry their own endpoint) plus the registered providers this
  // instance actually holds a connection for. A provider with no credential is
  // not shareable — the receiver would get a row that cannot answer.
  let shareableProviders = $derived.by(() => {
    const withConnections = new Set(providerConnections.filter((c) => c.isActive !== 0).map((c) => c.provider))
    const out: Array<{ id: string; name: string; isCompatible: boolean }> = []
    for (const n of providerNodes) out.push({ id: n.id, name: n.name || n.id, isCompatible: true })
    for (const item of PROVIDER_CATALOG) {
      if (withConnections.has(item.id) || withConnections.has(item.alias || '')) {
        out.push({ id: item.id, name: item.name || item.id, isCompatible: false })
      }
    }
    return out
  })
  let showHeaderOverrides = $state(false)
  let showFreePiConnect = $state(false)
  let isFreePi = $derived(providerId === 'free-pi' || storageAlias === 'fp' || storageAlias === 'free-pi')
  let freePiConn = $derived(
    providerConnections.find((c) => c.isActive === 1) ?? providerConnections[0] ?? null
  )
  let freePiResetBusy = $state(false)
  let freePiResetResult = $state<string>('')
  // Freebuff specific state & session tracking
  let isFreebuff = $derived(
    providerId === 'freebuff' || storageAlias === 'fb' || storageAlias === 'freebuff'
  )
  // DeepSeek's credential is renewed by a browser, not by the client: the
  // site's userToken is only issued by a real sign-in, and the WAF's cookie
  // is only renewed by the browser that solves its challenge. So the renewal
  // opens a browser and waits for a human.
  // The session API has to be asked about an account that can actually serve.
  // Connections are ordered by priority, and a disabled one can sort first —
  // its rejected credential reports `banned`/`unauthorized` and blanks the
  // panel while the live seat sits on the next account.
  let selectedFreebuffConnId = $state<string>('')
  let freebuffSessions = $state<Record<string, FreebuffSessionStatusResponse>>({})
  let targetFreebuffConn = $derived.by(() => {
    if (selectedFreebuffConnId) {
      const found = providerConnections.find((c) => c.id === selectedFreebuffConnId)
      if (found) return found
    }
    return providerConnections.find((c) => c.isActive === 1) ?? providerConnections[0]
  })
  let freebuffSession = $state<FreebuffSessionStatusResponse | null>(null)
  let isLoadingSession = $state(false)

  async function loadFreebuffSession() {
    if (!isFreebuff || providerConnections.length === 0) {
      freebuffSession = null
      return
    }
    const target = targetFreebuffConn
    if (!target) {
      freebuffSession = null
      return
    }
    isLoadingSession = true
    try {
      const res = await api.getFreebuffSessionStatus(target.id)
      freebuffSession = res
      if (res && target.id) {
        freebuffSessions = { ...freebuffSessions, [target.id]: res }
      }
      for (const c of providerConnections) {
        if (c.id !== target.id) {
          api.getFreebuffSessionStatus(c.id).then((st) => {
            if (st) {
              freebuffSessions = { ...freebuffSessions, [c.id]: st }
            }
          }).catch(() => {})
        }
      }
    } catch (err) {
      console.error('Failed to fetch Freebuff session status:', err)
      freebuffSession = null
    } finally {
      isLoadingSession = false
    }
  }

  function selectFreebuffAccount(connId: string) {
    selectedFreebuffConnId = connId
    loadFreebuffSession()
  }

  let sessionExpiresInMin = $derived.by(() => {
    if (!freebuffSession?.expiresAt) return null
    const exp = new Date(freebuffSession.expiresAt).getTime()
    const diffMs = exp - Date.now()
    return Math.max(0, Math.round(diffMs / 60000))
  })

  function checkIsActiveSession(modelId: string): boolean {
    if (!isFreebuff || freebuffSession?.status !== 'active' || !freebuffSession?.currentModel) {
      return false
    }
    const cur = freebuffSession.currentModel.toLowerCase().trim()
    const mid = modelId.toLowerCase().trim()
    return mid === cur || mid.endsWith('/' + cur) || cur.endsWith('/' + mid)
  }

  // Ends the active Freebuff session and re-admits it on the chosen model.
  // Freebuff serves one model per session and a session lives an hour even when
  // idle, so this is the only way to change models without waiting it out —
  // and it must stay an explicit user action (each switch spends a session).
  async function switchFreebuffModel(model: string) {
    const target = targetFreebuffConn
    const res = await api.switchFreebuffSession(model, target?.id)
    await loadFreebuffSession()
    onRefresh()
    return res
  }

  async function loadData() {
    const pid = providerId
    try {
      const [settingsData, poolsData] = await Promise.all([
        api.getSettings().catch((): Settings => ({})),
        api.getProxyPools().catch(() => []),
      ])
      if (pid !== providerId) return
      settings = settingsData
      proxyPools = poolsData

      // Extract free provider proxy & rotation settings
      const strategy = settingsData?.providerStrategies?.[providerId]
      if (strategy && !isSavingFreeProxy) {
        freeProxyPoolId = strategy.proxyPoolId || 'none'
        freeRotateStrategy = (strategy.rotateStrategy as 'none' | 'round-robin' | 'random') || 'none'
      }
      if (isFreebuff) {
        loadFreebuffSession()
      }
    } catch (err) {
      console.error('Failed to load provider details:', err)
    }
  }
  $effect(() => {
    if (providerId) untrack(() => loadData())
  })

  async function handleFreeProxyChange(newPool: string, newRotate: 'none' | 'round-robin' | 'random') {
    freeProxyPoolId = newPool
    freeRotateStrategy = newRotate
    isSavingFreeProxy = true
    try {
      const currentStrategies = { ...(settings?.providerStrategies || {}) }
      const currentStrat = { ...(currentStrategies[providerId] || {}) }
      if (newPool === 'none' || !newPool) {
        delete currentStrat.proxyPoolId
      } else {
        currentStrat.proxyPoolId = newPool
      }
      if (newRotate === 'none' || !newRotate) {
        delete currentStrat.rotateStrategy
      } else {
        currentStrat.rotateStrategy = newRotate
      }
      if (Object.keys(currentStrat).length === 0) {
        delete currentStrategies[providerId]
      } else {
        currentStrategies[providerId] = currentStrat
      }
      await api.updateSettings({ providerStrategies: currentStrategies })
      if (settings) settings.providerStrategies = currentStrategies
      savedFreeProxy = true
      setTimeout(() => (savedFreeProxy = false), 1500)
    } catch (err) {
      console.error('Failed to save proxy config:', err)
    } finally {
      isSavingFreeProxy = false
    }
  }
  function confirmRiskAndProceed() {
    if (typeof window !== 'undefined') {
      localStorage.setItem(providerId === 'agy-acp' ? 'agcpy_risk_confirmed' : 'ag_risk_confirmed', 'true')
    }
    showRiskNoticeModal = false
    requestAuth('oauth')
  }

  // antigravity and agy-acp share the Google consumer OAuth client; each
  // exchanges into its own provider's connection rows.

  async function clearFreePiSession() {
    if (!freePiConn || freePiResetBusy) return
    freePiResetBusy = true
    freePiResetResult = ''
    try {
      const res = await api.freePiResetSession(freePiConn.id)
      freePiResetResult = res.released
        ? 'Cleared your other sessions — you can start a new one now.'
        : 'No other session was running.'
    } catch (err) {
      freePiResetResult = err instanceof Error ? err.message : String(err)
    } finally {
      freePiResetBusy = false
    }
  }

  async function handleAddKeyConnection(payload: CreateConnectionPayload) {
    addConnectionError = ''
    try {
      await api.createConnection({
        ...payload,
        provider: payload.provider || providerId,
        name: payload.name || `${providerName} Key`
      })
      showAddKeyModal = false
      onRefresh()
    } catch (err) {
      // Upstream keeps the modal open and shows the error inline.
      addConnectionError = err instanceof Error ? err.message : String(err)
    }
  }

  function openAddKeyModal() {
    addConnectionError = ''
    showAddKeyModal = true
  }

  async function handleDeleteProviderNode(nodeId: string) {
    if (!confirm('Delete custom provider endpoint and all attached credentials?')) return
    try {
      await api.deleteProviderNode(nodeId)
      onBack()
      onRefresh()
    } catch (err) {
      alert(`Delete failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  // Upstream parity: PUT /api/provider-nodes/[id] then refresh the node list.
  //
  // A changed URL suffix renames the provider id, and this page is routed by
  // that id — so a rename has to navigate to the new one or the user lands on a
  // node that no longer exists.
  async function handleSaveEditedNode(data: {
    name: string
    prefix: string
    apiType?: string
    baseUrl: string
    urlSuffix: string
    limits: ProviderNodeLimitsPatch
  }) {
    if (!selectedNode) return
    const previousId = selectedNode.id
    try {
      const res = await api.updateProviderNode(previousId, {
        name: data.name,
        prefix: data.prefix,
        ...(selectedNode.type === 'openai-compatible' && data.apiType ? { apiType: data.apiType } : {}),
        baseUrl: data.baseUrl,
        urlSuffix: data.urlSuffix || undefined
      })
      // The id the server answered with, which differs from the one we sent when the
      // URL suffix changed. The policy is written against that id: the limits columns
      // live on the node's own row, so an edited suffix moves them, and a write aimed
      // at the old id would leave the node looking unlimited.
      const savedId = res?.node?.id || previousId
      try {
        const saved = await api.setProviderNodeLimits(savedId, data.limits)
        selectedNode = { ...selectedNode, id: savedId, limits: saved.limits }
      } catch (err) {
        alert(
          `Provider node saved, but its capacity limits did not: ${err instanceof Error ? err.message : String(err)}`,
        )
      }
      showEditNodeModal = false
      if (savedId !== previousId) {
        onSelectProvider?.(savedId)
      }
      onRefresh()
    } catch (err) {
      alert(`Save failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }

  // Compatible nodes: upstream CompatibleModelsSection handlers.
  //
  // The prefix a model id is published under, not the provider's internal id.
  // Upstream (providers/[id]/page.js:217) resolves it as
  // `isCompatible ? (providerNode?.prefix || providerId) : providerAlias`,
  // where providerAlias is the registry alias ("oc" for opencode). Returning
  // the raw id here published "opencode/nemotron-3-ultra-free" where the
  // gateway serves "oc/nemotron-3-ultra-free", so the copy button handed out
  // an id the router does not resolve. The published prefix is what
  // /v1/models serves, so it is what a copied id has to be.
  // Port of upstream ConnectionRow's secondaryDisplayName: the email when the
</script>

<div class="flex min-w-0 flex-col gap-6 px-1 sm:gap-8 sm:px-0">
<ProviderDetailHeader
  {providerId}
  {providerName}
  {providerColor}
  {providerWebsite}
  {providerWebsiteLabel}
  connectionCount={providerConnections.length}
  {isProviderActive}
  {isProviderAllDisabled}
  apiType={selectedNode?.apiType}
  onBack={onBack}
  onToggleProvider={handleToggleProvider}
/>

  <!-- Claude prompt-cache window: a billing knob that belongs on the provider page. -->
  {#if providerId === 'claude'}
    <ClaudeCacheTtl />
  {/if}

<ProviderNoticeBanners
  {hasRiskNotice}
  {providerNoticeText}
  {providerNoticeApiKeyUrl}
/>
{#if selectedNode}
  <CompatibleNodeCard
    node={selectedNode}
    isAnthropic={isAnthropicCompatibleNode}
    {isResponsesNode}
    onAddKey={openAddKeyModal}
    onExportKeys={() => (showExportKeysModal = true)}
    onShare={() => (showShareProviderModal = true)}
    onEdit={() => (showEditNodeModal = true)}
    onDelete={handleDeleteProviderNode}
  />
{/if}

  {#if isNoAuth}
<ProviderNoAuthProxyCard
  {activeProxyPools}
  {freeProxyPoolId}
  {freeRotateStrategy}
  {isSavingFreeProxy}
  {savedFreeProxy}
  onChange={handleFreeProxyChange}
  onCustomHeaders={() => (showHeaderOverrides = true)}
/>
  {:else}
  <ProviderConnectionsCard
    {providerId}
    {providerConnections}
    {proxyPools}
    {activeProxyPools}
    {settings}
    {isOAuth}
    {isCompatibleNode}
    {isLeaseProvider}
    {hasDualAuthModes}
    {oauthButtonLabel}
    {apiKeyButtonLabel}
    {isFreebuff}
    {isAuthorizingFreebuff}
    {freebuffSessions}
    onRefresh={onRefresh}
    onAddOAuth={() => requestAuth('oauth')}
    onAddKey={openAddKeyModal}
    onFreebuffAuthorize={() => requestAuth('freebuff')}
    onCustomHeaders={() => (showHeaderOverrides = true)}
    onExportKeys={() => (showExportKeysModal = true)}
    onShare={() => (showShareProviderModal = true)}
    onReconnectOAuth={(conn) => {
      reconnectConnectionId = conn.id
      requestAuth('oauth')
    }}
    onSelectFreebuffAccount={selectFreebuffAccount}
    onStrategiesChange={(strategies: Settings['providerStrategies']) => {
      if (settings) settings.providerStrategies = strategies
    }}
  />
  {/if}

  {#snippet freePiBanner()}
    {#if isFreePi && freePiConn}
      <div class="mb-4">
        <FreePiAdBanner connectionId={freePiConn.id} />
        <div class="flex flex-wrap items-center gap-2 rounded-[10px] border border-border-subtle bg-surface-2 px-3 py-2">
          <span class="material-symbols-outlined text-[16px] text-text-muted" aria-hidden="true">layers_clear</span>
          <span class="text-[11px] text-text-muted">Clear this account's other sessions if a stale one blocks a request.</span>
          <button type="button" onclick={clearFreePiSession} disabled={freePiResetBusy}
            class="ml-auto shrink-0 rounded-lg border border-border px-2.5 py-1 text-[11px] font-medium text-text-main hover:bg-surface-3 disabled:cursor-not-allowed disabled:opacity-50">
            {freePiResetBusy ? 'Clearing…' : 'Clear session'}
          </button>
        </div>
        {#if freePiResetResult}
          <p class="mt-1 text-[11px] text-text-muted">{freePiResetResult}</p>
        {/if}
      </div>
    {/if}
  {/snippet}

  {#snippet freebuffBanner(models: Array<{ id: string; name: string }>)}
    {#if isFreebuff}
      <div class="mb-4">
        {#if targetFreebuffConn}
          <FreebuffAdBanner connectionId={targetFreebuffConn.id} />
        {/if}
        <FreebuffSessionBanner
          session={freebuffSession}
          isLoading={isLoadingSession}
          expiresInMin={sessionExpiresInMin}
          onRefresh={loadFreebuffSession}
          {models}
          onSwitch={switchFreebuffModel}
          connections={providerConnections.map((c) => {
            const specific = c.providerSpecificData as Record<string, any> | undefined
            return {
              id: c.id,
              name: formatEmailLabel(c.name || c.email || 'Freebuff Account', $emailPrivacy),
              isActive: c.isActive === 1,
              currentModel: freebuffSessions[c.id]?.currentModel || (specific?.freebuffModel as string) || (specific?.assignedModel as string),
              status: freebuffSessions[c.id]?.status,
            }
          })}
          selectedConnectionId={targetFreebuffConn?.id}
          onSelectConnection={selectFreebuffAccount}
        />
      </div>
    {/if}
  {/snippet}

  <ProviderModelsSection
    providerId={providerId}
    providerConnections={providerConnections}
    selectedNode={selectedNode}
    catalogAlias={selectedCatalogItem?.alias}
    modelPrefix={selectedCatalogItem?.modelPrefix}
    modelsFetcher={selectedCatalogItem?.modelsFetcher}
    isCompatibleNode={isCompatibleNode}
    isAnthropicCompatibleNode={isAnthropicCompatibleNode}
    checkIsActiveSession={checkIsActiveSession}
    freePiBanner={freePiBanner}
    freebuffBanner={freebuffBanner}
  />
</div>

<!-- Modals -->


<ProviderRiskNoticeModal
  isOpen={showRiskNoticeModal}
  onClose={() => (showRiskNoticeModal = false)}
  onConfirm={confirmRiskAndProceed}
/>

<ProviderOAuthModal
  {providerId}
  {providerName}
  {isOAuth}
  request={authRequest}
  onConnected={handleOAuthConnected}
  onRiskNotice={() => (showRiskNoticeModal = true)}
  onAddKey={openAddKeyModal}
  onFreePiConnect={() => (showFreePiConnect = true)}
  onAuthorizingChange={(value: boolean) => (isAuthorizingFreebuff = value)}
  onFreebuffAuthorized={loadFreebuffSession}
  {reconnectConnectionId}
  onModalClose={() => (reconnectConnectionId = null)}
/>




<!-- 5a. Per-provider header overrides (upstream CustomConfigCard parity) -->
<ProviderHeaderOverridesModal
  isOpen={showHeaderOverrides}
  providerId={providerId}
  onClose={() => (showHeaderOverrides = false)}
/>


<FreePiConnectModal
  isOpen={showFreePiConnect}
  onClose={() => (showFreePiConnect = false)}
  onConnected={onRefresh}
/>

<!-- 5b. Edit Compatible Node Modal (upstream EditCompatibleNodeModal parity) -->
<EditCompatibleNodeModal
  isOpen={showEditNodeModal && isCompatibleNode}
  node={selectedNode}
  isAnthropic={isAnthropicCompatibleNode}
  onClose={() => (showEditNodeModal = false)}
  onSave={handleSaveEditedNode}
  onLimitsSaved={(limits) => {
    selectedNode = selectedNode ? { ...selectedNode, limits } : selectedNode
  }}
/>

<!-- 6. Add Key Connection Modal (for non-oauth providers) -->
<AddConnectionModal
  isOpen={showAddKeyModal}
  providerId={providerId}
  providerName={providerName}
  isCompatible={!!selectedNode}
  isAnthropic={selectedNode?.apiType === 'responses'}
  existingNames={connections.map((c) => c.name).filter((n): n is string => !!n)}
  {proxyPools}
  error={addConnectionError}
  onClose={() => {
    addConnectionError = ''
    showAddKeyModal = false
  }}
  onSubmit={handleAddKeyConnection}
  onBulkDone={onRefresh}
/>

<ExportKeysModal
  isOpen={showExportKeysModal}
  providerId={providerId}
  providerName={providerName}
  onClose={() => (showExportKeysModal = false)}
/>
<ShareProviderModal
  isOpen={showShareProviderModal}
  providerId={providerId}
  providerName={providerName}
  isCompatibleNode={isCompatibleNode}
  node={selectedNode}
  connections={providerConnections}
  availableProviders={shareableProviders}
  onClose={() => (showShareProviderModal = false)}
/>
