package quark

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsRateLimitOrBanClassification(t *testing.T) {
	t.Run("IsRateLimitOrBanResponse_true", func(t *testing.T) {
		cases := []struct {
			status int
			body   string
		}{
			{421, ""},
			{429, ""},
			{200, `{"code":15009}`},
			{200, `acc_forbid_stage_2`},
			{200, `触发限流`},
			{200, `too many requests`},
		}
		for _, c := range cases {
			if !IsRateLimitOrBanResponse(c.status, []byte(c.body)) {
				t.Fatalf("expected true for status=%d body=%q", c.status, c.body)
			}
		}
	})

	t.Run("IsRateLimitOrBanResponse_false", func(t *testing.T) {
		cases := []struct {
			status int
			body   string
		}{
			{404, "not found"},
			{200, "23004"},
			{401, "unauthorized"},
			{403, "forbidden"},
		}
		for _, c := range cases {
			if IsRateLimitOrBanResponse(c.status, []byte(c.body)) {
				t.Fatalf("expected false for status=%d body=%q", c.status, c.body)
			}
		}
	})

	t.Run("IsRateLimitOrBanError_true", func(t *testing.T) {
		errs := []error{
			ErrCircuitOpen,
			fmt.Errorf("wrapped: %w", ErrCircuitOpen),
			errors.New("http 421 acc_forbid_stage_2"),
			errors.New("http 429 rate limit"),
			errors.New("code 15009"),
			errors.New("too many requests"),
		}
		for _, err := range errs {
			if !IsRateLimitOrBanError(err) {
				t.Fatalf("expected true for %v", err)
			}
		}
	})

	t.Run("IsRateLimitOrBanError_false", func(t *testing.T) {
		errs := []error{
			errors.New("http 404"),
			errors.New("23004"),
			errors.New("http 401"),
			errors.New("http 403"),
			context.DeadlineExceeded,
			errors.New("context deadline exceeded"),
			errors.New("EOF"),
			errors.New("connection reset"),
		}
		for _, err := range errs {
			if IsRateLimitOrBanError(err) {
				t.Fatalf("expected false for %v", err)
			}
		}
	})

	t.Run("ExtractRateLimitReason", func(t *testing.T) {
		check := func(err error, want string) {
			t.Helper()
			if got := ExtractRateLimitReason(err); got != want {
				t.Fatalf("ExtractRateLimitReason(%v) = %q, want %q", err, got, want)
			}
		}
		check(errors.New("acc_forbid_stage_2"), "acc_forbid_stage_2")
		check(errors.New("biz code 15009"), "code_15009")
		check(errors.New("http 421"), "HTTP 421")
		check(errors.New("too many requests"), "HTTP 429")
	})

	t.Run("NormalizeOriginalStreamMode", func(t *testing.T) {
		if got := NormalizeOriginalStreamMode("tv_nocookie"); got != OriginalStreamModeTVNoCookie {
			t.Fatalf("got %q", got)
		}
		if got := NormalizeOriginalStreamMode(" TV_NOCOOKIE "); got != OriginalStreamModeTVNoCookie {
			t.Fatalf("got %q", got)
		}
		for _, raw := range []string{"", "pc_direct", " PC_DIRECT ", "other"} {
			if got := NormalizeOriginalStreamMode(raw); got != OriginalStreamModePCDirect {
				t.Fatalf("NormalizeOriginalStreamMode(%q) = %q, want pc_direct", raw, got)
			}
		}
	})
}

func testCircuitNow(start time.Time) (*CircuitBreaker, func(time.Duration)) {
	cb := NewCircuitBreaker(nil)
	now := start
	cb.SetNowFunc(func() time.Time { return now })
	advance := func(d time.Duration) { now = now.Add(d) }
	return cb, advance
}

func errRateLimit421() error {
	return errors.New("http 421 acc_forbid_stage_2")
}

func TestCircuitBreakerStateMachineAndBackoff(t *testing.T) {
	start := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	cb, advance := testCircuitNow(start)

	nonTrip := []error{
		errors.New("http 404"),
		errors.New("23004"),
		errors.New("http 401"),
		context.DeadlineExceeded,
	}
	for _, err := range nonTrip {
		cb.RecordTrip(err, "test")
	}
	if st := cb.Status(); st.State != "closed" {
		t.Fatalf("non-rate-limit errors must not trip, state=%s", st.State)
	}

	cb.RecordTrip(errRateLimit421(), "trip")
	st := cb.Status()
	if st.State != "open" {
		t.Fatalf("state=%s, want open", st.State)
	}
	if st.BackoffStep != 0 {
		t.Fatalf("backoff_step=%d, want 0", st.BackoffStep)
	}
	wantNext := start.Add(10 * time.Minute).Unix()
	if st.NextProbeAt != wantNext {
		t.Fatalf("next_probe_at=%d, want %d", st.NextProbeAt, wantNext)
	}
	if st.Reason != "acc_forbid_stage_2" {
		t.Fatalf("reason=%q", st.Reason)
	}

	nextBeforeRepeat := cb.Status().NextProbeAt
	cb.RecordTrip(errors.New("http 429 too many requests"), "repeat")
	st2 := cb.Status()
	if st2.BackoffStep != 0 || st2.NextProbeAt != nextBeforeRepeat || st2.State != "open" {
		t.Fatalf("repeat RecordTrip while open must not escalate: %+v", st2)
	}

	err := cb.Allow()
	if err == nil || !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("Allow() err=%v, want ErrCircuitOpen", err)
	}
	if cb.Status().BlockedCount != 1 {
		t.Fatalf("blocked_count=%d, want 1", cb.Status().BlockedCount)
	}

	var probeCalls int32
	probeFn := func(context.Context) error {
		atomic.AddInt32(&probeCalls, 1)
		return errRateLimit421()
	}

	if cb.TryAutoProbe(context.Background(), probeFn) {
		t.Fatal("TryAutoProbe before next_probe_at should return false")
	}
	if atomic.LoadInt32(&probeCalls) != 0 {
		t.Fatalf("probeFn called %d times before due", probeCalls)
	}

	advance(10 * time.Minute)
	if cb.TryAutoProbe(context.Background(), probeFn) {
		t.Fatal("probe with 421 should not recover")
	}
	st = cb.Status()
	if st.State != "open" || st.BackoffStep != 1 {
		t.Fatalf("after first failed probe: state=%s step=%d", st.State, st.BackoffStep)
	}
	if st.NextProbeAt != start.Add(10*time.Minute+30*time.Minute).Unix() {
		t.Fatalf("next_probe_at=%d", st.NextProbeAt)
	}

	advance(30 * time.Minute)
	if cb.TryAutoProbe(context.Background(), probeFn) {
		t.Fatal("expected false")
	}
	st = cb.Status()
	if st.BackoffStep != 2 || st.NextProbeAt != start.Add(40*time.Minute+1*time.Hour).Unix() {
		t.Fatalf("step=%d next=%d", st.BackoffStep, st.NextProbeAt)
	}

	advance(1 * time.Hour)
	if cb.TryAutoProbe(context.Background(), probeFn) {
		t.Fatal("expected false")
	}
	st = cb.Status()
	if st.BackoffStep != 3 || st.NextProbeAt != start.Add(40*time.Minute+1*time.Hour+2*time.Hour).Unix() {
		t.Fatalf("step=%d next=%d", st.BackoffStep, st.NextProbeAt)
	}

	advance(2 * time.Hour)
	if cb.TryAutoProbe(context.Background(), probeFn) {
		t.Fatal("expected false")
	}
	st = cb.Status()
	if st.BackoffStep != 3 {
		t.Fatalf("backoff_step=%d, want capped 3", st.BackoffStep)
	}
	capNext := st.NextProbeAt

	transientProbe := func(context.Context) error {
		atomic.AddInt32(&probeCalls, 1)
		return errors.New("connection reset")
	}
	advance(2 * time.Hour)
	if cb.TryAutoProbe(context.Background(), transientProbe) {
		t.Fatal("expected false on transient error")
	}
	st = cb.Status()
	if st.BackoffStep != 3 {
		t.Fatalf("transient error must not escalate step, got %d", st.BackoffStep)
	}
	transientDue := start.Add(40*time.Minute + 1*time.Hour + 4*time.Hour + 2*time.Minute)
	if st.NextProbeAt != transientDue.Unix() {
		t.Fatalf("next_probe_at=%d want %d (now+2m)", st.NextProbeAt, transientDue.Unix())
	}
	_ = capNext

	okProbe := func(context.Context) error {
		atomic.AddInt32(&probeCalls, 1)
		return nil
	}
	advance(2 * time.Minute)
	if !cb.TryAutoProbe(context.Background(), okProbe) {
		t.Fatal("expected recovery")
	}
	st = cb.Status()
	if st.State != "closed" || st.BlockedCount != 0 || st.LastRecoveredAt == 0 {
		t.Fatalf("after recovery: %+v", st)
	}
}

func TestCircuitBreakerManualProbeAndReset(t *testing.T) {
	start := time.Date(2026, 2, 1, 8, 0, 0, 0, time.UTC)
	cb, _ := testCircuitNow(start)

	cb.RecordTrip(errRateLimit421(), "trip")
	if cb.Status().State != "open" {
		t.Fatal("expected open")
	}

	st, err := cb.ManualProbe(context.Background(), func(context.Context) error { return nil })
	if err != nil {
		t.Fatalf("ManualProbe: %v", err)
	}
	if st.State != "closed" || st.BlockedCount != 0 {
		t.Fatalf("after manual success: %+v", st)
	}

	cb.RecordTrip(errRateLimit421(), "trip2")
	_ = cb.Allow()
	_ = cb.Allow()
	if cb.Status().BlockedCount != 2 {
		t.Fatalf("blocked_count=%d", cb.Status().BlockedCount)
	}
	cb.Reset("cookie_updated")
	st = cb.Status()
	if st.State != "closed" || st.BlockedCount != 0 {
		t.Fatalf("after reset: %+v", st)
	}
	if st.LastRecoveredAt == 0 {
		t.Fatal("expected last_recovered_at set")
	}
}

func TestCircuitBreakerSingleFlightAutoProbe(t *testing.T) {
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	cb, advance := testCircuitNow(start)
	cb.RecordTrip(errRateLimit421(), "trip")
	advance(10 * time.Minute)

	var calls int32
	var wg sync.WaitGroup
	probeFn := func(ctx context.Context) error {
		atomic.AddInt32(&calls, 1)
		time.Sleep(50 * time.Millisecond)
		return nil
	}

	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			cb.TryAutoProbe(context.Background(), probeFn)
		}()
	}
	wg.Wait()

	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("probeFn invoked %d times, want 1", n)
	}
	if st := cb.Status(); st.State != "closed" {
		t.Fatalf("expected closed after successful probe, got %s", st.State)
	}
}

func TestTrashFilesSkipsRetryOn421ButRetriesOnTransient(t *testing.T) {
	t.Run("stops_on_421", func(t *testing.T) {
		var calls int32
		srv := newFakeQuarkServer(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&calls, 1)
			w.WriteHeader(421)
			_, _ = w.Write([]byte(`{"status":421,"code":15009,"message":"acc forbid: [acc_forbid_stage_2]"}`))
		})
		c := newTestQuarkClientWithServer(t, srv.URL)
		err := c.trashFiles(context.Background(), []string{"fid1"})
		if err == nil || !IsRateLimitOrBanError(err) {
			t.Fatalf("expected 421 error, got %v", err)
		}
		if n := atomic.LoadInt32(&calls); n != 1 {
			t.Fatalf("expected 1 call (zero retries on 421), got %d", n)
		}
		if !c.CircuitBreaker().IsOpen() {
			t.Fatal("expected circuit breaker open after 421")
		}
	})

	t.Run("retries_on_500_transient", func(t *testing.T) {
		var calls int32
		srv := newFakeQuarkServer(t, func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&calls, 1)
			if n < 3 {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"status":500,"code":500,"message":"internal error"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":200,"code":0,"data":{}}`))
		})
		c := newTestQuarkClientWithServer(t, srv.URL)
		if err := c.trashFiles(context.Background(), []string{"fid1"}); err != nil {
			t.Fatalf("expected success on 3rd attempt, got %v", err)
		}
		if n := atomic.LoadInt32(&calls); n != 3 {
			t.Fatalf("expected 3 attempts on transient 500, got %d", n)
		}
		if c.CircuitBreaker().IsOpen() {
			t.Fatal("500 must not trip circuit breaker")
		}
	})
}

func TestRefreshSegmentURLDebounces421(t *testing.T) {
	p := NewPlayService(nil, nil)
	var calls int32
	p.m3u8Fetcher = func(ctx context.Context, fid, res string, wantHTTPS bool) ([]string, error) {
		atomic.AddInt32(&calls, 1)
		return nil, errors.New("夸克 TV HTTP 421: acc_forbid_stage_2")
	}
	if _, err := p.refreshSegmentURL(context.Background(), "fid1", "4k", false, 0, "old"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := p.refreshSegmentURL(context.Background(), "fid1", "4k", false, 0, "old"); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen from fail debounce cache, got %v", err)
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("expected 1 upstream fetch within debounce window, got %d", n)
	}
}

func newFakeQuarkServer(t *testing.T, fn http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(fn)
	t.Cleanup(srv.Close)
	return srv
}

type rewriteHostTransport struct {
	target string
	base   http.RoundTripper
}

func (rt rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = "http"
	cloned.URL.Host = strings.TrimPrefix(strings.TrimPrefix(rt.target, "http://"), "https://")
	return rt.base.RoundTrip(cloned)
}

func newTestQuarkClientWithServer(t *testing.T, serverURL string) *Client {
	t.Helper()
	c, err := NewClient(nil, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_ = c.SetCookie(context.Background(), "fake=1")
	c.SetHTTPClient(&http.Client{Transport: rewriteHostTransport{target: serverURL, base: http.DefaultTransport}})
	return c
}
