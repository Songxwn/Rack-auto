package bootstrap

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Songxwn/Rack-auto/internal/config"
)

const defaultUbuntuRelease = "26.04.1"

func installUbuntu(hc *http.Client, cfg config.Config, offline bool) error {
	rel := cfg.Bootstrap.UbuntuRelease
	if rel == "" {
		rel = defaultUbuntuRelease
	}
	arches := cfg.Bootstrap.UbuntuArches
	if len(arches) == 0 {
		arches = []string{"x86_64"}
	}
	fmt.Printf("   Ubuntu %s live-server; control plane caches ISO, machines fetch casper layers only (not the 2.7GB ISO)\n", rel)
	isoHC := &http.Client{Timeout: 2 * time.Hour}
	for _, arch := range arches {
		if err := installUbuntuArch(hc, isoHC, cfg, arch, rel, offline); err != nil {
			return err
		}
	}
	return nil
}

func installUbuntuArch(metaHC, isoHC *http.Client, cfg config.Config, arch, rel string, offline bool) error {
	debArch, err := ubuntuDebArch(arch)
	if err != nil {
		return err
	}
	dir := filepath.Join(cfg.RAMOSDir(), "ubuntu", arch)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	isoPath := filepath.Join(dir, "live-server.iso")
	vmlinuz := filepath.Join(dir, "vmlinuz")
	stock := filepath.Join(dir, "initrd.stock")
	initrd := filepath.Join(dir, "initrd")
	casperISO := filepath.Join(dir, "casper.iso")
	stage := filepath.Join(dir, "stage")
	layerFile := filepath.Join(dir, "layerfs-path")
	srcISO := localUbuntuISO(cfg, arch)
	if srcISO != "" {
		if err := stageLocalISO(srcISO, isoPath); err != nil {
			return err
		}
	} else if !isoReady(isoPath) {
		if offline {
			return fmt.Errorf("offline mode missing %s; run bootstrap online first, or place Ubuntu %s live-server ISO there (or set ubuntu_iso)", isoPath, rel)
		}
		name, sum, base, err := resolveLiveServerISO(metaHC, cfg, rel, debArch)
		if err != nil {
			return err
		}
		url := strings.TrimRight(base, "/") + "/" + name
		fmt.Println("   download", url)
		if err := downloadResume(isoHC, url, isoPath); err != nil {
			return fmt.Errorf("download Ubuntu ISO: %w", err)
		}
		if sum != "" {
			if err := verifySHA256(isoPath, sum); err != nil {
				_ = os.Remove(isoPath)
				return err
			}
		}
	} else {
		fmt.Println("   +", isoPath, "(cached)")
	}

	if kernelReady(vmlinuz, stock) && !fileNewer(isoPath, vmlinuz) {
		fmt.Println("   +", vmlinuz, "(cached)")
	} else {
		fmt.Println("   extract casper/vmlinuz and casper/initrd from ISO")
		if err := extractCasper(isoPath, vmlinuz, stock); err != nil {
			return fmt.Errorf("extract kernel: %w", err)
		}
		fmt.Println("   +", vmlinuz)
		fmt.Println("   +", stock)
	}

	if casperISOReady(casperISO) && fileMin(layerFile, 8) && !fileNewer(isoPath, casperISO) {
		fmt.Println("   +", casperISO, "(cached)")
	} else {
		fmt.Println("   extract casper squashfs from ISO (machines fetch this layer only)")
		_ = os.RemoveAll(stage)
		if err := extractCasperLive(isoPath, stage); err != nil {
			return fmt.Errorf("extract squashfs: %w", err)
		}
		if err := packCasperISO(stage, casperISO); err != nil {
			return fmt.Errorf("pack casper.iso: %w", err)
		}
		if err := writeLayerFSPath(filepath.Join(stage, "casper"), layerFile); err != nil {
			return fmt.Errorf("write layerfs-path: %w", err)
		}
		_ = os.RemoveAll(stage)
		fmt.Println("   +", casperISO)
	}

	fmt.Println("   write RAMOS start script into initrd")
	if err := appendInitrdOverlay(stock, initrd, casperBottomScript()); err != nil {
		return fmt.Errorf("build initrd: %w", err)
	}
	fmt.Println("   +", initrd)
	return nil
}

func ubuntuDebArch(arch string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "x86_64", "amd64":
		return "amd64", nil
	case "aarch64", "arm64":
		return "arm64", nil
	default:
		return "", fmt.Errorf("unsupported RAMOS arch %s (use x86_64 or aarch64)", arch)
	}
}

func localUbuntuISO(cfg config.Config, arch string) string {
	switch strings.ToLower(arch) {
	case "aarch64", "arm64":
		return strings.TrimSpace(cfg.Bootstrap.UbuntuISOARM)
	default:
		return strings.TrimSpace(cfg.Bootstrap.UbuntuISO)
	}
}

func isoReady(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Size() > 500<<20
}

func kernelReady(vmlinuz, initrd string) bool {
	v, err1 := os.Stat(vmlinuz)
	i, err2 := os.Stat(initrd)
	return err1 == nil && err2 == nil && v.Size() > 2<<20 && i.Size() > 8<<20
}

func casperISOReady(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Size() > 50<<20
}

func keepCasperLive(path string) bool {
	p := strings.ToLower(path)
	if strings.HasPrefix(p, "casper/") && strings.HasSuffix(p, ".squashfs") {
		return true
	}
	return strings.HasPrefix(p, ".disk/")
}

func extractCasperLive(iso, dest string) error {
	if err := ExtractISOPrefix(iso, dest, keepCasperLive); err == nil {
		return requireSquashfs(dest)
	} else {
		fmt.Printf("   ! Go ISO extract squashfs: %v\n", err)
	}
	_ = os.RemoveAll(dest)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	if err := extractCasperLiveExternal(iso, dest); err != nil {
		return err
	}
	if err := pruneStage(dest); err != nil {
		return err
	}
	return requireSquashfs(dest)
}

func requireSquashfs(dest string) error {
	matches, err := filepath.Glob(filepath.Join(dest, "casper", "*.squashfs"))
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		return fmt.Errorf("no casper/*.squashfs after extract")
	}
	return nil
}

func pruneStage(root string) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if !keepCasperLive(filepath.ToSlash(rel)) {
			return os.Remove(path)
		}
		return nil
	})
}

func extractCasperLiveExternal(iso, dest string) error {
	type tool struct {
		name string
		args []string
	}
	tools := []tool{
		{"7z", []string{"x", "-y", "-o" + dest, iso, "casper", ".disk"}},
		{"7za", []string{"x", "-y", "-o" + dest, iso, "casper", ".disk"}},
		{"7zz", []string{"x", "-y", "-o" + dest, iso, "casper", ".disk"}},
		{"bsdtar", []string{"-xf", iso, "-C", dest, "casper", ".disk"}},
	}
	var last error
	for _, t := range tools {
		if _, err := exec.LookPath(t.name); err != nil {
			continue
		}
		cmd := exec.Command(t.name, t.args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			last = err
			continue
		}
		return nil
	}
	if last != nil {
		return last
	}
	return fmt.Errorf("no 7z/bsdtar and built-in ISO parser failed")
}

func writeLayerFSPath(casperDir, dest string) error {
	matches, err := filepath.Glob(filepath.Join(casperDir, "*.squashfs"))
	if err != nil {
		return err
	}
	best := ""
	for _, m := range matches {
		b := filepath.Base(m)
		if len(b) > len(best) {
			best = b
		}
	}
	if best == "" {
		return fmt.Errorf("no squashfs")
	}
	return os.WriteFile(dest, []byte(best+"\n"), 0o644)
}

func stageLocalISO(src, dest string) error {
	st, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("local ISO %s: %w", src, err)
	}
	if st.Size() < 500<<20 {
		return fmt.Errorf("local ISO too small to be a live-server image: %s", src)
	}
	if same, err := sameFile(src, dest); err == nil && same {
		return nil
	}
	if isoReady(dest) {
		return nil
	}
	fmt.Println("   using local ISO", src)
	return copyFile(src, dest)
}

func sameFile(a, b string) (bool, error) {
	sa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	sb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(sa, sb), nil
}

func copyFile(src, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dest + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	cerr := out.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if cerr != nil {
		_ = os.Remove(tmp)
		return cerr
	}
	return os.Rename(tmp, dest)
}

func ubuntuISOBase(cfg config.Config, rel, debArch string) string {
	if debArch == "arm64" {
		root := strings.TrimSpace(cfg.Bootstrap.UbuntuCDImage)
		if isAutoMirror(root) {
			root = "https://cdimage.ubuntu.com/releases"
		}
		return strings.TrimRight(root, "/") + "/" + rel + "/release"
	}
	mirror := strings.TrimSpace(cfg.Bootstrap.UbuntuMirror)
	if isAutoMirror(mirror) {
		mirror = "https://releases.ubuntu.com"
	}
	return strings.TrimRight(mirror, "/") + "/" + rel
}

func pinnedMirror(cfg config.Config, debArch string) string {
	if debArch == "arm64" {
		return strings.TrimSpace(cfg.Bootstrap.UbuntuCDImage)
	}
	return strings.TrimSpace(cfg.Bootstrap.UbuntuMirror)
}

func resolveLiveServerISO(hc *http.Client, cfg config.Config, rel, debArch string) (name, sum, base string, err error) {
	fallback := fmt.Sprintf("ubuntu-%s-live-server-%s.iso", rel, debArch)
	var body string
	if pin := pinnedMirror(cfg, debArch); !isAutoMirror(pin) {
		for _, dir := range releaseProbeDirs(rel) {
			base = ubuntuISOBase(cfg, dir, debArch)
			sumsURL := strings.TrimRight(base, "/") + "/SHA256SUMS"
			body, err = httpGetBody(hc, sumsURL)
			if err == nil {
				fmt.Println("   using configured mirror", base)
				break
			}
		}
		if err != nil {
			base = ubuntuISOBase(cfg, rel, debArch)
			fmt.Printf("   ! cannot read SHA256SUMS on configured mirror (%v); falling back to filename %s\n", err, fallback)
			return fallback, "", adjustISOBase(base, fallback), nil
		}
	} else {
		fmt.Println("   fetch Ubuntu CD mirror list and probe latency...")
		officialBase := ubuntuISOBase(cfg, rel, debArch)
		sumsURL := strings.TrimRight(officialBase, "/") + "/SHA256SUMS"
		officialBody, officialErr := httpGetBody(hc, sumsURL)
		hit := pickFastestMirror(nil, mirrorsForArch(hc, debArch), rel)
		if hit.err != nil {
			fmt.Printf("   ! %v; falling back to official source\n", hit.err)
			base = officialBase
			if officialErr != nil {
				fmt.Printf("   ! cannot read %s (%v); falling back to filename %s\n", sumsURL, officialErr, fallback)
				return fallback, "", adjustISOBase(base, fallback), nil
			}
			body = officialBody
		} else {
			base = hit.base
			body = hit.sums
			if officialErr == nil && strings.TrimSpace(officialBody) != "" {
				body = officialBody
			}
			fmt.Printf("   using %s (%s) %s\n", hit.name, formatLatency(hit.d), base)
		}
	}
	name, sum, err = parseLiveServerISO(body, rel, debArch)
	if err != nil {
		fmt.Printf("   ! parse SHA256SUMS failed (%v); falling back to %s\n", err, fallback)
		return fallback, "", adjustISOBase(base, fallback), nil
	}
	base = adjustISOBase(base, name)
	return name, sum, base, nil
}

// releaseProbeDirs lists ISO directory names to try on mirrors (point release first).
func releaseProbeDirs(rel string) []string {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		rel = defaultUbuntuRelease
	}
	if isUbuntuSeriesOnly(rel) {
		return []string{rel + ".1", rel}
	}
	return []string{rel}
}

func isUbuntuSeriesOnly(rel string) bool {
	return len(strings.Split(rel, ".")) == 2
}

func isoReleaseFromName(isoName string) string {
	if !strings.HasPrefix(isoName, "ubuntu-") {
		return ""
	}
	rest := strings.TrimPrefix(isoName, "ubuntu-")
	before, _, ok := strings.Cut(rest, "-live-server-")
	if !ok || before == "" {
		return ""
	}
	return before
}

func compareUbuntuRelease(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var na, nb int
		if i < len(pa) {
			na, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			nb, _ = strconv.Atoi(pb[i])
		}
		if na != nb {
			return na - nb
		}
	}
	return 0
}

// adjustISOBase rewrites the release segment so .../26.04/ + ubuntu-26.04.1-... becomes .../26.04.1/.
func adjustISOBase(base, isoName string) string {
	fileRel := isoReleaseFromName(isoName)
	if fileRel == "" {
		return base
	}
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		return base
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 0 {
		return base
	}
	if parts[len(parts)-1] == "release" && len(parts) >= 2 {
		parts[len(parts)-2] = fileRel
	} else {
		parts[len(parts)-1] = fileRel
	}
	u.Path = "/" + strings.Join(parts, "/")
	return u.String()
}

func parseLiveServerISO(sums, rel, debArch string) (name, sum string, err error) {
	sc := bufio.NewScanner(strings.NewReader(sums))
	suffix := "live-server-" + debArch + ".iso"
	prefer := fmt.Sprintf("ubuntu-%s-live-server-%s.iso", rel, debArch)
	var bestName, bestSum, bestVer string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sumPart, filePart, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		filePart = strings.TrimSpace(filePart)
		filePart = strings.TrimPrefix(filePart, "*")
		filePart = strings.TrimSpace(filePart)
		base := filepath.Base(filePart)
		if !strings.HasSuffix(base, suffix) {
			continue
		}
		if strings.Contains(base, ".iso.") {
			continue
		}
		if len(sumPart) != 64 {
			continue
		}
		gotSum := strings.ToLower(sumPart)
		if base == prefer {
			// A series-only request ("26.04") must still pick the newest point
			// release ("26.04.1"), so only short-circuit for an exact version.
			if !isUbuntuSeriesOnly(rel) {
				return base, gotSum, nil
			}
			ver := isoReleaseFromName(base)
			if ver != "" && (bestVer == "" || compareUbuntuRelease(ver, bestVer) > 0) {
				bestName, bestSum, bestVer = base, gotSum, ver
			}
			continue
		}
		ver := isoReleaseFromName(base)
		if ver == "" {
			continue
		}
		if isUbuntuSeriesOnly(rel) && ver != rel && !strings.HasPrefix(ver, rel+".") {
			continue
		}
		if bestVer == "" || compareUbuntuRelease(ver, bestVer) > 0 {
			bestName, bestSum, bestVer = base, gotSum, ver
		}
	}
	if err := sc.Err(); err != nil {
		return "", "", err
	}
	if bestName != "" {
		return bestName, bestSum, nil
	}
	return "", "", fmt.Errorf("SHA256SUMS has no *%s", suffix)
}

func httpGetBody(hc *http.Client, url string) (string, error) {
	resp, err := hc.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("%s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func verifySHA256(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("ISO SHA256 mismatch\n  want %s\n  got  %s", want, got)
	}
	fmt.Println("   SHA256 OK")
	return nil
}

func downloadResume(hc *http.Client, url, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	var have int64
	if st, err := os.Stat(tmp); err == nil {
		have = st.Size()
		fmt.Printf("   resume %s already have %d MB\n", filepath.Base(dest), have>>20)
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var f *os.File
	switch resp.StatusCode {
	case http.StatusPartialContent:
		f, err = os.OpenFile(tmp, os.O_WRONLY|os.O_APPEND, 0o644)
	case http.StatusOK:
		f, err = os.Create(tmp)
		have = 0
	default:
		return fmt.Errorf("%s", resp.Status)
	}
	if err != nil {
		return err
	}
	defer f.Close()

	total := have + resp.ContentLength
	if resp.StatusCode == http.StatusOK && resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	buf := make([]byte, 1<<20)
	var wrote int64
	last := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			wrote += int64(n)
			if time.Since(last) >= 3*time.Second {
				cur := have + wrote
				if total > 0 {
					fmt.Printf("   ... %d / %d MB\n", cur>>20, total>>20)
				} else {
					fmt.Printf("   ... %d MB\n", cur>>20)
				}
				last = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

func extractCasper(iso, vmlinuz, initrd string) error {
	want := map[string]string{
		"casper/vmlinuz": vmlinuz,
		"casper/initrd":  initrd,
	}
	if err := ExtractISOFiles(iso, want); err == nil && fileMin(vmlinuz, 1<<20) && fileMin(initrd, 1<<20) {
		return nil
	} else if err != nil {
		fmt.Printf("   ! Go ISO parse: %v\n", err)
	}
	if err := extractCasperExternal(iso, filepath.Dir(vmlinuz)); err != nil {
		return fmt.Errorf("cannot extract casper kernel from ISO (install 7-Zip/p7zip and retry): %w", err)
	}
	if !fileMin(vmlinuz, 1<<20) || !fileMin(initrd, 1<<20) {
		return fmt.Errorf("extracted vmlinuz/initrd incomplete")
	}
	return nil
}

func fileMin(path string, n int64) bool {
	st, err := os.Stat(path)
	return err == nil && st.Size() >= n
}

func fileNewer(src, dst string) bool {
	ss, err1 := os.Stat(src)
	ds, err2 := os.Stat(dst)
	if err1 != nil || err2 != nil {
		return false
	}
	return ss.ModTime().After(ds.ModTime())
}

func extractCasperExternal(iso, dest string) error {
	type tool struct {
		name string
		args []string
	}
	tools := []tool{
		{"7z", []string{"e", "-y", "-o" + dest, iso, "casper/vmlinuz", "casper/initrd"}},
		{"7za", []string{"e", "-y", "-o" + dest, iso, "casper/vmlinuz", "casper/initrd"}},
		{"7zz", []string{"e", "-y", "-o" + dest, iso, "casper/vmlinuz", "casper/initrd"}},
		{"bsdtar", []string{"-xf", iso, "-C", dest, "casper/vmlinuz", "casper/initrd"}},
	}
	var last error
	for _, t := range tools {
		if _, err := exec.LookPath(t.name); err != nil {
			continue
		}
		cmd := exec.Command(t.name, t.args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			last = err
			continue
		}
		// bsdtar keeps casper/ prefix
		moveIfExists(filepath.Join(dest, "casper", "vmlinuz"), filepath.Join(dest, "vmlinuz"))
		moveIfExists(filepath.Join(dest, "casper", "initrd"), filepath.Join(dest, "initrd"))
		return nil
	}
	if last != nil {
		return last
	}
	return fmt.Errorf("no 7z/bsdtar and built-in ISO parser failed")
}

func moveIfExists(src, dest string) {
	if src == dest {
		return
	}
	if _, err := os.Stat(src); err == nil {
		_ = os.Rename(src, dest)
	}
}
