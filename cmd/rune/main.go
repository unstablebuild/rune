// Copyright (C) 2017-2026 The Rune Authors
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at
// your option) any later version.
//
// This program is distributed in the hope that it will be useful, but
// WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU
// General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	multierr "github.com/ernestrc/go-multierror"
	extbrowser "github.com/ernestrc/sensible/browser"
	log "github.com/sirupsen/logrus"
	flag "github.com/spf13/pflag"
	"github.com/unstablebuild/blue/logging"
	"github.com/unstablebuild/blue/release"
	"github.com/unstablebuild/blue/release/cdnrelease"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"google.golang.org/grpc"
	"unstable.build/rune/cmd/rune/crashreport"
	"unstable.build/rune/cmd/rune/ide/apiclient"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/extension/extensionv2"
	"unstable.build/rune/internal/ide"
	"unstable.build/rune/internal/ide/hostenv"
	"unstable.build/rune/internal/ide/idepkg"
	"unstable.build/rune/internal/ide/idepkg/pkgrpc"
	"unstable.build/rune/internal/ide/idepkg/pkgtrust"
	"unstable.build/rune/internal/llm/llmrpc"
	"unstable.build/rune/internal/rpc"
	"unstable.build/rune/internal/term/gui"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/workspace"
	"unstable.build/rune/internal/workspace/workspacerpc"
	"unstable.build/rune/internal/workspace/workspacessh"
)

const (
	doubleClickTimeout = 500 * time.Millisecond
	telemetryPeriod    = 1 * time.Hour

	flagNameNoSessionReopen = "no-session-reopen"

	// defaultOffscreenWidth, defaultOffscreenHeight and defaultOffscreenScale
	// are the size of a window --offscreen opens, for what --geometry
	// leaves unset.
	defaultOffscreenWidth  = 1280
	defaultOffscreenHeight = 800
	defaultOffscreenScale  = 2.0
	// maxGeometryPixels bounds each side of a --geometry window in device
	// pixels: it is the smallest texture size the Metal GPUs ebiten runs on
	// support.
	maxGeometryPixels = 8192
)

var (
	apicfg = apiclient.DefaultConfig()
	// Version is a combination of Tag, Commit and BuildDate,
	// representing this executables version.
	version string

	configFilename          = "config.yaml"
	configStarFilename      = "config.star"
	workspaceConfigFilename = ".rune/config.yaml"
	home                    string

	defaultConfigPath string
	flagConfigPath    *string
	defaultDataPath   string
	flagDataPath      *string

	flagWorkspaceServerLogFile *string

	flagVersion   = flag.BoolP("version", "v", false, "Print version information and exit")
	flagWorkspace = flag.StringP("workspace", "w", cwdURI().String(),
		"Set the initial workspace to open in the format [scheme:][//[userinfo@]host][/]path")
	flagFPS      = flag.BoolP("fps", "f", false, "Render FPS on GUI mode")
	flagGUI      = flag.BoolP("gui", "G", false, "Run Rune in manual GUI mode")
	flagTUI      = flag.Bool("tui", false, "Run Rune in TUI mode")
	flagHeadless = flag.Bool("headless", false,
		"Run Rune as a headless network node, with no editor UI")
	flagControlURL = flag.String("control-url", "",
		"With --headless, join your own Tailscale tailnet at this coordination "+
			"server URL instead of Rune's network. It signs in by URL, or with "+
			"the auth key in RUNE_TS_AUTHKEY")
	flagExec = flag.StringArrayP("exec", "e", nil,
		"Implies --gui. Run this command line as the command prompt would once Rune "+
			"starts, and write one reply line to standard output: ok, ok <path> or "+
			"error: <message>. Repeatable. - reads command lines from standard input "+
			"and exits Rune when it ends. Needs a data directory that is set up")
	flagOffscreen = flag.Bool("offscreen", false,
		"With --exec, run Rune without a window, Dock icon or menu bar, "+
			"drawing frames only for screenshots. It plays no sounds, opens no browser "+
			"and keeps its own clipboard. macOS, and Linux with Mesa's EGL, only")
	flagGeometry = flag.String("geometry", "",
		"With --gui, open the window at WxH points instead of its last size. With "+
			fmt.Sprintf("--offscreen, WxH@SCALE also sets the device scale; the default is %dx%d@%g",
				defaultOffscreenWidth, defaultOffscreenHeight, defaultOffscreenScale))

	// marked hidden
	flagWorkspaceServer = flag.StringP("workspace-server", "x", "",
		"Run a workspace server from standard input and output")
	flagHTTPAddress = flag.String("rune-http-address", apicfg.HTTPEndpointAddress,
		"Rune HTTP API endpoint host/port pair")
	flagGRPCAddress = flag.String("rune-grpc-address", apicfg.GRPCEndpointAddress,
		"Rune GRPC API endpoint host/port pair")
	flagGRPCInsecure = flag.Bool("rune-grpc-insecure", apicfg.InsecureTransport,
		"If set to false, does not use GRPC over TLS or oauth2 credentials.")
	flagReleaseCollection = flag.String("rune-release-collection",
		apicfg.ReleaseCollection,
		"Collection name for the release manager.")

	flagWebsiteAddress = flag.String("rune-website-address", apiclient.DefaultWebsiteAddress,
		"Base URL of the Rune website. Used to build the checkout URL "+
			"opened by the upgrade prompt during bootstrap and lockdown.")
	flagNoSessionReopen = flag.Bool(flagNameNoSessionReopen, false,
		"Do not offer to reopen the workspaces from the last session. "+
			"Set on the processes spawned by guiwindownew.")
)

func init() {
	var err error
	home, err = os.UserHomeDir()
	if err != nil {
		log.Error(err)
		home = "."
	}

	defaultDataPath = resolveDefaultDataPath(home)
	defaultConfigPath = resolveConfigPath("", false, "", false, home)
	flagConfigPath = flag.StringP("config", "c", defaultConfigPath,
		"Use this file for configuring rune")
	flagDataPath = flag.StringP("datadir", "d", defaultDataPath,
		"Set temporary data directory")

	flagWorkspaceServerLogFile = flag.StringP("workspace-server-log", "o",
		filepath.Join(defaultDataPath, "server.log"),
		"Log workspace server logs to this file")

	version = versionString(debug.Tag, debug.Commit, debug.BuildDate)
}

// versionString renders the --version line. buildDate is empty for
// builds that go through plain `go build` rather than the Makefile or
// a distro package, so it is reported only when the ldflag is set.
func versionString(tag, commit, buildDate string) string {
	if buildDate == "" {
		return fmt.Sprintf("%s (HEAD is %s)", tag, commit)
	}
	return fmt.Sprintf("%s (HEAD is %s, built %s)", tag, commit, buildDate)
}

// resolveDefaultDataPath picks the data directory when -d is not
// given: an existing ~/.rune install keeps using it, otherwise the
// data directory follows the XDG base directory convention.
func resolveDefaultDataPath(homeDir string) string {
	legacy := filepath.Join(homeDir, ".rune")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return filepath.Join(xdgDataHome(homeDir), "rune")
}

// resolveConfigPath picks the config file: an explicit -c wins, an
// explicit -d keeps the config beside the data directory, an existing
// ~/.rune config keeps working for legacy installs, and otherwise the
// config lives under the XDG config directory.
func resolveConfigPath(
	configPath string, configChanged bool,
	dataDir string, dataChanged bool, homeDir string,
) string {
	if configChanged {
		return configPath
	}
	if dataChanged {
		return configPathForDir(dataDir)
	}
	if p, ok := existingConfigPath(filepath.Join(homeDir, ".rune")); ok {
		return p
	}
	return configPathForDir(filepath.Join(xdgConfigHome(homeDir), "rune"))
}

// configPathForDir returns the config file inside dir, preferring the
// YAML file when both formats exist.
func configPathForDir(dir string) string {
	if p, ok := existingConfigPath(dir); ok {
		return p
	}
	return filepath.Join(dir, configFilename)
}

func existingConfigPath(dir string) (string, bool) {
	yamlPath := filepath.Join(dir, configFilename)
	if _, err := os.Stat(yamlPath); err == nil {
		return yamlPath, true
	}
	starPath := filepath.Join(dir, configStarFilename)
	if _, err := os.Stat(starPath); err == nil {
		return starPath, true
	}
	return "", false
}

// xdgDataHome and xdgConfigHome resolve the XDG base directories,
// ignoring environment values that are not absolute paths.
func xdgDataHome(homeDir string) string {
	if dir := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(homeDir, ".local", "share")
}

func xdgConfigHome(homeDir string) string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(homeDir, ".config")
}

func cwdURI() workspaceapi.URI {
	wd, err := os.Getwd()
	if err != nil {
		log.Fatalf("Failed to get working directory: %s", err)
	}
	uri, err := workspaceapi.CurrentUserHostURI(wd)
	if err != nil {
		log.Fatalf("Failed to parse working directory as URI %s: %s", wd, err)
	}
	return uri
}

func startWorkspaceServer(host *hostenv.Host, shellRCDir string, shellRCErr error) int {
	var logger *slog.Logger

	// The log defaults to <default datadir>/server.log; when the datadir is
	// overridden without an explicit --workspace-server-log, keep the log
	// beside the rest of the server state. debug.StartPProfOnSignal writes the
	// pprof HTTP address here on SIGUSR1.
	serverLogs := *flagWorkspaceServerLogFile
	if !flag.Lookup("workspace-server-log").Changed {
		serverLogs = filepath.Join(*flagDataPath, "server.log")
	}
	f, err := workspace.OpenFile(serverLogs,
		os.O_RDWR|os.O_CREATE|os.O_APPEND, 0666)
	if err != nil {
		log.Fatal(err)
	}
	log.SetOutput(f)
	log.SetLevel(log.InfoLevel)
	log.SetFormatter(logging.LogrusLogdFormatter{})
	rpc.EnableGRPCLogging(f, f, f)
	logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	}))
	defer f.Close()
	defer func() {
		_ = f.Sync()
	}()
	slog.SetDefault(logger)

	log.Tracef("Initialized debug logger")

	// log unhandled signals for debugging
	ch := make(chan os.Signal, 1)
	quitch := make(chan struct{})
	grpcServer := workspacessh.NewSchemeServer(
		grpc.ChainUnaryInterceptor(
			rpc.UnaryReportRecoveryInterceptor(),
		),
		grpc.ChainStreamInterceptor(
			rpc.StreamReportRecoveryInterceptor(),
		),
		grpc.MaxRecvMsgSize(llmrpc.MaxRecvMsgSize),
		grpc.MaxSendMsgSize(llmrpc.MaxSendMsgSize),
	)
	signal.Notify(ch)

	defer close(quitch)
	defer signal.Reset()

	go debug.CapturePanicReport(func() {
		defer grpcServer.Stop()
		for {
			select {
			case sig := <-ch:
				switch sig {
				case syscall.SIGTERM, syscall.SIGINT:
					log.Infof("Received %v signal: cleaning up...", sig)
					return
				case syscall.SIGKILL:
					log.Info("Received SIGKILL signal: exiting")
					os.Exit(1)
				default:
					if isUrgentDataSignal(sig) {
						break
					}
					log.Debugf("Received unhandled signal: %#v", sig)
				}
			case <-quitch:
				return
			}
		}
	})

	uri, err := workspaceapi.CurrentUserHostURI(*flagWorkspaceServer)
	if err != nil {
		log.Error(err)
		return 2
	}

	if shellRCErr != nil {
		reportRemoteShellRCErr(os.Stderr, shellRCErr)
	}
	newScheme := workspace.NewFileSchemeFunc(*flagDataPath, shellRCDir)

	scheme, err := newScheme(context.Background(), config.NopConfig(), uri)
	if err != nil {
		log.Error(err)
		return 3
	}
	defer scheme.Close()
	// Apply gui.env before serving so the tools the client starts here
	// see the packages installed on this host. Only this host's user
	// config applies: the workspace config needs the user's trust, and
	// the server has no UI to ask for it.
	applyUserConfigEnv(host)

	// The client installs the packages its workspace needs on this host
	// through this manager, served next to the workspace.
	pkgs, pkgStorage := newHostPackageManager(newRuneStorage(*flagDataPath),
		newRemoteReleaseManager(), scheme,
		func() { applyUserConfigEnv(host) })
	defer func() {
		_ = pkgStorage.Close()
	}()
	pkgrpc.NewServer(pkgs).Register(grpcServer)

	server := workspacerpc.NewServer(scheme,
		workspacerpc.CommandAuthorizerFunc(
			func(context.Context, workspaceapi.Cmd) error { return nil }))
	defer func() {
		_ = server.Stop()
	}()

	err = workspacessh.StartSchemeServer(log.StandardLogger(), server, grpcServer)
	if err != nil {
		log.Error(err)
		return 4
	}
	log.Tracef("StartSchemeServer returned with no error")
	return 0
}

func main() {
	if err := flag.CommandLine.MarkHidden("rune-http-address"); err != nil {
		panic(err)
	}
	if err := flag.CommandLine.MarkHidden("rune-grpc-address"); err != nil {
		panic(err)
	}
	if err := flag.CommandLine.MarkHidden("rune-grpc-insecure"); err != nil {
		panic(err)
	}
	if err := flag.CommandLine.MarkHidden("workspace-server"); err != nil {
		panic(err)
	}
	if err := flag.CommandLine.MarkHidden("workspace-server-log"); err != nil {
		panic(err)
	}
	if err := flag.CommandLine.MarkHidden("rune-release-collection"); err != nil {
		panic(err)
	}
	if err := flag.CommandLine.MarkHidden("rune-website-address"); err != nil {
		panic(err)
	}
	if err := flag.CommandLine.MarkHidden(flagNameNoSessionReopen); err != nil {
		panic(err)
	}

	flag.ErrHelp = errors.New("")
	flag.Usage = func() {
		fmt.Printf("Rune %s\n\n", version)
		flag.PrintDefaults()
	}

	flag.Parse()

	desktopLaunch := false
	if !*flagGUI && !*flagTUI && !*flagHeadless && *flagWorkspaceServer == "" {
		if flag.Lookup("exec").Changed {
			// Only scripts pass --exec, so it implies --gui alone. Parsing
			// again would append the --exec lines a second time.
			*flagGUI = true
		} else if defaults, ok := appLaunchArgs(runtime.GOOS); ok {
			// A desktop launcher passes no mode: inject the defaults it
			// would.
			os.Args = append(os.Args[:1], append(defaults, os.Args[1:]...)...)
			flag.Parse()
			desktopLaunch = true
		}
	}

	// ensure that data path exists
	if _, err := os.Stat(*flagDataPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			err = fmt.Errorf("stat %q: %s", *flagDataPath, err)
			fmt.Printf("%s", err)
			os.Exit(1)
		}
		if err := os.MkdirAll(*flagDataPath, 0777); err != nil {
			err = fmt.Errorf("mkdir %q: %s", *flagDataPath, err)
			fmt.Printf("%s", err)
			os.Exit(1)
		}
	}
	// The default config path resolves only what an unset -c would use:
	// an explicit -d pins it beside the data dir, a legacy ~/.rune config
	// keeps winning, and the rest lands under the XDG config dir.
	dataChanged := flag.Lookup("datadir").Changed
	defaultConfigPath = resolveConfigPath("", false, *flagDataPath, dataChanged, home)
	if !flag.Lookup("config").Changed {
		*flagConfigPath = defaultConfigPath
	}

	// Config and child processes expand $RUNE_DATADIR (log_path,
	// package entrypoints, skills dirs), so the resolved data dir is
	// exported before dispatching to any mode, not just the GUI.
	os.Setenv("RUNE_DATADIR", *flagDataPath)

	// Set up the crash report directory under the data path so reports
	// are stored durably rather than in the OS temp dir.
	reportsDir := filepath.Join(*flagDataPath, "reports")
	if err := os.MkdirAll(reportsDir, 0777); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir reports %q: %s", reportsDir, err)
	} else {
		debug.ReportsDir = reportsDir
	}

	var code int
	_, err, ok := debug.CapturePanicReportWith(
		reportsDir, debug.Package, debug.Tag, func() {
			code = run(desktopLaunch)
		})
	if ok {
		os.Exit(code)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fatal error: %v", err)
		log.Errorf("fatal error: %v", err)
	}
	os.Exit(4)
}

func appLaunchArgs(goos string) ([]string, bool) {
	switch goos {
	case "darwin", "linux", "windows":
		return []string{"-G", "-w", ""}, true
	default:
		return nil, false
	}
}

// headlessFlags are the flags a headless node reads. Any other flag
// passed with --headless is rejected rather than ignored, so a script
// finds out instead of getting a node that quietly differs from what it
// asked for.
var headlessFlags = map[string]bool{
	"headless":                true,
	"version":                 true,
	"config":                  true,
	"datadir":                 true,
	"rune-http-address":       true,
	"rune-grpc-address":       true,
	"rune-grpc-insecure":      true,
	"rune-release-collection": true,
	"rune-website-address":    true,
	"control-url":             true,
}

// checkModeArgs rejects the argument combinations the mode dispatch in
// run would otherwise resolve silently.
func checkModeArgs(
	fs *flag.FlagSet, gui, tui, headless bool, files []string,
) error {
	var modes []string
	for _, m := range []struct {
		name string
		set  bool
	}{{"gui", gui}, {"tui", tui}, {"headless", headless}} {
		if m.set {
			modes = append(modes, "--"+m.name)
		}
	}
	if len(modes) > 1 {
		return fmt.Errorf(
			"only one of --gui, --tui or --headless can be passed at once, got %s",
			strings.Join(modes, " "))
	}
	if f := fs.Lookup("exec"); f != nil && f.Changed && !headless {
		if !gui {
			return fmt.Errorf("--exec needs --gui")
		}
		lines, err := fs.GetStringArray("exec")
		if err != nil {
			return err
		}
		stdin := 0
		for _, l := range lines {
			if l == execStdin {
				stdin++
			}
		}
		if stdin > 1 {
			return fmt.Errorf("--exec %s can be passed only once", execStdin)
		}
	}
	offscreen := flagValue(fs, "offscreen") == "true"
	geometry := flagValue(fs, "geometry")
	if !headless && !gui && (offscreen || geometry != "") {
		return fmt.Errorf("--offscreen and --geometry need --gui")
	}
	if !headless && offscreen {
		// Without commands to run, nothing could reach or end an instance
		// that has no window.
		if f := fs.Lookup("exec"); f == nil || !f.Changed {
			return fmt.Errorf("--offscreen needs --exec")
		}
	}
	if !headless {
		if _, err := windowGeometry(geometry, offscreen); err != nil {
			return fmt.Errorf("--geometry: %w", err)
		}
	}
	if !headless {
		if f := fs.Lookup("control-url"); f != nil && f.Changed {
			return fmt.Errorf("--control-url needs --headless")
		}
		return nil
	}

	var rejected []string
	fs.Visit(func(f *flag.Flag) {
		if !headlessFlags[f.Name] {
			rejected = append(rejected, "--"+f.Name)
		}
	})
	if len(files) > 0 {
		rejected = append(rejected, "file arguments")
	}
	if len(rejected) == 0 {
		return nil
	}
	return fmt.Errorf("--headless does not take %s", strings.Join(rejected, ", "))
}

// flagValue returns the value of the flag name in fs, or "" if fs has no
// such flag.
func flagValue(fs *flag.FlagSet, name string) string {
	if f := fs.Lookup(name); f != nil {
		return f.Value.String()
	}
	return ""
}

// geometry is a window size in device-independent pixels.
type geometry struct {
	width, height int
	// scale is the device scale, or 0 when it follows the monitor.
	scale float64
}

// windowGeometry returns the window size --geometry spec sets: the zero
// geometry when spec is empty, the last size then applying. spec is WxH or,
// with offscreen, WxH@SCALE, where W and H are positive integers and SCALE a
// positive number. With offscreen the default offscreen size fills in what
// spec leaves out. Each side must fit in maxGeometryPixels device pixels,
// counting a scale that follows the monitor as 1.
func windowGeometry(spec string, offscreen bool) (geometry, error) {
	var g geometry
	if spec != "" {
		var err error
		if g, err = parseGeometry(spec); err != nil {
			return geometry{}, err
		}
	}
	if g.scale != 0 && !offscreen {
		return geometry{}, errors.New("a scale needs --offscreen")
	}
	if offscreen {
		if g.width == 0 {
			g.width, g.height = defaultOffscreenWidth, defaultOffscreenHeight
		}
		if g.scale == 0 {
			g.scale = defaultOffscreenScale
		}
	}
	s := max(g.scale, 1)
	if float64(g.width)*s > maxGeometryPixels || float64(g.height)*s > maxGeometryPixels {
		return geometry{}, fmt.Errorf("%dx%d at scale %g exceeds %d device pixels per side",
			g.width, g.height, s, maxGeometryPixels)
	}
	return g, nil
}

func parseGeometry(s string) (geometry, error) {
	size, scale, hasScale := strings.Cut(s, "@")
	w, h, ok := strings.Cut(size, "x")
	if !ok {
		return geometry{}, fmt.Errorf("expected WxH or WxH@SCALE, got %q", s)
	}
	var g geometry
	var err error
	if g.width, err = strconv.Atoi(w); err != nil || g.width <= 0 {
		return geometry{}, fmt.Errorf("width must be a positive integer, got %q", w)
	}
	if g.height, err = strconv.Atoi(h); err != nil || g.height <= 0 {
		return geometry{}, fmt.Errorf("height must be a positive integer, got %q", h)
	}
	if hasScale {
		if g.scale, err = strconv.ParseFloat(scale, 64); err != nil || !(g.scale > 0) {
			return geometry{}, fmt.Errorf("scale must be a positive number, got %q", scale)
		}
	}
	return g, nil
}

func run(desktopLaunch bool) int {
	var filenames []string

	if *flagVersion {
		fmt.Printf("Rune %s\n", version)
		return 0
	}

	filenames = append(filenames, flag.Args()...)
	var launchLog *os.File
	if desktopLaunch {
		// A desktop launcher shows no stderr, so the launch log keeps what
		// Rune writes there, including the runtime's fatal error dumps for
		// crash reports.
		if f, err := os.OpenFile(crashreport.DefaultLaunchLogPath(*flagDataPath),
			os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644); err == nil {
			launchLog = f
		}
	}
	if err := checkModeArgs(flag.CommandLine,
		*flagGUI, *flagTUI, *flagHeadless, filenames); err != nil {
		// Rune run from a terminal without a mode looks like a desktop
		// launch, so the error goes to stderr as well as to the log.
		w := io.Writer(os.Stderr)
		if launchLog != nil {
			w = io.MultiWriter(os.Stderr, launchLog)
		}
		fmt.Fprintln(w, err)
		return 1
	}
	if launchLog != nil {
		redirectStderr(launchLog)
	}

	// Taken before Rune starts any process, so that none inherits it.
	tailnetAuthKey := takeTailnetAuthKey(*flagHeadless && *flagControlURL != "")

	shellRCDir, shellRCErr := installShellRC(*flagDataPath)
	// The TUI runs inside the user's own shell session and applies no
	// gui.env, so it leaves the terminal fragments to the hosts that do.
	hostShellRCDir := shellRCDir
	if *flagTUI {
		hostShellRCDir = ""
	}
	host := hostenv.New(*flagDataPath, hostShellRCDir)
	if err := host.Apply(nil); err != nil {
		log.Errorf("installed executables will not be available: "+
			"set the PATH env variable: %v", err)
	}

	// The TUI inherits the parent-shell PATH the user already exported, so
	// it skips the login SHELL PATH resolve.
	var pathDone <-chan error
	if !*flagTUI {
		pathDone = startLoginShellPATHResolve(host)
	} else {
		ch := make(chan error)
		pathDone = ch
		close(ch)
	}

	rpc.DisableGRPCLogging()

	debug.StartPProfOnSignal()

	if *flagWorkspaceServer != "" {
		if err := <-pathDone; err != nil {
			log.Errorf("could not resolve login shell PATH; tools on "+
				"it (e.g. homebrew, mise) may be unavailable: %v", err)
		}
		code := startWorkspaceServer(host, shellRCDir, shellRCErr)
		return code
	}

	ctx := context.Background()

	if *flagHeadless {
		go debug.CapturePanicReport(func() {
			if err := <-pathDone; err != nil {
				log.Warnf("could not resolve login shell PATH; tools on "+
					"it may be unavailable: %v", err)
			}
		})
		return runHeadless(ctx, host, shellRCDir, shellRCErr, tailnetAuthKey)
	}

	var mu sync.Mutex
	runner, err := extensionv2.NewRunner(ctx, &mu, *flagDataPath)
	if err != nil {
		err = fmt.Errorf("new extension runner: %v", err)
		fmt.Fprintf(os.Stderr, "%s", err)
		return 1
	}

	if *flagConfigPath != defaultConfigPath {
		if _, err := os.Stat(*flagConfigPath); err != nil {
			err = fmt.Errorf("stat %q: %s", *flagConfigPath, err)
			fmt.Fprintf(os.Stderr, "%s\n", err)
			return 1
		}
	}

	// A single process-wide trust store distributes the package-signing
	// keyring to the package manager (install verification) and the
	// authorizer (verified-publisher check).
	trust := pkgtrust.NewStore()

	if *flagGUI {
		return runGUI(filenames, runner, trust, &mu, pathDone, host, shellRCDir, shellRCErr)
	} else if *flagTUI {
		return runTUI(filenames, runner, trust, &mu, shellRCDir, shellRCErr)
	} else {
		fmt.Fprintf(os.Stderr,
			"one of --gui, --tui or --headless must be set if running on %s\n",
			runtime.GOOS)
		return 1
	}
}

// installShellRC returns "" and an error for the user when the dotfiles
// could not be written, which leaves login shells to the user's own
// dotfiles.
func installShellRC(dataDir string) (string, error) {
	dir, err := workspace.InstallShellRC(dataDir)
	if err != nil {
		return "", fmt.Errorf("terminal modal mode may not work in zsh and "+
			"bash: install shell dotfiles: %w", err)
	}
	return dir, nil
}

func reportShellRCErr(n browserapi.Notifications, err error) {
	log.Warn(err)
	_, _ = n.Notify(browserapi.LevelWarn, "%v", err)
}

// reportRemoteShellRCErr reports err to the user of a rune -x server.
func reportRemoteShellRCErr(stderr io.Writer, err error) {
	log.Warn(err)
	_ = workspacessh.WriteWarning(stderr, err.Error())
}

func runTUI(
	filenames []string, runner ide.ExtensionsRunner, trust *pkgtrust.Store,
	mu *sync.Mutex, shellRCDir string, shellRCErr error,
) int {
	opts := []ide.Option{
		ide.WithExtensionsRunner(runner),
		// The Rune logo is drawn for the font and pictures of the GUI, so a
		// terminal shows the Unstable Build logo instead.
		ide.WithLogo(makeUnstableBuildLogo()),
		ide.WithShutdownShader(
			func(defaultAttr term.Attributes) shader.Shader {
				return shutdownShader(defaultAttr)
			}, 30, shutdownShaderDuration),
		ide.WithLoadingShader(loadingShader, loadingShaderFPS, loadingShaderDuration),
		ide.WithOpenShader(openShader, openShaderFPS, openShaderDuration),
		ide.WithLocker(mu),
		ide.WithConfigFilename(workspaceConfigFilename),
		ide.WithDefaultConfigStarlark(defaultStarlarkConfig, true, true),
		ide.WithScheduleNextTick(func(fn func()) bool {
			return tui.PublishEvent(term.Event{Type: term.EventInterrupt, UserFunc: fn})
		}),
		ide.WithShellRCDir(shellRCDir),
		ide.WithHostDataDir(*flagDataPath),
		ide.WithScheme(workspace.DocsScheme, newDocsSchemeFunc(*flagConfigPath)),
		ide.WithTrustedWorkspaceConfig(docsConfigYAML),
		ide.WithStreamingOpen(true),
		ide.WithClipboard(text.NewAsyncSystemClipboard()),
		ide.WithSystemURLOpener(func(u *url.URL) error { return extbrowser.Browse(u) }),
		ide.WithStartupCover(),
	}
	opts = append(opts, embeddedTutorialOptions()...)
	if debug.DebugBuild == "true" {
		opts = append(opts, ide.WithDebugCommands(true))
	}

	scheduleNextTick := func(fn func()) bool {
		return tui.PublishEvent(term.Event{Type: term.EventInterrupt, UserFunc: fn})
	}

	storage := newRuneStorage(*flagDataPath)
	rootCfg, err := rootConfig(*flagConfigPath)
	if err != nil {
		fmt.Printf("%s", err)
		return 1
	}
	client, releaseManager := newAPIClient(storage, os.TempDir(), rootCfg)
	defer client.Close()

	net := newNetwork(rootCfg, *flagDataPath, shellRCDir, newNetworkGate(client))
	net.start()
	defer func() {
		_ = net.Close()
	}()

	opts = append(opts,
		ide.WithReleaseManager(releaseManager),
		nagPromptOption(client),
		sponsorsOption(),
		ide.WithWatchedFilesChangeHook(client.RecordWatchedFilesChange),
		ide.WithCommandDispatchHook(client.RecordCommand),
	)
	opts = append(opts, net.completerOptions()...)

	i, err := ide.New(*flagWorkspace, *flagConfigPath,
		*flagDataPath, trust, storage, opts...)
	if err != nil {
		fmt.Printf("%s", err)
		return 1
	}
	if shellRCErr != nil {
		reportShellRCErr(i.Browser(), shellRCErr)
	}
	if err := net.register(i, scheduleNextTick); err != nil {
		log.Errorf("register network: %v", err)
	}

	err = subscribeOtherCommands(i, client, *flagConfigPath)
	if err != nil {
		log.Errorf("subscribe to commands: %v", err)
	}

	if client.TelemetryEnabled() {
		err := i.SubscribeEvents(apiclient.TelemetryEvents(), client)
		if err != nil {
			log.Errorf("subscribe telemetry events: %v", err)
		}
	}

	openFiles(i, filenames)

	scheduleCrashReportCheck(i, client, *flagDataPath, scheduleNextTick)

	upgradeCtx, upgradeCancel := context.WithCancel(context.Background())
	defer upgradeCancel()
	upgradeMgr := scheduleUpgradeCheck(upgradeCtx, i, apiclient.DefaultDownloadsHost,
		scheduleNextTick)
	if err := registerUpgradeCommand(i, upgradeMgr); err != nil {
		log.Errorf("register upgrade command: %v", err)
	}
	defer func() {
		_ = upgradeMgr.Close()
	}()

	var ret error
	if err := doRunTUI(mu, i); err != nil {
		ret = multierr.Append(ret, err)
	}
	if err := i.Close(); err != nil {
		ret = multierr.Append(ret, err)
	}
	if ret != nil {
		fmt.Printf("%s", ret)
		log.Error(ret)
		return 1
	}

	return 0
}

func runGUI(
	filenames []string, runner ide.ExtensionsRunner, trust *pkgtrust.Store,
	mu *sync.Mutex, pathDone <-chan error, host *hostenv.Host,
	shellRCDir string, shellRCErr error,
) int {
	setEnvForGUI()

	// Capture the launch command for guiwindownew. Visit iterates
	// only over flags that were explicitly set (including
	// macOS-injected defaults after the second flag.Parse), so
	// positional filename args are naturally excluded. The reopen
	// flag is re-added unconditionally rather than inherited, so a
	// spawned window never restores the parent instance's session.
	execPath, _ := os.Executable()
	var launchArgs []string
	flag.CommandLine.Visit(func(f *flag.Flag) {
		// A new window neither restores this instance's session nor runs
		// its --exec commands.
		if f.Name == flagNameNoSessionReopen || f.Name == "exec" {
			return
		}
		launchArgs = append(launchArgs, fmt.Sprintf("--%s=%s", f.Name, f.Value.String()))
	})
	launchArgs = append(launchArgs, "--"+flagNameNoSessionReopen)
	launchCmd := append([]string{execPath}, launchArgs...)
	if *flagOffscreen {
		// A new window would open on the user's screen, on this instance's
		// throwaway data directory.
		launchCmd = nil
	}

	if len(*flagExec) > 0 && !isBootstrapped(*flagDataPath) {
		fmt.Fprintf(os.Stderr, "--exec needs a data directory that is set up: "+
			"%s has no %s or %s\n", *flagDataPath, configFilename, configStarFilename)
		return 2
	}
	if *flagOffscreen && !gui.OffscreenSupported() {
		fmt.Fprintf(os.Stderr, "--offscreen: %s\n", gui.ErrOffscreenUnsupported)
		return 2
	}
	size, err := windowGeometry(*flagGeometry, *flagOffscreen)
	if err != nil {
		fmt.Fprintf(os.Stderr, "--geometry: %s\n", err)
		return 2
	}

	chdirerr := os.Chdir(home)
	if chdirerr != nil {
		chdirerr = fmt.Errorf("cd %s: %w", home, chdirerr)
	}

	// The GUI is created after the bootstrap handler, but the IDE starts
	// publishing events during its init, before the GUI exists.
	var guiRef atomic.Pointer[gui.GUI]
	var publisher guiPublisher
	cellPixelSize := func() (int, int) {
		g := guiRef.Load()
		if g == nil {
			return 0, 0
		}
		return g.CellPixelSize()
	}

	// We load config twice, but it's better than the race conditions caused
	// by env var resolution order.
	rootCfg, envErr := rootConfig(*flagConfigPath)
	if envErr != nil {
		envErr = fmt.Errorf("load config for gui.env: %w", envErr)
		rootCfg = config.NopConfig()
	}
	envGUICfg, _, err := getGUIConfig(rootCfg)
	if err != nil {
		envErr = multierr.Append(envErr, err)
	}
	if envGUICfg == nil {
		envGUICfg = config.NopConfig()
	}

	// gui.env must be applied before the workspace is created, otherwise we
	// risk running LSP servers or other workspace-wide processes without the
	// right env vars. When gui.env sets its own PATH the value may expand
	// $PATH, so we must wait for the login-shell PATH resolve first; when it
	// does not, we still wait, because we run LSP servers or other tools
	// which might need PATH to be set
	if err := applyShellPATHAndGUIEnv(host, envGUICfg, pathDone); err != nil {
		envErr = multierr.Append(envErr, err)
	}

	soundOutput := gui.NewSounds()
	clip := text.NewAsyncSystemClipboard()
	browse := func(u *url.URL) error { return extbrowser.Browse(u) }
	if *flagOffscreen {
		// An instance without a window stays off the user's desktop.
		soundOutput.SetMuted(true)
		clip = clipboard.NewInMemory()
		browse = func(*url.URL) error {
			return errors.New("an --offscreen instance opens no browser")
		}
	}
	root, err := newBootstrapHandler(
		*flagDataPath, *flagConfigPath,
		*flagWorkspace, shellRCDir, host, filenames,
		launchCmd, runner, mu, publisher.publish, cellPixelSize,
		browse, clip, soundOutput, os.TempDir(), rootCfg, trust,
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ide: %s\n", err)
		log.Errorf("ide: %v", err)
		return 1
	}

	browser := root.browser()
	if chdirerr != nil {
		_, _ = browser.Notify(browserapi.LevelError, "%v", chdirerr)
	}
	guiCfg, ok, err := getGUIConfig(root.config())
	if err != nil {
		_, _ = browser.Notify(browserapi.LevelError, "%v", err)
	}
	if !ok {
		guiCfg = config.NopConfig()
	}

	transparentWindow := getGUITransparentWindow(browser, guiCfg)

	if envErr != nil {
		_, _ = browser.Notify(browserapi.LevelError, "%s", envErr)
	}
	if shellRCErr != nil {
		reportShellRCErr(browser, shellRCErr)
	}

	root.soundVolume = getGUISoundVolume(browser, guiCfg)
	soundOutput.SetVolume(root.soundVolume)
	root.defaultTheme = getGUIDefaultColorTheme(browser, guiCfg)

	options := buildGUIOptions(browser, root.config(), guiCfg, transparentWindow, mu, *flagFPS)
	options = append(options, gui.WithDragObserver(root.dragObserver))
	options = append(options, gui.WithLinkObserver(root.linkObserver))
	options = append(options, gui.WithScreenshotDir(filepath.Join(*flagDataPath, "screenshots")))

	storage := root.storage
	var g *gui.GUI
	if *flagOffscreen {
		g, err = gui.NewOffscreen(root, size.width, size.height, size.scale, options...)
	} else {
		if size.width > 0 {
			options = append(options, gui.WithSize(size.width, size.height))
		} else if width, height, ok := getLastSize(storage); ok {
			options = append(options, gui.WithSize(width, height))
		}
		if x, y, ok := getLastPosition(storage); ok {
			options = append(options, gui.WithPosition(x, y))
		}
		g, err = gui.New(root, options...)
	}
	if errors.Is(err, gui.ErrNoDisplay) {
		fmt.Fprintf(os.Stderr, "%s\nuse --tui to run Rune in this terminal, or --headless to only "+
			"expose this machine's workspaces on the Rune network\n", err)
		log.Errorf("gui: %v", err)
		return 1
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "gui: %s\n", err)
		log.Errorf("gui: %v", err)
		return 1
	}
	return runThenClose(func() int {
		guiRef.Store(g)
		publisher.attach(g)
		root.attachGUI(g, transparentWindow)
		g.SetAppIcon(getGUIAppIcon(browser, guiCfg))
		defer watchGUISignals(root, quitEvent(appMenuKeyBindings(root.config())))()

		if fg, bg := getGUIWindowOpacity(browser, guiCfg); transparentWindow && (fg != 1 || bg != 1) {
			g.SetOpacity(bg, fg)
		}
		if root.alreadyBootstrapped() {
			if err := root.setupConfiguredIDE(root.realIDE, root.client); err != nil {
				fmt.Fprintf(os.Stderr, "setup ide: %s\n", err)
				log.Errorf("setup ide: %v", err)
				return 1
			}
		} else {
			if err := root.setupPreIDE(); err != nil {
				fmt.Fprintf(os.Stderr, "setup pre-config ide: %s\n", err)
				log.Errorf("setup pre-config ide: %v", err)
				return 1
			}
		}
		root.publishAppMenuInstall()
		if len(*flagExec) > 0 {
			// Events published before the loop starts wait for its first tick.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r := newExecRunner(root, *flagExec, os.Stdin, os.Stdout)
			go debug.CapturePanicReport(func() { r.run(ctx) })
		}
		err = g.Run(defaultWindowTitle)
		if !*flagOffscreen {
			// An offscreen size is fixed by the command line, not the user.
			saveLastSize(storage, g)
			saveLastPosition(storage, g)
		}
		if err != nil && !errors.Is(err, gui.ErrHandlerExited) {
			fmt.Fprintf(os.Stderr, "%s\n", err)
			log.Errorf("run: %v", err)
			return 1
		}
		return 0
	}, g, root)
}

// runThenClose returns the exit code of loop after closing closers in
// order. A panic in loop leaves them open: closing waits on locks and
// ticks that the interrupted event loop may never release or run, and
// a close that blocks would keep the panic from the crash report.
func runThenClose(loop func() int, closers ...io.Closer) int {
	code := loop()
	for _, c := range closers {
		_ = c.Close()
	}
	return code
}

// eventPublisher is the part of *gui.GUI that guiPublisher publishes to.
type eventPublisher interface {
	PublishEvent(ev term.Event) bool
}

// guiPublisher publishes the IDE's events to the GUI, which runGUI
// creates after the IDE has started scheduling functions on its event
// loop.
type guiPublisher struct {
	sink atomic.Pointer[eventPublisher]
	// mu orders the events held before attach ahead of those published
	// after it.
	mu      sync.Mutex
	pending []term.Event
}

// publish satisfies the IDE's publish-event hook. Before attach it holds
// the events for attach to publish, except plain redraw interrupts, which
// it drops because the GUI's first frame supersedes them.
func (p *guiPublisher) publish(ev term.Event) bool {
	if sink := p.sink.Load(); sink != nil {
		return (*sink).PublishEvent(ev)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if sink := p.sink.Load(); sink != nil {
		return (*sink).PublishEvent(ev)
	}
	if ev.Type == term.EventInterrupt && ev.Raw == nil && ev.UserFunc == nil {
		return false
	}
	p.pending = append(p.pending, ev)
	return true
}

// attach publishes the events held so far to sink, and every event
// published from then on.
func (p *guiPublisher) attach(sink eventPublisher) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ev := range p.pending {
		if !sink.PublishEvent(ev) {
			log.Errorf("publish event held until the GUI started: GUI rejected it")
		}
	}
	p.pending = nil
	p.sink.Store(&sink)
}

// buildGUIOptions builds the gui.Option list for the production GUI
// runtime from cfg, the full configuration, and guiCfg, its gui
// section. It is shared between runGUI and the GUI benchmark harness so
// benchmarks measure the exact production GUI wiring.
func buildGUIOptions(
	b browser.Browser, cfg, guiCfg config.Config, transparentWindow bool,
	mu sync.Locker, printFPS bool,
) []gui.Option {
	return []gui.Option{
		gui.WithColorThemes(getGUIDefaultColorTheme(b, guiCfg), getGUIColorThemes(b, guiCfg)),
		gui.WithFontDPI(getGUIFontDPI(b, guiCfg)),
		gui.WithFontSize(getGUIFontSize(b, guiCfg)),
		gui.WithFontFamily(getGUIFontFamily(b, guiCfg)),
		gui.WithColumnWidthOffset(getGUIColumnWidthOffset(b, guiCfg)),
		gui.WithLineHeightOffset(getGUILineHeightOffset(b, guiCfg)),
		gui.WithScrollMultiplier(getGUIScrollMultiplier(b, guiCfg)),
		gui.WithLigatures(getGUILigatures(b, guiCfg)),
		gui.WithTransparentWindow(transparentWindow),
		gui.WithBackgroundBlur(getGUIBackgroundBlur(b, guiCfg)),
		gui.WithLocker(mu),
		gui.WithPrintFPS(printFPS),
		gui.WithCloseRequestEvent(quitEvent(appMenuKeyBindings(cfg))),
	}
}

// applyShellPATHAndGUIEnv waits for the login-shell PATH resolution and then
// applies gui.env to host. gui.env.PATH may expand $PATH, which is the
// resolved login PATH once it lands. On resolution timeout or error Rune
// continues with the inherited PATH and notifies the user.
func applyShellPATHAndGUIEnv(
	host *hostenv.Host, cfg config.Config, pathDone <-chan error,
) (ret error) {
	env, err := getGUIEnvVars(cfg)
	if err != nil {
		return fmt.Errorf("load 'gui.env' from config: %v", err)
	}

	// we must always wait for PATH, otherwise we might end up with
	// tools like gopls running without PATH set, and having issues
	// when trying to find "go" in their PATH.
	ret = waitLoginShellPATH(pathDone)

	if err := host.Apply(env); err != nil {
		ret = multierr.Append(ret, fmt.Errorf("apply gui.env: %v", err))
	}
	return ret
}

// waitLoginShellPATH blocks until the background login-shell PATH resolution
// completes and reports an error for the user on failure or timeout.
func waitLoginShellPATH(pathDone <-chan error) error {
	select {
	case err := <-pathDone:
		if err != nil {
			return fmt.Errorf("could not resolve your login shell PATH; tools on it "+
				"(e.g. homebrew, mise) may be unavailable: %v", err)
		}
		return nil
	case <-time.After(loginPathTimeout + time.Second):
		return fmt.Errorf("resolving your login shell PATH timed out; tools on it " +
			"(e.g. homebrew, mise) may be unavailable")
	}
}

// sponsorsOption points the sponsors command at the configured API
// server. Every ide.New in this binary needs it, or the command fails.
func sponsorsOption() ide.Option {
	return ide.WithSponsorsURL(strings.TrimRight(*flagHTTPAddress, "/") + "/api/sponsors")
}

// newAPIClient constructs the production apiclient.Client and its
// release.Manager from a shared storage. Both can be passed to
// ide.New via WithReleaseManager without creating an
// IDE → apiclient → IDE cycle. installBackupDir hosts the install-ID
// tamper-detection backup (the OS temp dir in production).
func newAPIClient(
	storage storageapi.Service, installBackupDir string, cfg config.Config,
) (*apiclient.Client, release.Manager) {
	client := apiclient.New(storage,
		apiClientConfig(installBackupDir, cfg), *flagDataPath)
	// Release downloads are unauthenticated: the oauth transport
	// fails client-side with auth.ErrNotAuthenticated when no token
	// is cached, which would break package installs for logged-out
	// users under the usage-based paywall.
	releaseManager := cdnrelease.NewManager(newReleaseHTTPClient(),
		idepkg.ReleasesURL(*flagHTTPAddress, idepkg.HostArch()))
	return client, releaseManager
}

// releaseMaxConnsPerHost caps the connections to the release server: each
// holds an OS thread while macOS verifies its certificate, so looking up
// many packages at once would otherwise create a thread per lookup.
const releaseMaxConnsPerHost = 8

// newReleaseHTTPClient is the client release managers download through.
func newReleaseHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxConnsPerHost = releaseMaxConnsPerHost
	return &http.Client{Transport: transport}
}

// apiClientConfig is the production apiclient configuration from the
// command-line flags and cfg.
func apiClientConfig(installBackupDir string, cfg config.Config) apiclient.Config {
	apicfg := apiclient.DefaultConfig()
	apicfg.HTTPEndpointAddress = *flagHTTPAddress
	apicfg.GRPCEndpointAddress = *flagGRPCAddress
	apicfg.InsecureTransport = *flagGRPCInsecure
	apicfg.ReleaseCollection = *flagReleaseCollection
	apicfg.WebsiteAddress = *flagWebsiteAddress
	apicfg.EnableTelemetry = ide.TelemetryEnabled(cfg)
	apicfg.TelemetryPeriod = telemetryPeriod
	apicfg.InstallBackupDir = installBackupDir
	apicfg.EditorMode = ide.EditorMode(cfg)
	return apicfg
}

func doRunTUI(mu *sync.Mutex, i *ide.IDE) error {
	err := tui.Run(i.Ready(),
		tui.WithLocker(mu),
		tui.WithDefaultAttributes(i.DefaultAttributes()),
		tui.WithInputMode(i.InputMode()),
	)
	if err != nil {
		return fmt.Errorf("tui run: %w", err)
	}

	return nil
}

func openFiles(i *ide.IDE, filenames []string) {
	for _, file := range filenames {
		uri, err := workspaceapi.CurrentUserHostURI(file)
		if err != nil {
			err = fmt.Errorf("get uri: %w", err)
			_, _ = i.Notifications().Notify(browserapi.LevelError, err.Error())
			continue
		}
		err = i.Open(uri)
		if err != nil {
			_, _ = i.Notifications().Notify(browserapi.LevelError, err.Error())
			continue
		}
	}
}
