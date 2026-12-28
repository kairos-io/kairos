package collector_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/kairos-io/kairos/v4/sdk/collector"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

var _ = Describe("Config Collector", func() {
	Describe("ParseCmdLine", func() {
		writeCmdline := func(contents string) string {
			f, err := os.CreateTemp("", "cmdline")
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = os.Remove(f.Name()) })
			Expect(os.WriteFile(f.Name(), []byte(contents), 0o644)).To(Succeed())
			return f.Name()
		}

		passthrough := func(d []byte) ([]byte, error) { return d, nil }

		It("returns an empty Config when no cmdline tokens match", func() {
			path := writeCmdline("root=LABEL=X rd.immucore.debug\n")
			c, err := ParseCmdLine(path, FilterKeysTestMerge)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(BeEmpty())
			Expect(c.Sources).To(ConsistOf("cmdline"))
		})

		It("parses generic KEY=VALUE tokens through the filter", func() {
			path := writeCmdline(`root=X config_url="https://example.com/a.yaml" options.foo=bar`)
			c, err := ParseCmdLine(path, FilterKeysTest)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKeyWithValue("config_url", "https://example.com/a.yaml"))
			opts, ok := c.Values["options"].(ConfigValues)
			Expect(ok).To(BeTrue())
			Expect(opts).To(HaveKeyWithValue("foo", "bar"))
		})

		It("parses kairos.config stanzas with dot notation, bypassing the filter", func() {
			path := writeCmdline(`kairos.config=hostname=box kairos.config=install.auto=true`)
			c, err := ParseCmdLine(path, passthrough)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKeyWithValue("hostname", "box"))
			install, ok := c.Values["install"].(ConfigValues)
			Expect(ok).To(BeTrue())
			Expect(install).To(HaveKeyWithValue("auto", "true"))
		})

		It("kairos.config_url is a dedicated URL-only entrypoint that sets config_url verbatim", func() {
			path := writeCmdline(`kairos.config_url=https://example.com/x.yaml?token=abc=def`)
			c, err := ParseCmdLine(path, passthrough)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKeyWithValue("config_url", "https://example.com/x.yaml?token=abc=def"))
		})

		It("builds nested lists from numeric segments", func() {
			path := writeCmdline(`kairos.config=users.0.name=kairos kairos.config=users.1.name=foo`)
			c, err := ParseCmdLine(path, passthrough)
			Expect(err).ToNot(HaveOccurred())
			users, ok := c.Values["users"].([]interface{})
			Expect(ok).To(BeTrue())
			Expect(users).To(HaveLen(2))
		})

		It("cos.setup with a bare URI is a legacy alias that populates config_url", func() {
			path := writeCmdline(`cos.setup=https://example.com/legacy.yaml`)
			c, err := ParseCmdLine(path, passthrough)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKeyWithValue("config_url", "https://example.com/legacy.yaml"))
		})

		It("merges Kairos-owned stanzas and generic tokens in one pass", func() {
			path := writeCmdline(
				`root=X options.foo=bar kairos.config=hostname=box kairos.config_url=https://a/x.yaml`,
			)
			c, err := ParseCmdLine(path, FilterKeysTest)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKeyWithValue("hostname", "box"))
			Expect(c.Values).To(HaveKeyWithValue("config_url", "https://a/x.yaml"))
			opts, ok := c.Values["options"].(ConfigValues)
			Expect(ok).To(BeTrue())
			Expect(opts).To(HaveKeyWithValue("foo", "bar"))
			Expect(c.Values).ToNot(HaveKey("kairos"))
			Expect(c.Values).ToNot(HaveKey("cos"))
		})

		It("keeps the rest of the cmdline when one generic token does not parse", func() {
			path := writeCmdline(
				`root=X 8250.nr_uarts=0 options.foo=bar kairos.config_url=https://a/x.yaml`,
			)
			c, err := ParseCmdLine(path, FilterKeysTest)
			Expect(err).To(MatchError(ContainSubstring("8250")))
			Expect(c.Values).To(HaveKeyWithValue("config_url", "https://a/x.yaml"))
			Expect(c.Values).To(HaveKeyWithValue("root", "X"))
			opts, ok := c.Values["options"].(ConfigValues)
			Expect(ok).To(BeTrue())
			Expect(opts).To(HaveKeyWithValue("foo", "bar"))
		})

		It("Scan keeps the cmdline config when one generic token does not parse", func() {
			path := writeCmdline(`root=X 8250.nr_uarts=0 kairos.config=hostname=box`)
			o := &Options{}
			Expect(o.Apply(MergeBootLine, WithBootCMDLineFile(path), NoLogs)).To(Succeed())
			c, err := Scan(o, passthrough)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKeyWithValue("hostname", "box"))
			Expect(c.Values).To(HaveKeyWithValue("root", "X"))
			Expect(c.Sources).To(ContainElement("cmdline"))
		})

		It("Scan drops the cmdline config when a kairos.config stanza cannot be merged", func() {
			path := writeCmdline(`options.foo=bar kairos.config=options=disabled`)
			o := &Options{}
			Expect(o.Apply(MergeBootLine, WithBootCMDLineFile(path), NoLogs)).To(Succeed())
			c, err := Scan(o, passthrough)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).ToNot(HaveKey("options"))
			Expect(c.Sources).ToNot(ContainElement("cmdline"))
		})

		It("Scan wires ParseCmdLine when MergeBootCMDLine is set", func() {
			path := writeCmdline(`kairos.config=hostname=box`)
			o := &Options{}
			Expect(o.Apply(MergeBootLine, WithBootCMDLineFile(path), NoLogs)).To(Succeed())
			c, err := Scan(o, passthrough)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKeyWithValue("hostname", "box"))
		})
	})

	Describe("Options", func() {
		var options *Options

		BeforeEach(func() {
			options = &Options{
				NoLogs: false,
			}
		})

		It("applies a defined option function", func() {
			option := func(o *Options) error {
				o.NoLogs = true
				return nil
			}

			Expect(options.NoLogs).To(BeFalse())
			Expect(options.Apply(option)).NotTo(HaveOccurred())
			Expect(options.NoLogs).To(BeTrue())
		})
	})

	Describe("MergeConfig", func() {
		var originalConfig, newConfig *Config
		BeforeEach(func() {
			originalConfig = &Config{}
			newConfig = &Config{}
		})

		Context("different keys", func() {
			BeforeEach(func() {
				err := yaml.Unmarshal([]byte(`#cloud-config
name: Mario`), &originalConfig.Values)
				Expect(err).ToNot(HaveOccurred())
				err = yaml.Unmarshal([]byte(`#cloud-config
surname: Bros`), &newConfig.Values)
				Expect(err).ToNot(HaveOccurred())
			})

			It("gets merged together", func() {
				Expect(originalConfig.MergeConfig(newConfig)).ToNot(HaveOccurred())
				surname, isString := originalConfig.Values["surname"].(string)
				Expect(isString).To(BeTrue())
				Expect(surname).To(Equal("Bros"))
			})
		})

		Context("same keys", func() {
			Context("when the key is a map", func() {
				BeforeEach(func() {
					err := yaml.Unmarshal([]byte(`#cloud-config
info:
  name: Mario
`), &originalConfig.Values)
					Expect(err).ToNot(HaveOccurred())
					err = yaml.Unmarshal([]byte(`#cloud-config
info:
  surname: Bros
`), &newConfig.Values)
					Expect(err).ToNot(HaveOccurred())
				})
				It("merges the keys", func() {
					Expect(originalConfig.MergeConfig(newConfig)).ToNot(HaveOccurred())
					info, isMap := originalConfig.Values["info"].(ConfigValues)
					Expect(isMap).To(BeTrue())
					Expect(info["name"]).To(Equal("Mario"))
					Expect(info["surname"]).To(Equal("Bros"))
					Expect(originalConfig.Values).To(HaveLen(1))
					Expect(info).To(HaveLen(2))
				})
			})

			Context("when the key is a string", func() {
				BeforeEach(func() {
					err := yaml.Unmarshal([]byte("#cloud-config\nname: Mario"), &originalConfig.Values)
					Expect(err).ToNot(HaveOccurred())
					err = yaml.Unmarshal([]byte("#cloud-config\nname: Luigi"), &newConfig.Values)
					Expect(err).ToNot(HaveOccurred())
				})

				It("overwrites", func() {
					Expect(originalConfig.MergeConfig(newConfig)).ToNot(HaveOccurred())
					name, isString := originalConfig.Values["name"].(string)
					Expect(isString).To(BeTrue())
					Expect(name).To(Equal("Luigi"))
					Expect(originalConfig.Values).To(HaveLen(1))
				})
			})
		})
		Context("reset keys", func() {
			Context("remove keys", func() {
				BeforeEach(func() {
					err := yaml.Unmarshal([]byte("#cloud-config\nlist:\n - 1\n - 2\nname: Mario"), &originalConfig.Values)
					Expect(err).ToNot(HaveOccurred())
					err = yaml.Unmarshal([]byte("#cloud-config\nlist: null\nname: null"), &newConfig.Values)
					Expect(err).ToNot(HaveOccurred())
				})

				It("overwrites", func() {
					Expect(originalConfig.MergeConfig(newConfig)).ToNot(HaveOccurred())
					Expect(originalConfig.Values["list"]).To(BeEmpty())
					name, isString := originalConfig.Values["name"].(string)
					Expect(isString).To(BeTrue())
					Expect(name).To(Equal(""))
					Expect(originalConfig.Values).To(HaveLen(2))
				})
			})
		})
	})

	Describe("MergeConfigURL", func() {
		var originalConfig *Config
		BeforeEach(func() {
			originalConfig = &Config{}
		})

		Context("when there is no config_url defined", func() {
			BeforeEach(func() {
				err := yaml.Unmarshal([]byte("#cloud-config\nname: Mario"), &originalConfig.Values)
				Expect(err).ToNot(HaveOccurred())
			})

			It("does nothing", func() {
				Expect(originalConfig.MergeConfigURL()).ToNot(HaveOccurred())
				Expect(originalConfig.Values).To(HaveLen(1))
			})
		})

		Context("when there is a chain of config_url defined", func() {
			var closeFunc ServerCloseFunc
			var port int
			var err error
			var tmpDir string
			var originalConfig *Config

			BeforeEach(func() {
				tmpDir, err = os.MkdirTemp("", "config_url_chain")
				Expect(err).ToNot(HaveOccurred())

				closeFunc, port, err = startAssetServer(tmpDir)
				Expect(err).ToNot(HaveOccurred())

				originalConfig = &Config{}
				err = yaml.Unmarshal([]byte(fmt.Sprintf(`#cloud-config
config_url: http://127.0.0.1:%d/config1.yaml
name: Mario
surname: Bros
info:
  job: plumber
`, port)), &originalConfig.Values)
				Expect(err).ToNot(HaveOccurred())

				err := os.WriteFile(path.Join(tmpDir, "config1.yaml"), []byte(fmt.Sprintf(`#cloud-config

config_url: http://127.0.0.1:%d/config2.yaml
surname: Bras
`, port)), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				err = os.WriteFile(path.Join(tmpDir, "config2.yaml"), []byte(`#cloud-config

info:
  girlfriend: princess
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
			})

			AfterEach(func() {
				closeFunc()
				err := os.RemoveAll(tmpDir)
				Expect(err).ToNot(HaveOccurred())
			})

			It("merges them all together", func() {
				err := originalConfig.MergeConfigURL()
				Expect(err).ToNot(HaveOccurred())

				name, ok := originalConfig.Values["name"].(string)
				Expect(ok).To(BeTrue())
				Expect(name).To(Equal("Mario"))

				surname, ok := originalConfig.Values["surname"].(string)
				Expect(ok).To(BeTrue())
				Expect(surname).To(Equal("Bras"))

				info, ok := originalConfig.Values["info"].(ConfigValues)
				Expect(ok).To(BeTrue())
				Expect(info["job"]).To(Equal("plumber"))
				Expect(info["girlfriend"]).To(Equal("princess"))

				Expect(originalConfig.Values).To(HaveLen(4))
			})
		})

		Context("when the config_url cannot be used", func() {
			var warnings *bytes.Buffer

			BeforeEach(func() {
				warnings = &bytes.Buffer{}
				DeferCleanup(SetWarnOutForTest(warnings))
			})

			It("warns and keeps booting when every fetch attempt fails", func() {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{
					"config_url": server.URL + "/config.yaml",
					"name":       "Mario",
				}}
				Expect(c.MergeConfigURL()).To(Succeed())

				Expect(c.Values).To(HaveKeyWithValue("name", "Mario"))
				Expect(c.UnmergedConfigURLs).To(Equal([]string{server.URL + "/config.yaml"}))
				Expect(warnings.String()).To(ContainSubstring("could not fetch config_url"))
				Expect(warnings.String()).To(ContainSubstring(server.URL + "/config.yaml"))
			})

			It("stops at a config_url that names itself and still merges what it fetched", func() {
				var hits atomic.Int32
				var server *httptest.Server
				server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if hits.Add(1) > 50 {
						_, _ = w.Write([]byte("#cloud-config\nname: Luigi\n"))
						return
					}
					_, _ = fmt.Fprintf(w, "#cloud-config\nconfig_url: %s/self.yaml?token=supersecret\nname: Mario\n", server.URL)
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{"config_url": server.URL + "/self.yaml?token=supersecret"}}
				Expect(c.MergeConfigURL()).To(Succeed())

				Expect(hits.Load()).To(Equal(int32(1)))
				Expect(c.Values).To(HaveKeyWithValue("name", "Mario"))
				Expect(c.UnmergedConfigURLs).To(BeEmpty())
				Expect(warnings.String()).To(ContainSubstring("already fetched"))
				Expect(warnings.String()).To(ContainSubstring(server.URL + "/self.yaml"))
				Expect(warnings.String()).ToNot(ContainSubstring("supersecret"))
			})

			It("stops a config_url chain that never repeats once it is too long", func() {
				var hits atomic.Int32
				var server *httptest.Server
				server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					n := hits.Add(1)
					_, _ = fmt.Fprintf(w, "#cloud-config\nconfig_url: %s/hop-%d.yaml\n", server.URL, n)
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{"config_url": server.URL + "/hop-0.yaml"}}
				Expect(c.MergeConfigURL()).To(Succeed())

				Expect(hits.Load()).To(Equal(int32(10)))
				Expect(c.UnmergedConfigURLs).To(Equal([]string{server.URL + "/hop-10.yaml"}))
				Expect(warnings.String()).To(ContainSubstring("chain is longer than 10"))
			})

			It("warns when the remote config has no valid header", func() {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = w.Write([]byte("just_a_key: not_a_cloud_config\n"))
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{"config_url": server.URL + "/config.yaml"}}
				Expect(c.MergeConfigURL()).To(Succeed())

				Expect(c.UnmergedConfigURLs).To(Equal([]string{server.URL + "/config.yaml"}))
				Expect(warnings.String()).To(ContainSubstring("has no valid header"))
			})

			It("keeps the query string out of the warning so tokens are not leaked", func() {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusNotFound)
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{
					"config_url": server.URL + "/config.yaml?token=supersecret",
				}}
				Expect(c.MergeConfigURL()).To(Succeed())

				Expect(warnings.String()).ToNot(ContainSubstring("supersecret"))
				Expect(warnings.String()).To(ContainSubstring("<redacted>"))
			})

			It("keeps the query string out of the wrapped transport error too", func() {
				// A transport failure, unlike a bad status code, is a *url.Error that
				// stringifies the whole URL. Closing the server first gives a
				// connection refused on a port nothing is listening on.
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
				unreachable := server.URL
				server.Close()

				c := &Config{Values: ConfigValues{
					"config_url": unreachable + "/config.yaml?token=supersecret&machine=abc123",
				}}
				Expect(c.MergeConfigURL()).To(Succeed())

				Expect(warnings.String()).To(ContainSubstring("could not fetch config_url"))
				Expect(warnings.String()).ToNot(ContainSubstring("supersecret"))
				Expect(warnings.String()).ToNot(ContainSubstring("abc123"))
			})

			It("masks a basic auth password carried in the config_url userinfo", func() {
				// net/http lifts URL.User into an Authorization header, so
				// user:pass@host in config_url is a working setup and the password
				// must not reach the console.
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
				host := strings.TrimPrefix(server.URL, "http://")
				server.Close()

				c := &Config{Values: ConfigValues{
					"config_url": "http://user:hunter2@" + host + "/config.yaml",
				}}
				Expect(c.MergeConfigURL()).To(Succeed())

				// Pin what the warning does say, so this does not pass vacuously
				// if the URL stops being named at all.
				Expect(warnings.String()).To(ContainSubstring("could not fetch config_url"))
				Expect(warnings.String()).To(ContainSubstring("http://user:xxxxx@" + host + "/config.yaml"))
				Expect(warnings.String()).ToNot(ContainSubstring("hunter2"))
			})
		})

		Context("when config_url contains template markers", func() {
			It("renders {{ .Values.* }} before the HTTP fetch", func() {
				DeferCleanup(SetBuildContextForTest(func() (map[string]interface{}, error) {
					return WalkAndEscape(map[string]interface{}{
						"Values": map[string]interface{}{
							"product": map[string]interface{}{"uuid": "abc-123"},
						},
					}), nil
				}))

				var gotQuery atomic.Value
				gotQuery.Store("")
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					gotQuery.Store(r.URL.RawQuery)
					_, _ = w.Write([]byte("#cloud-config\nremote_key: remote_value\n"))
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{
					"config_url": server.URL + "/?uuid={{ .Values.product.uuid }}",
				}}
				Expect(c.MergeConfigURL()).To(Succeed())

				stored := gotQuery.Load().(string)
				Expect(stored).To(Equal("uuid=abc-123"))
				Expect(stored).ToNot(ContainSubstring("{{"))
				Expect(c.Values).To(HaveKeyWithValue("remote_key", "remote_value"))
			})

			It("aborts the merge and skips the fetch when rendering errors", func() {
				DeferCleanup(SetBuildContextForTest(func() (map[string]interface{}, error) {
					return WalkAndEscape(map[string]interface{}{
						"Values": map[string]interface{}{
							"product": map[string]interface{}{"uuid": "abc-123"},
						},
					}), nil
				}))

				var hits atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					_, _ = w.Write([]byte("#cloud-config\n"))
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{
					"config_url": server.URL + "/?u={{ .Values.nope }}",
				}}
				err := c.MergeConfigURL()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("rendering config_url"))
				Expect(err.Error()).To(ContainSubstring("nope"))
				Expect(hits.Load()).To(Equal(int32(0)), "the fake server must not be hit when rendering fails")
			})
		})

		Context("when config_url has no template markers", func() {
			It("fetches the plain URL and merges its payload", func() {
				DeferCleanup(SetBuildContextForTest(func() (map[string]interface{}, error) {
					return map[string]interface{}{"Values": map[string]interface{}{}}, nil
				}))

				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = w.Write([]byte("#cloud-config\nremote_key: remote_value\n"))
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{"config_url": server.URL + "/"}}
				Expect(c.MergeConfigURL()).To(Succeed())
				Expect(c.Values).To(HaveKeyWithValue("remote_key", "remote_value"))
			})

			It("does not build the sysinfo context (fast path stays in effect from the wiring site)", func() {
				DeferCleanup(SetBuildContextForTest(func() (map[string]interface{}, error) {
					Fail("buildContext must not be called for a plain URL with no template markers")
					return nil, nil
				}))

				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = w.Write([]byte("#cloud-config\n"))
				}))
				DeferCleanup(server.Close)

				c := &Config{Values: ConfigValues{"config_url": server.URL + "/"}}
				Expect(c.MergeConfigURL()).To(Succeed())
			})
		})

		It("lists config_url as unmerged without fetching it under NoConfigURLFetch", func() {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				_, _ = w.Write([]byte("#cloud-config\nname: remote\n"))
			}))
			DeferCleanup(server.Close)

			o := &Options{}
			Expect(o.Apply(Readers(strings.NewReader("config_url: "+server.URL+"/config.yaml\nname: local\n")), NoConfigURLFetch)).To(Succeed())
			c, err := Scan(o, nil)
			Expect(err).ToNot(HaveOccurred())

			Expect(requests.Load()).To(BeZero())
			Expect(c.Values).To(HaveKeyWithValue("name", "local"))
			Expect(c.UnmergedConfigURLs).To(Equal([]string{server.URL + "/config.yaml"}))
		})
	})

	Describe("Readers", func() {
		It("Reads from several reader objects and merges them (yaml)", func() {
			obj1 := bytes.NewReader([]byte(`mario: bros`))
			obj2 := bytes.NewReader([]byte(`luigi: bros`))
			obj3 := strings.NewReader(`princess: peach`)
			o := &Options{}
			err := o.Apply(
				Readers(obj1, obj2, obj3),
			)
			Expect(err).ToNot(HaveOccurred())

			c, err := Scan(o, func(d []byte) ([]byte, error) {
				return d, nil
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKey("mario"))
			Expect(c.Values).To(HaveKey("luigi"))
			Expect(c.Values).To(HaveKey("princess"))
			Expect(c.Values["mario"]).To(Equal("bros"))
			Expect(c.Values["luigi"]).To(Equal("bros"))
			Expect(c.Values["princess"]).To(Equal("peach"))
		})
		It("Reads from several reader objects and merges them (json)", func() {
			obj1 := bytes.NewReader([]byte(`{"mario":"bros"}`))
			obj2 := bytes.NewReader([]byte(`{"luigi":"bros"}`))
			obj3 := strings.NewReader(`{"princess":"peach"}`)
			o := &Options{}
			err := o.Apply(
				Readers(obj1, obj2, obj3),
			)
			Expect(err).ToNot(HaveOccurred())

			c, err := Scan(o, func(d []byte) ([]byte, error) {
				return d, nil
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKey("mario"))
			Expect(c.Values).To(HaveKey("luigi"))
			Expect(c.Values).To(HaveKey("princess"))
			Expect(c.Values["mario"]).To(Equal("bros"))
			Expect(c.Values["luigi"]).To(Equal("bros"))
			Expect(c.Values["princess"]).To(Equal("peach"))
		})
		It("Reads from several reader objects and merges them (json+yaml)", func() {
			obj1 := bytes.NewReader([]byte(`{"mario":"bros"}`))
			obj2 := bytes.NewReader([]byte(`luigi: bros`))
			obj3 := strings.NewReader(`{"princess":"peach"}`)
			o := &Options{}
			err := o.Apply(
				Readers(obj1, obj2, obj3),
			)
			Expect(err).ToNot(HaveOccurred())

			c, err := Scan(o, func(d []byte) ([]byte, error) {
				return d, nil
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).To(HaveKey("mario"))
			Expect(c.Values).To(HaveKey("luigi"))
			Expect(c.Values).To(HaveKey("princess"))
			Expect(c.Values["mario"]).To(Equal("bros"))
			Expect(c.Values["luigi"]).To(Equal("bros"))
			Expect(c.Values["princess"]).To(Equal("peach"))
		})
		It("Fails to read from a reader which is neither json or yaml", func() {
			obj1 := bytes.NewReader([]byte(`blip`))
			obj2 := bytes.NewReader([]byte(`blop`))
			obj3 := strings.NewReader(`piripipop`)
			o := &Options{}
			err := o.Apply(
				Readers(obj1, obj2, obj3),
				NoLogs, // Avoid polluting testing output
			)
			Expect(err).ToNot(HaveOccurred())

			c, err := Scan(o, func(d []byte) ([]byte, error) {
				return d, nil
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Values).ToNot(HaveKey("mario"))
			Expect(c.Values).ToNot(HaveKey("luigi"))
			Expect(c.Values).ToNot(HaveKey("princess"))
		})
	})

	Describe("deepMerge", func() {
		Context("different types", func() {
			a := map[string]interface{}{}
			b := []string{}

			It("merges", func() {
				_, err := DeepMerge(a, b)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(Equal("cannot merge map[string]interface {} with []string"))

				_, err = DeepMerge(b, a)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(Equal("cannot merge []string with map[string]interface {}"))
			})
		})

		Context("scalars of a different kind", func() {
			DescribeTable("b wins",
				func(a, b interface{}) {
					res, err := DeepMerge(a, b)
					Expect(err).ToNot(HaveOccurred())
					Expect(res).To(Equal(b))
				},
				Entry("bool then string", true, "true"),
				Entry("string then bool", "true", true),
				Entry("string then int", "3", 3),
				Entry("int then float", 1, 1.5),
			)

			It("merges across two sources in Configs.Merge", func() {
				file := &Config{Sources: []string{"file"}, Values: ConfigValues{
					"install": ConfigValues{"auto": true, "device": "auto"},
					"other":   "kept",
				}}
				cmdline := &Config{Sources: []string{"cmdline"}, Values: ConfigValues{
					"install": ConfigValues{"auto": "true", "reboot": true},
				}}

				merged, err := Configs{file, cmdline}.Merge()
				Expect(err).ToNot(HaveOccurred())
				Expect(merged.Values).To(HaveKeyWithValue("other", "kept"))
				Expect(merged.Values["install"]).To(Equal(ConfigValues{
					"auto":   "true",
					"device": "auto",
					"reboot": true,
				}))
			})
		})

		Context("simple slices", func() {
			a := []interface{}{"one", "three"}
			b := []interface{}{"two", 4}

			It("merges", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal([]interface{}{"one", "three", "two", 4}))
			})
		})

		Context("empty slice", func() {
			a := []interface{}{}
			b := []interface{}{"two", 4}

			It("merges", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal([]interface{}{"two", 4}))
			})
		})

		Context("slices containing maps", func() {
			a := []interface{}{
				map[string]interface{}{
					"users": []interface{}{
						map[string]interface{}{
							"kairos": map[string]interface{}{
								"passwd": "kairos",
							},
						},
					},
				},
			}
			b := []interface{}{
				map[string]interface{}{
					"users": []interface{}{
						map[string]interface{}{
							"foo": map[string]interface{}{
								"passwd": "bar",
							},
						},
					},
				},
			}

			It("merges", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(HaveLen(2))
				Expect(c).To(Equal([]interface{}{
					map[string]interface{}{
						"users": []interface{}{
							map[string]interface{}{
								"kairos": map[string]interface{}{
									"passwd": "kairos",
								},
							},
						},
					},
					map[string]interface{}{
						"users": []interface{}{
							map[string]interface{}{
								"foo": map[string]interface{}{
									"passwd": "bar",
								},
							},
						},
					},
				}))
			})
		})

		Context("empty map", func() {
			a := ConfigValues{}
			b := ConfigValues{
				"foo": "bar",
			}

			It("merges", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal(ConfigValues{
					"foo": "bar",
				}))
			})
		})

		Context("simple map", func() {
			a := ConfigValues{
				"es": "uno",
				"nl": "een",
				"#":  0,
			}
			b := ConfigValues{
				"en": "one",
				"nl": "één",
				"de": "Eins",
				"#":  1,
			}

			It("merges", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal(ConfigValues{
					"#":  1,
					"de": "Eins",
					"en": "one",
					"es": "uno",
					"nl": "één",
				}))
			})
		})

		Context("reset key", func() {
			a := ConfigValues{
				"string": "val",
				"slice":  []interface{}{"valA", "valB"},
				"map": map[string]interface{}{
					"valA": "",
					"valB": "",
				},
			}
			b := ConfigValues{
				"string": nil,
				"slice":  nil,
				"map":    nil,
			}

			It("merges", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal(ConfigValues{
					"string": "",
					"slice":  []interface{}{},
					"map":    map[string]interface{}{},
				}))
			})
		})

		Context("nil map on one side (e.g. an empty config file)", func() {
			var a ConfigValues // nil, as produced by yaml.Unmarshal on an empty document
			b := ConfigValues{"key": "value"}

			It("merges without panicking", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal(ConfigValues{"key": "value"}))
			})
		})

		Context("both sources set the same key to null", func() {
			// Both sides recurse into DeepMerge(nil, nil) for "outer". The old
			// guard (`a == nil && b != nil`) skipped the early return here,
			// falling through to reflect.TypeOf(nil).Kind(), which panics on
			// a nil Type.
			a := ConfigValues{"outer": nil}
			b := ConfigValues{"outer": nil}

			It("merges without panicking, keeping the key null", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal(ConfigValues{"outer": nil}))
			})
		})

		Context("nested value decoded as plain map[string]interface{} on both sides", func() {
			// yaml.Unmarshal recreates ConfigValues at every nesting level, but
			// parseReaders' json.Unmarshal fallback -- and any other caller that
			// hands DeepMerge a value straight out of encoding/json -- only ever
			// produces plain map[string]interface{}. A merge of two such nested
			// maps used to panic with a failed type assertion to ConfigValues.
			a := ConfigValues{
				"outer": map[string]interface{}{
					"inner": 1,
				},
			}
			b := ConfigValues{
				"outer": map[string]interface{}{
					"inner2": 2,
				},
			}

			It("merges without panicking", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal(ConfigValues{
					"outer": ConfigValues{
						"inner":  1,
						"inner2": 2,
					},
				}))
			})
		})

		Context("nested map with a non-string key (e.g. `1: a` under a yaml key)", func() {
			// yaml.Unmarshal decodes this to map[interface{}]interface{}.
			// asConfigValues used to stringify every key with fmt.Sprint,
			// which would silently collide the integer key 1 with a string
			// key "1" from another source instead of erroring.
			a := ConfigValues{
				"outer": map[interface{}]interface{}{
					1: "a",
				},
			}
			b := ConfigValues{
				"outer": map[interface{}]interface{}{
					2: "b",
				},
			}

			It("errors instead of silently coercing the key to a string", func() {
				_, err := DeepMerge(a, b)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("non-string map keys"))
			})
		})

		Context("slices whose items are themselves slices", func() {
			// mergeSlices compared items with ==, which panics at runtime on
			// uncomparable dynamic types. A yaml document like "a:\n- - 1\n"
			// decodes the item into []interface{}, which is uncomparable.
			a := []interface{}{[]interface{}{1}}
			b := []interface{}{[]interface{}{2}}

			It("merges without panicking", func() {
				c, err := DeepMerge(a, b)
				Expect(err).ToNot(HaveOccurred())
				Expect(c).To(Equal([]interface{}{[]interface{}{1}, []interface{}{2}}))
			})
		})
	})

	Describe("Scan", func() {
		Context("When users are created for the same stage on different files (issue kairos-io/kairos#1341)", func() {
			var cmdLinePath, tmpDir1 string
			var err error

			BeforeEach(func() {
				tmpDir1, err = os.MkdirTemp("", "config1")
				Expect(err).ToNot(HaveOccurred())
				cmdLinePath = writeTestCmdline("BOOT_IMAGE=/vmlinuz root=LABEL=COS_ACTIVE console=tty0 rd.immucore.debug\n")
				err := os.WriteFile(path.Join(tmpDir1, "local_config_1.yaml"), []byte(`#cloud-config
install:
  auto: true
  reboot: false
  poweroff: false
  grub_options:
     extra_cmdline: "console=tty0"
options:
  device: /dev/sda
stages:
  initramfs:
    - users:
        kairos:
          groups:
            - sudo
          passwd: kairos
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(path.Join(tmpDir1, "local_config_2.yaml"), []byte(`#cloud-config
stages:
  initramfs:
    - users:
        foo:
          groups:
            - sudo
          passwd: bar
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
			})

			AfterEach(func() {
				err = os.RemoveAll(tmpDir1)
				Expect(err).ToNot(HaveOccurred())
			})

			It("keeps the two users", func() {
				o := &Options{}
				err := o.Apply(
					MergeBootLine,
					WithBootCMDLineFile(cmdLinePath),
					Directories(tmpDir1),
				)
				Expect(err).ToNot(HaveOccurred())

				c, err := Scan(o, FilterKeysTestMerge)
				Expect(err).ToNot(HaveOccurred())

				Expect(c.String()).To(MatchRegexp(`#cloud-config

# Sources:
# - .*/local_config_1.yaml
# - .*/local_config_2.yaml
# - cmdline

install:
    auto: true
    grub_options:
        extra_cmdline: console=tty0
    poweroff: false
    reboot: false
options:
    device: /dev/sda
stages:
    initramfs:
        - users:
            kairos:
                groups:
                    - sudo
                passwd: kairos
        - users:
            foo:
                groups:
                    - sudo
                passwd: bar
`))
			})
		})

		Context("When a YIP if expression is contained", func() {
			var cmdLinePath, tmpDir1 string
			var err error

			BeforeEach(func() {
				tmpDir1, err = os.MkdirTemp("", "config1")
				Expect(err).ToNot(HaveOccurred())
				cmdLinePath = writeTestCmdline("BOOT_IMAGE=/vmlinuz root=LABEL=COS_ACTIVE console=tty0 rd.immucore.debug\n")
				err := os.WriteFile(path.Join(tmpDir1, "local_config_1.yaml"), []byte(`#cloud-config
stages:
  initramfs:
  - users:
      kairos:
        passwd: kairos
  - name: set_inotify_max_values
    if: '[ ! -f /oem/80_stylus.yaml ]'
    sysctl:
      fs.inotify.max_user_instances: "8192"
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(path.Join(tmpDir1, "local_config_2.yaml"), []byte(`#cloud-config
stages:
  initramfs:
  - commands:
    - ln -s /etc/kubernetes/admin.conf /run/kubeconfig
    sysctl:
      kernel.panic: "10"
      kernel.panic_on_oops: "1"
      vm.overcommit_memory: "1"
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
			})

			AfterEach(func() {
				err = os.RemoveAll(tmpDir1)
				Expect(err).ToNot(HaveOccurred())
			})

			It("it remains within its scope after merging", func() {
				o := &Options{}
				err := o.Apply(
					MergeBootLine,
					WithBootCMDLineFile(cmdLinePath),
					Directories(tmpDir1),
				)
				Expect(err).ToNot(HaveOccurred())

				c, err := Scan(o, FilterKeysTestMerge)
				Expect(err).ToNot(HaveOccurred())

				Expect(c.String()).To(MatchRegexp(`#cloud-config

# Sources:
# - .*/local_config_1.yaml
# - .*/local_config_2.yaml
# - cmdline

stages:
    initramfs:
        - users:
            kairos:
                passwd: kairos
        - if: '\[ ! -f /oem/80_stylus.yaml \]'
          name: set_inotify_max_values
          sysctl:
            fs.inotify.max_user_instances: "8192"
        - commands:
            - ln -s /etc/kubernetes/admin.conf /run/kubeconfig
          sysctl:
            kernel.panic: "10"
            kernel.panic_on_oops: "1"
            vm.overcommit_memory: "1"
`))
			})
		})

		Context("duplicated configs", func() {
			var cmdLinePath, tmpDir1 string
			var err error

			BeforeEach(func() {
				tmpDir1, err = os.MkdirTemp("", "config1")
				Expect(err).ToNot(HaveOccurred())
				cmdLinePath = writeTestCmdline("BOOT_IMAGE=/vmlinuz root=LABEL=COS_ACTIVE console=tty0 rd.immucore.debug\n")
				err := os.WriteFile(path.Join(tmpDir1, "local_config_1.yaml"), []byte(`#cloud-config

stages:
   initramfs:
     - name: "Set user and password"
       users:
         kairos:
           passwd: "kairos"
       hostname: kairos-{{ trunc 4 .Random }}

install:
  auto: true
  reboot: true
  device: auto
  grub_options:
    extra_cmdline: foobarzz
  bundles:
  - rootfs_path: /usr/local/lib/extensions/kubo
    targets:
    - container://ttl.sh/97d4530c-df80-4eb4-9ae7-39f8f90c26e5:8h
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(path.Join(tmpDir1, "local_config_2.yaml"), []byte(`#cloud-config

stages:
   initramfs:
     - name: "Set user and password"
       users:
         kairos:
           passwd: "kairos"
       hostname: kairos-{{ trunc 4 .Random }}

install:
  auto: true
  reboot: true
  device: auto
  grub_options:
    extra_cmdline: foobarzz
  bundles:
  - rootfs_path: /usr/local/lib/extensions/kubo
    targets:
    - container://ttl.sh/97d4530c-df80-4eb4-9ae7-39f8f90c26e5:8h
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
			})

			AfterEach(func() {
				err = os.RemoveAll(tmpDir1)
				Expect(err).ToNot(HaveOccurred())
			})

			It("remain duplicated, and are the responsibility of the user", func() {
				o := &Options{}
				err := o.Apply(
					MergeBootLine,
					WithBootCMDLineFile(cmdLinePath),
					Directories(tmpDir1),
				)
				Expect(err).ToNot(HaveOccurred())

				c, err := Scan(o, FilterKeysTestMerge)
				Expect(err).ToNot(HaveOccurred())

				Expect(c.String()).To(MatchRegexp(`#cloud-config

# Sources:
# - .*/local_config_1.yaml
# - .*/local_config_2.yaml
# - cmdline

install:
    auto: true
    bundles:
        - rootfs_path: /usr/local/lib/extensions/kubo
          targets:
            - container://ttl.sh/97d4530c-df80-4eb4-9ae7-39f8f90c26e5:8h
        - rootfs_path: /usr/local/lib/extensions/kubo
          targets:
            - container://ttl.sh/97d4530c-df80-4eb4-9ae7-39f8f90c26e5:8h
    device: auto
    grub_options:
        extra_cmdline: foobarzz
    reboot: true
stages:
    initramfs:
        - hostname: kairos-{{ trunc 4 .Random }}
          name: Set user and password
          users:
            kairos:
                passwd: kairos
        - hostname: kairos-{{ trunc 4 .Random }}
          name: Set user and password
          users:
            kairos:
                passwd: kairos
`))
			})
		})

		Context("With Overwrittes", func() {
			var tmpDir1 string
			var err error

			BeforeEach(func() {
				tmpDir1, err = os.MkdirTemp("", "config1")
				Expect(err).ToNot(HaveOccurred())
				err := os.WriteFile(path.Join(tmpDir1, "local_config_1.yaml"), []byte(`#cloud-config
install:
  auto: false
foo: bar
stages:
  initramfs:
    - users:
        kairos:
          groups:
            - sudo
          passwd: kairos
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
			})

			AfterEach(func() {
				err = os.RemoveAll(tmpDir1)
				Expect(err).ToNot(HaveOccurred())
			})

			It("replaces completely the keys given by the overwrite", func() {
				o := &Options{}
				overwriteYaml := `#cloud-config
install:
  auto: true
options:
  device: /dev/sda
stages:
  initramfs:
    - users:
        kairos:
          groups:
            - sudo
          passwd: kairos
        foobar:
          groups:
            - sudo
          passwd: barbaz
`
				err = o.Apply(
					Directories(tmpDir1),
					Overwrites(overwriteYaml),
				)
				Expect(err).ToNot(HaveOccurred())

				c, err := Scan(o, FilterKeysTestMerge)
				Expect(err).ToNot(HaveOccurred())

				Expect(c.String()).To(MatchRegexp(`#cloud-config

# Sources:
# - .*/local_config_1.yaml

foo: bar
install:
    auto: true
options:
    device: /dev/sda
stages:
    initramfs:
        - users:
            foobar:
                groups:
                    - sudo
                passwd: barbaz
            kairos:
                groups:
                    - sudo
                passwd: kairos
`))
			})

			It("returns an error when the overwrite is not valid YAML", func() {
				o := &Options{}
				err = o.Apply(
					Directories(tmpDir1),
					Overwrites("install:\n  device: [unclosed"),
				)
				Expect(err).ToNot(HaveOccurred())

				_, err := Scan(o, FilterKeysTestMerge)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("parsing overwrites"))
			})
		})

		Context("Deep merge maps within arrays", func() {
			var cmdLinePath, tmpDir1 string
			var err error

			BeforeEach(func() {
				tmpDir1, err = os.MkdirTemp("", "config1")
				Expect(err).ToNot(HaveOccurred())
				cmdLinePath = writeTestCmdline("BOOT_IMAGE=/vmlinuz root=LABEL=COS_ACTIVE console=tty0 rd.immucore.debug\n")
				err := os.WriteFile(path.Join(tmpDir1, "local_config_1.yaml"), []byte(`#cloud-config
install:
  auto: true
  reboot: false
  poweroff: false
  grub_options:
     extra_cmdline: "console=tty0"
options:
  device: /dev/sda
stages:
  initramfs:
    - users:
        kairos:
          groups:
            - sudo
          passwd: kairos
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(path.Join(tmpDir1, "local_config_2.yaml"), []byte(`#cloud-config
stages:
  initramfs:
    - users:
        foo:
          groups:
            - sudo
          passwd: bar
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
			})

			AfterEach(func() {
				err = os.RemoveAll(tmpDir1)
				Expect(err).ToNot(HaveOccurred())
			})

			It("merges all the sources accordingly", func() {
				o := &Options{}
				err := o.Apply(
					MergeBootLine,
					WithBootCMDLineFile(cmdLinePath),
					Directories(tmpDir1),
				)
				Expect(err).ToNot(HaveOccurred())

				c, err := Scan(o, FilterKeysTestMerge)
				Expect(err).ToNot(HaveOccurred())

				Expect(c.String()).To(MatchRegexp(`#cloud-config

# Sources:
# .*/local_config_1\.yaml
# .*/local_config_2\.yaml
# - cmdline

install:
    auto: true
    grub_options:
        extra_cmdline: console=tty0
    poweroff: false
    reboot: false
options:
    device: /dev/sda
stages:
    initramfs:
        - users:
            kairos:
                groups:
                    - sudo
                passwd: kairos
        - users:
            foo:
                groups:
                    - sudo
                passwd: bar
`))
			})
		})
		Context("multiple sources are defined", func() {
			var cmdLinePath, serverDir, tmpDir, tmpDir1, tmpDir2 string
			var err error
			var closeFunc ServerCloseFunc
			var port int

			BeforeEach(func() {
				// Prepare the cmdline config_url chain
				serverDir, err = os.MkdirTemp("", "config_url_chain")
				Expect(err).ToNot(HaveOccurred())
				closeFunc, port, err = startAssetServer(serverDir)
				Expect(err).ToNot(HaveOccurred())
				cmdLinePath = createRemoteConfigs(serverDir, port)

				tmpDir1, err = os.MkdirTemp("", "config1")
				Expect(err).ToNot(HaveOccurred())
				err := os.WriteFile(path.Join(tmpDir1, "local_config_1.yaml"), []byte(fmt.Sprintf(`#cloud-config

config_url: http://127.0.0.1:%d/remote_config_3.yaml
local_key_1: local_value_1
`, port)), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(path.Join(serverDir, "remote_config_3.yaml"), []byte(fmt.Sprintf(`#cloud-config

config_url: http://127.0.0.1:%d/remote_config_4.yaml
remote_key_3: remote_value_3
`, port)), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				err = os.WriteFile(path.Join(serverDir, "remote_config_4.yaml"), []byte(`#cloud-config

options:
  remote_option_1: remote_option_value_1
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				tmpDir2, err = os.MkdirTemp("", "config2")
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(path.Join(tmpDir2, "local_config_2.yaml"), []byte(fmt.Sprintf(`#cloud-config

config_url: http://127.0.0.1:%d/remote_config_5.yaml
local_key_2: local_value_2
`, port)), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(path.Join(tmpDir2, "local_config_3.yaml"), []byte(`#cloud-config
local_key_3: local_value_3
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
				err = os.WriteFile(path.Join(serverDir, "remote_config_5.yaml"), []byte(fmt.Sprintf(`#cloud-config

config_url: http://127.0.0.1:%d/remote_config_6.yaml
remote_key_4: remote_value_4
`, port)), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				err = os.WriteFile(path.Join(serverDir, "remote_config_6.yaml"), []byte(`#cloud-config

options:
  remote_option_2: remote_option_value_2
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
			})

			AfterEach(func() {
				err = os.RemoveAll(serverDir)
				Expect(err).ToNot(HaveOccurred())
				err = os.RemoveAll(tmpDir)
				Expect(err).ToNot(HaveOccurred())
				err = os.RemoveAll(tmpDir1)
				Expect(err).ToNot(HaveOccurred())
				err = os.RemoveAll(tmpDir2)
				Expect(err).ToNot(HaveOccurred())

				closeFunc()
			})

			It("merges all the sources accordingly", func() {
				o := &Options{}
				err := o.Apply(
					MergeBootLine,
					WithBootCMDLineFile(cmdLinePath),
					Directories(tmpDir1, tmpDir2),
				)
				Expect(err).ToNot(HaveOccurred())

				c, err := Scan(o, FilterKeysTestMerge)
				Expect(err).ToNot(HaveOccurred())

				configURL, ok := c.Values["config_url"].(string)
				Expect(ok).To(BeTrue())
				Expect(configURL).To(MatchRegexp("remote_config_2.yaml"))

				k := c.Values["local_key_1"].(string)
				Expect(k).To(Equal("local_value_1"))
				k = c.Values["local_key_2"].(string)
				Expect(k).To(Equal("local_value_2"))
				k = c.Values["local_key_3"].(string)
				Expect(k).To(Equal("local_value_3"))
				k = c.Values["remote_key_1"].(string)
				Expect(k).To(Equal("remote_value_1"))
				k = c.Values["remote_key_2"].(string)
				Expect(k).To(Equal("remote_value_2"))
				k = c.Values["remote_key_3"].(string)
				Expect(k).To(Equal("remote_value_3"))
				k = c.Values["remote_key_4"].(string)
				Expect(k).To(Equal("remote_value_4"))

				options := c.Values["options"].(ConfigValues)
				Expect(options["foo"]).To(Equal("bar"))
				Expect(options["remote_option_1"]).To(Equal("remote_option_value_1"))
				Expect(options["remote_option_2"]).To(Equal("remote_option_value_2"))

				player := c.Values["player"].(ConfigValues)
				fmt.Print(player)
				Expect(player["name"]).NotTo(Equal("Toad"))
				Expect(player["surname"]).To(Equal("Bros"))

				cs, _ := c.String()
				// Check "Sources" comment
				Expect(cs).To(MatchRegexp(`.*
# Sources:
# - /tmp/.*/local_config_1.yaml
# - http://127.0.0.1:.*/remote_config_3.yaml
# - http://127.0.0.1:.*/remote_config_4.yaml
# - /tmp/.*/local_config_2.yaml
# - http://127.0.0.1:.*/remote_config_5.yaml
# - http://127.0.0.1:.*/remote_config_6.yaml
# - /tmp/.*/local_config_3.yaml
# - cmdline
# - http://127.0.0.1:.*/remote_config_1.yaml
# - http://127.0.0.1:.*/remote_config_2.yaml
.*
`))
			})
		})

		Context("when files have invalid or missing headers", func() {
			var serverDir, tmpDir string
			var err error
			var closeFunc ServerCloseFunc
			var port int

			BeforeEach(func() {
				// Prepare the cmdline config_url chain
				serverDir, err = os.MkdirTemp("", "config_url_chain")
				Expect(err).ToNot(HaveOccurred())
				closeFunc, port, err = startAssetServer(serverDir)
				Expect(err).ToNot(HaveOccurred())

				tmpDir, err = os.MkdirTemp("", "config")
				Expect(err).ToNot(HaveOccurred())

				// Local configs
				err = os.WriteFile(path.Join(tmpDir, "local_config.yaml"), []byte(fmt.Sprintf(`#cloud-config
config_url: http://127.0.0.1:%d/remote_config_1.yaml
local_key_1: local_value_1
`, port)), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				// missing header
				err = os.WriteFile(path.Join(tmpDir, "local_config_2.yaml"),
					[]byte("local_key_2: local_value_2"), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				// Remote config with valid header
				err := os.WriteFile(path.Join(serverDir, "remote_config_1.yaml"), []byte(fmt.Sprintf(`#cloud-config
config_url: http://127.0.0.1:%d/remote_config_2.yaml
remote_key_1: remote_value_1`, port)), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				// Remote config with invalid header
				err = os.WriteFile(path.Join(serverDir, "remote_config_2.yaml"), []byte(`#invalid-header
remote_key_2: remote_value_2`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())
			})

			AfterEach(func() {
				closeFunc()
				err = os.RemoveAll(serverDir)
				Expect(err).ToNot(HaveOccurred())
				err = os.RemoveAll(tmpDir)
			})

			It("ignores them", func() {
				o := &Options{}
				err := o.Apply(Directories(tmpDir), NoLogs)
				Expect(err).ToNot(HaveOccurred())

				c, err := Scan(o, FilterKeysTest)
				Expect(err).ToNot(HaveOccurred())

				Expect(c.Values["local_key_2"]).To(BeNil())
				Expect(c.Values["remote_key_2"]).To(BeNil())

				// sanity check, the rest should be there
				v, ok := c.Values["config_url"].(string)
				Expect(ok).To(BeTrue())
				Expect(v).To(MatchRegexp("remote_config_2.yaml"))

				v, ok = c.Values["local_key_1"].(string)
				Expect(ok).To(BeTrue())
				Expect(v).To(Equal("local_value_1"))

				v, ok = c.Values["remote_key_1"].(string)
				Expect(ok).To(BeTrue())
				Expect(v).To(Equal("remote_value_1"))
			})
		})
		Context("when files have comments before the headers or jinja declarations", func() {
			var tmpDir string
			var err error

			BeforeEach(func() {
				tmpDir, err = os.MkdirTemp("", "config")
				Expect(err).ToNot(HaveOccurred())

				// Local configs
				err = os.WriteFile(path.Join(tmpDir, "local_config.yaml"), []byte(`## template: jinja
#cloud-config
local_key_1: local_value_1
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				// comments before the header
				err = os.WriteFile(path.Join(tmpDir, "local_config_2.yaml"),
					[]byte(`
# this is a comment
## then another comment
#and the last one

#cloud-config
local_key_2: local_value_2
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

			})

			AfterEach(func() {
				err = os.RemoveAll(tmpDir)
				Expect(err).ToNot(HaveOccurred())
			})

			It("reads them", func() {
				o := &Options{}
				err := o.Apply(Directories(tmpDir), NoLogs)
				Expect(err).ToNot(HaveOccurred())

				c, err := Scan(o, FilterKeysTest)
				Expect(err).ToNot(HaveOccurred())

				Expect(c.Values["local_key_1"]).ToNot(BeNil())
				Expect(c.Values["local_key_2"]).ToNot(BeNil())

				v, ok := c.Values["local_key_1"].(string)
				Expect(ok).To(BeTrue())
				Expect(v).To(Equal("local_value_1"))

				v, ok = c.Values["local_key_2"].(string)
				Expect(ok).To(BeTrue())
				Expect(v).To(Equal("local_value_2"))
			})
		})
		Context("when a config file is over the size limit (issue kairos-io/kairos#1275)", func() {
			var tmpDir string

			// The collector skips a candidate config once it reaches this
			// size. Anything at or above it must be reported, because the
			// alternative is a machine that installs with none of the
			// settings the user wrote and no explanation on the console.
			const overTheLimit = (2 * 1024 * 1024) + 1
			const atTheLimit = 2 * 1024 * 1024
			const underTheLimit = (2 * 1024 * 1024) - 1

			// captureStderr swaps os.Stderr for the duration of f and returns
			// everything written to it. The collector reports dropped configs
			// there rather than on stdout, so that `kairos-agent config` stays
			// pipeable.
			captureStderr := func(f func()) string {
				r, w, err := os.Pipe()
				Expect(err).ToNot(HaveOccurred())
				orig := os.Stderr
				os.Stderr = w
				defer func() { os.Stderr = orig }()

				f()

				Expect(w.Close()).To(Succeed())
				out, err := io.ReadAll(r)
				Expect(err).ToNot(HaveOccurred())
				Expect(r.Close()).To(Succeed())
				return string(out)
			}

			writeFile := func(name string, contents []byte) string {
				p := path.Join(tmpDir, name)
				Expect(os.WriteFile(p, contents, os.ModePerm)).To(Succeed())
				return p
			}

			padTo := func(prefix string, size int) []byte {
				b := make([]byte, size)
				copy(b, prefix)
				for i := len(prefix); i < size; i++ {
					b[i] = 'a'
				}
				return b
			}

			BeforeEach(func() {
				var err error
				tmpDir, err = os.MkdirTemp("", "config-size")
				Expect(err).ToNot(HaveOccurred())
				DeferCleanup(func() { _ = os.RemoveAll(tmpDir) })

				writeFile("small.yaml", []byte("#cloud-config\nsmall_key: small_value\n"))
			})

			It("reports the file it dropped even under NoLogs", func() {
				big := writeFile("big.yaml", padTo("#cloud-config\nbig_key: ", overTheLimit))

				var c *Config
				out := captureStderr(func() {
					o := &Options{}
					Expect(o.Apply(Directories(tmpDir), NoLogs)).To(Succeed())

					var err error
					c, err = Scan(o, FilterKeysTest)
					Expect(err).ToNot(HaveOccurred())
				})

				Expect(out).To(ContainSubstring(big))
				Expect(out).To(ContainSubstring("the limit for a single config file"))

				// The rest of the directory is still collected.
				Expect(c.Values["small_key"]).To(Equal("small_value"))
			})

			It("says nothing about oversized files that were never configs", func() {
				writeFile("grub.efi", padTo("MZ", overTheLimit))

				out := captureStderr(func() {
					o := &Options{}
					Expect(o.Apply(Directories(tmpDir), NoLogs)).To(Succeed())

					_, err := Scan(o, FilterKeysTest)
					Expect(err).ToNot(HaveOccurred())
				})

				Expect(out).To(BeEmpty())
			})

			// 2MiB exactly is the only size where the >= comparison differs
			// from >, and it is the boundary the old truncating arithmetic
			// skipped from: 2097152 bytes gave 2048 kilobytes gave 2.0
			// megabytes, which is > 1.0, while 2097151 gave 1.0, which is not.
			It("reports a config of exactly the limit", func() {
				atLimit := writeFile("at_limit.yaml", padTo("#cloud-config\nat_limit_key: ", atTheLimit))

				var c *Config
				out := captureStderr(func() {
					o := &Options{}
					Expect(o.Apply(Directories(tmpDir), NoLogs)).To(Succeed())

					var err error
					c, err = Scan(o, FilterKeysTest)
					Expect(err).ToNot(HaveOccurred())
				})

				Expect(out).To(ContainSubstring(atLimit))
				Expect(c.Values["at_limit_key"]).To(BeNil())
			})

			It("collects a config that is just under the limit", func() {
				writeFile("just_under.yaml", padTo("#cloud-config\nunder_key: ", underTheLimit))

				o := &Options{}
				Expect(o.Apply(Directories(tmpDir), NoLogs)).To(Succeed())

				c, err := Scan(o, FilterKeysTest)
				Expect(err).ToNot(HaveOccurred())
				Expect(c.Values["under_key"]).ToNot(BeNil())
			})
		})

		Context("when the scanned directory holds non-yaml files (issue kairos-io/kairos#2064)", func() {
			var tmpDir string

			BeforeEach(func() {
				var err error
				tmpDir, err = os.MkdirTemp("", "config_mixed")
				Expect(err).ToNot(HaveOccurred())
				DeferCleanup(func() { _ = os.RemoveAll(tmpDir) })

				Expect(os.WriteFile(path.Join(tmpDir, "local_config.yaml"), []byte(`#cloud-config
name: Mario
`), os.ModePerm)).To(Succeed())

				Expect(os.WriteFile(path.Join(tmpDir, "no_header.yaml"), []byte(`name: Luigi
`), os.ModePerm)).To(Succeed())

				for _, name := range []string{"grub.cfg", "bootx64.efi", "unicode.pf2", "acpi.mod"} {
					Expect(os.WriteFile(path.Join(tmpDir, name), []byte("x"), os.ModePerm)).To(Succeed())
				}
			})

			It("silently skips non-yaml files and keeps the header warning for yaml siblings", func() {
				origStdout := os.Stdout
				r, w, err := os.Pipe()
				Expect(err).ToNot(HaveOccurred())
				os.Stdout = w
				defer func() { os.Stdout = origStdout }()

				o := &Options{}
				Expect(o.Apply(Directories(tmpDir))).To(Succeed())

				c, scanErr := Scan(o, FilterKeysTest)

				Expect(w.Close()).To(Succeed())
				out, readErr := io.ReadAll(r)
				Expect(readErr).ToNot(HaveOccurred())

				Expect(scanErr).ToNot(HaveOccurred())
				Expect(c.Values).To(HaveKeyWithValue("name", "Mario"))

				Expect(string(out)).ToNot(ContainSubstring("(extension)"))
				Expect(string(out)).To(ContainSubstring("no_header.yaml because it has no valid header"))
			})
		})

		Context("when a scanned file does not parse", func() {
			var tmpDir string

			BeforeEach(func() {
				var err error
				tmpDir, err = os.MkdirTemp("", "config_unparseable")
				Expect(err).ToNot(HaveOccurred())
				DeferCleanup(func() { _ = os.RemoveAll(tmpDir) })

				Expect(os.WriteFile(path.Join(tmpDir, "good.yaml"), []byte(`#cloud-config
name: Mario
`), os.ModePerm)).To(Succeed())

				// Indentation that yaml rejects, reported as "line 4".
				Expect(os.WriteFile(path.Join(tmpDir, "broken.yaml"), []byte(`#cloud-config
install:
  device: /dev/sda
   auto: true
`), os.ModePerm)).To(Succeed())
			})

			It("names the file in the warning and says nothing was applied", func() {
				origStdout := os.Stdout
				r, w, err := os.Pipe()
				Expect(err).ToNot(HaveOccurred())
				os.Stdout = w
				defer func() { os.Stdout = origStdout }()

				o := &Options{}
				Expect(o.Apply(Directories(tmpDir))).To(Succeed())

				c, scanErr := Scan(o, FilterKeysTest)

				Expect(w.Close()).To(Succeed())
				out, readErr := io.ReadAll(r)
				Expect(readErr).ToNot(HaveOccurred())

				Expect(scanErr).ToNot(HaveOccurred())
				Expect(c.Values).To(HaveKeyWithValue("name", "Mario"))

				Expect(string(out)).To(ContainSubstring("broken.yaml"))
				Expect(string(out)).To(ContainSubstring("none of its settings were applied"))
			})

			It("does not list the unparseable file as a source of the merged config", func() {
				o := &Options{NoLogs: true}
				Expect(o.Apply(Directories(tmpDir))).To(Succeed())

				c, scanErr := Scan(o, FilterKeysTest)
				Expect(scanErr).ToNot(HaveOccurred())

				Expect(c.Sources).To(ContainElement(path.Join(tmpDir, "good.yaml")))
				Expect(c.Sources).ToNot(ContainElement(path.Join(tmpDir, "broken.yaml")))

				s, err := c.String()
				Expect(err).ToNot(HaveOccurred())
				Expect(s).ToNot(ContainSubstring("broken.yaml"))
			})

			// yaml.v3 reports a duplicate key as a *yaml.TypeError and still
			// fills the map with everything else it decoded. Skipping that
			// file would take `users:` off a node that boots today, so it is
			// kept and the warning says it was only partly applied.
			It("keeps the keys yaml did decode when a nested mapping has a duplicate key", func() {
				Expect(os.WriteFile(path.Join(tmpDir, "dup.yaml"), []byte(`#cloud-config
users:
- name: kairos
  ssh_authorized_keys:
  - ssh-rsa AAAAkey
install:
  device: /dev/sda
  device: /dev/sdb
`), os.ModePerm)).To(Succeed())

				origStdout := os.Stdout
				r, w, err := os.Pipe()
				Expect(err).ToNot(HaveOccurred())
				os.Stdout = w
				defer func() { os.Stdout = origStdout }()

				o := &Options{}
				Expect(o.Apply(Directories(tmpDir))).To(Succeed())

				c, scanErr := Scan(o, FilterKeysTest)

				Expect(w.Close()).To(Succeed())
				out, readErr := io.ReadAll(r)
				Expect(readErr).ToNot(HaveOccurred())

				Expect(scanErr).ToNot(HaveOccurred())
				Expect(c.Values).To(HaveKey("users"))
				Expect(c.Values).To(HaveKeyWithValue("name", "Mario"))
				Expect(c.Sources).To(ContainElement(path.Join(tmpDir, "dup.yaml")))

				Expect(string(out)).To(ContainSubstring("dup.yaml"))
				Expect(string(out)).To(ContainSubstring("some of its settings were not applied"))
				Expect(string(out)).ToNot(ContainSubstring("skipping " + path.Join(tmpDir, "dup.yaml")))
			})
		})

		// A FIFO named like a config blocks os.ReadFile in open(2) until a
		// writer shows up, which on a real boot is never: the agent parks in
		// openat with wchan=wait_for_partner, holds a shutdown inhibitor, and
		// the node can be neither reached nor rebooted (kairos-io/kairos#4865).
		Context("when the scanned directory holds a non-regular file (issue kairos-io/kairos#4865)", func() {
			var tmpDir string

			BeforeEach(func() {
				var err error
				tmpDir, err = os.MkdirTemp("", "config_fifo")
				Expect(err).ToNot(HaveOccurred())
				DeferCleanup(func() { _ = os.RemoveAll(tmpDir) })

				Expect(os.WriteFile(path.Join(tmpDir, "local_config.yaml"), []byte(`#cloud-config
name: Mario
`), os.ModePerm)).To(Succeed())
			})

			scanWithin := func(d time.Duration) *Config {
				GinkgoHelper()
				type outcome struct {
					c   *Config
					err error
				}
				done := make(chan outcome, 1)
				go func() {
					defer GinkgoRecover()
					o := &Options{}
					Expect(o.Apply(Directories(tmpDir), NoLogs)).To(Succeed())
					c, err := Scan(o, FilterKeysTest)
					done <- outcome{c, err}
				}()

				select {
				case got := <-done:
					Expect(got.err).ToNot(HaveOccurred())
					return got.c
				case <-time.After(d):
					Fail("Scan blocked on a non-regular file instead of skipping it")
					return nil
				}
			}

			It("does not block on a FIFO named like a config", func() {
				Expect(unix.Mkfifo(path.Join(tmpDir, "cluster.kairos.yaml"), 0o644)).To(Succeed())

				c := scanWithin(10 * time.Second)
				Expect(c.Values).To(HaveKeyWithValue("name", "Mario"))
			})

			It("does not block on a FIFO whose name is the only config", func() {
				Expect(unix.Mkfifo(path.Join(tmpDir, "only.yaml"), 0o644)).To(Succeed())
				Expect(os.Remove(path.Join(tmpDir, "local_config.yaml"))).To(Succeed())

				scanWithin(10 * time.Second)
			})

			It("skips a directory that a Walk would not have descended into", func() {
				// A dangling symlink to a FIFO: Walk reports the link itself,
				// so the open still lands on the FIFO.
				Expect(unix.Mkfifo(path.Join(tmpDir, "backing"), 0o644)).To(Succeed())
				Expect(os.Symlink(path.Join(tmpDir, "backing"), path.Join(tmpDir, "linked.yaml"))).To(Succeed())

				c := scanWithin(10 * time.Second)
				Expect(c.Values).To(HaveKeyWithValue("name", "Mario"))
			})

			// O_NONBLOCK alone is not enough here. Opening /dev/zero never
			// blocks, so without the fstat the read runs until the machine is
			// out of memory.
			It("does not read forever from a character device named like a config", func() {
				if _, err := os.Stat("/dev/zero"); err != nil {
					Skip("no /dev/zero")
				}
				Expect(os.Symlink("/dev/zero", path.Join(tmpDir, "zero.yaml"))).To(Succeed())

				c := scanWithin(10 * time.Second)
				Expect(c.Values).To(HaveKeyWithValue("name", "Mario"))
			})

			It("says why it skipped the file, in words", func() {
				Expect(unix.Mkfifo(path.Join(tmpDir, "cluster.kairos.yaml"), 0o644)).To(Succeed())

				origStdout := os.Stdout
				r, w, err := os.Pipe()
				Expect(err).ToNot(HaveOccurred())
				os.Stdout = w
				defer func() { os.Stdout = origStdout }()

				done := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(done)
					o := &Options{}
					Expect(o.Apply(Directories(tmpDir))).To(Succeed())
					_, scanErr := Scan(o, FilterKeysTest)
					Expect(scanErr).ToNot(HaveOccurred())
				}()

				Eventually(done, 10*time.Second).Should(BeClosed())

				Expect(w.Close()).To(Succeed())
				out, readErr := io.ReadAll(r)
				Expect(readErr).ToNot(HaveOccurred())

				Expect(string(out)).To(ContainSubstring("cluster.kairos.yaml"))
				Expect(string(out)).To(ContainSubstring("a named pipe"))
			})
		})
	})

	Describe("String", func() {
		var conf *Config
		BeforeEach(func() {
			conf = &Config{}
			err := yaml.Unmarshal([]byte("name: Mario"), &conf.Values)
			Expect(err).ToNot(HaveOccurred())
		})

		It("returns the YAML string representation of the Config", func() {
			s, err := conf.String()
			Expect(err).ToNot(HaveOccurred())
			Expect(s).To(Equal(`#cloud-config

name: Mario
`), s)
		})
	})

	Describe("Query", func() {
		var tmpDir string
		var err error

		BeforeEach(func() {
			tmpDir, err = os.MkdirTemp("", "config")
			Expect(err).ToNot(HaveOccurred())

			err = os.WriteFile(filepath.Join(tmpDir, "b"), []byte(`zz.foo="baa" options.foo=bar`), os.ModePerm)
			Expect(err).ToNot(HaveOccurred())

			err = os.WriteFile(path.Join(tmpDir, "local_config.yaml"), []byte(`#cloud-config
local_key_1: local_value_1
local_key_2: false
some:
  other:
    key: 3
`), os.ModePerm)
			Expect(err).ToNot(HaveOccurred())
		})

		It("can query for keys", func() {
			o := &Options{}

			err = o.Apply(MergeBootLine, Directories(tmpDir),
				WithBootCMDLineFile(filepath.Join(tmpDir, "b")),
			)
			Expect(err).ToNot(HaveOccurred())

			c, err := Scan(o, FilterKeysTest)
			Expect(err).ToNot(HaveOccurred())

			v, err := c.Query("local_key_1")
			Expect(err).ToNot(HaveOccurred())
			Expect(v).To(Equal("local_value_1\n"))
			v, err = c.Query("some")
			Expect(err).ToNot(HaveOccurred())
			Expect(v).To(Equal("other:\n    key: 3\n"))
			v, err = c.Query("some.other")
			Expect(err).ToNot(HaveOccurred())
			Expect(v).To(Equal("key: 3\n"))
			v, err = c.Query("some.other.key")
			Expect(err).ToNot(HaveOccurred())
			Expect(v).To(Equal("3\n"))
			Expect(c.Query("options")).To(Equal("foo: bar\n"))
			v, err = c.Query("local_key_2")
			Expect(err).ToNot(HaveOccurred())
			Expect(v).To(Equal("false\n"))
		})

		Context("with dashed keys", func() {
			var c *Config

			BeforeEach(func() {
				err = os.WriteFile(path.Join(tmpDir, "local_config.yaml"), []byte(`#cloud-config
k3s-agent:
  enabled: true
  args:
  - --node-label=a
some:
  other-key:
    deep-er:
      last-one: 7
  plain: 1
list:
- name: first
`), os.ModePerm)
				Expect(err).ToNot(HaveOccurred())

				o := &Options{}
				err = o.Apply(Directories(tmpDir))
				Expect(err).ToNot(HaveOccurred())

				c, err = Scan(o, FilterKeysTest)
				Expect(err).ToNot(HaveOccurred())
			})

			DescribeTable("returns the value",
				func(query, expected string) {
					v, err := c.Query(query)
					Expect(err).ToNot(HaveOccurred())
					Expect(v).To(Equal(expected))
				},
				Entry("dashed top-level key", "k3s-agent.enabled", "true\n"),
				Entry("dashed key alone", "k3s-agent", "args:\n    - --node-label=a\nenabled: true\n"),
				Entry("dashed nested key", "some.other-key", "deep-er:\n    last-one: 7\n"),
				Entry("dashed keys at depth", "some.other-key.deep-er.last-one", "7\n"),
				Entry("dashed key with an index", "k3s-agent.args[0]", "--node-label=a\n"),
				Entry("already quoted key", `"k3s-agent".enabled`, "true\n"),
				Entry("plain key", "some.plain", "1\n"),
				Entry("index into a list", "list[0].name", "first\n"),
				Entry("jq expression with a pipe", `"k3s-agent" | .enabled`, "true\n"),
				Entry("bracket key lookup", `["k3s-agent"].enabled`, "true\n"),
			)
		})
	})
})

func createRemoteConfigs(serverDir string, port int) string {
	err := os.WriteFile(path.Join(serverDir, "remote_config_1.yaml"), []byte(fmt.Sprintf(`#cloud-config

config_url: http://127.0.0.1:%d/remote_config_2.yaml
player:
remote_key_1: remote_value_1
`, port)), os.ModePerm)
	Expect(err).ToNot(HaveOccurred())
	err = os.WriteFile(path.Join(serverDir, "remote_config_2.yaml"), []byte(`#cloud-config

player:
  surname: Bros
remote_key_2: remote_value_2
`), os.ModePerm)
	Expect(err).ToNot(HaveOccurred())

	cmdLinePath := filepath.Join(serverDir, "cmdline")
	// We put the cmdline in the same dir, it doesn't matter.
	cmdLine := fmt.Sprintf(`config_url="http://127.0.0.1:%d/remote_config_1.yaml" player.name="Toad" options.foo=bar`, port)
	err = os.WriteFile(cmdLinePath, []byte(cmdLine), os.ModePerm)
	Expect(err).ToNot(HaveOccurred())

	return cmdLinePath
}

// writeTestCmdline writes a cmdline file removed after the spec, so specs that
// merge the boot cmdline never depend on the host /proc/cmdline.
func writeTestCmdline(contents string) string {
	f, err := os.CreateTemp("", "cmdline")
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(func() { _ = os.Remove(f.Name()) })
	Expect(f.Close()).To(Succeed())
	Expect(os.WriteFile(f.Name(), []byte(contents), 0o644)).To(Succeed())
	return f.Name()
}

// Generic config type with no fields, accepts everything for filtering
type TestCfgGeneric map[string]interface{}

func FilterKeysTest(d []byte) ([]byte, error) {
	cmdLineFilter := TestCfgGeneric{}
	err := yaml.Unmarshal(d, &cmdLineFilter)
	if err != nil {
		return []byte{}, err
	}

	out, err := yaml.Marshal(cmdLineFilter)
	if err != nil {
		return []byte{}, err
	}

	return out, nil
}

// Focused config with explicit fields, anything not here will be dropped by filterkeys
type TestCfgFields struct {
	ConfigURL string            `yaml:"config_url,omitempty"`
	Options   map[string]string `yaml:"options,omitempty"`
}

func FilterKeysTestMerge(d []byte) ([]byte, error) {
	cmdLineFilter := TestCfgFields{}
	err := yaml.Unmarshal(d, &cmdLineFilter)
	if err != nil {
		return []byte{}, err
	}

	out, err := yaml.Marshal(cmdLineFilter)
	if err != nil {
		return []byte{}, err
	}

	return out, nil
}
