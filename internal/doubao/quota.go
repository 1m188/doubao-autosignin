package doubao

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// FlexInt accepts JSON numbers or numeric strings (including thousands separators).
type FlexInt int

func (f *FlexInt) UnmarshalJSON(b []byte) error {
	v, err := parseFlexNumber(b)
	if err != nil {
		return err
	}
	*f = FlexInt(int(v))
	return nil
}

// FlexInt64 accepts JSON numbers or numeric strings (including thousands separators).
type FlexInt64 int64

func (f *FlexInt64) UnmarshalJSON(b []byte) error {
	v, err := parseFlexNumber(b)
	if err != nil {
		return err
	}
	*f = FlexInt64(int64(v))
	return nil
}

func parseFlexNumber(b []byte) (float64, error) {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		return 0, nil
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return 0, err
		}
		str = strings.TrimSpace(strings.ReplaceAll(str, ",", ""))
		if str == "" {
			return 0, nil
		}
		v, err := strconv.ParseFloat(str, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid numeric string %q", str)
		}
		return v, nil
	}
	var v float64
	if err := json.Unmarshal(b, &v); err != nil {
		return 0, err
	}
	return v, nil
}

// FlexString accepts JSON strings or numbers and keeps them as strings.
type FlexString string

func (f *FlexString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		*f = FlexString(str)
		return nil
	}
	*f = FlexString(s)
	return nil
}

type MemberInfo struct {
	HasActiveSubscription bool `json:"hasActiveSubscription"`
	UsrType               int  `json:"usr_type"`
}

// QuotaWindowLimit describes one quota window inside a quota section.
type QuotaWindowLimit struct {
	WindowType  int       `json:"window_type"`
	TotalAmount FlexInt   `json:"total_amount"`
	UsedAmount  FlexInt   `json:"used_amount"`
	UsedPercent FlexInt   `json:"used_percent"`
	StartTime   FlexInt64 `json:"start_time"`
	EndTime     FlexInt64 `json:"end_time"`
}

type QuotaWindowGroup struct {
	FeatureGroupName string             `json:"feature_group_name"`
	WindowLimits     []QuotaWindowLimit `json:"window_limits"`
}

type QuotaSection struct {
	WindowLimitGroups []QuotaWindowGroup `json:"window_limit_groups"`
}

// QuotaSummary mirrors the subscription quota summary response used by the desktop app.
type QuotaSummary struct {
	QuotaRemainingAmount         FlexInt      `json:"quota_remaining_amount"`
	MemberInfo                   MemberInfo   `json:"member_info"`
	WindowLimitSection           QuotaSection `json:"window_limit_section"`
	EnterpriseWindowLimitSection QuotaSection `json:"enterprise_window_limit_section"`
	IncentiveQuotaSection        QuotaSection `json:"incentive_quota_section"`
}

// GetQuotaSummary queries current quota balance and membership state.
func (c *Client) GetQuotaSummary(ctx context.Context) (*QuotaSummary, error) {
	var summary QuotaSummary
	if _, _, err := c.postSigned(ctx, quotaSummaryPath, map[string]any{"product_line": "membership"}, &summary); err != nil {
		return nil, err
	}
	return &summary, nil
}

// IncentiveExpiry returns the soonest future expiry time among activity-granted
// quota windows (incentive_quota_section, typically window_type=3).
func (s *QuotaSummary) IncentiveExpiry(now time.Time) string {
	if s == nil {
		return ""
	}
	var best time.Time
	for _, group := range s.IncentiveQuotaSection.WindowLimitGroups {
		for _, w := range group.WindowLimits {
			// Prefer explicit activity-grant windows, but accept any expiring window in this section.
			t := quotaWindowEndTime(w.EndTime)
			if t.IsZero() || !t.After(now) {
				continue
			}
			if best.IsZero() || t.Before(best) {
				best = t
			}
		}
	}
	if best.IsZero() {
		return ""
	}
	return best.Local().Format("2006-01-02 15:04:05")
}

func quotaWindowEndTime(v FlexInt64) time.Time {
	n := int64(v)
	if n <= 0 {
		return time.Time{}
	}
	if n > 1e12 {
		return time.UnixMilli(n)
	}
	if n > 1e9 {
		return time.Unix(n, 0)
	}
	return time.Time{}
}

type QuotaRecord struct {
	Amount         FlexString `json:"amount"`
	CreateTimeMs   FlexInt64  `json:"create_time_ms"`
	RecordID       FlexString `json:"record_id"`
	SourcePlatform string     `json:"source_platform"`
	TaskCode       string     `json:"task_code"`
	TaskName       string     `json:"task_name"`
	Unit           string     `json:"unit"`
}

type QuotaRecords struct {
	Records []QuotaRecord `json:"records"`
	HasMore bool          `json:"has_more"`
}

// GetQuotaRecords queries activity quota grant/usage records.
func (c *Client) GetQuotaRecords(ctx context.Context) (*QuotaRecords, error) {
	var records QuotaRecords
	if _, _, err := c.postSigned(ctx, quotaRecordsPath, map[string]any{"page_size": 100}, &records); err != nil {
		return nil, err
	}
	return &records, nil
}

// LatestDailySigninRecord returns the newest daily_signin quota record.
func (r *QuotaRecords) LatestDailySigninRecord() *QuotaRecord {
	if r == nil {
		return nil
	}
	var latest *QuotaRecord
	for i := range r.Records {
		rec := &r.Records[i]
		if rec.TaskCode != DailySigninCode {
			continue
		}
		if latest == nil || rec.CreateTimeMs > latest.CreateTimeMs {
			latest = rec
		}
	}
	return latest
}

// FindExpiryFromAny looks for common expiry/validity fields in an arbitrary JSON object.
func FindExpiryFromAny(v any) string {
	switch tv := v.(type) {
	case map[string]any:
		for k, val := range tv {
			lower := strings.ToLower(k)
			if strings.Contains(lower, "expire") || strings.Contains(lower, "valid_end") || strings.Contains(lower, "end_time") {
				if s := formatAnyTime(val); s != "" {
					return s
				}
			}
		}
		for _, val := range tv {
			if s := FindExpiryFromAny(val); s != "" {
				return s
			}
		}
	case []any:
		for _, val := range tv {
			if s := FindExpiryFromAny(val); s != "" {
				return s
			}
		}
	}
	return ""
}

func formatAnyTime(v any) string {
	switch tv := v.(type) {
	case string:
		s := strings.TrimSpace(tv)
		if s == "" {
			return ""
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.Local().Format("2006-01-02 15:04:05")
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return formatUnix(n)
		}
		return s
	case float64:
		return formatUnix(int64(tv))
	case json.Number:
		if n, err := tv.Int64(); err == nil {
			return formatUnix(n)
		}
	case int64:
		return formatUnix(tv)
	case int:
		return formatUnix(int64(tv))
	}
	return ""
}

func formatUnix(n int64) string {
	if n <= 0 {
		return ""
	}
	if n > 1e12 {
		return time.UnixMilli(n).Local().Format("2006-01-02 15:04:05")
	}
	if n > 1e9 {
		return time.Unix(n, 0).Local().Format("2006-01-02 15:04:05")
	}
	return ""
}

// MarshalCompact is a small helper for debugging raw JSON without leaking secrets.
func MarshalCompact(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSpace(buf.String())
}
