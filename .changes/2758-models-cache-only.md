# /v1/models serves from cache only; live catalog discovery moves to a refresh endpoint

`/v1/models` no longer fetches provider feeds in the request path. Discovery
runs through `POST /api/models/live-catalog/refresh` (dashboard Sync) and a
daily background pass; stale entries serve immediately while refresh runs
behind. A slow or dead provider can no longer stall model discovery.
