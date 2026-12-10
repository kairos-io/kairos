package image

import (
	"archive/tar"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/containerd/containerd/v2/pkg/archive"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/logs"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/daemon"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	registrytypes "github.com/moby/moby/api/types/registry"
)

// reference: https://github.com/mudler/luet/blob/master/pkg/helpers/docker/docker.go#L117
type staticAuth struct {
	auth *registrytypes.AuthConfig
}

func (s staticAuth) Authorization() (*authn.AuthConfig, error) {
	if s.auth == nil {
		return nil, nil
	}
	return &authn.AuthConfig{
		Username:      s.auth.Username,
		Password:      s.auth.Password,
		Auth:          s.auth.Auth,
		IdentityToken: s.auth.IdentityToken,
		RegistryToken: s.auth.RegistryToken,
	}, nil
}

var defaultRetryBackoff = remote.Backoff{
	Duration: 1.0 * time.Second,
	Factor:   3.0,
	Jitter:   0.1,
	Steps:    3,
}

var defaultRetryPredicate = func(err error) bool {
	if !isTransientNetworkError(err) {
		return false
	}
	logs.Warn.Printf("retrying %v", err)
	return true
}

// transientNetworkMessages are substrings of errors that are worth another
// attempt but carry no sentinel to compare against.
//
// The HTTP/2 entries are the reason this list is matched on text at all. A
// registry that resets a stream mid-download surfaces an *http2.StreamError
// ("stream error: stream ID 3; PROTOCOL_ERROR; received from peer"), and the
// HTTP/2 transport net/http uses is a bundled copy of golang.org/x/net/http2
// with its own unexported error types. Neither errors.Is nor errors.As can
// reach them from here.
var transientNetworkMessages = []string{
	"connection refused",
	"connection reset by peer",
	"stream error:",
	"http2: server sent GOAWAY",
	"http2: client connection",
	"unexpected EOF",
}

// isTransientNetworkError reports whether err is a network failure that a
// later attempt has a fair chance of getting past: a dropped or refused
// connection, a timeout, or a broken HTTP/2 stream.
//
// It deliberately does not match protocol-level rejections. A 401, a missing
// manifest or an untrusted certificate fails the same way every time, and
// retrying those only delays the error the caller needs to see.
func isTransientNetworkError(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	msg := err.Error()
	for _, m := range transientNetworkMessages {
		if strings.Contains(msg, m) {
			return true
		}
	}

	return false
}

// daemonImageOptions are the options GetImage passes to daemon.Image when it
// reads an image out of the local Docker daemon.
//
// The daemon package buffers the whole `docker save` stream by default
// (bufferMode is bufferMemory in pkg/v1/daemon/options.go), and its buffered
// opener is an io.ReadAll into a byte slice the opener then holds for its own
// lifetime. That asks for one allocation the size of the entire image before a
// single layer is read: a 5.4 GB local image killed AuroraBoot with
// "fatal error: runtime: out of memory" during the pull, which is
// kairos-io/kairos#3037.
//
// WithFileBufferedOpener spools that stream to a temporary file instead, so the
// cost lands on os.TempDir() rather than on the heap. It keeps the single save
// that memory buffering existed to get; WithUnbufferedOpener would drop the
// buffer entirely but re-run `docker save` on every access, and tarball.Image
// opens the archive once per layer plus once for the manifest.
//
// It is a variable so tests can add a fake docker client. Production code does
// not reassign it.
var daemonImageOptions = []daemon.Option{daemon.WithFileBufferedOpener()}

// ErrEmptyExtraction reports that unpacking an image produced no entries at
// all. Nothing Kairos extracts, be it a system image, a bundle or an
// extension, is of any use empty, so an extraction that writes nothing is a
// failure of the read rather than a property of the image.
var ErrEmptyExtraction = errors.New("image unpacked to an empty tree")

// ExtractOCIImage unpacks img into targetDestination.
//
// A Kairos raw extension artifact (see ExtractRawExtension) is written out as
// the single file it carries: its one layer is an extension image, not a tar
// stream, so untarring it fails on the missing tar header. excludes do not
// apply to that case, there being one blob whose name the artifact fixes.
// Every other image is applied layer by layer as a tar stream.
//
// An image that yields no tar entries is rejected with ErrEmptyExtraction.
// Reading an image out of a local Docker daemon can hand back a manifest whose
// layers unpack to nothing, and every step below this one then reports success
// on an empty directory: kairos-io/kairos#4946 had an ISO build fail three
// steps later complaining about a missing kernel, when what had happened is
// that the root filesystem was never copied. The count is of entries the tar
// stream carried, not of entries written, so excludes can still legitimately
// filter an extraction down to nothing.
func ExtractOCIImage(img v1.Image, targetDestination string, excludes ...string) error {
	if _, err := ExtractRawExtension(img, targetDestination); !errors.Is(err, ErrNotRawExtension) {
		return err
	}

	reader := mutate.Extract(img)
	defer reader.Close()

	entries := 0
	var options archive.ApplyOpt
	if len(excludes) > 0 {
		// Create a Filter option to exclude files during extraction
		options = archive.WithFilter(func(hdr *tar.Header) (bool, error) {
			entries++
			excluded, err := Excluded(hdr.Name, excludes...)
			return !excluded, err
		})
	} else {
		// Return all files
		options = archive.WithFilter(func(_ *tar.Header) (bool, error) {
			entries++
			return true, nil
		})
	}

	if _, err := archive.Apply(context.Background(), targetDestination, reader, options); err != nil {
		return err
	}

	// archive.Apply stops at the tar end marker. mutate.Extract can write that
	// marker while closing its tar writer after a layer read failure, leaving
	// the producer error pending on the pipe. Drain the reader so that error is
	// observed before reporting a successful extraction.
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return err
	}

	if entries == 0 {
		return fmt.Errorf("unpacking image into %s: %w", targetDestination, ErrEmptyExtraction)
	}
	return nil
}

// GetOption configures the behaviour of GetImage and GetOCIImageSize.
type GetOption func(*getOptions)

type getOptions struct {
	insecure       bool
	authRegistry   string
	authRegistries []string
}

// WithAuthRegistry restricts explicit credentials to a registry host, including
// its port. Other registries use the default keychain. An empty host leaves
// explicit credentials unscoped for compatibility with direct SDK callers.
func WithAuthRegistry(host string) GetOption {
	return func(o *getOptions) { o.authRegistry = host }
}

// WithAuthRegistries adds more registry hosts that explicit credentials may be
// sent to, next to the one given to WithAuthRegistry. Use it when one set of
// credentials covers images from several registries.
func WithAuthRegistries(hosts ...string) GetOption {
	return func(o *getOptions) { o.authRegistries = append(o.authRegistries, hosts...) }
}

// authAllowed reports whether explicit credentials may be sent to host.
func (o *getOptions) authAllowed(host string) bool {
	if o.authRegistry == "" && len(o.authRegistries) == 0 {
		return true
	}
	return host == o.authRegistry || slices.Contains(o.authRegistries, host)
}

// WithInsecureRegistry allows pulling from registries that serve over plain
// HTTP or that present an untrusted/self-signed TLS certificate. When set, the
// reference is parsed as insecure (the client also attempts HTTP) and, unless a
// custom transport is provided, TLS certificate verification is skipped.
func WithInsecureRegistry() GetOption {
	return func(o *getOptions) {
		o.insecure = true
	}
}

// insecureTransport clones base into an *http.Transport whose TLS verification
// is disabled, preserving any other settings already present on base. base is
// usually http.DefaultTransport, which is a RoundTripper that consumers (and
// tests) can replace, so the type assertion is guarded to avoid panicking when
// it is not an *http.Transport.
func insecureTransport(base http.RoundTripper) *http.Transport {
	t, ok := base.(*http.Transport)
	if !ok {
		t = &http.Transport{}
	}
	t = t.Clone()
	if t.TLSClientConfig == nil {
		t.TLSClientConfig = &tls.Config{} //nolint:gosec
	}
	t.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec
	return t
}

// ResolveDigest returns the digest the registry currently serves for
// targetImage, as "sha256:<hex>". It asks the registry only, never the local
// Docker daemon, because the result is meant to pin what a later pull fetches.
// For an image index this is the digest of the index, not of one platform.
func ResolveDigest(targetImage string, auth *registrytypes.AuthConfig, t http.RoundTripper, opts ...GetOption) (string, error) {
	o := &getOptions{}
	for _, fn := range opts {
		fn(o)
	}

	var nameOpts []name.Option
	if o.insecure {
		nameOpts = append(nameOpts, name.Insecure)
	}
	ref, err := name.ParseReference(targetImage, nameOpts...)
	if err != nil {
		return "", err
	}
	if d, ok := ref.(name.Digest); ok {
		return d.DigestStr(), nil
	}

	if t == nil {
		t = http.DefaultTransport
		if o.insecure {
			t = insecureTransport(http.DefaultTransport)
		}
	}
	tr := transport.NewRetry(t,
		transport.WithRetryBackoff(defaultRetryBackoff),
		transport.WithRetryPredicate(defaultRetryPredicate),
	)
	remoteOpts := []remote.Option{remote.WithTransport(tr)}
	if auth != nil && (o.authRegistry == "" || ref.Context().RegistryStr() == o.authRegistry) {
		remoteOpts = append(remoteOpts, remote.WithAuth(staticAuth{auth}))
	} else {
		remoteOpts = append(remoteOpts, remote.WithAuthFromKeychain(authn.DefaultKeychain))
	}

	desc, err := remote.Head(ref, remoteOpts...)
	if err != nil {
		return "", err
	}
	return desc.Digest.String(), nil
}

// GetImage if returns the proper image to pull with transport and auth
// tries local daemon first and then fallbacks into remote, except for a
// reference by digest, which is only ever pulled from the registry
// if auth is nil, it will try to use the default keychain https://github.com/google/go-containerregistry/tree/main/pkg/authn#tldr-for-consumers-of-this-package
func GetImage(targetImage, targetPlatform string, auth *registrytypes.AuthConfig, t http.RoundTripper, opts ...GetOption) (v1.Image, error) {
	var platform *v1.Platform
	var image v1.Image
	var err error

	o := &getOptions{}
	for _, fn := range opts {
		fn(o)
	}

	if targetPlatform != "" {
		platform, err = v1.ParsePlatform(targetPlatform)
		if err != nil {
			return image, err
		}
	} else {
		platform, err = v1.ParsePlatform(fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH))
		if err != nil {
			return image, err
		}
	}

	var nameOpts []name.Option
	if o.insecure {
		nameOpts = append(nameOpts, name.Insecure)
	}
	ref, err := name.ParseReference(targetImage, nameOpts...)
	if err != nil {
		return image, err
	}

	if t == nil {
		if o.insecure {
			// Skip TLS verification so registries with self-signed/untrusted
			// certificates can still be reached over HTTPS.
			t = insecureTransport(http.DefaultTransport)
		} else {
			t = http.DefaultTransport
		}
	}

	tr := transport.NewRetry(t,
		transport.WithRetryBackoff(defaultRetryBackoff),
		transport.WithRetryPredicate(defaultRetryPredicate),
	)

	// A reference by digest names exact content, usually because something
	// verified that content. The daemon can look an image up by digest, and
	// the config and layers it returns match the registry's, but the manifest
	// in the archive it returns is generated by the daemon, not the registry's.
	// The digest therefore cannot be checked against the local image, so pull
	// these from the registry only.
	if _, pinned := ref.(name.Digest); !pinned {
		// Try to get the image from the local Docker daemon
		image, daemonErr := daemon.Image(ref, daemonImageOptions...)
		if daemonErr == nil {
			imgConfig, cfgErr := image.ConfigFile()
			if cfgErr != nil {
				logs.Warn.Printf("local daemon image %q: read config: %v; falling back to remote", ref.String(), cfgErr)
			} else if imgConfig.Architecture == platform.Architecture && imgConfig.OS == platform.OS {
				return image, nil
			}
		} else {
			logs.Warn.Printf("local daemon image %q: %v; falling back to remote", ref.String(), daemonErr)
		}
	}

	remoteOpts := []remote.Option{
		remote.WithTransport(tr),
		remote.WithPlatform(*platform),
		remoteAuth(ref, auth, o),
	}

	image, err = remote.Image(ref, remoteOpts...)

	return image, err
}

// remoteAuth picks the credentials for ref: auth when it is given and scoped
// to ref's registry, or not scoped at all, and the default keychain
// otherwise.
func remoteAuth(ref name.Reference, auth *registrytypes.AuthConfig, o *getOptions) remote.Option {
	if auth != nil && o.authAllowed(ref.Context().RegistryStr()) {
		return remote.WithAuth(staticAuth{auth})
	}
	return remote.WithAuthFromKeychain(authn.DefaultKeychain)
}

// ErrNoMatchingManifest is returned by ResolveAnnotated when an image index
// has no manifest whose annotations match.
var ErrNoMatchingManifest = errors.New("no manifest in the image index matches")

// ResolveAnnotated looks targetImage up in its registry without pulling it.
// When it is an image index, it returns the reference, by digest, of the
// first manifest whose annotations satisfy match, or an error wrapping
// ErrNoMatchingManifest. When it is a single image, it returns targetImage
// unchanged, for the caller to check once it is pulled.
//
// It picks by annotation where GetImage picks by platform, for an index
// whose entries differ in something the platform does not say.
func ResolveAnnotated(targetImage string, match func(annotations map[string]string) bool, auth *registrytypes.AuthConfig, t http.RoundTripper, opts ...GetOption) (string, error) {
	o := &getOptions{}
	for _, fn := range opts {
		fn(o)
	}

	var nameOpts []name.Option
	if o.insecure {
		nameOpts = append(nameOpts, name.Insecure)
	}
	ref, err := name.ParseReference(targetImage, nameOpts...)
	if err != nil {
		return "", err
	}

	if t == nil {
		if o.insecure {
			t = insecureTransport(http.DefaultTransport)
		} else {
			t = http.DefaultTransport
		}
	}
	tr := transport.NewRetry(t,
		transport.WithRetryBackoff(defaultRetryBackoff),
		transport.WithRetryPredicate(defaultRetryPredicate),
	)

	desc, err := remote.Get(ref, remote.WithTransport(tr), remoteAuth(ref, auth, o))
	if err != nil {
		return "", err
	}
	if !desc.MediaType.IsIndex() {
		return targetImage, nil
	}
	idx, err := desc.ImageIndex()
	if err != nil {
		return "", err
	}
	manifest, err := idx.IndexManifest()
	if err != nil {
		return "", err
	}
	for _, m := range manifest.Manifests {
		if match(m.Annotations) {
			return ref.Context().Digest(m.Digest.String()).String(), nil
		}
	}
	return "", fmt.Errorf("%s: %w", targetImage, ErrNoMatchingManifest)
}

func GetOCIImageSize(targetImage, targetPlatform string, auth *registrytypes.AuthConfig, t http.RoundTripper, opts ...GetOption) (int64, error) {
	var size int64
	var img v1.Image
	var err error

	img, err = GetImage(targetImage, targetPlatform, auth, t, opts...)
	if err != nil {
		return size, err
	}
	layers, _ := img.Layers()
	for _, layer := range layers {
		s, _ := layer.Size()
		size += s
	}

	return size, nil
}
