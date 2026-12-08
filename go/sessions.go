package nuvaadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var rpcSequence atomic.Uint64

// SessionOwner identifies the user who owns a Session or authored a message.
type SessionOwner struct {
	UserID      string  `json:"userId"`
	DisplayName *string `json:"displayName,omitempty"`
}

// Session is a member's Agent Session metadata.
type Session struct {
	ID         string       `json:"id"`
	Kind       string       `json:"kind"`
	Title      string       `json:"title"`
	Owner      SessionOwner `json:"owner"`
	CreatedAt  time.Time    `json:"createdAt"`
	ArchivedAt *time.Time   `json:"archivedAt,omitempty"`
}

// SessionPage is one page of Sessions, newest first.
type SessionPage struct {
	Items      []Session `json:"items"`
	NextCursor *string   `json:"nextCursor"`
}

// SessionListOptions filters and paginates ListSessions.
// Omit Owner to list Sessions across all members of your organization; set Owner to a member's user ID
// to list only that member's Sessions. Archived nil lists active Sessions only; true lists archived only.
type SessionListOptions struct {
	Limit    int
	Cursor   *string
	Owner    string
	Archived *bool
}

// MessageRef identifies a single message within a Session.
type MessageRef struct {
	SessionID string `json:"sessionId"`
	MessageID string `json:"messageId"`
}

// ResourceRef identifies a resource attached to a message.
type ResourceRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// ResourceLink attaches a labeled resource to a message.
type ResourceLink struct {
	Ref   ResourceRef `json:"ref"`
	Label string      `json:"label"`
}

// MessageError describes a public failure recorded on a failed message.
type MessageError struct {
	Code       string  `json:"code"`
	Message    string  `json:"message"`
	Retryable  bool    `json:"retryable"`
	RequestID  *string `json:"requestId,omitempty"`
	Acceptance *string `json:"acceptance,omitempty"`
}

// MessageMetadata carries the author identity for user messages.
type MessageMetadata struct {
	User SessionOwner `json:"user"`
}

// SessionMessage is one message in a Session transcript.
// Content holds the raw JSON message parts so callers can decode known or future part types.
type SessionMessage struct {
	Ref         MessageRef        `json:"ref"`
	Role        string            `json:"role"`
	CreatedAt   time.Time         `json:"createdAt"`
	Content     []json.RawMessage `json:"content"`
	Attachments []ResourceLink    `json:"attachments"`
	ReplyTo     *MessageRef       `json:"replyTo,omitempty"`
	State       string            `json:"state"`
	Error       *MessageError     `json:"error,omitempty"`
	Metadata    *MessageMetadata  `json:"metadata,omitempty"`
	Unread      *bool             `json:"unread,omitempty"`
}

// MessagePage is one page of Session messages.
type MessagePage struct {
	Items      []SessionMessage `json:"items"`
	NextCursor *string          `json:"nextCursor"`
}

// SessionFile is a Session file's metadata and signed download URL.
type SessionFile struct {
	ID                   string    `json:"id"`
	Mime                 string    `json:"mime"`
	Label                string    `json:"label"`
	DownloadURL          string    `json:"download_url"`
	DownloadURLExpiresAt time.Time `json:"download_url_expires_at"`
}

func validSessionID(id string) bool {
	return id != "" && id != "." && id != ".." && validText(id, 255) &&
		strings.IndexFunc(id, func(r rune) bool { return r < 32 || r == 127 || r == '/' }) < 0
}

func validSession(s Session) bool {
	return s.ID != "" && (s.Kind == "main" || s.Kind == "work") && s.Owner.UserID != "" && !s.CreatedAt.IsZero()
}

func validMessage(m SessionMessage) bool {
	if m.Ref.SessionID == "" || m.Ref.MessageID == "" || m.CreatedAt.IsZero() {
		return false
	}
	if m.Role != "user" && m.Role != "assistant" {
		return false
	}
	if m.Content == nil || m.Attachments == nil {
		return false
	}
	switch m.State {
	case "streaming", "complete", "interrupted", "failed":
	default:
		return false
	}
	if m.State == "failed" && m.Error == nil {
		return false
	}
	return true
}

func statusForRPCCode(code string) int {
	switch code {
	case "UNAUTHENTICATED":
		return http.StatusUnauthorized
	case "FORBIDDEN":
		return http.StatusForbidden
	case "NOT_FOUND":
		return http.StatusNotFound
	case "RATE_LIMITED":
		return http.StatusTooManyRequests
	case "SERVICE_BUSY":
		return http.StatusServiceUnavailable
	case "SERVICE_ERROR":
		return http.StatusInternalServerError
	default:
		return http.StatusBadRequest
	}
}

func (c *connection) rpc(ctx context.Context, method string, params any, output any) error {
	if err := ctx.Err(); err != nil {
		return &APIError{Code: "CANCELLED", Message: "Request context ended before dispatch.", cause: err}
	}
	reqID := fmt.Sprintf("rpc-%d", rpcSequence.Add(1))
	payload := struct {
		Version int    `json:"version"`
		ID      string `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{
		Version: 1,
		ID:      reqID,
		Method:  method,
		Params:  params,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return invalid("Request contains invalid JSON values.")
	}
	target := *c.base
	target.Path = c.base.Path + "/api/rpc"
	target.RawQuery = ""
	req, err := http.NewRequestWithContext(ctx, "POST", target.String(), bytes.NewReader(body))
	if err != nil {
		return invalid("Cannot construct request.")
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(req)
	if err != nil {
		code := "CONNECTION_ERROR"
		cause := ctx.Err()
		if cause != nil {
			code = "CANCELLED"
		}
		return &APIError{Code: code, Message: "Backend request did not complete; it is safe to send again.", Retryable: true, cause: cause}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return &APIError{Code: "SERVICE_ERROR", Message: "Backend response was unreadable or too large.", StatusCode: response.StatusCode}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var wire struct {
			Error struct {
				Code      string        `json:"code"`
				Message   string        `json:"message"`
				Retryable *bool         `json:"retryable"`
				Details   []ErrorDetail `json:"details"`
			} `json:"error"`
			RequestID string `json:"request_id"`
		}
		if json.Unmarshal(raw, &wire) != nil || wire.Error.Code == "" || wire.Error.Message == "" || wire.Error.Retryable == nil {
			return &APIError{Code: "SERVICE_ERROR", Message: "Malformed backend error response.", StatusCode: response.StatusCode}
		}
		details := wire.Error.Details
		for i := range details {
			details[i].Path = c.scrub(details[i].Path)
			details[i].Message = c.scrub(details[i].Message)
		}
		return &APIError{
			Code:       c.scrub(wire.Error.Code),
			Message:    c.scrub(wire.Error.Message),
			Retryable:  *wire.Error.Retryable,
			RequestID:  c.scrub(wire.RequestID),
			Details:    details,
			StatusCode: response.StatusCode,
		}
	}
	var frame struct {
		Type   string          `json:"type"`
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			Retryable *bool  `json:"retryable"`
			RequestID string `json:"requestId"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return malformed()
	}
	if frame.Type == "error" {
		if frame.Error == nil || frame.Error.Code == "" || frame.Error.Message == "" || frame.Error.Retryable == nil {
			return malformed()
		}
		rid := frame.Error.RequestID
		if rid == "" {
			rid = frame.ID
		}
		return &APIError{
			StatusCode: statusForRPCCode(frame.Error.Code),
			Code:       c.scrub(frame.Error.Code),
			Message:    c.scrub(frame.Error.Message),
			Retryable:  *frame.Error.Retryable,
			RequestID:  c.scrub(rid),
		}
	}
	if frame.Type != "result" || len(bytes.TrimSpace(frame.Result)) == 0 {
		return malformed()
	}
	decoder := json.NewDecoder(bytes.NewReader(frame.Result))
	decoder.UseNumber()
	if decoder.Decode(output) != nil {
		return malformed()
	}
	return nil
}

// ListSessions lists Sessions across all members of your organization (read-only).
// Set options.Owner to a member's user UUID to filter to that member's Sessions.
// Configure AdminClient with the Agent service base URL when calling Session methods.
func (c *AdminClient) ListSessions(ctx context.Context, options SessionListOptions) (SessionPage, error) {
	var out SessionPage
	query := url.Values{}
	if options.Limit != 0 {
		if options.Limit < 1 || options.Limit > 100 {
			return out, invalid("Limit must be 1–100.")
		}
		query.Set("limit", strconv.Itoa(options.Limit))
	}
	if options.Cursor != nil {
		query.Set("cursor", *options.Cursor)
	}
	if options.Owner != "" {
		if !uuidPattern.MatchString(options.Owner) {
			return out, invalid("Owner must be a user UUID.")
		}
		query.Set("owner", options.Owner)
	}
	if options.Archived != nil {
		query.Set("archived", strconv.FormatBool(*options.Archived))
	}
	err := c.connection.request(ctx, "GET", "/v1/sessions", query, nil, &out, "items", "nextCursor")
	if err == nil {
		if out.Items == nil {
			err = malformed()
		} else {
			for _, item := range out.Items {
				if !validSession(item) {
					err = malformed()
					break
				}
			}
		}
	}
	return out, err
}

// GetSession reads metadata for any member's Session in your organization (read-only).
func (c *AdminClient) GetSession(ctx context.Context, sessionID string) (Session, error) {
	var out Session
	if !validSessionID(sessionID) {
		return out, invalid("A valid session ID is required.")
	}
	err := c.connection.request(ctx, "GET", "/v1/sessions/"+url.PathEscape(sessionID), nil, nil, &out, "id", "kind", "title", "owner", "createdAt")
	if err == nil && (!validSession(out) || out.ID != sessionID) {
		err = malformed()
	}
	return out, err
}

// SessionHistory reads one page of messages from any member's Session in your organization (read-only).
func (c *AdminClient) SessionHistory(ctx context.Context, sessionID string, options ListOptions) (MessagePage, error) {
	var out MessagePage
	if !validSessionID(sessionID) {
		return out, invalid("A valid session ID is required.")
	}
	params := map[string]any{"sessionId": sessionID}
	if options.Limit != 0 {
		if options.Limit < 1 || options.Limit > 100 {
			return out, invalid("Limit must be 1–100.")
		}
		params["limit"] = options.Limit
	}
	if options.Cursor != nil {
		if *options.Cursor == "" {
			return out, invalid("Cursor must be nonempty.")
		}
		params["cursor"] = *options.Cursor
	}
	err := c.connection.rpc(ctx, "sessions.history", params, &out)
	if err == nil {
		if out.Items == nil {
			err = malformed()
		} else {
			for _, item := range out.Items {
				if !validMessage(item) {
					err = malformed()
					break
				}
			}
		}
	}
	return out, err
}

// GetMessage reads a single message from any member's Session in your organization (read-only).
func (c *AdminClient) GetMessage(ctx context.Context, sessionID, messageID string) (SessionMessage, error) {
	var out SessionMessage
	if !validSessionID(sessionID) || messageID == "" || !validText(messageID, 255) {
		return out, invalid("Valid session ID and message ID are required.")
	}
	params := map[string]any{
		"ref": MessageRef{SessionID: sessionID, MessageID: messageID},
	}
	err := c.connection.rpc(ctx, "sessions.getMessage", params, &out)
	if err == nil && (!validMessage(out) || out.Ref.SessionID != sessionID || out.Ref.MessageID != messageID) {
		err = malformed()
	}
	return out, err
}

// GetSessionFile gets metadata and a signed download URL for a file in any member's Session (read-only).
func (c *AdminClient) GetSessionFile(ctx context.Context, sessionID, fileID string) (SessionFile, error) {
	var out SessionFile
	if !validSessionID(sessionID) || fileID == "" || !validText(fileID, 100) {
		return out, invalid("Valid session ID and file ID (1–100 characters) are required.")
	}
	params := map[string]any{
		"sessionId": sessionID,
		"id":        fileID,
	}
	err := c.connection.rpc(ctx, "files.get", params, &out)
	if err == nil && (out.ID != fileID || out.Mime == "" || out.DownloadURL == "" || out.DownloadURLExpiresAt.IsZero()) {
		err = malformed()
	}
	return out, err
}
