package client

import (
	"context"
	"errors"
	"testing"
)

func TestNextRetryPlanGivesUpAfterMaxAttempts(t *testing.T) {
	retryable := context.DeadlineExceeded
	tests := []struct {
		name          string
		retryCount    int
		err           error
		wantAutoRetry bool
		wantCount     int
		wantGiveUp    bool
	}{
		{name: "non-retryable stops", retryCount: 0, err: errors.New("representation changed"), wantAutoRetry: false, wantCount: 0, wantGiveUp: false},
		{name: "nil error stops", retryCount: 3, err: nil, wantAutoRetry: false, wantCount: 0, wantGiveUp: false},
		{name: "first retry", retryCount: 0, err: retryable, wantAutoRetry: true, wantCount: 1, wantGiveUp: false},
		{name: "below cap", retryCount: maxAutoRetryAttempts - 1, err: retryable, wantAutoRetry: true, wantCount: maxAutoRetryAttempts, wantGiveUp: false},
		{name: "at cap gives up", retryCount: maxAutoRetryAttempts, err: retryable, wantAutoRetry: false, wantCount: maxAutoRetryAttempts, wantGiveUp: true},
		{name: "beyond cap gives up", retryCount: maxAutoRetryAttempts + 5, err: retryable, wantAutoRetry: false, wantCount: maxAutoRetryAttempts, wantGiveUp: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			autoRetry, nextCount, giveUp := nextRetryPlan(tt.retryCount, tt.err)
			if autoRetry != tt.wantAutoRetry || nextCount != tt.wantCount || giveUp != tt.wantGiveUp {
				t.Fatalf("nextRetryPlan(%d, %v) = (%v, %d, %v), want (%v, %d, %v)",
					tt.retryCount, tt.err, autoRetry, nextCount, giveUp, tt.wantAutoRetry, tt.wantCount, tt.wantGiveUp)
			}
		})
	}
}
