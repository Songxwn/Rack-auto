package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Songxwn/Rack-auto/internal/bootstrap"
	"github.com/Songxwn/Rack-auto/internal/config"
	"github.com/Songxwn/Rack-auto/internal/logging"
	"github.com/Songxwn/Rack-auto/internal/netboot"
	"github.com/Songxwn/Rack-auto/internal/server"
	"github.com/Songxwn/Rack-auto/internal/store"
	"github.com/Songxwn/Rack-auto/internal/winpecurl"
)

var Version = "dev"

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("rackauto ")
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "bootstrap":
			os.Exit(runBootstrap(os.Args[2:]))
		case "iso":
			os.Exit(runISO(os.Args[2:]))
		case "version", "-version", "--version":
			fmt.Println("rackauto", Version)
			return
		case "help", "-h", "--help":
			usage()
			return
		}
	}

	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", env("RACKAUTO_CONFIG", "configs/rackauto.yaml"), "config file path")
	listen := fs.String("listen", "", "HTTP listen address")
	publicURL := fs.String("public-url", "", "public URL")
	dataDir := fs.String("data-dir", "", "data directory")
	_ = fs.Parse(filterServeArgs(os.Args[1:]))

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatal(err)
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	if *publicURL != "" {
		cfg.PublicURL = *publicURL
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	}
	if err := logging.Setup(cfg.Logging); err != nil {
		log.Printf("logging: %v", err)
	} else {
		defer logging.Close()
	}
	if err := cfg.EnsureDirs(); err != nil {
		logging.Fatalf("%v", err)
	}
	if err := bootstrap.CheckRAMOS(cfg); err != nil {
		logging.Warnf("%v", err)
	}
	if err := bootstrap.InstallIPXE(cfg.TFTPDir()); err != nil {
		logging.Warnf("install bundled iPXE: %v", err)
	}
	if err := winpecurl.Install(cfg); err != nil {
		logging.Warnf("WinPE curl.exe: %v", err)
	} else if p := winpecurl.Path(cfg); p != "" {
		logging.Infof("WinPE curl.exe %s", p)
	}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		logging.Fatalf("%v", err)
	}
	defer st.Close()
	applyStoredLogging(st)
	if cfg.APIToken != "" {
		_ = st.SetSetting("api_token", cfg.APIToken)
	}
	if cfg.PublicURL != "" {
		if st.Setting("public_url", "") == "" {
			_ = st.SetSetting("public_url", cfg.PublicURL)
		}
	}

	nb := netboot.New(cfg, st)
	if err := nb.StartTFTP(); err != nil {
		logging.Warnf("TFTP start failed (needs privileged port 69): %v", err)
	} else {
		logging.Infof("TFTP %s dir %s", cfg.TFTPListen, cfg.TFTPDir())
	}
	if err := nb.StartDHCP(); err != nil {
		logging.Errorf("DHCP start failed: %v", err)
	} else if nb.CurrentDHCP().Enabled {
		st := nb.DHCPStatus()
		logging.Infof("DHCP iface %s listen %s", st.Interface, st.Listen)
	}

	srv := server.New(cfg, st, nb)
	srv.Version = Version
	httpSrv := &http.Server{Addr: cfg.Listen, Handler: srv.Handler(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		logging.Infof("console http://%s  version %s", displayAddr(cfg.Listen), Version)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logging.Errorf("http server: %v", err)
		}
	}()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	<-ch
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	nb.CloseDHCP()
	_ = httpSrv.Shutdown(ctx)
}

func runBootstrap(args []string) int {
	fs := flag.NewFlagSet("bootstrap", flag.ExitOnError)
	cfgPath := fs.String("config", env("RACKAUTO_CONFIG", "configs/rackauto.yaml"), "config file")
	dataDir := fs.String("data-dir", "", "data directory")
	offline := fs.Bool("offline", false, "offline: bundled iPXE and cached Ubuntu RAMOS only")
	_ = fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Println(err)
		return 1
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	}
	if err := bootstrap.Run(cfg, ".", *offline); err != nil {
		log.Println(err)
		return 1
	}
	return 0
}

func runISO(args []string) int {
	fs := flag.NewFlagSet("iso", flag.ExitOnError)
	cfgPath := fs.String("config", env("RACKAUTO_CONFIG", "configs/rackauto.yaml"), "config file")
	dataDir := fs.String("data-dir", "", "data directory")
	out := fs.String("out", "", "output ISO path (default rackauto-ramos-<arch>.iso)")
	server := fs.String("server", "", "control-plane URL reachable from the machine (default public_url)")
	token := fs.String("token", "", "API token baked into the ISO (default api_token)")
	arch := fs.String("arch", "x86_64", "x86_64 or aarch64")
	mac := fs.String("mac", "", "target MAC (optional; otherwise the selected NIC MAC is used)")
	iface := fs.String("iface", "", "boot NIC name, e.g. eth0 / enp1s0")
	ifaceMAC := fs.String("iface-mac", "", "boot NIC MAC (alternative to -iface)")
	vlan := fs.Int("vlan", 0, "802.1Q VLAN ID on the boot NIC (1-4094)")
	ip := fs.String("ip", "", "static address in CIDR, e.g. 10.0.0.5/24 (empty = DHCP)")
	gw := fs.String("gw", "", "default gateway for a static address")
	dns := fs.String("dns", "", "DNS servers, comma separated, e.g. 10.0.0.1,8.8.8.8")
	dhcp := fs.Bool("dhcp", false, "force DHCP even when -ip is set")
	label := fs.String("label", "RACKAUTO", "ISO volume label")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Println(err)
		return 1
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	}
	if *server == "" {
		*server = cfg.PublicURL
	}
	if *token == "" {
		*token = cfg.APIToken
	}
	if err := cfg.EnsureDirs(); err != nil {
		log.Println(err)
		return 1
	}
	opts := bootstrap.ISOOptions{
		Arch:        *arch,
		Out:         *out,
		ServerURL:   *server,
		Token:       *token,
		MAC:         *mac,
		Iface:       *iface,
		IfaceMAC:    *ifaceMAC,
		VLAN:        *vlan,
		Address:     *ip,
		Gateway:     *gw,
		DNS:         splitDNS(*dns),
		DHCP:        *dhcp,
		VolumeLabel: *label,
	}
	path, err := bootstrap.BuildISO(cfg, opts)
	if err != nil {
		log.Println(err)
		return 1
	}
	fmt.Println("ISO ready:", path)
	return 0
}

func splitDNS(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func usage() {
	fmt.Fprintf(os.Stderr, `Rack-auto %s - bare-metal iPXE provisioner

Usage:
  rackauto serve [flags]      start control plane (HTTP / TFTP / optional DHCP)
  rackauto bootstrap [flags]  install local iPXE, cache Ubuntu RAMOS, build agent
  rackauto iso [flags]        build a BIOS+UEFI bootable RAMOS ISO (no PXE needed)
  rackauto version

Flags:
  -config string       config file (default configs/rackauto.yaml)
  -listen string       HTTP listen address
  -public-url string   URL machines can reach
  -data-dir string     data directory
  -offline             bootstrap without Internet (need cached Ubuntu live-server)

ISO flags:
  -out string          output ISO (default rackauto-ramos-<arch>.iso)
  -server string       control-plane URL baked into the ISO
  -token string        API token baked into the ISO
  -arch string         x86_64 or aarch64 (default x86_64)
  -iface string        boot NIC name, e.g. eth0
  -iface-mac string    boot NIC MAC instead of a name
  -vlan int            802.1Q VLAN on the boot NIC (1-4094)
  -ip string           static CIDR, e.g. 10.0.0.5/24 (empty = DHCP)
  -gw string           default gateway for -ip
  -dns string          comma-separated DNS servers
  -dhcp                force DHCP even when -ip is set
`, Version)
}

func applyStoredLogging(st *store.Store) {
	raw := strings.TrimSpace(st.Setting("logging_config", ""))
	if raw == "" {
		return
	}
	var lc config.Logging
	if err := json.Unmarshal([]byte(raw), &lc); err != nil {
		logging.Warnf("stored logging config: %v", err)
		return
	}
	lc.Normalize()
	if err := logging.Setup(lc); err != nil {
		logging.Warnf("stored logging config: %v", err)
	}
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func filterServeArgs(args []string) []string {
	if len(args) > 0 && args[0] == "serve" {
		return args[1:]
	}
	return args
}

func displayAddr(listen string) string {
	if len(listen) > 0 && listen[0] == ':' {
		return "127.0.0.1" + listen
	}
	return listen
}
