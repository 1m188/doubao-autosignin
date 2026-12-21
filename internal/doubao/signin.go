package doubao

import (
	"context"
	"fmt"
)

const (
	detailPath       = "/alice/ug/campaign/v3/detail/"
	landingGetPath   = "/alice/ug/campaign/landing/get"
	reportPath       = "/alice/ug/campaign/landing/report"
	checkinPath      = "/alice/ug/campaign/landing/checkin"
	quotaRecordsPath = "/alice/ug/campaign/quota/records/"
	quotaSummaryPath = "/alice/commerce/sale/subscription/quota/summary/"
)

type RewardSummary struct {
	RewardAmount int    `json:"reward_amount"`
	RewardType   string `json:"reward_type"`
}

type DailyCheckIn struct {
	CheckedInToday  bool          `json:"checked_in_today"`
	ContinuousDays  int           `json:"continuous_days"`
	LastCheckinDate string        `json:"last_checkin_date"`
	Reward          RewardSummary `json:"reward"`
	RewardStatus    int           `json:"reward_status"`
	TotalDays       int           `json:"total_days"`
}

type Task struct {
	CampaignCode    string          `json:"campaign_code"`
	TaskKind        string          `json:"task_kind"`
	TaskStatus      int             `json:"task_status"`
	RewardMode      int             `json:"reward_mode"`
	Title           string          `json:"title"`
	DailyCheckIn    *DailyCheckIn   `json:"daily_checkin"`
	RewardSummaries []RewardSummary `json:"reward_summaries"`
}

type CampaignDetail struct {
	CampaignCode string `json:"campaign_code"`
	Progress     struct {
		TotalAmount int `json:"total_amount"`
	} `json:"progress"`
	Tasks      []Task `json:"tasks"`
	Milestones []Task `json:"milestones"`
}

func (d *CampaignDetail) DailySignin() *Task {
	if d == nil {
		return nil
	}
	for i := range d.Tasks {
		if d.Tasks[i].CampaignCode == DailySigninCode || d.Tasks[i].TaskKind == DailySigninCode {
			return &d.Tasks[i]
		}
	}
	return nil
}

// GetCampaignDetail fetches the V3 campaign task list and returns the daily_signin task.
func (c *Client) GetCampaignDetail(ctx context.Context) (*CampaignDetail, error) {
	var detail CampaignDetail
	if _, _, err := c.postSigned(ctx, detailPath, map[string]any{"campaign_group_code": CampaignGroupCode}, &detail); err != nil {
		return nil, err
	}
	return &detail, nil
}

type LandingButton struct {
	ButtonID        string `json:"button_id"`
	Content         string `json:"content"`
	InteractionType int    `json:"interaction_type"`
}

type LandingCard struct {
	CardCode string          `json:"card_code"`
	CardID   string          `json:"card_id"`
	TaskCode string          `json:"task_code"`
	Title    string          `json:"title"`
	Buttons  []LandingButton `json:"buttons"`
}

type LandingPage struct {
	ChosenType   int           `json:"chosen_type"`
	LandingCards []LandingCard `json:"landing_cards"`
}

func (l *LandingPage) DailySigninCard() *LandingCard {
	if l == nil {
		return nil
	}
	for i := range l.LandingCards {
		if l.LandingCards[i].CardCode == DailySigninCode || l.LandingCards[i].TaskCode == DailySigninCode {
			return &l.LandingCards[i]
		}
	}
	return nil
}

// GetLandingPage fetches the activity landing page card info (used for check-in report metadata).
func (c *Client) GetLandingPage(ctx context.Context) (*LandingPage, error) {
	var page LandingPage
	if _, _, err := c.postSigned(ctx, landingGetPath, map[string]any{"scene": CampaignGroupCode}, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// ReportCheckinEvent best-effort sends the pre-checkin user_operate/check_in event.
func (c *Client) ReportCheckinEvent(ctx context.Context, cardID, buttonID string) error {
	body := map[string]any{
		"event_type":     "user_operate",
		"biz_event_name": "check_in",
		"card_event": map[string]any{
			"card_id":   cardID,
			"button_id": buttonID,
			"event_id":  newUUID(),
		},
	}
	_, _, err := c.postSigned(ctx, reportPath, body, nil)
	return err
}

type CheckinResult struct {
	CheckedIn      bool   `json:"checked_in"`
	CheckinDate    string `json:"checkin_date"`
	ContinuousDays int    `json:"continuous_days"`
	Idempotent     bool   `json:"idempotent"`
	RewardAmount   int    `json:"reward_amount"`
	RewardCode     string `json:"reward_code"`
	RewardStatus   int    `json:"reward_status"`
	RewardType     string `json:"reward_type"`
}

// DailyCheckIn performs exactly one daily check-in claim request.
func (c *Client) DailyCheckIn(ctx context.Context) (*CheckinResult, error) {
	var result CheckinResult
	if _, _, err := c.postSigned(ctx, checkinPath, map[string]any{"scene": CampaignGroupCode}, &result); err != nil {
		return nil, err
	}
	if !result.CheckedIn {
		return &result, fmt.Errorf("check-in response did not confirm checked_in=true")
	}
	return &result, nil
}
