package quark

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"mooncast/internal/domain"
)

var ErrCircuitOpen = errors.New("网盘通道当前处于风控冷却保护中")

type circuitOpenError struct {
	msg string
}

func (e *circuitOpenError) Error() string { return e.msg }
func (e *circuitOpenError) Unwrap() error { return ErrCircuitOpen }

type circuitProbeKey struct{}

// WithCircuitProbe marks ctx as a single lightweight health probe allowed through an open breaker.
func WithCircuitProbe(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, circuitProbeKey{}, true)
}

func IsCircuitProbe(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(circuitProbeKey{}).(bool)
	return ok && v
}

const (
	OriginalStreamModeTVNoCookie = "tv_nocookie"
	OriginalStreamModePCDirect   = "pc_direct"
)

func NormalizeOriginalStreamMode(raw string) string {
	if strings.ToLower(strings.TrimSpace(raw)) == OriginalStreamModeTVNoCookie {
		return OriginalStreamModeTVNoCookie
	}
	return OriginalStreamModePCDirect
}

type CircuitStatus struct {
	State           string `json:"state"`
	Reason          string `json:"reason"`
	RawError        string `json:"raw_error"`
	OpenedAt        int64  `json:"opened_at"`
	NextProbeAt     int64  `json:"next_probe_at"`
	BackoffStep     int    `json:"backoff_step"`
	BlockedCount    int64  `json:"blocked_count"`
	LastProbeAt     int64  `json:"last_probe_at"`
	LastRecoveredAt int64  `json:"last_recovered_at"`
}

var rateLimitBodySubstrings = []string{
	"15009",
	"acc_forbid",
	"acc forbid",
	"触发限流",
	"请求过于频繁",
	"频率过高",
	"操作过于频繁",
	"rate limit",
	"rate_limit",
	"too many requests",
}

var rateLimitErrorSubstrings = []string{
	"http 421",
	"http 429",
	"status\":421",
	"status\":429",
	"status\": 421",
	"status\": 429",
	"code\":15009",
	"code\": 15009",
	"15009",
	"acc_forbid",
	"acc forbid",
	"触发限流",
	"请求过于频繁",
	"频率过高",
	"操作过于频繁",
	"rate limit",
	"rate_limit",
	"too many requests",
}

var accForbidReasonRE = regexp.MustCompile(`acc_forbid[a-zA-Z0-9_]*`)

// IsRateLimitOrBanResponse strictly matches only rate-limit / risk-control / ban responses.
// Never matches 404, 23004, 401, 403, or generic network errors.
func IsRateLimitOrBanResponse(status int, body []byte) bool {
	if status == 421 || status == 429 {
		return true
	}
	lower := strings.ToLower(string(body))
	for _, sub := range rateLimitBodySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

// IsRateLimitOrBanError strictly matches only ErrCircuitOpen or rate-limit / risk-control / ban errors.
func IsRateLimitOrBanError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrCircuitOpen) {
		return true
	}
	lower := strings.ToLower(err.Error())
	for _, sub := range rateLimitErrorSubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func ExtractRateLimitReason(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if m := accForbidReasonRE.FindString(msg); m != "" {
		return m
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "15009") {
		return "code_15009"
	}
	if strings.Contains(lower, "421") {
		return "HTTP 421"
	}
	if strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests") {
		return "HTTP 429"
	}
	for _, phrase := range []string{"触发限流", "请求过于频繁", "频率过高", "操作过于频繁"} {
		if strings.Contains(msg, phrase) {
			return "触发限流"
		}
	}
	return "风控限流"
}

var defaultCircuitBackoff = []time.Duration{
	10 * time.Minute,
	30 * time.Minute,
	1 * time.Hour,
	2 * time.Hour,
}

const rawErrorMaxLen = 240

type CircuitBreaker struct {
	mu sync.Mutex

	state           string
	reason          string
	rawError        string
	openedAt        time.Time
	nextProbeAt     time.Time
	backoffStep     int
	blockedCount    int64
	lastProbeAt     time.Time
	lastRecoveredAt time.Time

	log     *slog.Logger
	nowFn   func() time.Time
	backoff []time.Duration
}

func NewCircuitBreaker(log *slog.Logger) *CircuitBreaker {
	return &CircuitBreaker{
		state:   "closed",
		log:     log,
		nowFn:   time.Now,
		backoff: defaultCircuitBackoff,
	}
}

func (cb *CircuitBreaker) SetNowFunc(fn func() time.Time) {
	if cb == nil {
		return
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if fn == nil {
		cb.nowFn = time.Now
		return
	}
	cb.nowFn = fn
}

func (cb *CircuitBreaker) now() time.Time {
	if cb == nil || cb.nowFn == nil {
		return time.Now()
	}
	return cb.nowFn()
}

func (cb *CircuitBreaker) schedule() []time.Duration {
	if cb == nil || len(cb.backoff) == 0 {
		return defaultCircuitBackoff
	}
	return cb.backoff
}

func truncateCircuitErr(s string) string {
	r := []rune(s)
	if len(r) <= rawErrorMaxLen {
		return s
	}
	return string(r[:rawErrorMaxLen])
}

func (cb *CircuitBreaker) Status() CircuitStatus {
	if cb == nil {
		return CircuitStatus{State: "closed"}
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.statusLocked()
}

func (cb *CircuitBreaker) statusLocked() CircuitStatus {
	st := CircuitStatus{
		State:        cb.state,
		Reason:       cb.reason,
		RawError:     cb.rawError,
		BackoffStep:  cb.backoffStep,
		BlockedCount: cb.blockedCount,
	}
	if !cb.openedAt.IsZero() {
		st.OpenedAt = cb.openedAt.Unix()
	}
	if !cb.nextProbeAt.IsZero() {
		st.NextProbeAt = cb.nextProbeAt.Unix()
	}
	if !cb.lastProbeAt.IsZero() {
		st.LastProbeAt = cb.lastProbeAt.Unix()
	}
	if !cb.lastRecoveredAt.IsZero() {
		st.LastRecoveredAt = cb.lastRecoveredAt.Unix()
	}
	return st
}

func (cb *CircuitBreaker) IsOpen() bool {
	if cb == nil {
		return false
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.state == "open" || cb.state == "half_open"
}

func (cb *CircuitBreaker) ShouldAutoProbe() bool {
	if cb == nil {
		return false
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	now := cb.now()
	return cb.state == "open" && !now.Before(cb.nextProbeAt)
}

func (cb *CircuitBreaker) Allow() error {
	if cb == nil {
		return nil
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == "closed" {
		return nil
	}
	cb.blockedCount++
	reason := cb.reason
	if reason == "" {
		reason = "风控限流"
	}
	nextStr := "稍后"
	if !cb.nextProbeAt.IsZero() {
		nextStr = cb.nextProbeAt.Format("15:04")
	}
	msg := fmt.Sprintf("网盘通道当前处于风控冷却保护中（%s），预计 %s 自动检测恢复，请稍后再试或联系管理员", reason, nextStr)
	return domain.Wrap(domain.CodeDriverError, &circuitOpenError{msg: msg})
}

func (cb *CircuitBreaker) RecordTrip(err error, source string) {
	if cb == nil || err == nil || errors.Is(err, ErrCircuitOpen) || !IsRateLimitOrBanError(err) {
		return
	}
	reason := ExtractRateLimitReason(err)
	raw := truncateCircuitErr(err.Error())

	var logRef *slog.Logger
	var cooldown time.Duration
	var nextProbe time.Time
	shouldLog := false

	cb.mu.Lock()
	now := cb.now()
	sched := cb.schedule()
	if cb.state == "closed" {
		cb.state = "open"
		cb.backoffStep = 0
		cb.openedAt = now
		cooldown = sched[0]
		nextProbe = now.Add(cooldown)
		cb.nextProbeAt = nextProbe
		cb.reason = reason
		cb.rawError = raw
		shouldLog = cb.log != nil
		logRef = cb.log
	}
	cb.mu.Unlock()

	if shouldLog && logRef != nil {
		logRef.Error("夸克风控熔断已触发",
			"module", "夸克凭证",
			"source", source,
			"reason", reason,
			"backoff", cooldown.String(),
			"next_probe_at", nextProbe.Format(time.RFC3339),
			"raw_error", raw,
		)
	}
}

func (cb *CircuitBreaker) finishProbeSuccess(mode string) {
	if cb == nil {
		return
	}
	var blocked int64
	var logRef *slog.Logger
	var wasOpen bool

	cb.mu.Lock()
	wasOpen = cb.state != "closed"
	blocked = cb.blockedCount
	cb.state = "closed"
	cb.reason = ""
	cb.rawError = ""
	cb.openedAt = time.Time{}
	cb.nextProbeAt = time.Time{}
	cb.backoffStep = 0
	cb.blockedCount = 0
	cb.lastRecoveredAt = cb.now()
	logRef = cb.log
	cb.mu.Unlock()

	if wasOpen && logRef != nil {
		logRef.Info("夸克风控熔断已恢复",
			"module", "夸克凭证",
			"mode", mode,
			"blocked_count", blocked,
		)
	}
}

func (cb *CircuitBreaker) escalateLocked(err error, now time.Time) (reason, raw string, step int, cooldown time.Duration, nextProbe time.Time) {
	sched := cb.schedule()
	reason = ExtractRateLimitReason(err)
	raw = truncateCircuitErr(err.Error())
	step = cb.backoffStep + 1
	if step >= len(sched) {
		step = len(sched) - 1
	}
	cooldown = sched[step]
	nextProbe = now.Add(cooldown)
	cb.backoffStep = step
	cb.state = "open"
	cb.nextProbeAt = nextProbe
	cb.reason = reason
	cb.rawError = raw
	return
}

func (cb *CircuitBreaker) TryAutoProbe(ctx context.Context, probeFn func(context.Context) error) bool {
	if cb == nil || probeFn == nil {
		return false
	}

	cb.mu.Lock()
	now := cb.now()
	if cb.state != "open" || now.Before(cb.nextProbeAt) {
		cb.mu.Unlock()
		return false
	}
	cb.state = "half_open"
	cb.lastProbeAt = now
	cb.mu.Unlock()

	err := probeFn(WithCircuitProbe(ctx))
	if err == nil {
		cb.finishProbeSuccess("auto_probe")
		return true
	}

	cb.mu.Lock()
	now = cb.now()
	logRef := cb.log
	if IsRateLimitOrBanError(err) {
		reason, raw, step, cooldown, nextProbe := cb.escalateLocked(err, now)
		cb.mu.Unlock()
		if logRef != nil {
			logRef.Error("自动探活仍受限，延长熔断冷却",
				"module", "夸克凭证",
				"reason", reason,
				"backoff_step", step,
				"backoff", cooldown.String(),
				"next_probe_at", nextProbe.Format(time.RFC3339),
				"raw_error", raw,
			)
		}
		return false
	}
	// Non-rate-limit transient error: short retry without escalating ban backoff.
	cb.state = "open"
	cb.nextProbeAt = now.Add(2 * time.Minute)
	nextProbe := cb.nextProbeAt
	step := cb.backoffStep
	cb.mu.Unlock()
	if logRef != nil {
		logRef.Warn("自动探活遇到瞬时错误，稍后重试",
			"module", "夸克凭证",
			"backoff_step", step,
			"next_probe_at", nextProbe.Format(time.RFC3339),
			"err", err,
		)
	}
	return false
}

func (cb *CircuitBreaker) ManualProbe(ctx context.Context, probeFn func(context.Context) error) (CircuitStatus, error) {
	if cb == nil || probeFn == nil {
		return CircuitStatus{State: "closed"}, errors.New("探活函数未初始化")
	}

	cb.mu.Lock()
	if cb.state == "closed" {
		cb.mu.Unlock()
		err := probeFn(WithCircuitProbe(ctx))
		if err != nil && IsRateLimitOrBanError(err) {
			cb.RecordTrip(err, "manual_probe")
		}
		return cb.Status(), err
	}
	if cb.state == "half_open" {
		st := cb.statusLocked()
		cb.mu.Unlock()
		return st, errors.New("已有探活检测正在进行中，请稍候")
	}
	cb.state = "half_open"
	cb.lastProbeAt = cb.now()
	cb.mu.Unlock()

	err := probeFn(WithCircuitProbe(ctx))
	if err == nil {
		cb.finishProbeSuccess("manual_probe")
		return cb.Status(), nil
	}

	cb.mu.Lock()
	now := cb.now()
	logRef := cb.log
	if IsRateLimitOrBanError(err) {
		reason, raw, step, cooldown, nextProbe := cb.escalateLocked(err, now)
		st := cb.statusLocked()
		cb.mu.Unlock()
		if logRef != nil {
			logRef.Error("手动探活仍受限，延长熔断冷却",
				"module", "夸克凭证",
				"reason", reason,
				"backoff_step", step,
				"backoff", cooldown.String(),
				"next_probe_at", nextProbe.Format(time.RFC3339),
				"raw_error", raw,
			)
		}
		return st, err
	}
	cb.state = "open"
	minRetry := now.Add(30 * time.Second)
	if cb.nextProbeAt.Before(minRetry) {
		cb.nextProbeAt = minRetry
	}
	st := cb.statusLocked()
	cb.mu.Unlock()
	return st, err
}

func (cb *CircuitBreaker) Reset(reason string) {
	if cb == nil {
		return
	}
	cb.mu.Lock()
	wasOpen := cb.state != "closed"
	blocked := cb.blockedCount
	cb.state = "closed"
	cb.reason = ""
	cb.rawError = ""
	cb.openedAt = time.Time{}
	cb.nextProbeAt = time.Time{}
	cb.backoffStep = 0
	cb.blockedCount = 0
	cb.lastRecoveredAt = cb.now()
	logRef := cb.log
	cb.mu.Unlock()

	if wasOpen && logRef != nil {
		logRef.Info("夸克风控熔断已重置恢复",
			"module", "夸克凭证",
			"reason", reason,
			"blocked_count", blocked,
		)
	}
}
