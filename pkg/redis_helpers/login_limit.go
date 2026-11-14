package redis_helpers

import (
	"context"
	"fmt"
	"os"
	"strconv"
)

const CounterLoginIPKey = "COUNTER_LOGIN_IP:%s"

// CountLoginIP is the per-IP login rate limit that sits in front of the
// per-account lockout (PRD §11.2). It returns an error once an IP made more
// than MAX_COUNTER_VALUE_LOGIN_IP attempts (default 20) within
// MAX_EXPIRED_COUNTER_LOGIN_IP minutes (default 5).
func CountLoginIP(ctx context.Context, ip string) error {
	maxExp, _ := strconv.ParseInt(os.Getenv("MAX_EXPIRED_COUNTER_LOGIN_IP"), 10, 64)
	if maxExp <= 0 {
		maxExp = 5
	}

	maxCounter, _ := strconv.ParseInt(os.Getenv("MAX_COUNTER_VALUE_LOGIN_IP"), 10, 64)
	if maxCounter <= 0 {
		maxCounter = 20
	}

	return handleCounter(ctx, fmt.Sprintf(CounterLoginIPKey, ip), maxExp, maxCounter)
}
