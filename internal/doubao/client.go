package doubao

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"doubao-autosignin/internal/config"
)

const (
	BaseURL         = "https://www.doubao.com"
	AccountsBaseURL = "https://accounts.doubao.com"
	UserAgent       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/147.0.0.0 Safari/537.36 SamanthaDoubao/2.41.12 SamanExplorer"
	Aid             = "582478"
	WebAid          = "497858"

	CampaignGroupCode = "pc_incentive_task_mvp_v3"
	DailySigninCode   = "daily_signin"

	PCVersion       = "2.41.12"
	WebPCVersion    = "2.38.7"
	RuntimeVersion  = "5.76.40"
	ChromiumVersion = "147.0.0.0"
	Channel         = "win"
)

var ErrAuthExpired = errors.New("doubao login credential expired")

// APIError represents a non-zero business response or HTTP error from Doubao.
type APIError struct {
	HTTPStatus int
	Code       int
	Msg        string
	LogID      string
}

func (e *APIError) Error() string {
	parts := []string{}
	if e.HTTPStatus != 0 {
		parts = append(parts, fmt.Sprintf("HTTP %d", e.HTTPStatus))
	}
	if e.Code != 0 {
		parts = append(parts, fmt.Sprintf("code=%d", e.Code))
	}
	if e.Msg != "" {
		parts = append(parts, e.Msg)
	}
	if e.LogID != "" {
		parts = append(parts, "logid="+e.LogID)
	}
	return "doubao API error: " + strings.Join(parts, ", ")
}

func IsSystemError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == 710010702
}

// Device holds the stable client-like identity parameters required by the API.
type Device struct {
	DeviceID string
	WebID    string
	TeaUUID  string
	FP       string
}

// NewDevice generates a fresh persistent device identity for a new login.
func NewDevice() Device {
	deviceID := randomDigits(16)
	webID := randomDigits(19)
	return Device{
		DeviceID: deviceID,
		WebID:    webID,
		TeaUUID:  deviceID,
		FP:       "verify_" + deviceID,
	}
}

func randomDigits(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	out := make([]byte, n)
	for i := range out {
		d := int(buf[i]) % 10
		if i == 0 && d == 0 {
			d = 1
		}
		out[i] = byte('0' + d)
	}
	return string(out)
}

func deriveDigits(seed string, n int) string {
	sum := sha256.Sum256([]byte(seed))
	out := make([]byte, n)
	for i := range out {
		d := int(sum[i%len(sum)]+sum[(i*7+3)%len(sum)]) % 10
		if i == 0 && d == 0 {
			d = 1
		}
		out[i] = byte('0' + d)
	}
	return string(out)
}

func resolveDevice(auth config.AuthConfig) Device {
	dev := Device{
		DeviceID: strings.TrimSpace(auth.DeviceID),
		WebID:    strings.TrimSpace(auth.WebID),
		TeaUUID:  strings.TrimSpace(auth.TeaUUID),
		FP:       strings.TrimSpace(auth.FP),
	}
	if dev.DeviceID == "" {
		dev.DeviceID = deriveDigits("doubao-device:"+auth.SidGuard, 16)
	}
	if dev.WebID == "" {
		dev.WebID = deriveDigits("doubao-web:"+auth.SidGuard, 19)
	}
	// The official activity page sends web_id and tea_uuid with the same value.
	dev.TeaUUID = dev.WebID
	if dev.FP == "" {
		dev.FP = "verify_" + dev.DeviceID
	}
	return dev
}

// URISigner signs a request URL and returns it with a_bogus appended.
type URISigner interface {
	SignURL(rawURL, cookieString string) (string, error)
}

// requestBodySigner is implemented by signers that include the POST body in a_bogus.
type requestBodySigner interface {
	SignRequestWithBody(method, rawURL, cookieString, body string) (string, error)
}

// Client calls signed Doubao web API endpoints using sid_guard and a pure-Go bdms signer.
type Client struct {
	httpClient *http.Client
	signer     URISigner
	auth       config.AuthConfig
	session    map[string]string
	device     Device
	msToken    string
	webTabID   string
	now        func() time.Time
}

// NewClient constructs an API client with in-memory session cookies from heartbeat.
func NewClient(httpClient *http.Client, sg URISigner, auth config.AuthConfig, session map[string]string) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if session == nil {
		session = map[string]string{}
	}
	return &Client{
		httpClient: httpClient,
		signer:     sg,
		auth:       auth,
		session:    session,
		device:     resolveDevice(auth),
		msToken:    newMsToken(),
		webTabID:   newUUID(),
		now:        time.Now,
	}
}

func newMsToken() string {
	buf := make([]byte, 119)
	_, _ = rand.Read(buf)
	return base64.URLEncoding.EncodeToString(buf) // 160 chars, URL-safe, padded
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// CookieHeader builds the Cookie header for signed API requests.
func (c *Client) CookieHeader() string {
	var pairs []string
	seen := map[string]bool{}
	add := func(k, v string) {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" || seen[k] {
			return
		}
		seen[k] = true
		pairs = append(pairs, k+"="+v)
	}
	add("sid_guard", c.auth.SidGuard)
	add("ttwid", c.auth.Ttwid)
	add("odin_tt", c.auth.OdinTT)
	add("passport_csrf_token", c.auth.PassportCSRFToken)
	sessionKeys := make([]string, 0, len(c.session))
	for k := range c.session {
		sessionKeys = append(sessionKeys, k)
	}
	sort.Strings(sessionKeys)
	for _, k := range sessionKeys {
		add(k, c.session[k])
	}
	add("msToken", c.msToken)
	return strings.Join(pairs, "; ")
}

type queryPair struct{ k, v string }

func (c *Client) commonParams() []queryPair {
	// Mirror the official activity page request (web profile): aid=497858,
	// doubao_device_platform=web, empty os/device_id, web_id == tea_uuid.
	return []queryPair{
		{"version_code", "20800"},
		{"language", "zh"},
		{"device_platform", "web"},
		{"doubao_device_platform", "web"},
		{"aid", WebAid},
		{"os", ""},
		{"real_aid", WebAid},
		{"pkg_type", "release_version"},
		{"device_id", ""},
		{"pc_version", WebPCVersion},
		{"doubao_pc_version", RuntimeVersion},
		{"web_id", c.device.WebID},
		{"tea_uuid", c.device.TeaUUID},
		{"region", ""},
		{"sys_region", ""},
		{"samantha_web", "1"},
		{"web_platform", "desktop"},
		{"use-olympus-account", "1"},
		{"web_tab_id", c.webTabID},
		{"runtime_version", RuntimeVersion},
		{"runtime", "web"},
	}
}

func encodePairs(pairs []queryPair) string {
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(p.k))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(p.v))
	}
	return b.String()
}

func (c *Client) signURLWithBody(path, body string) (string, error) {
	pairs := append(c.commonParams(), queryPair{"msToken", c.msToken})
	raw := BaseURL + path + "?" + encodePairs(pairs)
	if c.signer == nil {
		return "", fmt.Errorf("signer is nil")
	}
	if bodySigner, ok := c.signer.(requestBodySigner); ok {
		return bodySigner.SignRequestWithBody(http.MethodPost, raw, c.CookieHeader(), body)
	}
	return c.signer.SignURL(raw, c.CookieHeader())
}

type envelope struct {
	Code    int             `json:"code"`
	Msg     string          `json:"msg"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (c *Client) postSigned(ctx context.Context, path string, body any, out any) (json.RawMessage, http.Header, error) {
	var bodyBytes []byte
	var err error
	if body != nil {
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal request body: %w", err)
		}
	} else {
		bodyBytes = []byte("{}")
	}
	signedURL, err := c.signURLWithBody(path, string(bodyBytes))
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, signedURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("build request %s: %w", path, err)
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", BaseURL)
	req.Header.Set("Referer", BaseURL+"/pc/agent-explore?enter_method=fixed_entry")
	req.Header.Set("Agw-Js-Conv", "str")
	req.Header.Set("Cookie", c.CookieHeader())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("request %s failed: %w", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, nil, fmt.Errorf("read response %s: %w", path, err)
	}
	// The server refreshes the msToken in x-ms-token; official pages reuse this
	// token for subsequent signed requests (including landing/checkin).
	if token := strings.TrimSpace(resp.Header.Get("x-ms-token")); token != "" {
		c.msToken = token
	}
	logID := resp.Header.Get("x-tt-logid")
	if resp.StatusCode == http.StatusUnauthorized || resp.Header.Get("x-tt-agw-login") == "0" {
		return raw, resp.Header, fmt.Errorf("%w (HTTP %d, logid=%s)", ErrAuthExpired, resp.StatusCode, logID)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return raw, resp.Header, &APIError{HTTPStatus: resp.StatusCode, Msg: strings.TrimSpace(string(raw)), LogID: logID}
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return raw, resp.Header, &APIError{HTTPStatus: resp.StatusCode, Msg: fmt.Sprintf("invalid JSON: %v", err), LogID: logID}
	}
	code := env.Code
	if code != 0 {
		msg := env.Msg
		if msg == "" {
			msg = env.Message
		}
		if code == 710012001 {
			return raw, resp.Header, fmt.Errorf("%w (code=%d, %s, logid=%s)", ErrAuthExpired, code, msg, logID)
		}
		return raw, resp.Header, &APIError{HTTPStatus: resp.StatusCode, Code: code, Msg: msg, LogID: logID}
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return raw, resp.Header, fmt.Errorf("decode data for %s: %w", path, err)
		}
	}
	return raw, resp.Header, nil
}

// LoadWebIdentity fetches the account's real web_id from the launch endpoint
// and uses it as web_id/tea_uuid, matching the official activity page.
func (c *Client) LoadWebIdentity(ctx context.Context) (string, error) {
	raw, _, err := c.postSigned(ctx, "/alice/user/launch", map[string]any{}, nil)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Data struct {
			Config struct {
				WebID FlexString `json:"web_id"`
			} `json:"config"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("decode launch response: %w", err)
	}
	webID := strings.TrimSpace(string(parsed.Data.Config.WebID))
	if webID == "" {
		return "", fmt.Errorf("launch response did not contain data.config.web_id")
	}
	c.device.WebID = webID
	c.device.TeaUUID = webID
	return webID, nil
}

// Heartbeat renews/checks the session using sid_guard only.
// It returns the in-memory short-lived cookies issued by the heartbeat response.
func (c *Client) Heartbeat(ctx context.Context) (map[string]string, error) {
	endpoint := AccountsBaseURL + "/passport/token/beat/web/?device_platform=web&aid=" + Aid + "&scene=polling"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build heartbeat request: %w", err)
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", BaseURL+"/")
	req.Header.Set("Origin", BaseURL)
	req.Header.Set("Cookie", "sid_guard="+c.auth.SidGuard)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("heartbeat failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read heartbeat response: %w", err)
	}
	logID := resp.Header.Get("x-tt-logid")
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("%w (heartbeat HTTP 401, logid=%s)", ErrAuthExpired, logID)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{HTTPStatus: resp.StatusCode, Msg: strings.TrimSpace(string(raw)), LogID: logID}
	}
	var parsed struct {
		Message   string `json:"message"`
		ErrorCode int    `json:"error_code"`
		Data      struct {
			ErrorCode   int    `json:"error_code"`
			ErrorName   string `json:"error_name"`
			Description string `json:"description"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, &APIError{HTTPStatus: resp.StatusCode, Msg: fmt.Sprintf("heartbeat invalid JSON: %v", err), LogID: logID}
	}
	code := parsed.Data.ErrorCode
	if code == 0 {
		code = parsed.ErrorCode
	}
	// The heartbeat only carries sid_guard, so any non-zero passport error
	// means that credential is no longer usable and the user must log in again.
	if code != 0 {
		return nil, fmt.Errorf("%w (heartbeat error_code=%d, %s, logid=%s)", ErrAuthExpired, code, firstNonEmpty(parsed.Data.Description, parsed.Data.ErrorName, parsed.Message), logID)
	}
	if strings.EqualFold(parsed.Message, "error") {
		return nil, fmt.Errorf("%w (heartbeat message=error, %s, logid=%s)", ErrAuthExpired, firstNonEmpty(parsed.Data.Description, parsed.Data.ErrorName), logID)
	}
	session := map[string]string{}
	for _, ck := range resp.Cookies() {
		if ck.Name != "" && ck.Value != "" {
			session[ck.Name] = ck.Value
		}
	}
	c.session = session
	return session, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
