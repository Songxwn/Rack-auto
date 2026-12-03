package bootstrap

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Songxwn/Rack-auto/internal/config"
)

// ISOOptions describes a bootable RAMOS ISO built from the cached Ubuntu
// live-server image. The ISO embeds the control-plane URL/token and the
// network settings applied before the agent starts, so it works on machines
// that cannot PXE boot (USB stick, virtual CD, out-of-band console).
type ISOOptions struct {
	Arch      string
	Out       string
	ServerURL string
	Token     string
	MAC       string
	Iface     string
	IfaceMAC  string
	VLAN      int
	Address   string
	Gateway   string
	DNS       []string
	// DHCP forces DHCP even when Address is set. Empty Address always means DHCP.
	DHCP bool
	// LayerFS is the squashfs basename casper should use (filled automatically).
	LayerFS     string
	VolumeLabel string
}

// BuildISO packs a BIOS+UEFI bootable ISO from data/ramos/ubuntu/<arch>/.
// It requires the Ubuntu live-server ISO to be cached (rackauto bootstrap)
// and xorriso on PATH.
func BuildISO(cfg config.Config, o ISOOptions) (string, error) {
	archDir, err := isoArchDir(o.Arch)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cfg.RAMOSDir(), "ubuntu", archDir)
	liveISO := filepath.Join(dir, "live-server.iso")
	initrd := filepath.Join(dir, "initrd")
	vmlinuz := filepath.Join(dir, "vmlinuz")
	if !isoReady(liveISO) {
		return "", fmt.Errorf("missing cached Ubuntu live-server ISO %s; run `rackauto bootstrap` first (or copy data/ramos/ubuntu/%s/ from a control plane)", liveISO, archDir)
	}
	if !fileMin(vmlinuz, 1<<20) || !fileMin(initrd, 8<<20) {
		return "", fmt.Errorf("missing RAMOS kernel/initrd in %s; run `rackauto bootstrap` first", dir)
	}
	if o.ServerURL == "" {
		o.ServerURL = cfg.PublicURL
	}
	o.ServerURL = strings.TrimRight(strings.TrimSpace(o.ServerURL), "/")
	if o.ServerURL == "" {
		return "", fmt.Errorf("control-plane URL is required (-server or public_url in config)")
	}
	if o.VLAN < 0 || o.VLAN > 4094 {
		return "", fmt.Errorf("VLAN %d out of range 1-4094", o.VLAN)
	}
	for name, v := range map[string]string{
		"server":    o.ServerURL,
		"token":     o.Token,
		"mac":       o.MAC,
		"iface":     o.Iface,
		"iface-mac": o.IfaceMAC,
		"ip":        o.Address,
		"gateway":   o.Gateway,
		"dns":       strings.Join(o.DNS, ","),
	} {
		if err := validateISOArg(name, v); err != nil {
			return "", err
		}
	}
	if o.Out == "" {
		o.Out = "rackauto-ramos-" + archDir + ".iso"
	}
	if o.VolumeLabel == "" {
		o.VolumeLabel = "RACKAUTO"
	}
	if len(o.VolumeLabel) > 32 {
		return "", fmt.Errorf("volume label too long (max 32 bytes)")
	}
	if o.Address == "" {
		o.DHCP = true
	}
	if _, err := exec.LookPath("xorriso"); err != nil {
		return "", fmt.Errorf("xorriso not found; install it on the control plane (apt-get install -y xorriso)")
	}
	if err := os.MkdirAll(cfg.RAMOSDir(), 0o755); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(cfg.RAMOSDir(), "iso-stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)

	fmt.Println("   extract boot files and casper squashfs from", liveISO)
	if err := ExtractISOPrefix(liveISO, stage, keepRAMOSISOFiles); err != nil {
		return "", fmt.Errorf("extract boot files from live-server ISO: %w", err)
	}
	if err := requireSquashfs(stage); err != nil {
		return "", err
	}
	o.LayerFS = longestSquashfs(filepath.Join(stage, "casper"))
	if archDir == "x86_64" {
		hasISOLINUX := fileExists(filepath.Join(stage, "boot", "isolinux", "isolinux.bin"))
		hasGRUBBIOS := fileExists(filepath.Join(stage, "boot", "grub", "i386-pc", "eltorito.img"))
		if !hasISOLINUX && !hasGRUBBIOS {
			return "", fmt.Errorf("live-server ISO has no BIOS boot image (boot/isolinux/isolinux.bin or boot/grub/i386-pc/eltorito.img)")
		}
	}
	// Ubuntu 26.04 keeps its UEFI image only in the El Torito catalog, not in
	// the ISO9660 tree, so pull it out by catalog extent.
	efiImg := filepath.Join(stage, "boot", "grub", "efi.img")
	if err := extractEFIBootImage(liveISO, efiImg); err != nil {
		return "", fmt.Errorf("extract UEFI boot image: %w", err)
	}
	fmt.Println("   install RAMOS kernel/initrd (with network-aware agent bootstrap)")
	if err := copyFile(vmlinuz, filepath.Join(stage, "casper", "vmlinuz")); err != nil {
		return "", err
	}
	if err := copyFile(initrd, filepath.Join(stage, "casper", "initrd")); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "boot", "grub", "grub.cfg"), []byte(isoGRUBConfig(o)), 0o644); err != nil {
		return "", err
	}
	if fileExists(filepath.Join(stage, "boot", "isolinux", "isolinux.bin")) {
		if err := os.WriteFile(filepath.Join(stage, "boot", "isolinux", "isolinux.cfg"), []byte(isoISOLINUXConfig(o)), 0o644); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(filepath.Dir(o.Out), 0o755); err != nil {
		return "", err
	}
	return xorrisoPack(stage, o.Out, o.VolumeLabel, archDir, liveISO)
}

func isoArchDir(arch string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "", "x86_64", "amd64":
		return "x86_64", nil
	case "aarch64", "arm64":
		return "aarch64", nil
	default:
		return "", fmt.Errorf("unsupported ISO arch %s (use x86_64 or aarch64)", arch)
	}
}

// keepRAMOSISOFiles keeps everything needed to boot from local media:
// boot loaders, casper squashfs, and the .disk marker.
func keepRAMOSISOFiles(p string) bool {
	p = strings.ToLower(strings.TrimPrefix(p, "/"))
	if strings.HasPrefix(p, "boot/") || strings.HasPrefix(p, ".disk/") {
		return true
	}
	if strings.HasPrefix(p, "casper/") {
		return strings.HasSuffix(p, ".squashfs") || p == "casper/vmlinuz" || p == "casper/initrd"
	}
	return false
}

// longestSquashfs mirrors writeLayerFSPath: casper picks the longest
// casper/*.squashfs name when the live layer has several.
func longestSquashfs(casperDir string) string {
	matches, err := filepath.Glob(filepath.Join(casperDir, "*.squashfs"))
	if err != nil {
		return ""
	}
	best := ""
	for _, m := range matches {
		if b := filepath.Base(m); len(b) > len(best) {
			best = b
		}
	}
	return best
}

func validateISOArg(name, v string) error {
	if v == "" {
		return nil
	}
	if strings.ContainsAny(v, " \t\r\n\"'`$") {
		return fmt.Errorf("%s must not contain spaces, quotes, backticks or $: %q", name, v)
	}
	return nil
}

// isoKernelArgs mirrors the PXE kernel line. Casper boots from local media
// (/casper/*.squashfs), so iso-url and layerfs-path are not needed.
func isoKernelArgs(o ISOOptions) string {
	parts := []string{"boot=casper", "autoinstall", "console=tty0", "console=ttyS0,115200", "---"}
	parts = append(parts, "rackauto_url="+o.ServerURL)
	if o.Token != "" {
		parts = append(parts, "rackauto_token="+o.Token)
	}
	if o.MAC != "" {
		parts = append(parts, "rackauto_mac="+o.MAC)
	}
	if o.Iface != "" {
		parts = append(parts, "rackauto_iface="+o.Iface)
	}
	if o.IfaceMAC != "" {
		parts = append(parts, "rackauto_iface_mac="+o.IfaceMAC)
	}
	if o.VLAN > 0 {
		parts = append(parts, "rackauto_vlan="+strconv.Itoa(o.VLAN))
	}
	if o.Address != "" {
		parts = append(parts, "rackauto_ip="+o.Address)
	}
	if o.Gateway != "" {
		parts = append(parts, "rackauto_gw="+o.Gateway)
	}
	if len(o.DNS) > 0 {
		parts = append(parts, "rackauto_dns="+strings.Join(o.DNS, ","))
	}
	if o.LayerFS != "" {
		parts = append(parts, "layerfs-path="+o.LayerFS)
	}
	if o.Address != "" {
		if o.DHCP {
			parts = append(parts, "rackauto_dhcp=1")
		} else {
			parts = append(parts, "rackauto_dhcp=0")
		}
	}
	return strings.Join(parts, " ")
}

func hasISONetwork(o ISOOptions) bool {
	return o.Iface != "" || o.IfaceMAC != "" || o.VLAN > 0 || o.Address != ""
}

func isoGRUBConfig(o ISOOptions) string {
	var b strings.Builder
	b.WriteString("set timeout=15\nset default=0\n\n")
	fmt.Fprintf(&b, "menuentry \"Rack-auto RAMOS (configured network)\" --id rackauto {\n  linux /casper/vmlinuz %s\n  initrd /casper/initrd\n}\n", isoKernelArgs(o))
	if hasISONetwork(o) {
		fallback := o
		fallback.Iface = ""
		fallback.IfaceMAC = ""
		fallback.VLAN = 0
		fallback.Address = ""
		fallback.Gateway = ""
		fallback.DNS = nil
		fallback.DHCP = true
		fmt.Fprintf(&b, "\nmenuentry \"Rack-auto RAMOS (DHCP, auto NIC)\" --id rackauto-dhcp {\n  linux /casper/vmlinuz %s\n  initrd /casper/initrd\n}\n", isoKernelArgs(fallback))
	}
	return b.String()
}

func isoISOLINUXConfig(o ISOOptions) string {
	var b strings.Builder
	b.WriteString("DEFAULT rackauto\nPROMPT 1\nTIMEOUT 150\n\n")
	b.WriteString("LABEL rackauto\n  MENU LABEL Rack-auto RAMOS (configured network)\n  KERNEL /casper/vmlinuz\n")
	fmt.Fprintf(&b, "  APPEND initrd=/casper/initrd %s\n", isoKernelArgs(o))
	if hasISONetwork(o) {
		fallback := o
		fallback.Iface = ""
		fallback.IfaceMAC = ""
		fallback.VLAN = 0
		fallback.Address = ""
		fallback.Gateway = ""
		fallback.DNS = nil
		fallback.DHCP = true
		b.WriteString("\nLABEL rackauto-dhcp\n  MENU LABEL Rack-auto RAMOS (DHCP, auto NIC)\n  KERNEL /casper/vmlinuz\n")
		fmt.Fprintf(&b, "  APPEND initrd=/casper/initrd %s\n", isoKernelArgs(fallback))
	}
	return b.String()
}

func findStageFile(stage, base string) string {
	var found string
	_ = filepath.Walk(stage, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() || found != "" {
			return nil
		}
		if strings.EqualFold(info.Name(), base) {
			found = p
		}
		return nil
	})
	return found
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Size() > 0
}

// extractMBR copies the isohybrid MBR code area from the source ISO. It is
// not part of the ISO filesystem, and xorriso only needs the code area.
func extractMBR(isoPath, dest string) error {
	in, err := os.Open(isoPath)
	if err != nil {
		return err
	}
	defer in.Close()
	buf := make([]byte, 432)
	if _, err := io.ReadFull(in, buf); err != nil {
		return err
	}
	return os.WriteFile(dest, buf, 0o644)
}

// extractEFIBootImage copies the EFI El Torito boot image. Ubuntu 26.04
// stores it only in the boot catalog (an appended ESP), so ISO9660 extraction
// cannot find it.
func extractEFIBootImage(isoPath, dest string) error {
	f, err := os.Open(isoPath)
	if err != nil {
		return err
	}
	defer f.Close()
	var catalog uint32
	for i := 16; i < 64; i++ {
		sec := make([]byte, isoSector)
		if _, err := f.ReadAt(sec, int64(i)*isoSector); err != nil {
			break
		}
		if string(sec[1:6]) != "CD001" {
			continue
		}
		if sec[0] == 255 {
			break
		}
		if sec[0] == 0 {
			catalog = binary.LittleEndian.Uint32(sec[71:75])
			break
		}
	}
	if catalog == 0 {
		return fmt.Errorf("El Torito boot catalog not found")
	}
	buf := make([]byte, 4*isoSector)
	if _, err := f.ReadAt(buf, int64(catalog)*isoSector); err != nil {
		return err
	}
	copyEntry := func(e []byte) error {
		if e[0] != 0x88 {
			return fmt.Errorf("invalid EFI boot entry")
		}
		sectors := int64(binary.LittleEndian.Uint16(e[6:8]))
		lba := int64(binary.LittleEndian.Uint32(e[8:12]))
		if sectors == 0 || lba == 0 {
			return fmt.Errorf("empty EFI boot entry")
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		out, err := os.Create(dest)
		if err != nil {
			return err
		}
		defer out.Close()
		r := io.NewSectionReader(f, lba*isoSector, sectors*512)
		_, err = io.Copy(out, r)
		return err
	}
	if buf[0] == 0x01 && buf[1] == 0xEF {
		// EFI as the default (platform) entry.
		if err := copyEntry(buf[32:64]); err == nil {
			return nil
		}
	}
	off := 32
	for off+64 <= len(buf) {
		e := buf[off : off+32]
		switch e[0] {
		case 0x90, 0x91:
			platform := e[1]
			ent := buf[off+32 : off+64]
			if platform == 0xEF && ent[0] == 0x88 {
				return copyEntry(ent)
			}
			off += 64
		case 0x88:
			off += 32
		default:
			return fmt.Errorf("unsupported boot catalog entry 0x%02x", e[0])
		}
	}
	return fmt.Errorf("no EFI boot entry in the El Torito catalog")
}

func xorrisoPack(stage, out, label, archDir, liveISO string) (string, error) {
	tmp := out + ".tmp"
	_ = os.Remove(tmp)
	defer os.Remove(out + ".mbr")
	args := []string{"-as", "mkisofs", "-quiet", "-r", "-J", "-joliet-long", "-V", label}
	if archDir == "x86_64" {
		bios := "boot/grub/i386-pc/eltorito.img"
		if fileExists(filepath.Join(stage, "boot", "isolinux", "isolinux.bin")) {
			bios = "boot/isolinux/isolinux.bin"
		}
		args = append(args,
			"-b", bios,
			"-no-emul-boot", "-boot-load-size", "4", "-boot-info-table",
		)
		mbr := findStageFile(stage, "isohdpfx.bin")
		if mbr == "" {
			mbr = out + ".mbr"
			if err := extractMBR(liveISO, mbr); err != nil {
				return "", fmt.Errorf("extract isohybrid MBR: %w", err)
			}
		}
		args = append(args, "-isohybrid-mbr", mbr)
	}
	if archDir == "x86_64" {
		args = append(args, "-eltorito-alt-boot")
	}
	args = append(args, "-e", "boot/grub/efi.img", "-no-emul-boot")
	efiImg := filepath.Join(stage, "boot", "grub", "efi.img")
	args = append(args, "-append_partition", "2", "0xef", efiImg, "-appended_part_as_gpt")
	args = append(args, "-o", tmp, stage)

	fmt.Println("   xorriso: building", out)
	cmd := exec.Command("xorriso", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("xorriso: %w", err)
	}
	if err := os.Rename(tmp, out); err != nil {
		return "", err
	}
	st, err := os.Stat(out)
	if err != nil {
		return "", err
	}
	if st.Size() < 100<<20 {
		return "", fmt.Errorf("xorriso produced a suspiciously small ISO (%d bytes)", st.Size())
	}
	fmt.Printf("   + %s (%d MB)\n", out, st.Size()>>20)
	if st.Size() > 2<<30 {
		fmt.Println("   ! ISO is larger than 2 GiB; GitHub Releases cannot upload it as one asset")
	}
	return out, nil
}
