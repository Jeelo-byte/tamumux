package widgets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/jeelo-byte/tamumux/internal/api"
)

const (
	DefaultAtollURL        = "ws://127.0.0.1:9020"
	DefaultAtollBundleID   = "com.tamumux.desktop"
	DefaultAtollActivityID = "tamumux-live-usage"
)

// AtollClient pushes TamuMux live usage activities to Atoll (macOS Dynamic Island
// utility) via AtollRPC JSON-RPC 2.0 over local WebSocket (ws://127.0.0.1:9020).
type AtollClient struct {
	url        string
	bundleID   string
	activityID string
	dialer     *websocket.Dialer

	mu         sync.Mutex
	conn       *websocket.Conn
	authorized bool
	presented  bool
	reqID      atomic.Int64
}

type rpcRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      int64       `json:"id"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type atollColor struct {
	Red   float64 `json:"red"`
	Green float64 `json:"green"`
	Blue  float64 `json:"blue"`
	Alpha float64 `json:"alpha"`
}

type atollIcon struct {
	Type   string `json:"type"`
	Name   string `json:"name,omitempty"`
	Size   int    `json:"size,omitempty"`
	Weight string `json:"weight,omitempty"`
}

type atollTrailing struct {
	Type  string      `json:"type"`
	Text  string      `json:"text,omitempty"`
	Color *atollColor `json:"color,omitempty"`
}

type atollProgress struct {
	Type         string      `json:"type"`
	Height       int         `json:"height,omitempty"`
	CornerRadius int         `json:"cornerRadius,omitempty"`
	Color        *atollColor `json:"color,omitempty"`
}

type atollLiveActivityDescriptor struct {
	ID                     string            `json:"id"`
	BundleIdentifier       string            `json:"bundleIdentifier"`
	Priority               string            `json:"priority"`
	Title                  string            `json:"title"`
	Subtitle               string            `json:"subtitle,omitempty"`
	LeadingIcon            atollIcon         `json:"leadingIcon"`
	TrailingContent        *atollTrailing    `json:"trailingContent,omitempty"`
	ProgressIndicator      *atollProgress    `json:"progressIndicator,omitempty"`
	Progress               float64           `json:"progress"`
	AccentColor            atollColor        `json:"accentColor"`
	AllowsMusicCoexistence bool              `json:"allowsMusicCoexistence"`
	Metadata               map[string]string `json:"metadata"`
}

// NewAtollClient constructs an AtollRPC client targeting ws://127.0.0.1:9020 by default.
func NewAtollClient(wsURL, bundleID string) *AtollClient {
	if wsURL == "" {
		wsURL = DefaultAtollURL
	}
	if bundleID == "" {
		bundleID = DefaultAtollBundleID
	}
	return &AtollClient{
		url:        wsURL,
		bundleID:   bundleID,
		activityID: DefaultAtollActivityID,
		dialer: &websocket.Dialer{
			HandshakeTimeout: 2 * time.Second,
		},
	}
}

// BuildDescriptor builds the Atoll Live Activity descriptor from ServiceStatus.
func (c *AtollClient) BuildDescriptor(st api.ServiceStatus) atollLiveActivityDescriptor {
	sum := FormatSummary(st)
	accent := atollColor{Red: 0.545, Green: 0.114, Blue: 0.173, Alpha: 1.0} // TAMU maroon glow
	if sum.Warning {
		accent = atollColor{Red: 0.95, Green: 0.55, Blue: 0.12, Alpha: 1.0}
	}
	iconName := "bolt.horizontal.circle.fill"
	if !st.Running {
		iconName = "bolt.slash.circle"
	} else if st.ActiveInFlight > 0 {
		iconName = "waveform.circle.fill"
	}
	priority := "normal"
	if sum.Warning || st.ActiveInFlight > 0 {
		priority = "high"
	}
	desc := atollLiveActivityDescriptor{
		ID:               c.activityID,
		BundleIdentifier: c.bundleID,
		Priority:         priority,
		Title:            "TamuMux",
		Subtitle:         sum.Subtitle,
		LeadingIcon: atollIcon{
			Type:   "symbol",
			Name:   iconName,
			Size:   16,
			Weight: "semibold",
		},
		TrailingContent: &atollTrailing{
			Type:  "text",
			Text:  sum.Trailing,
			Color: &accent,
		},
		Progress:               sum.Progress,
		AccentColor:            accent,
		AllowsMusicCoexistence: true,
		Metadata: map[string]string{
			"profile": st.Profile,
			"tokens":  FormatTokens(st.TodayTotalTokens),
		},
	}
	if sum.HasProgress {
		desc.ProgressIndicator = &atollProgress{
			Type:         "bar",
			Height:       4,
			CornerRadius: 2,
			Color:        &accent,
		}
	}
	return desc
}

// Sync connects lazily to Atoll (if running), authorizes once, and presents or
// updates TamuMux's Live Activity. If Atoll is not running, it returns a connection
// error so callers can back off quietly.
func (c *AtollClient) Sync(ctx context.Context, st api.ServiceStatus) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureConnectedLocked(ctx); err != nil {
		return err
	}
	if !c.authorized {
		ok, err := c.checkOrRequestAuthLocked(ctx)
		if err != nil {
			c.closeLocked()
			return err
		}
		if !ok {
			return errors.New("atoll authorization pending or denied in Atoll settings")
		}
		c.authorized = true
	}

	desc := c.BuildDescriptor(st)
	method := "atoll.presentLiveActivity"
	if c.presented {
		method = "atoll.updateLiveActivity"
	}
	if _, err := c.callLocked(ctx, method, map[string]interface{}{"descriptor": desc}); err != nil {
		// If an update failed because the user dismissed the activity, retry with present once.
		if c.presented {
			c.presented = false
			if _, err2 := c.callLocked(ctx, "atoll.presentLiveActivity", map[string]interface{}{"descriptor": desc}); err2 == nil {
				c.presented = true
				return nil
			}
		}
		c.closeLocked()
		return err
	}
	c.presented = true
	return nil
}

// Dismiss removes any active TamuMux Live Activity from Atoll and closes the socket.
func (c *AtollClient) Dismiss(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.closeLocked()

	if !c.presented || c.conn == nil {
		c.presented = false
		return nil
	}
	_, err := c.callLocked(ctx, "atoll.dismissLiveActivity", map[string]interface{}{
		"activityID":       c.activityID,
		"bundleIdentifier": c.bundleID,
	})
	c.presented = false
	return err
}

// Close closes the underlying WebSocket without sending a dismiss RPC.
func (c *AtollClient) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked()
}

func (c *AtollClient) ensureConnectedLocked(ctx context.Context) error {
	if c.conn != nil {
		return nil
	}
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, _, err := c.dialer.DialContext(dialCtx, c.url, http.Header{})
	if err != nil {
		return fmt.Errorf("connect atoll rpc (%s): %w", c.url, err)
	}
	c.conn = conn
	c.authorized = false
	c.presented = false
	return nil
}

func (c *AtollClient) checkOrRequestAuthLocked(ctx context.Context) (bool, error) {
	raw, err := c.callLocked(ctx, "atoll.checkAuthorization", map[string]string{
		"bundleIdentifier": c.bundleID,
	})
	if err == nil {
		var res struct {
			Authorized bool `json:"authorized"`
		}
		if json.Unmarshal(raw, &res) == nil && res.Authorized {
			return true, nil
		}
	}
	raw, err = c.callLocked(ctx, "atoll.requestAuthorization", map[string]string{
		"bundleIdentifier": c.bundleID,
	})
	if err != nil {
		return false, err
	}
	var res struct {
		Authorized bool `json:"authorized"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return false, err
	}
	return res.Authorized, nil
}

func (c *AtollClient) callLocked(ctx context.Context, method string, params interface{}) (json.RawMessage, error) {
	if c.conn == nil {
		return nil, errors.New("atoll rpc not connected")
	}
	id := c.reqID.Add(1)
	deadline := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.conn.SetWriteDeadline(deadline)
	if err := c.conn.WriteJSON(rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}); err != nil {
		return nil, err
	}
	_ = c.conn.SetReadDeadline(deadline)
	for {
		var resp rpcResponse
		if err := c.conn.ReadJSON(&resp); err != nil {
			return nil, err
		}
		// Skip unsolicited server notifications (no ID).
		if resp.ID == 0 {
			continue
		}
		if resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("atoll rpc %s error %d: %s", method, resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	}
}

func (c *AtollClient) closeLocked() {
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
	c.authorized = false
	c.presented = false
}
