package nuvaadmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testOwnerID = "01a175e0-31b3-da69-176e-0842e6f6602e"
const testSessionID = "11111111-1111-4111-8111-111111111111"
const testSessionJSON = `{"id":"` + testSessionID + `","kind":"work","title":"Spring campaign","owner":{"userId":"` + testOwnerID + `","displayName":"Alice"},"createdAt":"2026-10-24T00:00:00Z"}`
const testMessageJSON = `{"ref":{"sessionId":"` + testSessionID + `","messageId":"msg-1"},"role":"user","createdAt":"2026-10-24T00:01:00Z","content":[{"id":"p1","type":"text","format":"plain","text":"Hello"}],"attachments":[],"state":"complete","metadata":{"user":{"userId":"` + testOwnerID + `"}}}`
const testFileJSON = `{"id":"sf_abc123","mime":"image/png","label":"Storyboard frame","download_url":"https://media.example.com/signed","download_url_expires_at":"2026-10-25T00:00:00Z"}`

func TestAdminSessionReadContracts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer admin-key" {
			t.Errorf("wrong authorization header: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/sessions":
			if r.Method != "GET" {
				t.Errorf("expected GET, got %s", r.Method)
			}
			if r.URL.Query().Get("owner") == testOwnerID {
				if r.URL.Query().Get("archived") != "true" || r.URL.Query().Get("limit") != "10" {
					t.Errorf("unexpected query: %s", r.URL.RawQuery)
				}
				fmt.Fprint(w, `{"items":[`+testSessionJSON+`],"nextCursor":"42"}`)
				return
			}
			fmt.Fprint(w, `{"items":[`+testSessionJSON+`],"nextCursor":null}`)
		case "/v1/sessions/" + testSessionID:
			if r.Method != "GET" {
				t.Errorf("expected GET, got %s", r.Method)
			}
			fmt.Fprint(w, testSessionJSON)
		case "/api/rpc":
			if r.Method != "POST" {
				t.Errorf("expected POST, got %s", r.Method)
			}
			var frame struct {
				Version int            `json:"version"`
				ID      string         `json:"id"`
				Method  string         `json:"method"`
				Params  map[string]any `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&frame); err != nil {
				t.Fatal(err)
			}
			if frame.Version != 1 || frame.ID == "" {
				t.Errorf("bad rpc envelope: %+v", frame)
			}
			switch frame.Method {
			case "sessions.history":
				if frame.Params["sessionId"] != testSessionID || frame.Params["limit"] != float64(20) {
					t.Errorf("bad history params: %+v", frame.Params)
				}
				fmt.Fprintf(w, `{"version":1,"type":"result","id":%q,"result":{"items":[%s],"nextCursor":null}}`, frame.ID, testMessageJSON)
			case "sessions.getMessage":
				ref, _ := frame.Params["ref"].(map[string]any)
				if ref["sessionId"] != testSessionID || ref["messageId"] != "msg-1" {
					t.Errorf("bad getMessage params: %+v", frame.Params)
				}
				fmt.Fprintf(w, `{"version":1,"type":"result","id":%q,"result":%s}`, frame.ID, testMessageJSON)
			case "files.get":
				if frame.Params["sessionId"] != testSessionID || frame.Params["id"] != "sf_abc123" {
					t.Errorf("bad files.get params: %+v", frame.Params)
				}
				fmt.Fprintf(w, `{"version":1,"type":"result","id":%q,"result":%s}`, frame.ID, testFileJSON)
			default:
				t.Errorf("unexpected rpc method %s", frame.Method)
				w.WriteHeader(400)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()

	admin, err := NewAdminClient(server.URL, "admin-key")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	all, err := admin.ListSessions(ctx, SessionListOptions{})
	if err != nil || len(all.Items) != 1 || all.Items[0].ID != testSessionID || all.NextCursor != nil {
		t.Fatalf("ListSessions(all) failed: %+v, %v", all, err)
	}

	archived := true
	filtered, err := admin.ListSessions(ctx, SessionListOptions{Owner: testOwnerID, Archived: &archived, Limit: 10})
	if err != nil || len(filtered.Items) != 1 || filtered.NextCursor == nil || *filtered.NextCursor != "42" {
		t.Fatalf("ListSessions(filtered) failed: %+v, %v", filtered, err)
	}

	sess, err := admin.GetSession(ctx, testSessionID)
	if err != nil || sess.ID != testSessionID || sess.Owner.UserID != testOwnerID || sess.Title != "Spring campaign" {
		t.Fatalf("GetSession failed: %+v, %v", sess, err)
	}

	history, err := admin.SessionHistory(ctx, testSessionID, ListOptions{Limit: 20})
	if err != nil || len(history.Items) != 1 || history.Items[0].Ref.MessageID != "msg-1" || history.Items[0].Role != "user" {
		t.Fatalf("SessionHistory failed: %+v, %v", history, err)
	}

	msg, err := admin.GetMessage(ctx, testSessionID, "msg-1")
	if err != nil || msg.Ref.MessageID != "msg-1" || len(msg.Content) != 1 {
		t.Fatalf("GetMessage failed: %+v, %v", msg, err)
	}

	file, err := admin.GetSessionFile(ctx, testSessionID, "sf_abc123")
	if err != nil || file.ID != "sf_abc123" || file.Mime != "image/png" || file.DownloadURL != "https://media.example.com/signed" {
		t.Fatalf("GetSessionFile failed: %+v, %v", file, err)
	}
}

func TestAdminSessionErrorsAndValidation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"version":1,"type":"error","id":"rpc-1","error":{"code":"FORBIDDEN","message":"secret-key denied","retryable":false,"requestId":"req-secret-key"}}`)
	}))
	defer server.Close()

	admin, err := NewAdminClient(server.URL, "secret-key")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// RPC error scrubs secret and maps status code
	_, err = admin.SessionHistory(ctx, testSessionID, ListOptions{})
	var api *APIError
	if !errors.As(err, &api) || api.Code != "FORBIDDEN" || api.StatusCode != http.StatusForbidden || strings.Contains(fmt.Sprint(err), "secret-key") {
		t.Fatalf("unexpected RPC error: %v", err)
	}

	// Local input validation rejects bad inputs before dispatch
	if _, err := admin.ListSessions(ctx, SessionListOptions{Limit: 101}); err == nil {
		t.Fatal("expected error for limit > 100")
	}
	if _, err := admin.ListSessions(ctx, SessionListOptions{Owner: "not-a-uuid"}); err == nil {
		t.Fatal("expected error for non-UUID owner")
	}
	if _, err := admin.GetSession(ctx, "../escape"); err == nil {
		t.Fatal("expected error for invalid session ID")
	}
	if _, err := admin.GetMessage(ctx, testSessionID, ""); err == nil {
		t.Fatal("expected error for empty message ID")
	}
	if _, err := admin.GetSessionFile(ctx, testSessionID, ""); err == nil {
		t.Fatal("expected error for empty file ID")
	}
}
