package bootstrap

import (
	"strings"
	"testing"
)

func sampleISOOptions() ISOOptions {
	return ISOOptions{
		ServerURL: "http://10.0.0.1:8080",
		Token:     "secret",
		MAC:       "aa:bb:cc:dd:ee:ff",
		Iface:     "eth1",
		VLAN:      100,
		Address:   "10.0.0.5/24",
		Gateway:   "10.0.0.1",
		DNS:       []string{"10.0.0.1", "8.8.8.8"},
	}
}

func TestISOKernelArgsStatic(t *testing.T) {
	got := isoKernelArgs(sampleISOOptions())
	for _, want := range []string{
		"boot=casper",
		"autoinstall",
		"rackauto_url=http://10.0.0.1:8080",
		"rackauto_token=secret",
		"rackauto_mac=aa:bb:cc:dd:ee:ff",
		"rackauto_iface=eth1",
		"rackauto_vlan=100",
		"rackauto_ip=10.0.0.5/24",
		"rackauto_gw=10.0.0.1",
		"rackauto_dns=10.0.0.1,8.8.8.8",
		"rackauto_dhcp=0",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("kernel args missing %q: %s", want, got)
		}
	}
	if strings.Contains(got, "rackauto_dhcp=1") {
		t.Fatalf("static config must not force DHCP: %s", got)
	}
}

func TestISOKernelArgsDHCP(t *testing.T) {
	o := sampleISOOptions()
	o.Address = ""
	o.Gateway = ""
	o.DNS = nil
	o.DHCP = true
	got := isoKernelArgs(o)
	if strings.Contains(got, "rackauto_ip=") {
		t.Fatalf("DHCP config must not carry a static address: %s", got)
	}
	if strings.Contains(got, "rackauto_dhcp=") {
		t.Fatalf("DHCP is the default; no override expected: %s", got)
	}
}

func TestISOGRUBConfigFallback(t *testing.T) {
	got := isoGRUBConfig(sampleISOOptions())
	if !strings.Contains(got, "linux /casper/vmlinuz") {
		t.Fatalf("grub config must boot /casper/vmlinuz: %s", got)
	}
	if strings.Count(got, "rackauto_iface=") != 1 {
		t.Fatalf("only the configured entry should pin a NIC: %s", got)
	}
	if strings.Count(got, "rackauto_vlan=") != 1 {
		t.Fatalf("only the configured entry should pin a VLAN: %s", got)
	}
	if !strings.Contains(got, "--id rackauto-dhcp") {
		t.Fatalf("missing DHCP fallback entry: %s", got)
	}
}

func TestISOGRUBConfigNoNetwork(t *testing.T) {
	got := isoGRUBConfig(ISOOptions{ServerURL: "http://10.0.0.1:8080", DHCP: true})
	if strings.Contains(got, "rackauto-dhcp") {
		t.Fatalf("no fallback entry without custom network config: %s", got)
	}
}

func TestISOISOLINUXConfig(t *testing.T) {
	got := isoISOLINUXConfig(sampleISOOptions())
	for _, want := range []string{
		"DEFAULT rackauto",
		"KERNEL /casper/vmlinuz",
		"APPEND initrd=/casper/initrd",
		"rackauto_vlan=100",
		"LABEL rackauto-dhcp",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("isolinux config missing %q: %s", want, got)
		}
	}
}

func TestValidateISOArg(t *testing.T) {
	for _, bad := range []string{"a b", "a\nb", "a\"b", "a'b", "a$(id)", "a`id`"} {
		if err := validateISOArg("x", bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
	for _, ok := range []string{"", "http://10.0.0.1:8080", "aa:bb:cc:dd:ee:ff", "10.0.0.5/24"} {
		if err := validateISOArg("x", ok); err != nil {
			t.Fatalf("expected %q to be accepted: %v", ok, err)
		}
	}
}

func TestKeepRAMOSISOFiles(t *testing.T) {
	keep := []string{"boot/grub/efi.img", "boot/isolinux/isolinux.bin", "casper/foo.squashfs", "casper/vmlinuz", "casper/initrd", ".disk/info"}
	for _, p := range keep {
		if !keepRAMOSISOFiles(p) {
			t.Fatalf("expected %s to be kept", p)
		}
	}
	drop := []string{"pool/main/x.deb", "casper/README", "md5sum.txt"}
	for _, p := range drop {
		if keepRAMOSISOFiles(p) {
			t.Fatalf("expected %s to be dropped", p)
		}
	}
}

func TestISOArchDir(t *testing.T) {
	for in, want := range map[string]string{"": "x86_64", "amd64": "x86_64", "x86_64": "x86_64", "arm64": "aarch64", "aarch64": "aarch64"} {
		got, err := isoArchDir(in)
		if err != nil || got != want {
			t.Fatalf("isoArchDir(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := isoArchDir("mips"); err == nil {
		t.Fatal("expected unsupported arch to fail")
	}
}

func TestCasperBottomScriptNetworkSupport(t *testing.T) {
	body := casperBottomScript()
	for _, want := range []string{
		"rackauto_iface=",
		"rackauto_iface_mac=",
		"rackauto_vlan=",
		"rackauto_ip=",
		"rackauto_gw=",
		"rackauto_dns=",
		"rackauto_dhcp=",
		"netplan apply",
		"99-rackauto-boot.yaml",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("initrd boot script missing %q", want)
		}
	}
}
