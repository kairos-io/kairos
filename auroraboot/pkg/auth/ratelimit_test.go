package auth_test

import (
	"math"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/kairos-io/kairos/auroraboot/pkg/auth"
	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// spentBurstProbe is how many requests past the expected burst an allowance spec
// fires. It must be large enough that the refill cannot cover all of it on a
// healthy run, otherwise the upper bound expectAllowance checks would be vacuous.
const spentBurstProbe = 20

// batch is the outcome of firing a group of requests through a limiter: the
// status code of each request, and how long the whole group took.
type batch struct {
	codes   []int
	elapsed time.Duration
}

// expectAllowance asserts that a batch saw the limiter's instantaneous allowance
// served and the rest refused.
//
// The bucket refills while the batch runs, so the only sound upper bound on how
// many requests may legitimately have been served is the burst plus whatever
// refilled during the elapsed time. Asserting instead that one fixed index was
// refused is not sound, and it is what made these specs flaky: at 50 rps a token
// comes back every 20ms, and a loaded runner has taken longer than that to fire
// the batch, so the request just past the burst was legitimately served
// (AuroraBoot#776, #893). The refill is rounded down, so the bound stays tight:
// a healthy batch finishes inside one token period, the slack is zero, and a
// limiter whose burst is one too large still fails here.
func expectAllowance(b batch, rps float64, burst int) {
	ExpectWithOffset(1, b.codes).To(HaveLen(burst + spentBurstProbe))
	for i, code := range b.codes[:burst] {
		ExpectWithOffset(1, code).To(Equal(http.StatusOK),
			"request %d of the burst of %d must be served", i+1, burst)
	}

	served := 0
	for _, code := range b.codes {
		if code == http.StatusOK {
			served++
		}
	}
	refilled := int(math.Floor(b.elapsed.Seconds() * rps))
	ExpectWithOffset(1, served).To(BeNumerically("<=", burst+refilled),
		"a burst of %d plus the %d token(s) refilled in %s is the most that may be served", burst, refilled, b.elapsed)
}

var _ = Describe("Rate limiting", func() {
	var e *echo.Echo

	BeforeEach(func() { e = echo.New() })

	okHandler := func(c echo.Context) error { return c.String(http.StatusOK, "ok") }

	Describe("NodeRateLimiter", func() {
		// fireAsNode sends n requests through the limiter with the given node ID set
		// in context (as the node-auth middleware would have), returning the status
		// codes and the elapsed time. The remote address is left at httptest's
		// default so the IP plays no part — the key under test is the node ID. An
		// empty nodeID models an admin request, which sets no node ID.
		fireAsNode := func(mw echo.MiddlewareFunc, nodeID string, n int) batch {
			codes := make([]int, 0, n)
			handler := mw(okHandler)
			start := time.Now()
			for i := 0; i < n; i++ {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				rec := httptest.NewRecorder()
				c := e.NewContext(req, rec)
				if nodeID != "" {
					c.Set(auth.ContextKeyNodeID, nodeID)
				}
				_ = handler(c)
				codes = append(codes, rec.Code)
			}
			return batch{codes: codes, elapsed: time.Since(start)}
		}

		It("limits a node once its burst is spent", func() {
			mw := auth.NodeRateLimiter(1, 2) // burst 2, ~1 rps refill
			expectAllowance(fireAsNode(mw, "node-a", 2+spentBurstProbe), 1, 2)
		})

		It("keys per node — one node's burst does not affect another", func() {
			mw := auth.NodeRateLimiter(1, 2)
			_ = fireAsNode(mw, "node-a", 5) // exhaust node-a
			codes := fireAsNode(mw, "node-b", 2).codes
			Expect(codes).To(Equal([]int{http.StatusOK, http.StatusOK}))
		})

		It("never limits admin requests (no node ID in context)", func() {
			mw := auth.NodeRateLimiter(1, 2)
			codes := fireAsNode(mw, "", 10).codes // admin: AuthNodeID == ""
			for _, code := range codes {
				Expect(code).To(Equal(http.StatusOK))
			}
		})

		It("passes through when disabled (non-positive rps)", func() {
			mw := auth.NodeRateLimiter(0, 0)
			codes := fireAsNode(mw, "node-a", 50).codes
			for _, code := range codes {
				Expect(code).To(Equal(http.StatusOK))
			}
		})

		It("keeps the generous floor as the default burst at the shipped rate", func() {
			mw := auth.NodeRateLimiter(auth.DefaultNodeRateLimitRPS, 0)
			b := fireAsNode(mw, "node-a", auth.DefaultNodeRateLimitBurst+spentBurstProbe)
			expectAllowance(b, auth.DefaultNodeRateLimitRPS, auth.DefaultNodeRateLimitBurst)
		})

		It("defaults the burst to one second of the rate once that exceeds the floor", func() {
			// The whole point of --node-rate-limit: at 50 rps the old flat burst of
			// 20 was the binding constraint, so the 21st request in an instant was
			// refused even though the node's sustained budget was 50/s.
			mw := auth.NodeRateLimiter(50, 0)
			expectAllowance(fireAsNode(mw, "node-a", 50+spentBurstProbe), 50, 50)
		})

		It("lets an explicit burst override the default in both directions", func() {
			mw := auth.NodeRateLimiter(50, 3)
			expectAllowance(fireAsNode(mw, "node-a", 3+spentBurstProbe), 50, 3)
		})
	})

	// kairos-io/kairos#6001: the agent websocket asks Allow for each
	// heartbeat frame, and has to draw from the bucket the REST routes use.
	Describe("NodeLimiter", func() {
		fire := func(mw echo.MiddlewareFunc, nodeID string) int {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.Set(auth.ContextKeyNodeID, nodeID)
			_ = mw(okHandler)(c)
			return rec.Code
		}

		It("shares one bucket per node between Allow and Middleware", func() {
			// A rate this low refills nothing during the spec.
			limiter := auth.NewNodeLimiter(0.001, 3)
			mw := limiter.Middleware()

			Expect(limiter.Allow("node-a")).To(BeTrue())
			Expect(fire(mw, "node-a")).To(Equal(http.StatusOK))
			Expect(limiter.Allow("node-a")).To(BeTrue())
			// The burst of 3 is spent, over both paths.
			Expect(limiter.Allow("node-a")).To(BeFalse())
			Expect(fire(mw, "node-a")).To(Equal(http.StatusTooManyRequests))

			// Another node has a bucket of its own.
			Expect(limiter.Allow("node-b")).To(BeTrue())
		})

		It("always allows when disabled, and for an empty node ID", func() {
			disabled := auth.NewNodeLimiter(0, 0)
			limiter := auth.NewNodeLimiter(0.001, 1)
			for i := 0; i < 10; i++ {
				Expect(disabled.Allow("node-a")).To(BeTrue())
				Expect(limiter.Allow("")).To(BeTrue())
			}
			var unset *auth.NodeLimiter
			Expect(unset.Allow("node-a")).To(BeTrue())
		})
	})

	Describe("RegistrationRateLimiter", func() {
		// fireFromIP sends n requests through the limiter from the given client IP,
		// returning the status codes and the elapsed time. No node ID is set —
		// registration has no node identity yet, so the key is the client IP.
		fireFromIP := func(mw echo.MiddlewareFunc, ip string, n int) batch {
			codes := make([]int, 0, n)
			handler := mw(okHandler)
			start := time.Now()
			for i := 0; i < n; i++ {
				req := httptest.NewRequest(http.MethodPost, "/", nil)
				req.RemoteAddr = ip + ":12345"
				rec := httptest.NewRecorder()
				c := e.NewContext(req, rec)
				_ = handler(c)
				codes = append(codes, rec.Code)
			}
			return batch{codes: codes, elapsed: time.Since(start)}
		}

		It("limits an IP once its burst is spent", func() {
			mw := auth.RegistrationRateLimiter(0.5, 2)
			expectAllowance(fireFromIP(mw, "203.0.113.5", 2+spentBurstProbe), 0.5, 2)
		})

		It("keys per IP — one IP's flood does not affect another", func() {
			mw := auth.RegistrationRateLimiter(0.5, 2)
			_ = fireFromIP(mw, "203.0.113.5", 5) // exhaust one IP
			codes := fireFromIP(mw, "198.51.100.9", 2).codes
			Expect(codes).To(Equal([]int{http.StatusOK, http.StatusOK}))
		})

		It("passes through when disabled (non-positive rps)", func() {
			mw := auth.RegistrationRateLimiter(0, 0)
			codes := fireFromIP(mw, "203.0.113.5", 50).codes
			for _, code := range codes {
				Expect(code).To(Equal(http.StatusOK))
			}
		})

		It("keeps the generous floor as the default burst at the shipped rate", func() {
			mw := auth.RegistrationRateLimiter(auth.DefaultRegisterRateLimitRPS, 0)
			b := fireFromIP(mw, "203.0.113.5", auth.DefaultRegisterRateLimitBurst+spentBurstProbe)
			expectAllowance(b, auth.DefaultRegisterRateLimitRPS, auth.DefaultRegisterRateLimitBurst)
		})

		It("defaults the burst to one second of the rate once that exceeds the floor", func() {
			mw := auth.RegistrationRateLimiter(40, 0)
			expectAllowance(fireFromIP(mw, "203.0.113.5", 40+spentBurstProbe), 40, 40)
		})

		It("lets an explicit burst override the default in both directions", func() {
			mw := auth.RegistrationRateLimiter(40, 2)
			expectAllowance(fireFromIP(mw, "203.0.113.5", 2+spentBurstProbe), 40, 2)
		})
	})

	Describe("FailedAuthLimiter", func() {
		const adminPassword = "admin-pass"

		var (
			sessions *auth.SessionStore
			admin    *auth.AdminAuth
		)

		BeforeEach(func() {
			sessions = auth.NewSessionStore()
			admin = auth.NewAdminAuth(adminPassword, sessions, "https://aurora.example.com")
		})

		// adminStack is the server's wiring: the failure throttle registered
		// before AdminMiddleware, so it wraps it and sees whether the
		// credential was rejected.
		adminStack := func(l *auth.FailedAuthLimiter) echo.HandlerFunc {
			return l.Middleware()(auth.AdminMiddleware(admin)(okHandler))
		}

		// fireBearer sends n GET requests from one IP with the given Bearer
		// token, or with no Authorization header at all when token is empty.
		fireBearer := func(handler echo.HandlerFunc, ip, token string, n int) []int {
			codes := make([]int, 0, n)
			for i := 0; i < n; i++ {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil)
				req.RemoteAddr = ip + ":12345"
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				rec := httptest.NewRecorder()
				_ = handler(e.NewContext(req, rec))
				codes = append(codes, rec.Code)
			}
			return codes
		}

		countOf := func(codes []int, want int) int {
			n := 0
			for _, code := range codes {
				if code == want {
					n++
				}
			}
			return n
		}

		It("never limits a credential that matches, however many requests it makes", func() {
			handler := adminStack(auth.NewFailedAuthLimiter(0.5, 2))
			codes := fireBearer(handler, "203.0.113.5", adminPassword, 50)
			for i, code := range codes {
				Expect(code).To(Equal(http.StatusOK), "request %d of a signed-in admin must be served", i+1)
			}
		})

		It("refuses a client once it has spent its budget of wrong passwords", func() {
			handler := adminStack(auth.NewFailedAuthLimiter(0.5, 2))
			codes := fireBearer(handler, "203.0.113.5", "wrong", 2+spentBurstProbe)

			// The budget is spent by the failures themselves, so the first
			// requests past the burst still reach the credential check and
			// answer 401. What must stop is the guessing going on for ever.
			Expect(codes[0]).To(Equal(http.StatusUnauthorized))
			Expect(codes).To(ContainElement(http.StatusTooManyRequests))
			Expect(countOf(codes, http.StatusUnauthorized)).To(BeNumerically("<=", 3),
				"a burst of 2 wrong passwords plus at most one refill may be checked: %v", codes)
			Expect(codes[len(codes)-1]).To(Equal(http.StatusTooManyRequests))
		})

		It("lets the right password through again after wrong ones, while budget is left", func() {
			limiter := auth.NewFailedAuthLimiter(0.5, 5)
			handler := adminStack(limiter)
			Expect(fireBearer(handler, "203.0.113.5", "wrong", 2)).To(Equal([]int{http.StatusUnauthorized, http.StatusUnauthorized}))
			Expect(fireBearer(handler, "203.0.113.5", adminPassword, 1)).To(Equal([]int{http.StatusOK}))
		})

		It("does not count a request that presented no credential at all", func() {
			handler := adminStack(auth.NewFailedAuthLimiter(0.5, 2))
			codes := fireBearer(handler, "203.0.113.5", "", 2+spentBurstProbe)
			// A signed-out browser probing the admin API sends nothing. That is
			// not a password guess, so it must never turn into a 429 that the
			// UI cannot tell apart from a real throttle.
			for i, code := range codes {
				Expect(code).To(Equal(http.StatusUnauthorized), "request %d without a credential must answer 401", i+1)
			}
		})

		It("does not count a rejection that was about the origin, not the password", func() {
			limiter := auth.NewFailedAuthLimiter(0.5, 2)
			handler := adminStack(limiter)
			id, _ := sessions.Create()

			// A live session cookie with an unsafe method from another origin:
			// the credential is a real admin's, so a hostile page must not be
			// able to spend that admin's budget.
			for i := 0; i < 2+spentBurstProbe; i++ {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes", nil)
				req.RemoteAddr = "203.0.113.5:12345"
				req.Header.Set("Origin", "https://evil.example.com")
				req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: id})
				rec := httptest.NewRecorder()
				_ = handler(e.NewContext(req, rec))
				Expect(rec.Code).To(Equal(http.StatusForbidden), "request %d from a foreign origin must answer 403", i+1)
			}
		})

		It("keeps a separate budget per client IP", func() {
			handler := adminStack(auth.NewFailedAuthLimiter(0.5, 2))
			_ = fireBearer(handler, "203.0.113.5", "wrong", 2+spentBurstProbe) // exhaust one IP
			codes := fireBearer(handler, "198.51.100.9", "wrong", 2)
			Expect(codes).To(Equal([]int{http.StatusUnauthorized, http.StatusUnauthorized}))
		})

		It("passes through when disabled (non-positive rps)", func() {
			handler := adminStack(auth.NewFailedAuthLimiter(0, 0))
			codes := fireBearer(handler, "203.0.113.5", "wrong", 50)
			for _, code := range codes {
				Expect(code).To(Equal(http.StatusUnauthorized))
			}
		})

		It("keeps the generous floor as the default burst at the shipped rate", func() {
			handler := adminStack(auth.NewFailedAuthLimiter(auth.DefaultAdminAuthRateLimitRPS, 0))
			codes := fireBearer(handler, "203.0.113.5", "wrong", auth.DefaultAdminAuthRateLimitBurst+spentBurstProbe)
			Expect(countOf(codes, http.StatusUnauthorized)).To(BeNumerically(">=", auth.DefaultAdminAuthRateLimitBurst),
				"the whole burst of %d must be checked before any throttle", auth.DefaultAdminAuthRateLimitBurst)
			Expect(codes[len(codes)-1]).To(Equal(http.StatusTooManyRequests))
		})

		It("spends one budget per IP across both the login route and the Bearer header", func() {
			// The server shares one limiter between the two paths, so a client
			// cannot double its allowance by alternating between them.
			limiter := auth.NewFailedAuthLimiter(0.5, 4)
			bearer := adminStack(limiter)
			// A handler standing in for the login route, which reports the
			// wrong password itself because the password is in the body.
			login := limiter.Middleware()(func(c echo.Context) error {
				auth.MarkAuthFailure(c)
				return c.NoContent(http.StatusUnauthorized)
			})

			codes := append(fireBearer(bearer, "203.0.113.5", "wrong", 2), fireBearer(login, "203.0.113.5", "", 2+spentBurstProbe)...)
			Expect(countOf(codes, http.StatusUnauthorized)).To(BeNumerically("<=", 5),
				"4 failures of either kind plus at most one refill: %v", codes)
			Expect(codes[len(codes)-1]).To(Equal(http.StatusTooManyRequests))
		})
	})
})
