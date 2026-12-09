package nuvaadmin

import (
	"context"
	"time"
)

const maxAssetDownloadBatch = 100

// AssetDownload holds a temporary direct download URL and metadata for one Asset.
type AssetDownload struct {
	AssetID     string    `json:"asset_id"`
	DownloadURL string    `json:"download_url"`
	ExpiresAt   time.Time `json:"expires_at"`
	Kind        string    `json:"kind"`
	Mime        string    `json:"mime"`
	SizeBytes   int64     `json:"size_bytes"`
	Label       *string   `json:"label,omitempty"`
	Filename    string    `json:"filename"`
}

// AssetDownloads is the response from POST /v1/assets/downloads.
type AssetDownloads struct {
	Items           []AssetDownload `json:"items"`
	MissingAssetIDs []string        `json:"missing_asset_ids"`
}

// GetAssetDownloads returns temporary direct download URLs for up to 100 assets readable by the
// organization's API key. Duplicate IDs are deduplicated while preserving first-seen order.
func (c *AdminClient) GetAssetDownloads(ctx context.Context, assetIDs []string) (AssetDownloads, error) {
	return c.connection.getAssetDownloads(ctx, assetIDs)
}

// GetAssetDownloads returns temporary direct download URLs for up to 100 assets readable by the
// user. Duplicate IDs are deduplicated while preserving first-seen order.
func (c *UserClient) GetAssetDownloads(ctx context.Context, assetIDs []string) (AssetDownloads, error) {
	return c.connection.getAssetDownloads(ctx, assetIDs)
}

func (c *connection) getAssetDownloads(ctx context.Context, assetIDs []string) (AssetDownloads, error) {
	var out AssetDownloads
	if len(assetIDs) < 1 || len(assetIDs) > maxAssetDownloadBatch {
		return out, invalid("Provide between 1 and 100 asset UUIDs.")
	}
	for _, id := range assetIDs {
		if !uuidPattern.MatchString(id) {
			return out, invalid("Every asset_id must be a UUID.")
		}
	}
	err := c.request(ctx, "POST", "/v1/assets/downloads", nil, struct {
		AssetIDs []string `json:"asset_ids"`
	}{AssetIDs: assetIDs}, &out, "items", "missing_asset_ids")
	if err != nil {
		return out, err
	}
	if out.Items == nil || out.MissingAssetIDs == nil {
		return out, malformed()
	}
	for _, item := range out.Items {
		if !uuidPattern.MatchString(item.AssetID) ||
			item.DownloadURL == "" ||
			item.ExpiresAt.IsZero() ||
			item.Kind == "" ||
			item.Mime == "" ||
			item.SizeBytes < 0 ||
			item.Filename == "" {
			return out, malformed()
		}
	}
	for _, missing := range out.MissingAssetIDs {
		if !uuidPattern.MatchString(missing) {
			return out, malformed()
		}
	}
	return out, nil
}
