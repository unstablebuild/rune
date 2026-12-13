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
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/logging"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"google.golang.org/grpc"
	"unstable.build/rune/auth"
	"unstable.build/rune/cmd/rune/ide/apiclient"
	"unstable.build/rune/internal/ide"
	"unstable.build/rune/internal/ide/hostenv"
	"unstable.build/rune/internal/ide/idepkg/pkgrpc"
	"unstable.build/rune/internal/runenet"
	"unstable.build/rune/internal/tailnet"
	"unstable.build/rune/internal/term/vte"
	"unstable.build/rune/internal/workspace"
)

// headlessClient is the subset of *apiclient.Client a headless node
// needs to get itself signed in.
type headlessClient interface {
	LoginWithDeviceCode(ctx context.Context) apiclient.DeviceLoginSession
	AccountStatus(ctx context.Context) (auth.RPCUser, bool, error)
	CheckSignIn(ctx context.Context) error
	Logout(ctx context.Context) error
}

// runHeadless serves this machine's workspaces on the Rune network with
// no editor at all: no IDE, no terminal UI and no window. Everything the
// operator would otherwise read out of the editor — the sign-in code, the
// account, the node's mesh status — goes to stdout, and the editor log
// is teed there too so the process is usable under a service manager.
// tailnetAuthKey is what takeTailnetAuthKey returned.
func runHeadless(
	ctx context.Context, host *hostenv.Host, shellRCDir string, shellRCErr error,
	tailnetAuthKey string,
) int {
	rootCfg, err := rootConfig(*flagConfigPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %s\n", err)
		return 1
	}

	closeLog, err := startHeadlessLogging(rootCfg, os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		return 1
	}
	defer closeLog()
	// No UI to notify: the log is teed to the operator's stdout.
	if shellRCErr != nil {
		log.Warn(shellRCErr)
	}

	netCfg, err := networkConfig(rootCfg, *flagDataPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		return 1
	}
	if *flagControlURL != "" {
		return runHeadlessTailnet(ctx, netCfg, *flagControlURL, tailnetAuthKey,
			host, shellRCDir, ide.HostTerminalConfig(rootCfg), os.Stdout)
	}
	// A headless node exists to be on the network and has no console to
	// bring it up later, so auto_join being off leaves nothing to run.
	if !netCfg.AutoJoin {
		fmt.Fprintf(os.Stderr,
			"network.auto_join is off in %s, so --headless has nothing to "+
				"serve; set it to true to run a headless node\n",
			*flagConfigPath)
		return 1
	}

	storage := newRuneStorage(*flagDataPath)
	apicfg := apiClientConfig(os.TempDir(), rootCfg)
	apicfg.Headless = true
	client := apiclient.New(storage, apicfg, *flagDataPath)
	defer client.Close()

	if err := headlessLogin(ctx, client, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "login: %s\n", err)
		return 1
	}

	net := newNetwork(rootCfg, *flagDataPath, shellRCDir, newNetworkGate(client))
	defer func() {
		_ = net.Close()
	}()

	closePackages, err := serveHeadlessPackages(ctx, &net.packages, storage, host, shellRCDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		return 1
	}
	defer closePackages()

	if err := net.join(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "could not join the network: %s\n", err)
		return 1
	}

	st, err := net.node.Status(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "network status: %s\n", err)
		return 1
	}
	fmt.Fprint(os.Stdout, formatNodeStatus(st))

	waitForShutdownSignal(ctx)
	return 0
}

// runHeadlessTailnet serves this machine's workspaces on the user's own
// tailnet, which it joins as a machine of its own at the coordination
// server controlURL. No Rune account is involved: the machine signs in
// with authKey the first time it joins, when there is one, and by URL
// otherwise, printed to out each time the coordination server asks for
// one, including when the machine's key expires long after startup.
func runHeadlessTailnet(
	ctx context.Context, netCfg runenet.Config, controlURL, authKey string,
	host *hostenv.Host, shellRCDir string, terminal vte.Config, out io.Writer,
) int {
	controlURL, err := runenet.ParseControlURL(controlURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "--control-url: %s\n", err)
		return 1
	}
	node := runenet.New(runenet.Config{
		Hostname:      netCfg.Hostname,
		ControlURL:    controlURL,
		CustomControl: true,
		AuthKey:       authKey,
		// Fixed, unlike on Rune's network: the machines of the tailnet
		// open workspaces on this port and have no config to say
		// otherwise.
		Port: runenet.DefaultPort,
		Dir:  *flagDataPath,
		OnAuthURL: func(authURL string) {
			fmt.Fprint(out, formatTailnetSignIn(controlURL, authURL))
		},
	})
	defer func() {
		_ = node.Close()
	}()

	var packages servedPackages
	closePackages, err := serveHeadlessPackages(
		ctx, &packages, newRuneStorage(*flagDataPath), host, shellRCDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		return 1
	}
	defer closePackages()

	// Signing in waits on a human, so a stop request has to be able to
	// end the wait cleanly.
	joinCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	server, err := joinHeadlessTailnet(joinCtx, node, &packages,
		*flagDataPath, shellRCDir, terminal, out)
	stopped := joinCtx.Err() != nil && ctx.Err() == nil
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		return 1
	}
	if server == nil {
		return 0
	}
	defer func() {
		_ = server.Close()
	}()
	if !stopped {
		waitForShutdownSignal(ctx)
	}
	return 0
}

// joinHeadlessTailnet starts node and serves this machine's workspaces
// on it to whom the tailnet lets in, see tailnet.Authorizer, then
// blocks until the machine is signed in and prints its status to out.
// It returns a nil server, and no error, when ctx ends first.
func joinHeadlessTailnet(
	ctx context.Context, node *runenet.Node, packages *servedPackages,
	dataDir, shellRCDir string, terminal vte.Config, out io.Writer,
) (*runenet.WorkspaceServer, error) {
	scheme, dataDir, err := rootWorkspaceScheme(dataDir, shellRCDir)
	if err != nil {
		return nil, err
	}
	server, err := tailnet.Join(ctx, node, scheme, dataDir,
		runenet.WithTerminalConfig(terminal),
		runenet.WithServices(func(r grpc.ServiceRegistrar) {
			pkgrpc.NewServer(packages).Register(r)
		}))
	if err != nil || server == nil {
		_ = scheme.Close()
		return nil, err
	}
	st, err := node.Status(ctx)
	if err != nil {
		_ = server.Close()
		return nil, fmt.Errorf("network status: %w", err)
	}
	fmt.Fprint(out, formatNodeStatus(st))
	return server, nil
}

func formatTailnetSignIn(controlURL, authURL string) string {
	return fmt.Sprintf("To add this machine to your tailnet on %s, open\n\n"+
		"    %s\n\nin any browser and sign in. The machines of whoever signs "+
		"it in will be able to open workspaces on it.\n\n",
		controlHost(controlURL), authURL)
}

// takeTailnetAuthKey returns the auth key in RUNE_TS_AUTHKEY and
// removes the variable from the process environment, so that no process
// Rune starts, such as the shells and commands of the workspaces it
// serves, inherits the key. It must run before Rune starts any. The key
// is only for `rune --headless --control-url`: with signsIn false it is
// dropped with a warning.
func takeTailnetAuthKey(signsIn bool) string {
	key, ok := os.LookupEnv(runenet.EnvTailnetAuthKey)
	if !ok {
		return ""
	}
	_ = os.Unsetenv(runenet.EnvTailnetAuthKey)
	if !signsIn {
		log.Warnf("ignoring %s: only rune --headless --control-url signs in with it",
			runenet.EnvTailnetAuthKey)
		return ""
	}
	return strings.TrimSpace(key)
}

// controlHost is how the coordination server at controlURL is named to
// the user.
func controlHost(controlURL string) string {
	if u, err := url.Parse(controlURL); err == nil && u.Host != "" {
		return u.Host
	}
	return controlURL
}

// serveHeadlessPackages has peers install packages on this machine
// through a manager of its own: there is no editor to own them. The
// user config's gui.env is applied now and after every install that
// changes it, so commands peers start see the installed toolchains.
func serveHeadlessPackages(
	ctx context.Context, packages *servedPackages, rootStorage storageapi.Service,
	host *hostenv.Host, shellRCDir string,
) (func(), error) {
	uri, err := workspaceapi.CurrentUserHostURI("/")
	if err != nil {
		return nil, fmt.Errorf("root workspace URI: %w", err)
	}
	scheme, err := workspace.NewFileSchemeFunc(*flagDataPath, shellRCDir)(
		ctx, config.NopConfig(), uri)
	if err != nil {
		return nil, fmt.Errorf("root workspace scheme: %w", err)
	}
	applyEnv := func() { applyUserConfigEnv(host) }
	applyEnv()
	pkgs, pkgStorage := newHostPackageManager(
		rootStorage, newRemoteReleaseManager(), scheme, applyEnv)
	packages.set(pkgs)
	return func() {
		_ = pkgStorage.Close()
		_ = scheme.Close()
	}, nil
}

func applyUserConfigEnv(host *hostenv.Host) {
	cfg, err := rootConfig(*flagConfigPath)
	if err != nil {
		log.Warnf("load config to apply gui.env: %v", err)
		if cfg == nil {
			return
		}
	}
	applyConfigEnv(host, cfg)
}

// startHeadlessLogging points the editor log at its configured file and
// tees it to extra, so an operator watching the process sees what the
// log file records. Without a configured log_path the log goes to extra
// only.
func startHeadlessLogging(
	rootCfg config.Config, extra io.Writer,
) (func(), error) {
	level := headlessLogLevel(rootCfg)
	log.SetLevel(level)
	log.SetFormatter(logging.LogrusLogdFormatter{})

	logPath, err := rootCfg.GetString("log_path")
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return nil, fmt.Errorf("read log_path from config: %w", err)
	}
	logPath = os.ExpandEnv(logPath)
	if logPath == "" {
		log.SetOutput(extra)
		slog.SetDefault(slog.New(slog.NewTextHandler(extra, nil)))
		return func() {}, nil
	}

	f, err := workspace.OpenFile(logPath,
		os.O_RDWR|os.O_CREATE|os.O_APPEND, 0666)
	if err != nil {
		return nil, fmt.Errorf("open log file %q: %w", logPath, err)
	}
	out := io.MultiWriter(f, extra)
	log.SetOutput(out)
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	return func() {
		_ = f.Close()
	}, nil
}

func headlessLogLevel(rootCfg config.Config) log.Level {
	levelStr, err := rootCfg.GetString("log_level")
	if err != nil {
		return log.InfoLevel
	}
	level, err := log.ParseLevel(levelStr)
	if err != nil {
		return log.InfoLevel
	}
	return level
}

// headlessLogin signs the machine in as a serve-only machine when it is
// not already, printing the sign-in code to out and blocking until the
// operator enters it in a browser on whatever machine they are sitting
// at. A sign-in with full account access is never kept: whoever took
// the machine would hold the account.
func headlessLogin(
	ctx context.Context, client headlessClient, out io.Writer,
) error {
	user, ok, err := client.AccountStatus(ctx)
	if err != nil {
		return err
	}
	// Left over from before headless nodes were serve-only, or in a
	// data directory copied from a desktop install.
	if ok && !user.ServeOnly {
		fmt.Fprint(out, "This machine holds a sign-in with full account "+
			"access; signing it in again to serve only.\n\n")
		if err := client.Logout(ctx); err != nil {
			return fmt.Errorf("discard full-access sign-in: %w", err)
		}
		ok = false
	}
	// The cached copy cannot tell whether the sign-in has been revoked
	// or has expired since it was stored; only the server can, and only
	// when asked to refresh it.
	if ok {
		switch err := client.CheckSignIn(ctx); {
		case errors.Is(err, auth.ErrNotAuthenticated):
			fmt.Fprint(out, "This machine's sign-in was revoked or has "+
				"expired; signing it in again.\n\n")
			ok = false
		case err != nil:
			return fmt.Errorf("check sign-in: %w", err)
		}
	}
	if ok {
		fmt.Fprint(out, formatHeadlessAccount(user))
		return nil
	}

	session := client.LoginWithDeviceCode(ctx)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case prompt, ok := <-session.Prompt:
		if ok {
			fmt.Fprint(out, formatDevicePrompt(prompt))
		}
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-session.Done:
		if err != nil {
			return err
		}
	}

	user, ok, err = client.AccountStatus(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("login completed but no account token was stored")
	}
	if !user.ServeOnly {
		_ = client.Logout(ctx)
		return errors.New("the API server did not issue a serve-only " +
			"sign-in, so this machine cannot run headless; the sign-in " +
			"was discarded")
	}
	fmt.Fprint(out, formatHeadlessAccount(user))
	return nil
}

func formatDevicePrompt(p apiclient.DevicePrompt) string {
	var b strings.Builder
	fmt.Fprintf(&b, "To sign this machine in, open\n\n    %s\n\n"+
		"in any browser and enter the code %s", p.VerificationURI, p.UserCode)
	if !p.Expiry.IsZero() {
		fmt.Fprintf(&b, " (expires %s)", p.Expiry.Local().Format("15:04"))
	}
	b.WriteString(".\n\n")
	return b.String()
}

func formatHeadlessAccount(u auth.RPCUser) string {
	var b strings.Builder
	b.WriteString("Signed in")
	if u.Email != "" {
		fmt.Fprintf(&b, " as %s", u.Email)
	}
	fmt.Fprintf(&b, " (%s)\n", headlessPlanLabel(u.Role))
	return b.String()
}

func headlessPlanLabel(role auth.Role) string {
	switch {
	case role == auth.RoleOneOff:
		return "One-off"
	case role >= auth.RolePaid:
		return "Rune Pro"
	default:
		return "Rune"
	}
}

func formatNodeStatus(st runenet.Status) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Network node %s is %s\n", st.Hostname, st.State)
	for _, addr := range st.Addrs {
		fmt.Fprintf(&b, "  address: %s\n", addr)
	}
	if st.LastError != "" {
		fmt.Fprintf(&b, "  last error: %s\n", st.LastError)
	}
	return b.String()
}

// waitForShutdownSignal blocks until the service manager (or the
// operator) asks the node to stop, or ctx is cancelled.
func waitForShutdownSignal(ctx context.Context) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(ch)
	select {
	case sig := <-ch:
		log.Infof("Received %v signal: cleaning up...", sig)
	case <-ctx.Done():
	}
}
