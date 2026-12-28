package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	qr "github.com/kairos-io/go-nodepair/qrcode"
	"github.com/kairos-io/kairos/v4/agent/internal/bus"
	"github.com/kairos-io/kairos/v4/agent/internal/cmd"
	"github.com/kairos-io/kairos/v4/agent/pkg/action"
	"github.com/kairos-io/kairos/v4/agent/pkg/config"
	"github.com/kairos-io/kairos/v4/agent/pkg/constants"
	"github.com/kairos-io/kairos/v4/agent/pkg/uki"
	internalutils "github.com/kairos-io/kairos/v4/agent/pkg/utils"
	fsutils "github.com/kairos-io/kairos/v4/agent/pkg/utils/fs"
	"github.com/kairos-io/kairos/v4/sdk/branding"
	events "github.com/kairos-io/kairos/v4/sdk/bus"
	"github.com/kairos-io/kairos/v4/sdk/collector"
	"github.com/kairos-io/kairos/v4/sdk/machine"
	sdkConfig "github.com/kairos-io/kairos/v4/sdk/types/config"
	"github.com/kairos-io/kairos/v4/sdk/utils"
	"github.com/mudler/go-pluggable"
	"github.com/pterm/pterm"
)

// installerInfoLine names the interfaces this node holds, so an operator who
// has to reach it, to pair with `kairosctl register` or to open the web UI the
// interactive installer serves, can read them off the installer's own screen.
//
// It advertises no web UI address. The plain installer this line belongs to
// serves nothing on its own: it used to run next to a kairos-webui service
// that listened on 8080, and that service is retired. The web UI now lives
// inside the interactive installer, which prints its own address, so an
// address printed here would point at a closed port.
func installerInfoLine(ifaces []string) string {
	return "Interfaces: " + strings.Join(ifaces, " ")
}

func displayInfo() {
	fmt.Println(installerInfoLine(machine.Interfaces()))
}

// configErrorNotice is the line reporting a config that was found but could
// not be read, or nothing when the scan went through. config.Scan reports no
// config at all as an empty config, not as an error, so a node booted without
// one gets no notice.
func configErrorNotice(scanErr error) string {
	if scanErr == nil {
		return ""
	}
	return "The configuration on this node could not be read: " + scanErr.Error()
}

func printConfigError(scanErr error) {
	if notice := configErrorNotice(scanErr); notice != "" {
		pterm.Error.Println(notice)
	}
}

// printPairing draws the end of the pairing screen. The config error goes
// last, below the QR code, so it is still on screen once the code is drawn.
func printPairing(tk string, scanErr error) {
	if tk != "" {
		qr.Print(tk)
		displayInfo()
	}
	printConfigError(scanErr)
}

// manualInstallPreflightClient is the client manual-install checks a remote
// config URL with. It carries the same timeout the rest of the agent uses
// for its own HTTP work, so a config server that never answers costs one
// timeout rather than the whole install.
func manualInstallPreflightClient() *http.Client {
	return &http.Client{Timeout: time.Second * constants.HTTPTimeout}
}

func ManualInstall(c, sourceImgURL, device string, reboot, poweroff, strictValidations, useDefaultDirs, allowInsecureRegistries bool) error {
	configSource, err := prepareConfiguration(c, manualInstallPreflightClient())
	if err != nil {
		return err
	}

	cliConf := generateInstallConfForCLIArgs(sourceImgURL, allowInsecureRegistries)
	cliConfManualArgs := generateInstallConfForManualCLIArgs(device, reboot, poweroff)

	scanOpts := []collector.Option{
		collector.Readers(configSource, strings.NewReader(cliConf), strings.NewReader(cliConfManualArgs)),
		collector.MergeBootLine,
		collector.StrictValidation(strictValidations),
		collector.NoLogs,
	}

	if useDefaultDirs {
		scanOpts = append(scanOpts, collector.Directories(constants.GetUserConfigDirs()...))
	}

	cc, err := config.Scan(scanOpts...)
	if err != nil {
		return err
	}

	cc, err = announceInstall(cc, manualInstallType(), func() ([]collector.Option, error) {
		configSource, err := prepareConfiguration(c, manualInstallPreflightClient())
		if err != nil {
			return nil, err
		}
		opts := []collector.Option{
			collector.Readers(configSource, strings.NewReader(cliConf), strings.NewReader(cliConfManualArgs)),
			collector.MergeBootLine,
			collector.StrictValidation(strictValidations),
		}
		if useDefaultDirs {
			opts = append(opts, collector.Directories(constants.GetUserConfigDirs()...))
		}
		return opts, nil
	})
	if err != nil {
		return err
	}

	return runInstallFn(cc)
}

// manualInstallType is the type agent.install carries for manual-install: the
// installer frontends say they started it through the environment, anything
// else is a person or a script running the command.
func manualInstallType() string {
	if os.Getenv(events.EnvInstallType) == events.InstallTypeInteractive {
		return events.InstallTypeInteractive
	}
	return events.InstallTypeManual
}

// autoInstallRequested reports whether the config asks to be installed without
// being asked anything, so there is no UX to show.
func autoInstallRequested(cc *sdkConfig.Config) bool {
	return cc != nil && cc.Install != nil && cc.Install.Auto
}

// runInstallFn is a seam so a spec can assert AutoInstall and ManualInstall
// reached the install without running a real installation against a real
// disk.
var runInstallFn = RunInstall

// publishInstall sends agent.install to the providers on the bus and returns
// the data each of them answered with. A provider that fails the event does
// not end the process: its error is returned with the answers of the others.
// With no provider registered it sends nothing and returns nothing.
func publishInstall(payload events.InstallPayload) ([]string, error) {
	bus.Manager.Initialize()
	if !bus.Manager.HasRegisteredPlugins() {
		return nil, nil
	}

	// The bus has no way to drop a listener, so this one stops collecting
	// once the publish below is over and a later publish does not reach it.
	// The providers answer concurrently, hence the lock.
	var (
		mu        sync.Mutex
		answers   []string
		listening = true
	)
	bus.Manager.Response(events.EventInstall, func(_ *pluggable.Plugin, r *pluggable.EventResponse) {
		mu.Lock()
		defer mu.Unlock()
		if listening && !r.Errored() && r.Data != "" {
			answers = append(answers, r.Data)
		}
	})

	err := bus.Manager.PublishCollectingErrors(events.EventInstall, payload)

	mu.Lock()
	defer mu.Unlock()
	listening = false
	return answers, err
}

// withEventConfig scans the config again with the cloud config a provider
// answered agent.install with laid over it. A cloud config that does not scan
// is reported and the config in hand is kept.
func withEventConfig(cc *sdkConfig.Config, cloudConfig string, opts ...collector.Option) *sdkConfig.Config {
	newcc, err := config.Scan(append(opts, collector.Overwrites(cloudConfig), collector.NoLogs)...)
	if err != nil {
		fmt.Printf("WARNING: ignoring the cloud-config sent with the install event: %s\n", err)
		return cc
	}
	return newcc
}

// announceInstall publishes agent.install, tagged with how the install was
// started, for an install that is about to run and returns the config to install, with the cloud config of any
// provider that answered with one laid over it. scanOpts gives the options
// the config was scanned with; it is a function because a reader can only be
// read once. A provider that fails the event does not stop the install: the
// error is reported and the answers that did come back are still applied.
func announceInstall(cc *sdkConfig.Config, installType string, scanOpts func() ([]collector.Option, error)) (*sdkConfig.Config, error) {
	configStr, err := cc.Collector.String()
	if err != nil {
		return cc, err
	}

	answers, err := publishInstall(events.InstallPayload{Config: configStr, Type: installType})
	if err != nil {
		fmt.Printf("WARNING: ignoring the error from the install event: %s\n", err)
	}

	for _, data := range answers {
		r := map[string]string{}
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			fmt.Println(err)
			continue
		}
		cloudConfig, exists := r["cc"]
		if !exists {
			continue
		}
		opts, err := scanOpts()
		if err != nil {
			fmt.Printf("WARNING: ignoring the cloud-config sent with the install event: %s\n", err)
			continue
		}
		cc = withEventConfig(cc, cloudConfig, opts...)
	}

	return cc, nil
}

// startGetty puts a login back on tty1, which is what both install
// entrypoints do when they are done drawing on the console.
func startGetty() {
	svc, err := machine.Getty(1)
	if err == nil {
		_ = svc.Start() //nolint:errcheck
	}
}

// exitOnInstallSignal makes SIGINT and SIGTERM end an install that is already
// running: it gives tty1 back and then exits with the conventional 128+signal
// code. The handler used to only start the getty and return, which left the
// signals captured for the rest of the run, so the "press Ctrl+C to cancel"
// grace period before a reboot could not cancel anything and a service stop
// had to wait for SIGKILL.
func exitOnInstallSignal() {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		handleInstallSignal(<-sigs, startGetty, os.Exit)
	}()
}

// handleInstallSignal runs getty and then exit with 128+signal. Both are
// parameters so a spec can run it without starting a service or ending the
// test process.
func handleInstallSignal(sig os.Signal, getty func(), exit func(int)) {
	getty()
	code := 1
	if s, ok := sig.(syscall.Signal); ok {
		code = 128 + int(s)
	}
	exit(code)
}

// AutoInstall performs the unattended installation a config asks for with
// install.auto, and reports whether it did.
//
// Both live boot entrypoints call it before they show anything: a config that
// says "install me without asking" leaves nothing to ask, and a live CD that
// boots with an autoinstall datasource must install rather than stop at a
// prompt with nobody there to answer it. When it reports false there is still
// a decision left for a human, and the caller runs its own UX.
//
// A config that cannot be read is not an error here, only the absence of an
// unattended install; the failure is printed and returned as scanErr, and the
// caller carries on. err is only ever the unattended install failing. The
// config it did read is returned so the caller does not have to scan again:
// config.Scan follows config_url over HTTP, so a second scan refetches the
// remote config.
func AutoInstall(sourceImgURL string, allowInsecureRegistries bool, dir ...string) (installed bool, cc *sdkConfig.Config, scanErr error, err error) {
	// Without the wait, a config still being written by the datasource reads
	// as absent, which is the race this function exists to close.
	ensureDataSourceReady()

	cc, scanErr = config.Scan(collector.Directories(dir...),
		collector.Readers(strings.NewReader(generateInstallConfForCLIArgs(sourceImgURL, allowInsecureRegistries))),
		collector.MergeBootLine)
	if scanErr != nil {
		// This is where the scan happens now, so it is where the failure has
		// to be reported: Install used to print it and no longer scans.
		fmt.Printf("- config not found in the system: %s\n", scanErr.Error())
	}

	if scanErr != nil || !autoInstallRequested(cc) {
		return false, cc, scanErr, nil
	}

	// Only the branch that installs captures SIGINT and SIGTERM. Registering
	// it earlier left interactive-install with the default kill disabled and a
	// handler whose only act is to start a getty on the console the installer
	// TUI is drawing on.
	exitOnInstallSignal()

	cc, err = announceInstall(cc, events.InstallTypeAuto, func() ([]collector.Option, error) {
		return []collector.Option{
			collector.Directories(dir...),
			collector.Readers(strings.NewReader(generateInstallConfForCLIArgs(sourceImgURL, allowInsecureRegistries))),
			collector.MergeBootLine,
		}, nil
	})
	if err != nil {
		return true, cc, nil, err
	}

	if err := runInstallFn(cc); err != nil {
		return true, cc, nil, err
	}

	if !cc.Install.Reboot && !cc.Install.Poweroff {
		_, _ = pterm.DefaultInteractiveContinue.Show("Installation completed, press enter to go back to the shell.")
		startGetty()
	}

	return true, cc, nil, nil
}

// Install runs the provider flow for a config that still needs a human
// decision. cc is the config AutoInstall already scanned; scanning it again
// here would refetch a remote config_url once more per boot. scanErr is the
// error that scan reported, if any: Install clears the screen, so it prints
// it again once the screen is drawn.
func Install(cc *sdkConfig.Config, scanErr error, sourceImgURL string, allowInsecureRegistries bool, dir ...string) error {
	bus.Manager.Initialize()
	exitOnInstallSignal()

	tk := ""
	r := map[string]string{}

	bus.Manager.Response(events.EventChallenge, func(p *pluggable.Plugin, r *pluggable.EventResponse) {
		tk = r.Data
	})

	bus.Manager.Response(events.EventInstall, func(p *pluggable.Plugin, resp *pluggable.EventResponse) {
		if resp.Data == "" {
			return
		}
		err := json.Unmarshal([]byte(resp.Data), &r)
		if err != nil {
			fmt.Println(err)
		}
		cloudConfig, exists := r["cc"]
		if exists {
			// Re-read the full config and add the config coming from the event
			cc = withEventConfig(cc, cloudConfig, collector.Directories(dir...), collector.MergeBootLine)
		}
	})

	agentConfig, err := branding.LoadConfig()
	if err != nil {
		return err
	}

	// try to clear screen
	cmd.ClearScreen()
	cmd.PrintBranding(DefaultBanner)

	// If there are no providers registered, we enter a shell for manual
	// installation and print the interfaces it can be reached on.
	if !bus.Manager.HasRegisteredPlugins() {
		displayInfo()
		fmt.Println("No providers found, dropping to a shell. \n -- For instructions on how to install manually, see: https://kairos.io/docs/installation/manual/")
		printConfigError(scanErr)
		return utils.Shell().Run()
	}

	// config.Scan hands back a usable config on every failure it reports, so
	// nil here means it could not even build one (an arch it does not know).
	// Say so instead of dereferencing it.
	if cc == nil {
		return errors.New("no configuration could be read, stopping installation")
	}

	configStr, err := cc.Collector.String()
	if err != nil {
		return err
	}
	_, err = bus.Manager.Publish(events.EventChallenge, events.EventPayload{Config: configStr})
	if err != nil {
		return err
	}

	cmd.PrintText(agentConfig.Branding.Install, "Installation")

	if !agentConfig.Fast {
		time.Sleep(5 * time.Second)
	}

	printPairing(tk, scanErr)

	if _, err := bus.Manager.Publish(events.EventInstall, events.InstallPayload{Token: tk, Config: configStr}); err != nil {
		return err
	}

	if len(r) == 0 {
		// This means there is no config in the system AND no config was obtained from events
		return errors.New("no configuration, stopping installation")
	}
	pterm.Info.Println("Starting installation")

	cc.Logger.Debugf("Runinstall with cc: %s\n", config.RedactedConfigDump(cc))
	if err := RunInstall(cc); err != nil {
		return err
	}

	if cc.Install.Reboot {
		pterm.Info.Println("Installation completed, starting reboot in 5 seconds.")

	}
	if cc.Install.Poweroff {
		pterm.Info.Println("Installation completed, starting power off in 5 seconds.")
	}

	// If neither reboot and poweroff are enabled let the user insert enter to go back to a new shell
	// This is helpful to see the installation messages instead of just cleaning the screen with a new tty
	if !cc.Install.Reboot && !cc.Install.Poweroff {
		_, _ = pterm.DefaultInteractiveContinue.Show("Installation completed, press enter to go back to the shell.")

		_, _ = utils.Prompt("") //nolint:errcheck

		// give tty1 back
		svc, err := machine.Getty(1)
		if err == nil {
			_ = svc.Start() //nolint: errcheck
		}
	}

	return nil
}

func RunInstall(c *sdkConfig.Config) error {
	utils.SetEnv(c.Env)
	utils.SetEnv(c.Install.Env)

	err := config.CheckConfigForUsers(c)
	if err != nil {
		return err
	}

	err = config.CheckConfigForExtraPartitions(c)
	if err != nil {
		return err
	}

	// UKI path. Check if we are on UKI AND if we are running off a cd, otherwise it makes no sense to run the install
	// From the installed system
	if internalutils.IsUkiWithFs(c.Fs) {
		c.Logger.Debugf("UKI mode: %s\n", internalutils.UkiBootMode())
		if internalutils.UkiBootMode() == internalutils.UkiRemovableMedia {
			return runInstallUki(c)
		}
		c.Logger.Warnf("UKI boot mode is not removable media, skipping install")
		return nil
	} else { // Non-uki path
		return runInstall(c)
	}
}

// runInstallUki runs the UKI path install
func runInstallUki(c *sdkConfig.Config) error {
	// Load the spec from the config
	installSpec, err := config.ReadUkiInstallSpecFromConfig(c)
	if err != nil {
		return err
	}

	// Set our cloud-init to the file we just created
	f, err := dumpCCStringToFile(c)
	if err == nil {
		installSpec.CloudInit = append(installSpec.CloudInit, f)
	}

	// Check if values are correct
	err = installSpec.Sanitize()
	if err != nil {
		return err
	}

	// Add user's cloud-config (to run user defined "before-install" stages)
	c.CloudInitPaths = append(c.CloudInitPaths, installSpec.CloudInit...)

	installAction := uki.NewInstallAction(c, installSpec)
	return installAction.Run()
}

// runInstall runs the non-UKI path install
func runInstall(c *sdkConfig.Config) error {
	// Load the installation spec from the Config
	installSpec, err := config.ReadInstallSpecFromConfig(c)
	if err != nil {
		return err
	}

	// Set our cloud-init to the file we just created
	f, err := dumpCCStringToFile(c)
	if err == nil {
		installSpec.CloudInit = append(installSpec.CloudInit, f)
	}

	// Check if values are correct
	err = installSpec.Sanitize()
	if err != nil {
		return err
	}

	// Add user's cloud-config (to run user defined "before-install" stages)
	c.CloudInitPaths = append(c.CloudInitPaths, installSpec.CloudInit...)

	installAction := action.NewInstallAction(c, installSpec)
	return installAction.Run()
}

// dumpCCStringToFile dumps the cloud-init string to a file and returns the path of the file
func dumpCCStringToFile(c *sdkConfig.Config) (string, error) {
	f, err := fsutils.TempFile(c.Fs, "", "kairos-install-config-xxx.yaml")
	if err != nil {
		c.Logger.Errorf("Error creating temporary file for install config: %s", err.Error())
		return "", err
	}
	defer func(f *os.File) {
		_ = f.Close()
	}(f)
	ccstring, err := c.Collector.String()
	if err != nil {
		return "", err
	}
	err = os.WriteFile(f.Name(), []byte(ccstring), os.ModePerm)
	if err != nil {
		fmt.Printf("could not write cloud init to %s: %s\n", f.Name(), err.Error())
		return "", err
	}
	return f.Name(), nil
}

func ensureDataSourceReady() {
	timeout := time.NewTimer(5 * time.Minute)
	ticker := time.NewTicker(500 * time.Millisecond)

	defer timeout.Stop()
	defer ticker.Stop()

	for {
		select {
		case <-timeout.C:
			fmt.Println("userdata configuration failed to load after 5m, ignoring.")
			return
		case <-ticker.C:
			if _, err := os.Stat("/run/.userdata_load"); os.IsNotExist(err) {
				return
			}
			fmt.Println("userdata configuration has not yet completed. (waiting for /run/.userdata_load to be deleted)")
		}
	}
}

// prepareConfiguration turns the config argument of manual-install into a
// reader the collector can consume. A remote source is only checked for
// existence here, the collector fetches it for real afterwards.
//
// client bounds that existence check. http.DefaultClient has a zero-value
// Timeout, so a config server that completes the TCP handshake and then
// never answers blocks the install forever, with nothing on screen. The
// collector that fetches the same URL a moment later is bounded for the
// same reason, see fetchRemoteConfig in sdk/collector.
func prepareConfiguration(source string, client *http.Client) (io.Reader, error) {
	var cfg io.Reader
	// source can be either a file in the system or an url
	// We need to differentiate between the two
	// If its a local file, we just read it and return it
	// If its a url, we need to create a configuration with the url and let the config.Scan handle it
	// if the source is not an url it is already a configuration path
	if u, err := url.Parse(source); err != nil || u.Scheme == "" {
		file, err := os.ReadFile(source)
		if err != nil {
			return cfg, err
		}
		cfg = bytes.NewReader(file)
		return cfg, nil
	}
	// Its a remote url
	// Check if it actually exists and fail if it doesn't
	req, err := http.NewRequest(http.MethodHead, source, nil)
	if err != nil {
		return nil, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound {
			return nil, errors.New("configuration file not found in remote address")
		} else {
			return nil, errors.New(resp.Status)
		}
	}

	cfgURL := fmt.Sprintf(`config_url: %s`, source)
	cfg = strings.NewReader(cfgURL)

	return cfg, nil
}

func generateInstallConfForCLIArgs(sourceImageURL string, allowInsecureRegistries bool) string {
	if sourceImageURL == "" && !allowInsecureRegistries {
		return ""
	}

	cfg := "install:\n"
	if sourceImageURL != "" {
		cfg += fmt.Sprintf("  source: %s\n", sourceImageURL)
	}
	if allowInsecureRegistries {
		cfg += "  allow-insecure-registries: true\n"
	}

	return cfg
}

// generateInstallConfForManualCLIArgs creates a kairos configuration for flags passed via manual install
func generateInstallConfForManualCLIArgs(device string, reboot, poweroff bool) string {
	// if no options were passed, return empty string
	if !reboot && !poweroff && device == "" {
		return ""
	}

	cfg := "install:\n"
	// Only add those options if they are set to true, otherwise it gets the default values from the config
	if reboot {
		cfg += "  reboot: true\n"
	}
	if poweroff {
		cfg += "  poweroff: true\n"
	}
	if device != "" {
		cfg += fmt.Sprintf("  device: %s\n", device)
	}
	return cfg
}
