// Package esxi builds the boot.cfg and kickstart payloads used to install
// VMware ESXi from an uploaded installer ISO over the network.
package esxi

import (
	"fmt"
	"net"
	"regexp"
	"strings"
)

// KickstartOptions describes one unattended ESXi installation.
type KickstartOptions struct {
	RootPasswordHash string
	Hostname         string
	// NIC is the ESXi device name (vmnic0, vmnic1...). Empty falls back to vmnic0.
	NIC string
	// Address is the static CIDR (10.0.0.5/24). Empty means DHCP.
	Address string
	Gateway string
	DNS     []string
	VLANID  int
	// DiskID is a kickstart disk id (naa.*, t10.*, ...). Empty means --firstdisk.
	DiskID     string
	LicenseKey string
	// DoneURL is fetched from %post to tell the control plane installation finished.
	DoneURL string
	// EnableSSH starts SSH in %firstboot (ESXi disables it by default).
	EnableSSH bool
}

var (
	hostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)
	diskIDRe   = regexp.MustCompile(`^[A-Za-z0-9_.:/-]+$`)
	licenseRe  = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	nicRe      = regexp.MustCompile(`^vmnic[0-9]{1,3}$`)
)

// ValidateNIC accepts ESXi device names such as vmnic0.
func ValidateNIC(s string) error {
	s = strings.TrimSpace(s)
	if s == "" || nicRe.MatchString(s) {
		return nil
	}
	return fmt.Errorf("invalid ESXi NIC device %q (use vmnic0, vmnic1, ...)", s)
}

// ValidateRootPassword checks the ESXi root password before hashing it.
func ValidateRootPassword(pw string) error {
	if len(pw) < 8 {
		return fmt.Errorf("ESXi root password must be at least 8 characters")
	}
	if len(pw) > 128 {
		return fmt.Errorf("ESXi root password is too long")
	}
	return nil
}

// ValidHostname reports whether s is a valid DNS hostname (with optional dots).
func ValidHostname(s string) bool {
	return len(s) <= 253 && hostnameRe.MatchString(s)
}

// SanitizeHostname turns a machine name into a valid ESXi hostname.
func SanitizeHostname(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-'
		if !ok {
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
			continue
		}
		lastDash = r == '-'
		b.WriteRune(r)
	}
	out := strings.Trim(b.String(), ".-")
	// Collapse empty labels.
	parts := strings.Split(out, ".")
	var labels []string
	for _, p := range parts {
		p = strings.Trim(p, "-")
		if p != "" {
			labels = append(labels, p)
		}
	}
	out = strings.Join(labels, ".")
	if out == "" {
		out = "esxi"
	}
	if len(out) > 253 {
		out = out[:253]
	}
	if !ValidHostname(out) {
		out = "esxi"
	}
	return out
}

// ValidateDiskID rejects values that could inject kickstart directives.
func ValidateDiskID(id string) error {
	if id == "" {
		return nil
	}
	if !diskIDRe.MatchString(id) || strings.Contains(id, "..") {
		return fmt.Errorf("invalid ESXi disk id (use naa.*, t10.* or leave empty)")
	}
	return nil
}

// ValidateLicenseKey accepts ESXi serial numbers such as XXXXX-XXXXX-XXXXX-XXXXX-XXXXX.
func ValidateLicenseKey(key string) error {
	if key == "" {
		return nil
	}
	if len(key) > 64 || !licenseRe.MatchString(key) {
		return fmt.Errorf("invalid ESXi license key")
	}
	return nil
}

// NormalizeModulePath turns ./b.b00 or /b.b00 into b.b00 so it resolves under prefix.
func NormalizeModulePath(p string) string {
	p = strings.TrimSpace(p)
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	return strings.TrimPrefix(p, "/")
}

// BootConfig rewrites an ESXi boot.cfg so the loader fetches kernel and modules
// from prefix over HTTP and runs the kickstart at ksURL.
func BootConfig(orig, prefix, ksURL string) string {
	prefix = strings.TrimRight(strings.TrimSpace(prefix), "/") + "/"
	orig = strings.ReplaceAll(orig, "\r\n", "\n")
	lines := strings.Split(orig, "\n")
	var out []string
	hadPrefix, hadKernelOpt := false, false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		key, _, _ := strings.Cut(trim, "=")
		switch key {
		case "prefix":
			hadPrefix = true
			out = append(out, "prefix="+prefix)
		case "kernelopt":
			hadKernelOpt = true
			opt := "runweasel"
			if ksURL != "" {
				opt += " ks=" + ksURL
			}
			out = append(out, "kernelopt="+opt)
		case "kernel":
			out = append(out, "kernel="+NormalizeModulePath(strings.TrimPrefix(trim, "kernel=")))
		case "modules":
			rest := strings.TrimPrefix(trim, "modules=")
			var mods []string
			for _, m := range strings.Split(rest, "---") {
				m = strings.TrimSpace(m)
				if m == "" {
					continue
				}
				mods = append(mods, NormalizeModulePath(m))
			}
			out = append(out, "modules="+strings.Join(mods, " --- "))
		default:
			out = append(out, line)
		}
	}
	if !hadPrefix {
		out = append(out, "prefix="+prefix)
	}
	if !hadKernelOpt {
		opt := "runweasel"
		if ksURL != "" {
			opt += " ks=" + ksURL
		}
		out = append(out, "kernelopt="+opt)
	}
	return strings.Join(out, "\n") + "\n"
}

// Netmask returns the dotted netmask for a CIDR address.
func Netmask(cidr string) string {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "255.255.255.0"
	}
	mask := ipnet.Mask
	if len(mask) == net.IPv4len {
		return net.IP(mask).String()
	}
	return "255.255.255.0"
}

// Kickstart renders the ESXi scripted-install answer file.
func Kickstart(o KickstartOptions) string {
	var b strings.Builder
	b.WriteString("vmaccepteula\n")
	b.WriteString("keyboard 'US Default'\n")
	if o.RootPasswordHash != "" {
		fmt.Fprintf(&b, "rootpw --iscrypted %s\n", o.RootPasswordHash)
	}
	b.WriteString("install ")
	if strings.TrimSpace(o.DiskID) != "" {
		fmt.Fprintf(&b, "--disk=%s ", strings.TrimSpace(o.DiskID))
	} else {
		b.WriteString("--firstdisk ")
	}
	b.WriteString("--overwritevmfs --ignoreprereqwarnings --ignoreprereqerrors --forceunsupportedinstall\n")

	b.WriteString("network ")
	if strings.TrimSpace(o.Address) != "" {
		b.WriteString("--bootproto=static ")
		ip, cidr, err := net.ParseCIDR(strings.TrimSpace(o.Address))
		if err == nil {
			fmt.Fprintf(&b, "--ip=%s --netmask=%s ", ip.String(), Netmask(cidr.String()))
		}
		if o.Gateway != "" {
			fmt.Fprintf(&b, "--gateway=%s ", o.Gateway)
		}
		if len(o.DNS) > 0 {
			fmt.Fprintf(&b, "--nameserver=%s ", strings.Join(o.DNS, ","))
		}
	} else {
		b.WriteString("--bootproto=dhcp ")
	}
	device := strings.TrimSpace(o.NIC)
	if device == "" {
		device = "vmnic0"
	}
	fmt.Fprintf(&b, "--device=%s ", device)
	if o.VLANID > 0 {
		fmt.Fprintf(&b, "--vlanid=%d ", o.VLANID)
	}
	if h := strings.TrimSpace(o.Hostname); h != "" {
		fmt.Fprintf(&b, "--hostname=%s ", h)
	}
	b.WriteString("\n")

	if key := strings.TrimSpace(o.LicenseKey); key != "" {
		fmt.Fprintf(&b, "serialnum --esx=%s\n", key)
	}
	b.WriteString("reboot\n")

	if o.DoneURL != "" {
		b.WriteString("\n%post --interpreter=busybox\n")
		fmt.Fprintf(&b, "wget -q -O /dev/null %q || curl -sk -o /dev/null %q || true\n", o.DoneURL, o.DoneURL)
	}
	if o.EnableSSH {
		b.WriteString("\n%firstboot --interpreter=busybox\n")
		b.WriteString("vim-cmd hostsvc/enable_ssh >/dev/null 2>&1 || true\n")
		b.WriteString("vim-cmd hostsvc/start_ssh >/dev/null 2>&1 || true\n")
		b.WriteString("esxcli network firewall ruleset set --ruleset-id=sshServer --allowed-all=true >/dev/null 2>&1 || true\n")
	}
	return b.String()
}