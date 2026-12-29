package auth

import (
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"golang.org/x/time/rate"
)

// Default rate limits for the node-driven fleet endpoints (fleet-server
// hardening, kairos-io/kairos#4117). They are deliberately generous: a healthy
// node heartbeats on the order of once every few tens of seconds, so these caps
// only ever bite a runaway or a flood, never normal operation. Admin-
// authenticated traffic (e.g. the CAPI infra provider) is never limited — see
// NodeRateLimiter.
const (
	// DefaultNodeRateLimitRPS / DefaultNodeRateLimitBurst cap per-node heartbeat
	// and command polling. The burst is a floor, not a cap — see defaultBurst.
	DefaultNodeRateLimitRPS   = 5.0
	DefaultNodeRateLimitBurst = 20

	// DefaultRegisterRateLimitRPS / DefaultRegisterRateLimitBurst cap registration
	// attempts per client IP, so a leaked or guessed registration token cannot be
	// used to flood the fleet with fake nodes (or to brute-force the token).
	// ~30 sustained attempts/min with a burst of 20.
	DefaultRegisterRateLimitRPS   = 0.5
	DefaultRegisterRateLimitBurst = 20

	// DefaultAdminAuthRateLimitRPS / DefaultAdminAuthRateLimitBurst cap FAILED
	// admin authentications per client IP, so an operator-set --admin-password
	// cannot be guessed at network speed (kairos-io/kairos#5787). Only a
	// credential that did not match is counted, so an admin who is signed in,
	// and the CAPI infra provider presenting the right password, are never
	// limited however much traffic they make. Same numbers as registration:
	// ~30 sustained wrong guesses/min with a burst of 20.
	DefaultAdminAuthRateLimitRPS   = 0.5
	DefaultAdminAuthRateLimitBurst = 20

	// rateLimitExpiry is how long an idle per-key bucket is kept before the memory
	// store evicts it. Comfortably longer than any real client's request cadence.
	rateLimitExpiry = 5 * time.Minute
)

// NodeRateLimiter returns middleware that rate-limits node-driven requests keyed
// on the authenticated node ID, while never limiting admin-authenticated
// requests. It must run AFTER the node-auth middleware (NodeAPIKeyMiddleware or
// AgentOrAdminMiddleware) so the node ID is already in the context.
//
// Admin requests set no node ID (AuthNodeID == ""), so the Skipper lets them
// straight through: this is what keeps the CAPI infra provider's admin-bearer
// polling of the shared command routes exempt. On the heartbeat route, where only
// a node ever authenticates, the node ID is always present and every request is
// counted against that node's bucket.
//
// A non-positive rps disables limiting (the middleware passes through), so the
// server can turn the limiter off without special-casing the wiring.
func NodeRateLimiter(rps float64, burst int) echo.MiddlewareFunc {
	return NewNodeLimiter(rps, burst).Middleware()
}

// NodeLimiter holds one rate-limit bucket per node. A node reaches the server
// over REST and over the agent websocket, so the server builds one NodeLimiter
// and hands it to both: Middleware for the REST routes, Allow for the frames
// of the websocket. Two limiters would give a node twice the configured rate.
type NodeLimiter struct {
	// store is nil when limiting is disabled.
	store middleware.RateLimiterStore
}

// NewNodeLimiter returns a NodeLimiter allowing rps requests per second per
// node, with the given burst (0 picks one, see defaultBurst). A non-positive
// rps disables limiting.
func NewNodeLimiter(rps float64, burst int) *NodeLimiter {
	if rps <= 0 {
		return &NodeLimiter{}
	}
	if burst <= 0 {
		burst = defaultBurst(rps, DefaultNodeRateLimitBurst)
	}
	return &NodeLimiter{store: newRateLimiterStore(rps, burst)}
}

// Allow takes one request from the bucket of nodeID and reports whether it was
// within the limit. It always allows when limiting is disabled, and for an
// empty node ID, which is how admin requests are told apart.
func (l *NodeLimiter) Allow(nodeID string) bool {
	if l == nil || l.store == nil || nodeID == "" {
		return true
	}
	allowed, err := l.store.Allow(nodeID)
	return err == nil && allowed
}

// Middleware returns the middleware that limits the REST requests of nodes
// with this limiter's buckets. See NodeRateLimiter for where it must run.
func (l *NodeLimiter) Middleware() echo.MiddlewareFunc {
	if l == nil || l.store == nil {
		return passthrough
	}
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Store: l.store,
		Skipper: func(c echo.Context) bool {
			// Admin-authenticated requests carry no node ID; never limit them.
			return AuthNodeID(c) == ""
		},
		IdentifierExtractor: func(c echo.Context) (string, error) {
			return AuthNodeID(c), nil
		},
		DenyHandler: rateLimitDenyHandler,
	})
}

// RegistrationRateLimiter returns middleware that rate-limits registration
// attempts keyed on the client IP, regardless of whether the registration token
// is valid. Register it BEFORE RegistrationTokenAuth so invalid-token attempts
// are throttled too — otherwise the token check would run (and cost work) on
// every brute-force attempt before the limiter ever saw it.
//
// The key is echo's RealIP, so it is whatever the server's IPExtractor says:
// the TCP peer by default, or the X-Forwarded-For client when the request comes
// through a configured trusted proxy. A client cannot pick its own key, but many
// nodes behind one NAT share it, so the limiter is a flood speed-bump, not the
// access control — the registration token is.
//
// A non-positive rps disables limiting (the middleware passes through).
func RegistrationRateLimiter(rps float64, burst int) echo.MiddlewareFunc {
	if rps <= 0 {
		return passthrough
	}
	if burst <= 0 {
		burst = defaultBurst(rps, DefaultRegisterRateLimitBurst)
	}
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Store: newRateLimiterStore(rps, burst),
		IdentifierExtractor: func(c echo.Context) (string, error) {
			return c.RealIP(), nil
		},
		DenyHandler: rateLimitDenyHandler,
	})
}

// contextKeyAuthFailure marks a request that presented an admin credential
// which did not match. FailedAuthLimiter reads it once the wrapped middleware
// or handler has run.
const contextKeyAuthFailure = "authFailure"

// MarkAuthFailure records that this request presented an admin credential that
// did not match, so a FailedAuthLimiter wrapping it spends one token of the
// client's budget. AdminMiddleware marks a Bearer password that did not match,
// and the session handler marks a wrong login password, which no middleware
// can see because it arrives in the request body.
//
// A request that presented no credential at all is never marked. A signed-out
// browser probing GET /api/v1/session sends nothing, and that is not a guess.
func MarkAuthFailure(c echo.Context) {
	c.Set(contextKeyAuthFailure, true)
}

// authFailureMarked reports whether MarkAuthFailure ran for this request.
func authFailureMarked(c echo.Context) bool {
	marked, _ := c.Get(contextKeyAuthFailure).(bool)
	return marked
}

// FailedAuthLimiter holds one token bucket per client IP, spent only by a
// failed admin authentication (kairos-io/kairos#5787).
//
// It cannot use echo's rate limiter store, which spends a token on every
// request it sees. The budget here has to survive any amount of successful
// admin traffic and shrink only on a credential that did not match, so asking
// whether a client has budget left and spending that budget are two separate
// steps, which the store's single Allow cannot express.
type FailedAuthLimiter struct {
	mu sync.Mutex
	// buckets is nil when limiting is disabled.
	buckets   map[string]*failureBucket
	rps       rate.Limit
	burst     int
	lastSweep time.Time
}

// failureBucket is one client IP's budget, with the time a request last touched
// it so an idle one can be evicted.
type failureBucket struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// NewFailedAuthLimiter returns a limiter that lets one IP present burst wrong
// credentials at once and rps more per second after that (a non-positive burst
// picks one, see defaultBurst). A non-positive rps disables limiting, so the
// server can turn it off without special-casing the wiring.
func NewFailedAuthLimiter(rps float64, burst int) *FailedAuthLimiter {
	if rps <= 0 {
		return &FailedAuthLimiter{}
	}
	if burst <= 0 {
		burst = defaultBurst(rps, DefaultAdminAuthRateLimitBurst)
	}
	return &FailedAuthLimiter{
		buckets: map[string]*failureBucket{},
		rps:     rate.Limit(rps),
		burst:   burst,
	}
}

// Blocked reports whether key has spent its whole failure budget, so the next
// request from it is refused before any credential is checked. It never spends
// a token itself, so it costs a client nothing to be asked about.
func (l *FailedAuthLimiter) Blocked(key string) bool {
	if l == nil || l.buckets == nil || key == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		return false
	}
	b.lastSeen = time.Now()
	return b.limiter.Tokens() < 1
}

// Fail spends one token of key's budget, after a credential from it did not
// match. The first failure from an address is what creates its bucket, so an
// address that only ever authenticates correctly costs no memory.
func (l *FailedAuthLimiter) Fail(key string) {
	if l == nil || l.buckets == nil || key == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweepLocked()
	b, ok := l.buckets[key]
	if !ok {
		b = &failureBucket{limiter: rate.NewLimiter(l.rps, l.burst)}
		l.buckets[key] = b
	}
	b.lastSeen = time.Now()
	b.limiter.Allow()
}

// Middleware returns the middleware that refuses a client with no failure
// budget left and spends a token for every credential that did not match. It
// must run OUTSIDE the middleware or handler that checks the credential, so
// register it on the group BEFORE that one: it reads the MarkAuthFailure flag
// only after the inner handler has returned.
//
// The key is echo's RealIP, so it is whatever the server's IPExtractor says:
// the TCP peer by default, or the X-Forwarded-For client when the request
// comes through a configured trusted proxy. A client cannot pick its own key,
// but several admins behind one NAT share it, so this is a brute-force speed
// bump, not the access control. The admin password is.
func (l *FailedAuthLimiter) Middleware() echo.MiddlewareFunc {
	if l == nil || l.buckets == nil {
		return passthrough
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			key := c.RealIP()
			if l.Blocked(key) {
				return rateLimitDenyHandler(c, key, nil)
			}
			err := next(c)
			if authFailureMarked(c) {
				l.Fail(key)
			}
			return err
		}
	}
}

// sweepLocked drops the buckets no request has touched for rateLimitExpiry, and
// does so at most once per that interval, so a flood from many addresses does
// not walk the whole map on every request. A bucket idle that long has
// refilled completely, so dropping it gives the client nothing it did not
// already have.
func (l *FailedAuthLimiter) sweepLocked() {
	now := time.Now()
	if now.Sub(l.lastSweep) < rateLimitExpiry {
		return
	}
	l.lastSweep = now
	for key, b := range l.buckets {
		if now.Sub(b.lastSeen) >= rateLimitExpiry {
			delete(l.buckets, key)
		}
	}
}

// defaultBurst picks the burst for a limiter whose caller did not set one: the
// larger of floor and one second of the configured rate.
//
// Burst is a hard instantaneous ceiling (the store builds rate.NewLimiter(rate,
// burst)), so a flat floor silently contradicts a rate raised above it: with
// --node-rate-limit 50 and a burst pinned to 20, the 21st request in the same
// instant was refused even though the node's sustained budget was 50/s, and
// raising the flag no longer raised the peak. Echo applies the same
// one-second coupling when Burst is left at zero; keeping the floor is what
// preserves the generous allowance the low shipped defaults rely on, where
// ceil(rate) alone would cut the node burst to 5 and registration's to 1.
func defaultBurst(rps float64, floor int) int {
	if perSecond := int(math.Ceil(rps)); perSecond > floor {
		return perSecond
	}
	return floor
}

// newRateLimiterStore builds an in-memory token-bucket store with the given
// sustained rate and burst, evicting idle buckets after rateLimitExpiry.
func newRateLimiterStore(rps float64, burst int) middleware.RateLimiterStore {
	return middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
		Rate:      rate.Limit(rps),
		Burst:     burst,
		ExpiresIn: rateLimitExpiry,
	})
}

// passthrough is a no-op middleware used when a limiter is disabled.
func passthrough(next echo.HandlerFunc) echo.HandlerFunc { return next }

// rateLimitDenyHandler answers a throttled request with 429 and the same small
// JSON error shape the rest of the API uses.
func rateLimitDenyHandler(c echo.Context, _ string, _ error) error {
	return c.JSON(http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
}
