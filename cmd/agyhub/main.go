package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/what1f/agyhub/internal/auth"
	"github.com/what1f/agyhub/internal/config"
	"github.com/what1f/agyhub/internal/daemon"
	"github.com/what1f/agyhub/internal/hub"
	"github.com/what1f/agyhub/internal/proxy"
	"github.com/what1f/agyhub/internal/pwa"
	"github.com/what1f/agyhub/internal/qr"
	"github.com/what1f/agyhub/internal/tunnel"
)

var version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "up", "start":
		err = cmdUp(args)
	case "down", "stop":
		err = cmdDown(args)
	case "status":
		err = cmdStatus(args)
	case "url":
		err = cmdURL(args)
	case "qr":
		err = cmdQR(args)
	case "token":
		err = cmdToken(args)
	case "config":
		err = cmdConfig(args)
	case "service":
		err = cmdService(args)
	case "_serve":
		err = cmdServe(args)
	case "version", "-v", "--version":
		fmt.Printf("agyhub %s\n", version)
		return
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`agyhub — instant-open mobile PWA bridge for agy --hub

Usage:
  agyhub up [flags]          Start agy --hub, proxy, and tunnel, then print URL & QR
  agyhub down [--all]        Stop tunnel, proxy, and hub (if started by agyhub; --all stops any hub)
  agyhub status              Show running state, endpoint, and prewarm metrics
  agyhub url [--pair]        Print public URL (--pair includes one-scan pairing link)
  agyhub qr [--plain]        Print scannable terminal QR code
  agyhub token [show|rotate|set <tok>]
                             Inspect, rotate, or set the access token
  agyhub config [show|save|reset]
                             Show effective config, save current flags/env, or reset
  agyhub service [install|uninstall|status]
                             Manage login auto-start (macOS launchd / Windows Task Scheduler)

Common flags (all configurable via AGYHUB_* environment variables):
  --tunnel <mode>       tailscale (default) | cloudflare | none      [AGYHUB_TUNNEL]
  --auth <mode>         token (default) | none                       [AGYHUB_AUTH]
  --token <value>       Custom access token (auto-generated if empty) [AGYHUB_TOKEN]
  --hub-port <port>     Upstream agy --hub port (default 4400)       [AGYHUB_HUB_PORT]
  --listen <addr>       Local proxy addr (default 127.0.0.1:4401)    [AGYHUB_LISTEN]
  --serve-port <port>   Tailscale serve HTTPS port (default 18441)   [AGYHUB_SERVE_PORT]
  --public-url <url>    Public URL override (for --tunnel none)      [AGYHUB_PUBLIC_URL]
  --prewarm=true|false  0-RTT localhost boot RPC prewarming          [AGYHUB_PREWARM]
  --snapshot=true|false Instant last-frame DOM snapshot              [AGYHUB_SNAPSHOT]
`)
}

type commonFlags struct {
	tunnel    string
	auth      string
	token     string
	hubPort   int
	listen    string
	servePort int
	publicURL string
	agyBin    string
	stateDir  string
	prewarm   bool
	snapshot  bool
	set       map[string]bool
}

func bindCommonFlags(fs *flag.FlagSet) *commonFlags {
	cf := &commonFlags{set: map[string]bool{}}
	fs.StringVar(&cf.tunnel, "tunnel", "", "Tunnel provider: tailscale | cloudflare | none")
	fs.StringVar(&cf.auth, "auth", "", "Auth mode: token | none")
	fs.StringVar(&cf.token, "token", "", "Custom access token")
	fs.IntVar(&cf.hubPort, "hub-port", 0, "Upstream agy --hub port")
	fs.StringVar(&cf.listen, "listen", "", "Local proxy listen address")
	fs.IntVar(&cf.servePort, "serve-port", 0, "Tailscale serve HTTPS port")
	fs.StringVar(&cf.publicURL, "public-url", "", "Public URL override")
	fs.StringVar(&cf.agyBin, "agy-bin", "", "Path to agy binary")
	fs.StringVar(&cf.stateDir, "state-dir", "", "State directory (default ~/.agyhub)")
	fs.BoolVar(&cf.prewarm, "prewarm", true, "Enable 0-RTT boot RPC prewarming")
	fs.BoolVar(&cf.snapshot, "snapshot", true, "Enable instant last-frame DOM snapshot")
	return cf
}

func (cf *commonFlags) resolve(fs *flag.FlagSet) (config.Config, error) {
	fs.Visit(func(f *flag.Flag) { cf.set[f.Name] = true })
	var ov config.Overrides
	if cf.set["tunnel"] {
		ov.Tunnel = &cf.tunnel
	}
	if cf.set["auth"] {
		ov.Auth = &cf.auth
	}
	if cf.set["token"] {
		ov.Token = &cf.token
	}
	if cf.set["hub-port"] {
		ov.HubPort = &cf.hubPort
	}
	if cf.set["listen"] {
		ov.Listen = &cf.listen
	}
	if cf.set["serve-port"] {
		ov.ServePort = &cf.servePort
	}
	if cf.set["public-url"] {
		ov.PublicURL = &cf.publicURL
	}
	if cf.set["agy-bin"] {
		ov.AgyBin = &cf.agyBin
	}
	if cf.set["state-dir"] {
		ov.StateDir = &cf.stateDir
	}
	if cf.set["prewarm"] {
		ov.Prewarm = &cf.prewarm
	}
	if cf.set["snapshot"] {
		ov.Snapshot = &cf.snapshot
	}
	return config.Load(ov)
}

func cmdUp(args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	foreground := fs.Bool("foreground", false, "Run proxy in foreground (for launchd/debugging)")
	fs.BoolVar(foreground, "f", false, "Run proxy in foreground")
	noQR := fs.Bool("no-qr", false, "Do not print terminal QR code")
	saveCfg := fs.Bool("save", false, "Save resolved options to ~/.agyhub/config.json")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := cf.resolve(fs)
	if err != nil {
		return err
	}
	if *saveCfg {
		if err := cfg.Save(); err != nil {
			return err
		}
	}

	tok, err := cfg.EnsureToken()
	if err != nil {
		return err
	}

	if cfg.Tunnel == "cloudflare" && cfg.Auth == "none" {
		fmt.Fprintln(os.Stderr, "warning: --tunnel cloudflare exposes a public internet URL with --auth none; consider --auth token")
	}

	// 1. Ensure agy --hub is running
	agyBin, err := hub.FindAgyBin(cfg.AgyBin)
	if err != nil {
		return err
	}
	hubPID, hubOwned, err := hub.EnsureRunning(agyBin, cfg.HubPort, cfg.HubLog())
	if err != nil {
		return err
	}

	prev, _ := daemon.ReadState(cfg.StatePath())
	if prev != nil && prev.HubOwned && prev.HubPID == hubPID {
		hubOwned = true
	}

	cfgHash := daemon.ConfigHash(cfg, tok)

	// Foreground mode (used by launchd or debugging)
	if *foreground {
		tun, err := tunnel.New(cfg.Tunnel)
		if err != nil {
			return err
		}
		if prev != nil && prev.TunnelPID > 0 && prev.Tunnel == "cloudflare" {
			_ = (tunnel.Cloudflare{}).Stop(cfg, prev.TunnelPID)
		}
		if prev != nil && prev.ProxyPID > 0 && prev.ProxyPID != os.Getpid() {
			daemon.KillProcess(prev.ProxyPID)
		}
		srv, httpSrv := buildProxyServer(cfg, tok)
		go srv.WarmStaticCache(context.Background())

		lnErr := make(chan error, 1)
		go func() {
			lnErr <- httpSrv.ListenAndServe()
		}()

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && !daemon.ProxyHealthy(cfg.Listen) {
			select {
			case err := <-lnErr:
				return err
			default:
				time.Sleep(80 * time.Millisecond)
			}
		}

		res, err := tun.Start(cfg)
		if err != nil {
			_ = httpSrv.Close()
			return err
		}
		_ = daemon.WriteState(cfg.StatePath(), daemon.State{
			HubPID:     hubPID,
			HubOwned:   hubOwned,
			HubPort:    cfg.HubPort,
			ProxyPID:   os.Getpid(),
			Listen:     cfg.Listen,
			Tunnel:     cfg.Tunnel,
			TunnelPID:  res.PID,
			ServePort:  cfg.ServePort,
			Auth:       cfg.Auth,
			PublicURL:  res.PublicURL,
			ConfigHash: cfgHash,
			StartedAt:  time.Now().Unix(),
		})
		printUpSummary(cfg, res.PublicURL, tok, !*noQR)

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		select {
		case <-sigCh:
		case err := <-lnErr:
			if err != nil && err != http.ErrServerClosed {
				return err
			}
		}
		_ = tun.Stop(cfg, res.PID)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		return nil
	}

	// 2. Ensure background Go proxy is running with up-to-date config
	proxyPID := 0
	if prev != nil && prev.ProxyPID > 0 && hub.PIDAlive(prev.ProxyPID) &&
		prev.ConfigHash == cfgHash && daemon.ProxyHealthy(cfg.Listen) {
		proxyPID = prev.ProxyPID
	} else {
		if prev != nil && prev.ProxyPID > 0 {
			daemon.KillProcess(prev.ProxyPID)
		}
		proxyPID, err = daemon.StartProxyDetached(cfg, tok)
		if err != nil {
			return err
		}
	}

	// 3. Ensure tunnel is active (stop stale tunnel if switching mode)
	if prev != nil && prev.Tunnel != "" && (prev.Tunnel != cfg.Tunnel || prev.ServePort != cfg.ServePort) {
		if oldTun, err := tunnel.New(prev.Tunnel); err == nil {
			oldCfg := cfg
			if prev.ServePort > 0 {
				oldCfg.ServePort = prev.ServePort
			}
			_ = oldTun.Stop(oldCfg, prev.TunnelPID)
		}
	}

	var tunRes tunnel.Result
	if prev != nil && prev.Tunnel == cfg.Tunnel && cfg.Tunnel == "cloudflare" &&
		prev.TunnelPID > 0 && hub.PIDAlive(prev.TunnelPID) && prev.PublicURL != "" && prev.Listen == cfg.Listen {
		tunRes = tunnel.Result{Kind: "cloudflare", PublicURL: prev.PublicURL, PID: prev.TunnelPID}
	} else {
		if prev != nil && prev.Tunnel == "cloudflare" && prev.TunnelPID > 0 {
			_ = (tunnel.Cloudflare{}).Stop(cfg, prev.TunnelPID)
		}
		tun, err := tunnel.New(cfg.Tunnel)
		if err != nil {
			return err
		}
		tunRes, err = tun.Start(cfg)
		if err != nil {
			return err
		}
	}

	st := daemon.State{
		HubPID:     hubPID,
		HubOwned:   hubOwned,
		HubPort:    cfg.HubPort,
		ProxyPID:   proxyPID,
		Listen:     cfg.Listen,
		Tunnel:     cfg.Tunnel,
		TunnelPID:  tunRes.PID,
		ServePort:  cfg.ServePort,
		Auth:       cfg.Auth,
		PublicURL:  tunRes.PublicURL,
		ConfigHash: cfgHash,
		StartedAt:  time.Now().Unix(),
	}
	if err := daemon.WriteState(cfg.StatePath(), st); err != nil {
		return err
	}

	printUpSummary(cfg, tunRes.PublicURL, tok, !*noQR)
	return nil
}

func printUpSummary(cfg config.Config, pubURL, tok string, showQR bool) {
	guard := auth.NewGuard(cfg.Auth, tok)
	pairURL := guard.PairURL(pubURL)

	fmt.Printf("agyhub ready\n")
	fmt.Printf("  url:    %s\n", pubURL)
	if guard.Enabled() {
		fmt.Printf("  pair:   %s\n", pairURL)
	}
	fmt.Printf("  tunnel: %s  auth: %s  hub: 127.0.0.1:%d -> %s\n",
		cfg.Tunnel, cfg.Auth, cfg.HubPort, cfg.Listen)

	if showQR {
		if rendered, err := qr.RenderHalfBlock(pairURL); err == nil {
			fmt.Println()
			fmt.Print(rendered)
			fmt.Println("  Scan with iPhone Camera -> Share -> Add to Home Screen")
		}
	}
}

func cmdDown(args []string) error {
	fs := flag.NewFlagSet("down", flag.ContinueOnError)
	all := fs.Bool("all", false, "Also stop agy --hub even if it was started outside agyhub")
	stateDir := fs.String("state-dir", "", "State directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var ov config.Overrides
	if *stateDir != "" {
		ov.StateDir = stateDir
	}
	cfg, err := config.Load(ov)
	if err != nil {
		return err
	}

	st, _ := daemon.ReadState(cfg.StatePath())
	if st != nil {
		if tun, err := tunnel.New(st.Tunnel); err == nil {
			tCfg := cfg
			if st.ServePort > 0 {
				tCfg.ServePort = st.ServePort
			}
			_ = tun.Stop(tCfg, st.TunnelPID)
		}
		if st.ProxyPID > 0 {
			daemon.KillProcess(st.ProxyPID)
		}
		if st.HubPID > 0 && (st.HubOwned || *all) {
			daemon.KillProcess(st.HubPID)
		}
	} else {
		// Best-effort tailscale cleanup if state was missing.
		if cfg.Tunnel == "tailscale" {
			_ = (tunnel.Tailscale{}).Stop(cfg, 0)
		}
	}

	if *all {
		tp := hub.NewTokenProvider(cfg.HubPort)
		if d := tp.Discovery(); d != nil && d.PID > 0 {
			daemon.KillProcess(d.PID)
		}
	}

	daemon.RemoveState(cfg.StatePath())
	fmt.Println("agyhub stopped")
	return nil
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "Print status as JSON")
	stateDir := fs.String("state-dir", "", "State directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var ov config.Overrides
	if *stateDir != "" {
		ov.StateDir = stateDir
	}
	cfg, err := config.Load(ov)
	if err != nil {
		return err
	}

	st, _ := daemon.ReadState(cfg.StatePath())
	listen := cfg.Listen
	hubPort := cfg.HubPort
	if st != nil {
		if st.Listen != "" {
			listen = st.Listen
		}
		if st.HubPort > 0 {
			hubPort = st.HubPort
		}
	}

	hubUp := hub.HTTPAlive(hubPort)
	health, healthErr := daemon.FetchHealth(listen)
	proxyUp := healthErr == nil && health != nil && health.OK

	if *jsonOut {
		out := map[string]any{
			"hub_up":            hubUp,
			"proxy_up":          proxyUp,
			"state":             st,
			"health":            health,
			"service_installed": daemon.ServiceInstalled(),
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	hubPID := 0
	if d := hub.NewTokenProvider(hubPort).Discovery(); d != nil {
		hubPID = d.PID
	}
	fmt.Printf("hub:     %s (127.0.0.1:%d, pid=%d)\n", onOff(hubUp), hubPort, hubPID)
	if proxyUp {
		fmt.Printf("proxy:   running (%s, prewarm_rpcs=%d)\n", listen, health.PrewarmCount)
	} else {
		fmt.Printf("proxy:   stopped (%s)\n", listen)
	}
	if st != nil {
		fmt.Printf("tunnel:  %s\n", st.Tunnel)
		fmt.Printf("auth:    %s\n", st.Auth)
		fmt.Printf("url:     %s\n", st.PublicURL)
	} else {
		fmt.Printf("tunnel:  %s (configured)\n", cfg.Tunnel)
		fmt.Printf("auth:    %s (configured)\n", cfg.Auth)
	}
	if daemon.ServiceInstalled() {
		fmt.Printf("service: installed (%s)\n", daemon.ServiceLocation())
	}
	return nil
}

func cmdURL(args []string) error {
	fs := flag.NewFlagSet("url", flag.ContinueOnError)
	pair := fs.Bool("pair", false, "Include pairing token query parameter")
	stateDir := fs.String("state-dir", "", "State directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var ov config.Overrides
	if *stateDir != "" {
		ov.StateDir = stateDir
	}
	cfg, err := config.Load(ov)
	if err != nil {
		return err
	}
	st, err := daemon.ReadState(cfg.StatePath())
	if err != nil || st.PublicURL == "" {
		return fmt.Errorf("agyhub is not running; start it with: agyhub up")
	}
	if *pair && st.Auth == "token" {
		tok, err := cfg.EnsureToken()
		if err != nil {
			return err
		}
		fmt.Println(auth.NewGuard("token", tok).PairURL(st.PublicURL))
		return nil
	}
	fmt.Println(st.PublicURL)
	return nil
}

func cmdQR(args []string) error {
	fs := flag.NewFlagSet("qr", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "Encode base URL without pairing token")
	stateDir := fs.String("state-dir", "", "State directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var ov config.Overrides
	if *stateDir != "" {
		ov.StateDir = stateDir
	}
	cfg, err := config.Load(ov)
	if err != nil {
		return err
	}
	st, err := daemon.ReadState(cfg.StatePath())
	if err != nil || st.PublicURL == "" {
		return fmt.Errorf("agyhub is not running; start it with: agyhub up")
	}
	target := st.PublicURL
	if !*plain && st.Auth == "token" {
		tok, err := cfg.EnsureToken()
		if err != nil {
			return err
		}
		target = auth.NewGuard("token", tok).PairURL(st.PublicURL)
	}
	rendered, err := qr.RenderHalfBlock(target)
	if err != nil {
		return err
	}
	fmt.Println(target)
	fmt.Println()
	fmt.Print(rendered)
	return nil
}

func cmdToken(args []string) error {
	sub := "show"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}
	cfg, err := config.Load(config.Overrides{})
	if err != nil {
		return err
	}
	switch sub {
	case "show":
		tok, err := cfg.EnsureToken()
		if err != nil {
			return err
		}
		if tok == "" {
			fmt.Println("(auth=none; no token active)")
			return nil
		}
		fmt.Println(tok)
		return nil
	case "rotate":
		tok, err := cfg.RotateToken()
		if err != nil {
			return err
		}
		fmt.Printf("rotated token: %s\n", tok)
		if st, err := daemon.ReadState(cfg.StatePath()); err == nil && st.ProxyPID > 0 && hub.PIDAlive(st.ProxyPID) {
			fmt.Println("restarting proxy to apply new token...")
			return cmdUp([]string{"--no-qr"})
		}
		return nil
	case "set":
		if len(args) < 1 {
			return fmt.Errorf("usage: agyhub token set <token>")
		}
		if err := cfg.SetToken(args[0]); err != nil {
			return err
		}
		fmt.Println("token updated")
		if st, err := daemon.ReadState(cfg.StatePath()); err == nil && st.ProxyPID > 0 && hub.PIDAlive(st.ProxyPID) {
			fmt.Println("restarting proxy to apply new token...")
			return cmdUp([]string{"--no-qr"})
		}
		return nil
	default:
		return fmt.Errorf("unknown token subcommand %q (expected: show | rotate | set)", sub)
	}
}

func cmdConfig(args []string) error {
	sub := "show"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := cf.resolve(fs)
	if err != nil {
		return err
	}
	switch sub {
	case "show":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(cfg)
	case "save":
		if err := cfg.Save(); err != nil {
			return err
		}
		fmt.Printf("saved config to %s\n", cfg.ConfigPath())
		return nil
	case "reset":
		_ = os.Remove(cfg.ConfigPath())
		fmt.Printf("removed %s\n", cfg.ConfigPath())
		return nil
	default:
		return fmt.Errorf("unknown config subcommand %q (expected: show | save | reset)", sub)
	}
}

func cmdService(args []string) error {
	sub := "status"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("service", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := cf.resolve(fs)
	if err != nil {
		return err
	}
	switch sub {
	case "install":
		if _, err := cfg.EnsureToken(); err != nil {
			return err
		}
		loc, err := daemon.InstallService(cfg)
		if err != nil {
			return err
		}
		fmt.Printf("installed service: %s\n", loc)
		return nil
	case "uninstall":
		if err := daemon.UninstallService(); err != nil {
			return err
		}
		fmt.Println("uninstalled service")
		return nil
	case "status":
		if daemon.ServiceInstalled() {
			fmt.Printf("installed (%s)\n", daemon.ServiceLocation())
		} else {
			fmt.Println("not installed")
		}
		return nil
	default:
		return fmt.Errorf("unknown service subcommand %q (expected: install | uninstall | status)", sub)
	}
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("_serve", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := cf.resolve(fs)
	if err != nil {
		return err
	}
	tok, err := cfg.EnsureToken()
	if err != nil {
		return err
	}

	srv, httpSrv := buildProxyServer(cfg, tok)
	warmCtx, warmCancel := context.WithCancel(context.Background())
	defer warmCancel()
	go srv.WarmStaticCache(warmCtx)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		warmCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}()

	err = httpSrv.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func buildProxyServer(cfg config.Config, tok string) (*proxy.Server, *http.Server) {
	tokens := hub.NewTokenProvider(cfg.HubPort)
	guard := auth.NewGuard(cfg.Auth, tok)
	assets := pwa.NewAssets()
	prewarmer := proxy.NewPrewarmer(cfg.Prewarm, cfg.HubPort, cfg.PrewarmPath(), tokens)
	srv := proxy.NewServer(proxy.Options{
		HubPort:   cfg.HubPort,
		Tokens:    tokens,
		Guard:     guard,
		Assets:    assets,
		Prewarmer: prewarmer,
		Prewarm:   cfg.Prewarm,
		Snapshot:  cfg.Snapshot,
	})
	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
	}
	return srv, httpSrv
}

func onOff(b bool) string {
	if b {
		return "running"
	}
	return "stopped"
}
