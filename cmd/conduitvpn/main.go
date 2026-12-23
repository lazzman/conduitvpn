// ConduitVPN — VPNGate 代理网关管理器（Go 重写版）。
// 守护进程：inbound（多协议多端口入站）+ manager（多路由组隧道监督）+ webui（管理后台）。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"conduitvpn/internal/config"
	"conduitvpn/internal/inbound"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/manager"
	"conduitvpn/internal/netfix"
	"conduitvpn/internal/state"
	"conduitvpn/internal/tunnel"
	"conduitvpn/internal/webui"
)

func main() {
	os.Exit(run())
}

func run() int {
	demo := flag.Bool("demo", false, "start the interactive Web UI demo without VPN or proxy services")
	dataDir := flag.String("data-dir", "", "state directory (overrides CONDUIT_DATA_DIR)")
	flag.Parse()

	cfg := config.Load()
	if *demo {
		cfg.Demo = true
		cfg.DataDir = config.DemoDataDir()
	}
	if dir := strings.TrimSpace(*dataDir); dir != "" {
		cfg.DataDir = dir
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		return 2
	}
	logx.Init(cfg.LogLevel)

	if err := state.SecureDir(cfg.DataDir); err != nil {
		logx.Error("cannot secure data dir", "dir", cfg.DataDir, "err", err)
		return 1
	}
	if !cfg.Demo && cfg.NetworkMode == "host" {
		if created, err := state.EnsureStartupTemplate(cfg.DataDir); err != nil {
			logx.Error("cannot create startup template", "dir", cfg.DataDir, "err", err)
			return 1
		} else if created {
			logx.Info("host startup template created", "path", cfg.DataDir+"/conduitvpn.env.example")
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store := state.NewStore(cfg.DataDir)

	// Demo credentials are explicit, while production requires configured
	// credentials on first boot and migrates existing legacy files in place.
	var err error
	demoUser, demoPass := "", ""
	if *demo {
		demoUser, demoPass = demoCredential("UI_USER", "admin"), demoCredential("UI_PASSWORD", "demo")
		err = store.EnsureAuthConfigured(demoUser, demoPass, true)
	} else {
		err = store.EnsureAuthConfigured(cfg.UIUser, cfg.UIPassword, false)
	}
	if err != nil {
		logx.Error("webui auth init failed", "err", err)
		return 1
	}

	var m *manager.Manager
	var inbounds *inbound.Manager
	if *demo {
		m = manager.NewDemo(cfg)
		inbounds = inbound.New(cfg, store, m)
		m.SetGroupInUseFunc(inbounds.HasBoundGroup)
	} else {
		if v, err := tunnel.Version(); err != nil {
			logx.Error("openvpn unavailable", "err", err)
			return 1
		} else {
			logx.Info("openvpn found", "version", v)
		}

		m = manager.New(cfg)
		if err := m.LoadErr(); err != nil {
			logx.Error("route group startup failed", "err", err)
			return 1
		}
		inbounds = inbound.New(cfg, store, m)
		m.SetGroupInUseFunc(inbounds.HasBoundGroup)

		// Arm kernel-level fail-closed policy rules before opening any external
		// proxy listeners so marked sing-box sockets cannot leak over eth0 while
		// tunnels are still initializing. Abort startup if fail-closed protection
		// cannot be verified.
		if err := m.ArmFailClosed(); err != nil {
			logx.Error("fail-closed egress policy setup failed", "err", err)
			return 1
		}
		// Guarantee any armed kernel fail-closed policies are cleaned up even
		// if inbound startup, Web UI startup, or Manager.Run fails early.
		defer m.DestroyPolicies()

		if cfg.NetworkMode == "container" {
			// Preserve netfix reply-routing rules for container deployments.
			tcpPorts := []string{fmt.Sprint(cfg.UIPort)}
			udpPorts := []string{}
			for _, sum := range inbounds.Summaries() {
				if sum.Protocol == inbound.ProtoHysteria2 {
					udpPorts = append(udpPorts, fmt.Sprint(sum.Port))
				} else {
					tcpPorts = append(tcpPorts, fmt.Sprint(sum.Port))
				}
			}
			if err := netfix.Apply(tcpPorts, udpPorts); err != nil {
				logx.Warn("netfix skipped", "err", err)
			} else {
				logx.Info("netfix applied", "tcp", strings.Join(tcpPorts, ","), "udp", strings.Join(udpPorts, ","))
			}
		}

		if err := inbounds.Start(ctx); err != nil {
			logx.Error("inbound startup failed", "err", err)
			_ = inbounds.Close()
			return 1
		}
	}

	ui := webui.New(cfg, store, m)
	ui.SetInbounds(inbounds)
	if err := ui.Start(); err != nil {
		logx.Error("webui start failed", "err", err)
		if inbounds != nil {
			_ = inbounds.Close()
		}
		return 1
	}

	// Ensure Web UI and all proxy inbounds (including sing-box) stop BEFORE
	// Manager.Run destroys kernel fail-closed policy rules on shutdown, while
	// still guaranteeing cleanup on any early return path.
	var closeOnce sync.Once
	stopFrontend := func() {
		closeOnce.Do(func() {
			_ = ui.Close()
			if inbounds != nil {
				_ = inbounds.Close()
			}
		})
	}
	defer stopFrontend()
	m.SetBeforeDestroyFunc(stopFrontend)
	scheme := "http"
	if cfg.UITLSCert != "" {
		scheme = "https"
	}
	logx.Info("webui listening", "addr", ui.Addr().String(), "scheme", scheme, "path", "/"+ui.SecretPath()+"/", "auth", "login required")

	if *demo {
		logx.Info("conduitvpn demo starting", "data_dir", cfg.DataDir, "username", demoUser, "password", demoPass)
		<-ctx.Done()
		logx.Info("conduitvpn demo stopped")
		return 0
	}

	logx.Info("conduitvpn starting", "data_dir", cfg.DataDir, "network_mode", cfg.NetworkMode)
	if err := m.Run(ctx); err != nil && ctx.Err() == nil {
		logx.Error("manager exited", "err", err)
		return 1
	}
	logx.Info("conduitvpn stopped")
	return 0
}

func demoCredential(env, fallback string) string {
	if value := os.Getenv(env); value != "" {
		return value
	}
	return fallback
}
