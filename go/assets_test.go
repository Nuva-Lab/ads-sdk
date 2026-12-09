package nuvaadmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetAssetDownloadsAdminAndUser(t *testing.T) {
	const (
		id1       = "01a175e0-31b3-da69-176e-0842e6f6602e"
		id2       = "01a175e0-31b3-da69-176e-0842e6f6602f"
		missingID = "01a175e0-31b3-da69-176e-0842e6f66030"
	)
	var gotAuth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/assets/downloads" {
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		var body struct {
			AssetIDs []string `json:"asset_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if len(body.AssetIDs) != 3 || body.AssetIDs[0] != id1 || body.AssetIDs[2] != missingID {
			t.Fatalf("unexpected asset_ids: %+v", body.AssetIDs)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"items": [
				{
					"asset_id": "` + id1 + `",
					"download_url": "https://files.invalid/a",
					"expires_at": "2026-11-07T01:00:00Z",
					"kind": "video",
					"mime": "video/mp4",
					"size_bytes": 2048,
					"label": "Hero Cut",
					"filename": "Hero Cut.mp4"
				},
				{
					"asset_id": "` + id2 + `",
					"download_url": "https://files.invalid/b",
					"expires_at": "2026-11-07T01:00:00Z",
					"kind": "image",
					"mime": "image/png",
					"size_bytes": 512,
					"label": null,
					"filename": "` + id2 + `.png"
				}
			],
			"missing_asset_ids": ["` + missingID + `"]
		}`))
	}))
	defer server.Close()

	admin, err := NewAdminClient(server.URL, "admin-key")
	if err != nil {
		t.Fatalf("NewAdminClient: %v", err)
	}
	user, err := NewUserClient(server.URL, "user-token")
	if err != nil {
		t.Fatalf("NewUserClient: %v", err)
	}

	for _, call := range []func(context.Context, []string) (AssetDownloads, error){
		admin.GetAssetDownloads,
		user.GetAssetDownloads,
	} {
		out, err := call(context.Background(), []string{id1, id2, missingID})
		if err != nil {
			t.Fatalf("GetAssetDownloads: %v", err)
		}
		if len(out.Items) != 2 || out.Items[0].AssetID != id1 || out.Items[0].Filename != "Hero Cut.mp4" {
			t.Fatalf("unexpected items: %+v", out.Items)
		}
		if out.Items[0].Label == nil || *out.Items[0].Label != "Hero Cut" {
			t.Fatalf("expected label Hero Cut, got %+v", out.Items[0].Label)
		}
		if out.Items[1].Label != nil {
			t.Fatalf("expected nil label, got %v", *out.Items[1].Label)
		}
		if len(out.MissingAssetIDs) != 1 || out.MissingAssetIDs[0] != missingID {
			t.Fatalf("unexpected missing_asset_ids: %+v", out.MissingAssetIDs)
		}
	}
	if len(gotAuth) != 2 || gotAuth[0] != "Bearer admin-key" || gotAuth[1] != "Bearer user-token" {
		t.Fatalf("unexpected auth headers: %+v", gotAuth)
	}
}

func TestGetAssetDownloadsValidation(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	admin, err := NewAdminClient(server.URL, "admin-key")
	if err != nil {
		t.Fatalf("NewAdminClient: %v", err)
	}
	tooMany := make([]string, 101)
	for i := range tooMany {
		tooMany[i] = "01a175e0-31b3-da69-176e-0842e6f6602e"
	}
	for _, bad := range [][]string{nil, {}, {"not-a-uuid"}, tooMany} {
		_, err := admin.GetAssetDownloads(context.Background(), bad)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "INVALID_INPUT" {
			t.Fatalf("expected INVALID_INPUT for %v, got %v", bad, err)
		}
	}
	if called {
		t.Fatalf("expected no network call for invalid inputs")
	}
}

func TestGetAssetDownloadsMalformedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items": [{"asset_id": "bad"}], "missing_asset_ids": []}`))
	}))
	defer server.Close()

	user, err := NewUserClient(server.URL, "user-token")
	if err != nil {
		t.Fatalf("NewUserClient: %v", err)
	}
	_, err = user.GetAssetDownloads(context.Background(), []string{"01a175e0-31b3-da69-176e-0842e6f6602e"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "SERVICE_ERROR" {
		t.Fatalf("expected SERVICE_ERROR, got %v", err)
	}
}
