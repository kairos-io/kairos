package phonehome

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kairos-io/kairos/v4/internal/version"
	"github.com/kairos-io/kairos/v4/kcrypt/pkg/attestation"
	"github.com/kairos-io/kairos/v4/sdk/retry"
	sdkLogger "github.com/kairos-io/kairos/v4/sdk/types/logger"
	"gopkg.in/yaml.v3"
)

// CommandHandler is called when a command is received from the management server.
// It should execute the command and return a result string and any error.
type CommandHandler func(cmd CommandData) (result string, err error)

// ClientOption configures the Client.
type ClientOption func(*Client)

// WithCredentialsPath overrides the default credentials file path.
func WithCredentialsPath(path string) ClientOption {
	return func(c *Client) { c.credPath = path }
}

// WithMachineIDFunc overrides the function that returns the machine ID.
func WithMachineIDFunc(fn func() string) ClientOption {
	return func(c *Client) { c.machineIDFn = fn }
}

// WithCommandHandler sets the handler for incoming commands.
func WithCommandHandler(h CommandHandler) ClientOption {
	return func(c *Client) { c.cmdHandler = h }
}

// WithLogger sets a custom logger. Pass the scanned agent's sdkConfig.Config
// Logger here so every phone-home line lands in the same journal/file
// stream as the rest of kairos-agent's output.
func WithLogger(l sdkLogger.KairosLogger) ClientOption {
	return func(c *Client) { c.logger = l }
}

// TPMAttestor answers the TPM challenge of a registration.
type TPMAttestor interface {
	CreateInit() (*attestation.Init, error)
	HandleChallenge(challenge *attestation.Challenge, pcrs []int) (*attestation.Proof, error)
	Close() error
}

// WithTPMOpener overrides how the client opens the node's TPM. An opener that
// fails means the node has no usable TPM and registers without one.
func WithTPMOpener(open func() (TPMAttestor, error)) ClientOption {
	return func(c *Client) {
		c.openTPM = open
	}
}

func openNodeTPM() (TPMAttestor, error) {
	return attestation.NewRemoteAttestationClient()
}

// Client manages the connection to a phone-home management server.
type Client struct {
	cfg         *Config
	credentials *Credentials
	httpClient  *http.Client
	credPath    string
	machineIDFn func() string
	cmdHandler  CommandHandler
	logger      sdkLogger.KairosLogger
	openTPM     func() (TPMAttestor, error)

	mu   sync.Mutex
	conn *websocket.Conn

	// unsent holds command statuses that found no session to go out on. A
	// command handler can outlive the session it was started from, so its
	// result waits here for the next one rather than going to a closed
	// connection. Guarded by mu.
	unsent [][]byte

	// cpu keeps the previous /proc/stat reading across heartbeats, because CPU
	// usage only exists as a delta between two samples.
	cpu cpuTracker

	// stopCancel cancels the derived context the Run loop uses; nil until Run
	// starts. Stop() captures the current value under mu.
	stopCancel context.CancelFunc
}

// Stop signals a running Run loop to exit cleanly without reconnecting.
// It is the counterpart to `unregister`: after the command handler has
// finished the teardown on disk, calling Stop tells the reconnect loop it
// has nothing left to attach to. Safe to call from any goroutine; no-op if
// Run has not started yet or has already returned.
func (c *Client) Stop() {
	c.mu.Lock()
	cancel := c.stopCancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// APIKey returns the node's API key, or empty string if not yet registered.
func (c *Client) APIKey() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.credentials == nil {
		return ""
	}
	return c.credentials.APIKey
}

// NewClient creates a new phone-home client.
func NewClient(cfg *Config, opts ...ClientOption) *Client {
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if cfg.ReconnectBackoff <= 0 {
		cfg.ReconnectBackoff = DefaultReconnectBackoff
	}

	c := &Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		credPath:   DefaultCredentialsPath,
		machineIDFn: func() string {
			data, err := os.ReadFile("/etc/machine-id")
			if err != nil {
				return "unknown"
			}
			return strings.TrimSpace(string(data))
		},
		// Default logger; callers should pass WithLogger(cfg.Logger) from
		// the scanned sdkConfig.Config so the two output streams match.
		logger:  sdkLogger.NewKairosLogger("phonehome", "info", false),
		openTPM: openNodeTPM,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// credentialsRejectedError marks a WebSocket upgrade the server refused with
// 401: it does not know the node's API key, because the node was deleted
// there or the server lost its state. Run answers it by registering again.
// It wraps the dial error without changing its text.
type credentialsRejectedError struct{ error }

func (e credentialsRejectedError) Unwrap() error { return e.error }

// serverURL is the configured phonehome.url in the form credentials record it.
func (c *Client) serverURL() string {
	return strings.TrimRight(c.cfg.URL, "/")
}

// Register contacts the server to register this node. Stores credentials locally.
// If credentials issued by the configured server already exist on disk, they
// are loaded and registration is skipped.
func (c *Client) Register(ctx context.Context) error {
	// Try loading existing credentials
	if creds, err := c.loadCredentials(); err == nil {
		if creds.ServerURL == "" || creds.ServerURL == c.serverURL() {
			c.setCredentials(creds)
			c.logger.Infof("loaded existing credentials for node %s", creds.NodeID)
			return nil
		}
		c.logger.Infof("saved credentials for node %s were issued by %s, registering with %s",
			creds.NodeID, creds.ServerURL, c.serverURL())
	}

	reqBody := RegisterRequest{
		MachineID:         c.machineIDFn(),
		Hostname:          gatherHostname(),
		RegistrationToken: c.cfg.RegistrationToken,
		Group:             c.cfg.Group,
		Labels:            c.cfg.Labels,
		Addresses:         gatherAddresses(),
		BootState:         detectBootState(c.logger.Logger),
	}

	creds, err := c.registerWithTPM(ctx, &reqBody)
	if err != nil {
		return err
	}

	creds.ServerURL = c.serverURL()
	c.setCredentials(creds)
	if err := c.saveCredentials(creds); err != nil {
		c.logger.Warnf("could not save credentials: %v", err)
	}

	c.logger.Infof("registered as node %s", creds.NodeID)
	return nil
}

// registerQuotePCRs are the PCRs the node quotes when it registers, the same
// ones kcrypt quotes for a disk passphrase.
var registerQuotePCRs = []int{0, 7, 11}

// registerWithTPM registers the node, answering a TPM challenge when the node
// has a TPM. A node without a usable TPM registers without one, and the server
// decides whether that is allowed.
func (c *Client) registerWithTPM(ctx context.Context, reqBody *RegisterRequest) (*Credentials, error) {
	tpm, err := c.openTPM()
	if err != nil {
		c.logger.Debugf("registering without a TPM: %v", err)
		return c.postRegister(ctx, reqBody)
	}
	defer tpm.Close()

	init, err := tpm.CreateInit()
	if err != nil {
		c.logger.Warnf("registering without a TPM, reading it failed: %v", err)
		return c.postRegister(ctx, reqBody)
	}
	reqBody.Attestation = &RegisterAttestation{Init: init}
	creds, err := c.postRegister(ctx, reqBody)
	var challenge *challengeError
	if !errors.As(err, &challenge) {
		// A server that does not know the TPM challenge registers the node at once.
		return creds, err
	}

	proof, err := tpm.HandleChallenge(&challenge.resp.Challenge, registerQuotePCRs)
	if err != nil {
		return nil, fmt.Errorf("answering the TPM challenge: %w", err)
	}
	reqBody.Attestation = &RegisterAttestation{ChallengeID: challenge.resp.ChallengeID, Proof: proof}
	creds, err = c.postRegister(ctx, reqBody)
	if errors.As(err, &challenge) {
		return nil, fmt.Errorf("registration failed: server sent a second TPM challenge")
	}
	return creds, err
}

// challengeError is returned by postRegister when the server answered with a
// TPM challenge rather than credentials.
type challengeError struct {
	resp RegisterChallengeResponse
}

func (e *challengeError) Error() string {
	return "server sent a TPM challenge"
}

func (c *Client) postRegister(ctx context.Context, reqBody *RegisterRequest) (*Credentials, error) {
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal register request: %w", err)
	}

	reqURL := c.serverURL() + "/api/v1/nodes/register"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create register request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("register request: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
	case http.StatusAccepted:
		var ch RegisterChallengeResponse
		if err := json.NewDecoder(resp.Body).Decode(&ch); err != nil {
			return nil, fmt.Errorf("decode TPM challenge: %w", err)
		}
		return nil, &challengeError{resp: ch}
	case http.StatusUnauthorized:
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, handshakeBodyLimit))
		return nil, fmt.Errorf("registration failed: invalid registration token or TPM attestation refused: %s",
			strings.TrimSpace(string(respBody)))
	default:
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("registration failed: %d %s", resp.StatusCode, string(respBody))
	}

	var creds Credentials
	if err := json.NewDecoder(resp.Body).Decode(&creds); err != nil {
		return nil, fmt.Errorf("decode register response: %w", err)
	}
	return &creds, nil
}

// handshakeBodyLimit bounds how much of a refused upgrade's body reaches the
// log line. The server's own refusals are a one-line JSON object; a proxy in
// front of it can answer with a whole HTML page instead, and that belongs in
// nobody's journal.
const handshakeBodyLimit = 256

// handshakeDetail renders what the server said about a refused WebSocket
// upgrade, as a suffix to append to the dial error, or the empty string when
// there was no response to read. "websocket: bad handshake" on its own is the
// same sentence for a revoked API key, a deleted node and a gateway that is
// down, so the status is the only thing that tells an operator which one they
// have. Register reports both for the same reason.
//
// The caller keeps the error free of the dialled URL, which carries the node's
// API key in its query. This takes nothing from the request.
func handshakeDetail(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	defer resp.Body.Close() //nolint:errcheck

	// On a refused upgrade gorilla/websocket has already closed the network
	// connection and left the first kilobyte of the body in resp.Body, so
	// this reads a buffer rather than the wire.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, handshakeBodyLimit))
	message := strings.Join(strings.Fields(string(body)), " ")
	if message == "" {
		return fmt.Sprintf(" (%s)", resp.Status)
	}

	return fmt.Sprintf(" (%s: %s)", resp.Status, message)
}

// Connect establishes a WebSocket connection to the server and handles messages.
// It blocks until the connection is closed or the context is cancelled.
func (c *Client) Connect(ctx context.Context) error {
	_, err := c.connect(ctx)
	return err
}

// connect is Connect, and additionally reports whether the WebSocket was
// established before the session ended. Run needs that to tell a server it
// could not reach from a session the server ended, which are the same error
// to everyone else.
func (c *Client) connect(ctx context.Context) (bool, error) {
	if c.credentials == nil {
		return false, fmt.Errorf("not registered")
	}

	wsURL, err := c.buildWSURL()
	if err != nil {
		return false, err
	}

	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, wsURL.String(), nil)
	if err != nil {
		rejected := resp != nil && resp.StatusCode == http.StatusUnauthorized
		err = fmt.Errorf("websocket dial: %w%s", err, handshakeDetail(resp))
		if rejected {
			err = credentialsRejectedError{err}
		}
		return false, err
	}

	c.mu.Lock()
	c.conn = conn
	c.flushUnsent()
	c.mu.Unlock()

	defer func() {
		_ = conn.Close()
		c.mu.Lock()
		c.conn = nil
		c.mu.Unlock()
	}()

	c.logger.Infof("connected to %s", logSafeURL(wsURL))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Close connection when context is cancelled (unblocks ReadMessage).
	// Writes must be serialized with the heartbeat/status goroutines —
	// gorilla/websocket panics on concurrent writes.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-ctx.Done()
		c.mu.Lock()
		_ = conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		c.mu.Unlock()
		_ = conn.Close()
	}()

	// Start heartbeat writer
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.heartbeatLoop(ctx, conn)
	}()

	// Read loop — blocks on ReadMessage, unblocked by conn.Close() above
	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			cancel()
			wg.Wait()
			if ctx.Err() != nil {
				return true, nil // clean shutdown
			}
			if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				return true, nil
			}
			return true, fmt.Errorf("websocket read: %w", err)
		}

		var msg WSMessage
		if err := json.Unmarshal(message, &msg); err != nil {
			c.logger.Warnf("invalid message: %v", err)
			continue
		}

		switch msg.Type {
		case "command":
			var cmd CommandData
			if err := json.Unmarshal(msg.Data, &cmd); err != nil {
				c.logger.Warnf("invalid command data: %v", err)
				continue
			}
			go c.handleCommand(cmd)
		default:
			c.logger.Warnf("unknown message type: %s", msg.Type)
		}
	}
}

// Run is the main loop: register, then connect with auto-reconnect.
func (c *Client) Run(ctx context.Context) error {
	// Derive a cancelable context so Stop() (invoked by e.g. the unregister
	// command handler) can break out of this loop without the caller having
	// to plumb a second cancel through. The parent ctx still takes precedence.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.mu.Lock()
	c.stopCancel = cancel
	c.mu.Unlock()

	if !c.registerUntilDone(ctx) {
		return nil
	}

	backoff := c.cfg.ReconnectBackoff
	for {
		start := time.Now()
		established, err := c.connect(ctx)
		if ctx.Err() != nil {
			return nil // context cancelled, clean shutdown
		}

		// A session that came up and stayed up for at least one heartbeat
		// interval says the server is reachable, so the next attempt starts
		// from the base delay again. Only an attempt that never got a working
		// session keeps doubling it. Without the reset the delay only ever
		// grows, and a node that lives through one outage then waits
		// MaxReconnectBackoff for every later reconnect, for the life of the
		// process, including the reconnects after a server restart that the
		// server closed cleanly and that cost it nothing.
		worked := established && time.Since(start) >= c.cfg.HeartbeatInterval
		if worked {
			backoff = c.cfg.ReconnectBackoff
		}

		// The server does not know this node's key any more: the node was
		// deleted there, or the server lost its state. Retrying the same key
		// is refused for ever, so drop it and register again. The new key
		// still waits out the backoff below: a server that registers the node
		// but refuses every websocket with 401 (a proxy that strips the token,
		// say) would otherwise get a new registration on every pass of a
		// tight loop.
		if errors.As(err, &credentialsRejectedError{}) {
			c.logger.Warnf("disconnected: %v, registering again", err)
			c.dropCredentials()
			if !c.registerUntilDone(ctx) {
				return nil
			}
			c.logger.Infof("registered again, reconnecting in %s", backoff)
		} else if err != nil {
			c.logger.Warnf("disconnected: %v, reconnecting in %s", err, backoff)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}

		if worked {
			continue
		}

		// Exponential backoff
		backoff = backoff * 2
		if backoff > MaxReconnectBackoff {
			backoff = MaxReconnectBackoff
		}
	}
}

// registerUntilDone retries Register with backoff until it succeeds, and
// reports false when ctx ends first.
func (c *Client) registerUntilDone(ctx context.Context) bool {
	regDelay := retry.Exponential(c.cfg.ReconnectBackoff, MaxReconnectBackoff)
	err := retry.Do(func() error {
		return c.Register(ctx)
	}, retry.Config{
		Ctx:   ctx,
		Delay: regDelay,
		OnRetry: func(n uint, err error) {
			c.logger.Warnf("registration failed: %v, retrying in %s", err, regDelay(n))
		},
	})
	// Only ctx being done can end an unlimited-attempts retry loop early.
	return err == nil
}

// setCredentials replaces the node's credentials. A command handler that
// outlives its session can read the API key while Run registers again, so the
// write is guarded by mu.
func (c *Client) setCredentials(creds *Credentials) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.credentials = creds
}

// dropCredentials forgets the node's credentials in memory and on disk, so the
// next Register asks the server for new ones.
func (c *Client) dropCredentials() {
	c.setCredentials(nil)
	if err := os.Remove(c.credPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		c.logger.Warnf("could not remove credentials %s: %v", c.credPath, err)
	}
}

func (c *Client) heartbeatLoop(ctx context.Context, conn *websocket.Conn) {
	ticker := time.NewTicker(c.cfg.HeartbeatInterval)
	defer ticker.Stop()

	// Send initial heartbeat immediately. If it fails the ticker-driven loop
	// below will surface the next write error, so log-and-continue is enough here.
	if err := c.sendHeartbeat(conn); err != nil {
		c.logger.Warnf("initial heartbeat error: %v", err)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.sendHeartbeat(conn); err != nil {
				c.logger.Warnf("heartbeat error: %v", err)
				return
			}
		}
	}
}

func (c *Client) sendHeartbeat(conn *websocket.Conn) error {
	hb := HeartbeatData{
		AgentVersion: version.Version,
		OSRelease:    gatherSystemInfo(),
		Labels:       c.cfg.Labels,
		Addresses:    gatherAddresses(),
		BootState:    detectBootState(c.logger.Logger),
		Hostname:     gatherHostname(),
		Metrics:      c.cpu.gather(),
	}
	data, _ := json.Marshal(hb)
	msg := WSMessage{Type: "heartbeat", Data: data}
	msgBytes, _ := json.Marshal(msg)

	c.mu.Lock()
	defer c.mu.Unlock()
	return conn.WriteMessage(websocket.TextMessage, msgBytes)
}

func (c *Client) handleCommand(cmd CommandData) {
	c.logger.Infof("executing command %s: %s", cmd.ID, cmd.Command)

	// Report running
	c.sendCommandStatus(cmd.ID, "Running", "")

	var result string
	var err error

	if c.cmdHandler != nil {
		result, err = c.cmdHandler(cmd)
	} else {
		result = "no command handler configured"
		err = fmt.Errorf("no command handler")
	}

	if err != nil {
		c.sendCommandStatus(cmd.ID, "Failed", err.Error())
	} else {
		c.sendCommandStatus(cmd.ID, "Completed", result)
	}
}

// sendCommandStatus writes a command status to the session that is up now,
// which is not necessarily the one the command came in on. With no session,
// or when the write fails, the status is kept for the next session.
func (c *Client) sendCommandStatus(id, phase, result string) {
	status := CommandStatusData{ID: id, Phase: phase, Result: result}
	data, _ := json.Marshal(status)
	msg := WSMessage{Type: "command_status", Data: data}
	msgBytes, _ := json.Marshal(msg)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.unsent = append(c.unsent, msgBytes)
	c.flushUnsent()
}

// flushUnsent writes the held command statuses, oldest first, to the current
// session, and keeps whatever it could not write. The caller holds mu.
func (c *Client) flushUnsent() {
	if c.conn == nil {
		c.logger.Warnf("no session to send %d command status(es) on, holding them for the next one", len(c.unsent))
		return
	}
	for len(c.unsent) > 0 {
		if err := c.conn.WriteMessage(websocket.TextMessage, c.unsent[0]); err != nil {
			c.logger.Errorf("failed to send command status, holding it for the next session: %v", err)
			return
		}
		c.unsent = c.unsent[1:]
	}
}

// secretQueryParams names the query parameters whose value is a credential.
// The WebSocket upgrade is authenticated from ?token=, so unlike the artifact
// download, which carries the key in an Authorization header, the value has to
// travel in the URL. It must not travel anywhere else.
var secretQueryParams = map[string]bool{"token": true}

// redactedQueryValue stands in for a credential in a URL rendered for a human.
// Letters only, so url.Values.Encode leaves it alone and the line stays
// readable.
const redactedQueryValue = "REDACTED"

// logSafeURL renders a URL for a log line with the value of every credential
// in its query replaced. It takes the parsed URL rather than the dial string
// so that there is no second parse to get wrong: the caller cannot hand it a
// value it fails to redact. Redacted, not String, so a password written into
// the configured url goes the same way as the query token.
func logSafeURL(u *url.URL) string {
	q := u.Query()
	redacted := false
	for name := range q {
		if secretQueryParams[strings.ToLower(name)] {
			q.Set(name, redactedQueryValue)
			redacted = true
		}
	}
	if !redacted {
		return u.Redacted()
	}
	safe := *u
	safe.RawQuery = q.Encode()
	return safe.Redacted()
}

func (c *Client) buildWSURL() (*url.URL, error) {
	u, err := url.Parse(c.cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}

	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}

	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/ws"
	q := u.Query()
	q.Set("token", c.credentials.APIKey)
	u.RawQuery = q.Encode()

	return u, nil
}

func (c *Client) loadCredentials() (*Credentials, error) {
	data, err := os.ReadFile(c.credPath)
	if err != nil {
		return nil, err
	}
	var creds Credentials
	if err := yaml.Unmarshal(data, &creds); err != nil {
		return nil, err
	}
	if creds.NodeID == "" || creds.APIKey == "" {
		return nil, fmt.Errorf("incomplete credentials")
	}
	return &creds, nil
}

func (c *Client) saveCredentials(creds *Credentials) error {
	dir := filepath.Dir(c.credPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := yaml.Marshal(creds)
	if err != nil {
		return err
	}
	return os.WriteFile(c.credPath, data, 0600)
}
