package esxi

import (
	"strings"
	"testing"
)

func TestBootConfig(t *testing.T) {
	orig := `bootstate=0
title=Loading ESXi installer
timeout=5
kernel=./b.b00
kernelopt=runweasel cdromBoot
modules=./jumpstrt.gz --- ./useropts.gz --- ./k.b00 --- ./vmx.v00
prefix=/old
build=12345
updated=0
`
	got := BootConfig(orig, "http://10.0.0.1:8080/esxi/job1/files/", "http://10.0.0.1:8080/esxi/job1/ks.cfg")
	for _, want := range []string{
		"prefix=http://10.0.0.1:8080/esxi/job1/files/",
		"kernelopt=runweasel ks=http://10.0.0.1:8080/esxi/job1/ks.cfg",
		"kernel=b.b00",
		"modules=jumpstrt.gz --- useropts.gz --- k.b00 --- vmx.v00",
		"title=Loading ESXi installer",
		"build=12345",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("boot.cfg missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "cdromBoot") || strings.Contains(got, "/old") || strings.Contains(got, "./") {
		t.Fatalf("boot.cfg kept stale paths:\n%s", got)
	}
}

func TestBootConfigAddsMissingLines(t *testing.T) {
	got := BootConfig("title=ESXi\nkernel=./b.b00\nmodules=./a.v00\n", "http://h/files", "http://h/ks.cfg")
	if !strings.Contains(got, "prefix=http://h/files/") {
		t.Fatalf("prefix not added: %s", got)
	}
	if !strings.Contains(got, "kernelopt=runweasel ks=http://h/ks.cfg") {
		t.Fatalf("kernelopt not added: %s", got)
	}
}

func TestKickstartDHCP(t *testing.T) {
	ks := Kickstart(KickstartOptions{
		RootPasswordHash: "$6$salt$hash",
		Hostname:         "esxi-01.example.com",
		NIC:              "vmnic1",
		DoneURL:          "http://10.0.0.1:8080/api/v1/esxi/done?job=job1&token=abc",
		EnableSSH:        true,
	})
	for _, want := range []string{
		"vmaccepteula",
		"rootpw --iscrypted $6$salt$hash",
		"install --firstdisk --overwritevmfs",
		"network --bootproto=dhcp --device=vmnic1 --hostname=esxi-01.example.com",
		"reboot",
		"%post --interpreter=busybox",
		"http://10.0.0.1:8080/api/v1/esxi/done?job=job1&token=abc",
		"%firstboot --interpreter=busybox",
	} {
		if !strings.Contains(ks, want) {
			t.Fatalf("kickstart missing %q:\n%s", want, ks)
		}
	}
	if strings.Contains(ks, "serialnum") || strings.Contains(ks, "--vlanid") {
		t.Fatalf("unexpected optional lines:\n%s", ks)
	}
}

func TestKickstartStaticAndOptions(t *testing.T) {
	ks := Kickstart(KickstartOptions{
		RootPasswordHash: "$6$x",
		Hostname:         "esxi-02",
		Address:          "10.0.0.25/24",
		Gateway:          "10.0.0.1",
		DNS:              []string{"10.0.0.1", "8.8.8.8"},
		VLANID:           100,
		DiskID:           "naa.6001405abcdef",
		LicenseKey:       "AAAAA-BBBBB-CCCCC-DDDDD-EEEEE",
	})
	for _, want := range []string{
		"network --bootproto=static --ip=10.0.0.25 --netmask=255.255.255.0 --gateway=10.0.0.1 --nameserver=10.0.0.1,8.8.8.8 --device=vmnic0 --vlanid=100 --hostname=esxi-02",
		"install --disk=naa.6001405abcdef --overwritevmfs",
		"serialnum --esx=AAAAA-BBBBB-CCCCC-DDDDD-EEEEE",
	} {
		if !strings.Contains(ks, want) {
			t.Fatalf("kickstart missing %q:\n%s", want, ks)
		}
	}
	if strings.Contains(ks, "%post") || strings.Contains(ks, "%firstboot") {
		t.Fatalf("optional sections should be absent:\n%s", ks)
	}
}

func TestValidateRootPassword(t *testing.T) {
	if err := ValidateRootPassword("short"); err == nil {
		t.Fatal("short password must be rejected")
	}
	if err := ValidateRootPassword("Vmware123!"); err != nil {
		t.Fatal(err)
	}
}

func TestSanitizeHostname(t *testing.T) {
	for in, want := range map[string]string{
		"node 01":          "node-01",
		"Node.Example.COM": "node.example.com",
		"":                 "esxi",
		"---":              "esxi",
	} {
		if got := SanitizeHostname(in); got != want {
			t.Fatalf("SanitizeHostname(%q)=%q want %q", in, got, want)
		}
	}
}

func TestValidateDiskAndLicense(t *testing.T) {
	if err := ValidateDiskID("naa.6001405abcdef"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDiskID("naa.1\nreboot"); err == nil {
		t.Fatal("newline in disk id must be rejected")
	}
	if err := ValidateLicenseKey("AAAAA-BBBBB-CCCCC-DDDDD-EEEEE"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateLicenseKey("bad key"); err == nil {
		t.Fatal("space in license key must be rejected")
	}
	if err := ValidateNIC("vmnic12"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateNIC("vmnic0\nreboot"); err == nil {
		t.Fatal("newline in NIC must be rejected")
	}
}

func TestNetmask(t *testing.T) {
	if got := Netmask("10.0.0.5/24"); got != "255.255.255.0" {
		t.Fatalf("netmask = %q", got)
	}
	if got := Netmask("10.0.0.5/16"); got != "255.255.0.0" {
		t.Fatalf("netmask = %q", got)
	}
}