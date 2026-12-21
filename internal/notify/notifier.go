package notify

import (
	"context"
	"time"
)

// EventType categorizes a sign-in run outcome for notification formatting.
type EventType string

const (
	EventSigninSuccess EventType = "success"
	EventAlreadySigned EventType = "already_signed"
	EventAuthExpired   EventType = "auth_expired"
	EventError         EventType = "error"
)

// Message carries structured sign-in result details for notifiers.
type Message struct {
	AccountName        string
	Event              EventType
	Date               string
	RewardAmount       int
	RewardType         string
	RewardStatus       int
	ContinuousDays     int
	TotalDays          int
	TotalAmount        int
	RemainingAmount    int
	HasRemaining       bool
	LatestRecord       string
	RewardExpireAt     string
	CredentialExpireAt time.Time
	Detail             string
	LogID              string
	Timestamp          time.Time
}

// Notifier sends sign-in notifications to an external channel.
type Notifier interface {
	Send(ctx context.Context, msg Message) error
}
