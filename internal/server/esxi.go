package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Songxwn/Rack-auto/internal/bootstrap"
	"github.com/Songxwn/Rack-auto/internal/cryptpw"
	"github.com/Songxwn/Rack-auto/internal/esxi"
	"github.com/Songxwn/Rack-auto/internal/logging"
	"github.com/Songxwn/Rack-auto/internal/model"
	"github.com/Songxwn/Rack-auto/internal/osprofile"
	"github.com/Songxwn/Rack-auto/internal/store"
)

func (s *Server) esxiImageDir(id string) string {
	return filepath.Join(s.Cfg.DataDir, "esxi", id)
}

func randomTokenHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func (s *Server) removeESXiPayload(id string) {
	if id != "" {
		_ = os.RemoveAll(s.esxiImageDir(id))
	}
}

func (s *Server) coerceESXiImage(img *model.Image) {
	if img == nil || !img.IsESXi() {
		return
	}
	img.OSFamily = "esxi"
	if img.OSVersion == "" {
		img.OSVersion = osprofile.Lookup("esxi", "").ID
	}
	if img.Kind == "" || img.Kind == model.ImageCloudDisk {
		img.Kind = model.ImageESXiISO
	}
}

// materializeESXi inspects an ESXi installer ISO and extracts the bootloader
// and modules the network loader reads over HTTP.
func (s *Server) materializeESXi(img *model.Image, src string) {
	if img == nil || src == "" {
		return
	}
	if img.ID == "" {
		img.ID = store.NewID("img")
	}
	in := &model.ImageInspect{Format: "esxi-iso", ESXi: true, Status: "error", InspectedAt: time.Now().UTC()}
	img.Inspect = in
	st, err := os.Stat(src)
	if err != nil {
		in.Message = err.Error()
		return
	}
	in.VirtualSizeB = st.Size()

	list, err := bootstrap.ListISOFiles(src)
	if err != nil {
		in.Message = "read ISO: " + err.Error()
		return
	}
	var hasBootCfg, hasMboot, hasUEFI bool
	for _, e := range list {
		if e.Dir {
			continue
		}
		p := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(e.Path), "/"))
		switch p {
		case "boot.cfg":
			hasBootCfg = true
		case "mboot.c32":
			hasMboot = true
		case "efi/boot/bootx64.efi":
			hasUEFI = true
		}
	}
	in.BootBIOS = hasMboot
	in.BootUEFI = hasUEFI
	if !hasBootCfg || (!hasMboot && !hasUEFI) {
		in.Message = "not an ESXi installer ISO (missing boot.cfg or bootloader)"
		return
	}

	dest := s.esxiImageDir(img.ID)
	// Re-extract when the payload is missing or older than the ISO.
	needExtract := true
	if pst, err := os.Stat(filepath.Join(dest, "boot.cfg")); err == nil && !pst.ModTime().Before(st.ModTime()) {
		needExtract = false
	}
	if needExtract {
		_ = os.RemoveAll(dest)
		if err := os.MkdirAll(dest, 0o755); err != nil {
			in.Message = "mkdir ESXi payload: " + err.Error()
			return
		}
		if err := bootstrap.ExtractISOPrefix(src, dest, func(string) bool { return true }); err != nil {
			in.Message = "extract ESXi ISO: " + err.Error()
			return
		}
	}

	// Verify that every module named in boot.cfg was extracted.
	cfgPath := filepath.Join(dest, "boot.cfg")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		in.Message = "read extracted boot.cfg: " + err.Error()
		return
	}
	var missing []string
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "modules=") {
			continue
		}
		for _, m := range strings.Split(strings.TrimPrefix(trim, "modules="), "---") {
			name := esxi.NormalizeModulePath(m)
			if name == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(name))); err != nil {
				missing = append(missing, name)
			}
		}
	}
	if len(missing) > 0 {
		in.Warnings = append(in.Warnings, "ESXi ISO modules missing after extract: "+strings.Join(missing, ", "))
		in.Status = "warn"
	} else {
		in.Status = "ok"
	}
	in.Message = "ESXi installer media ready"
}

// esxiFile serves boot.cfg, ks.cfg and the extracted installer files for a job.
// The ESXi bootloader has no API token, so the unguessable job id is the capability.
func (s *Server) esxiFile(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("job")
	rest := strings.TrimPrefix(r.PathValue("rest"), "/")
	j, err := s.Store.GetJob(jobID)
	if err != nil || j.Type != model.JobInstall {
		http.NotFound(w, r)
		return
	}
	img, err := s.Store.GetImage(j.ImageID)
	if err != nil || !img.IsESXi() {
		http.NotFound(w, r)
		return
	}
	if j.Status == model.JobFailed || j.Status == model.JobCancelled || j.Status == model.JobSucceeded {
		http.NotFound(w, r)
		return
	}
	base := s.publicURL()
	if base == "" {
		http.Error(w, "public_url is not configured", http.StatusInternalServerError)
		return
	}
	imgDir := s.esxiImageDir(img.ID)

	switch {
	case rest == "boot.cfg":
		s.markESXiStarted(&j)
		orig, err := os.ReadFile(filepath.Join(imgDir, "boot.cfg"))
		if err != nil {
			http.Error(w, "ESXi payload missing; re-inspect the image", http.StatusNotFound)
			return
		}
		prefix := base + "/esxi/" + jobID + "/files/"
		ksURL := base + "/esxi/" + jobID + "/ks.cfg"
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(esxi.BootConfig(string(orig), prefix, ksURL)))
	case rest == "ks.cfg":
		body, err := s.esxiKickstart(j, img, base)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(body))
	case strings.HasPrefix(rest, "files/"):
		rel := strings.TrimPrefix(rest, "files/")
		root, err := filepath.Abs(imgDir)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		target := filepath.Join(root, filepath.FromSlash(filepath.Clean("/"+rel)))
		if target != root && !strings.HasPrefix(target, root+string(os.PathSeparator)) {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, target)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) markESXiStarted(j *model.Job) {
	if j.Status != model.JobPending {
		return
	}
	now := time.Now().UTC()
	j.Status = model.JobRunning
	j.Progress = 20
	j.Message = "ESXi 安装程序已启动（安装中）"
	if j.StartedAt == nil {
		j.StartedAt = &now
	}
	if err := s.Store.UpdateJob(*j); err == nil {
		s.Store.AddEvent("info", "ESXi 安装程序已启动 "+j.ID, j.MachineID)
	}
}

func (s *Server) esxiKickstart(j model.Job, img model.Image, base string) (string, error) {
	spec, err := model.ParseInstallSpec(j.Params)
	if err != nil {
		return "", err
	}
	if spec.Password == "" {
		return "", fmt.Errorf("ESXi job has no root password")
	}
	hash, err := cryptpw.SHA512(spec.Password)
	if err != nil {
		return "", err
	}
	host := esxi.SanitizeHostname(spec.Hostname)
	net := esxiNetwork(spec)
	token := strings.TrimSpace(spec.ESXiToken)
	done := ""
	if token != "" {
		done = base + "/api/v1/esxi/done?job=" + url.QueryEscape(j.ID) + "&token=" + url.QueryEscape(token)
	}
	return esxi.Kickstart(esxi.KickstartOptions{
		RootPasswordHash: hash,
		Hostname:         host,
		NIC:              strings.TrimSpace(spec.ESXiNIC),
		Address:          net.address,
		Gateway:          net.gateway,
		DNS:              net.dns,
		VLANID:           net.vlanID,
		DiskID:           strings.TrimSpace(spec.ESXiDisk),
		LicenseKey:       strings.TrimSpace(spec.ProductKey),
		DoneURL:          done,
		EnableSSH:        true,
	}), nil
}

type esxiNet struct {
	address string
	gateway string
	dns     []string
	vlanID  int
}

// esxiNetwork maps the wizard's NIC model onto ESXi's single-install-NIC
// kickstart. Bonding is not supported by the installer; VLANs are folded into
// the physical NIC.
func esxiNetwork(spec model.InstallSpec) esxiNet {
	nics := spec.Network.NICs
	var phys *model.NICConfig
	var vlan *model.NICConfig
	for i := range nics {
		n := &nics[i]
		switch n.Type() {
		case model.NICEthernet:
			if phys == nil {
				phys = n
			}
		case model.NICVLAN:
			if vlan == nil {
				vlan = n
			}
		}
	}
	out := esxiNet{}
	// A VLAN row usually carries the management address; fold it into the
	// physical NIC's kickstart VLAN settings. Otherwise use the physical row.
	addrSrc := phys
	if vlan != nil && vlan.VLANID > 0 {
		parent := strings.TrimSpace(vlan.Parent)
		if phys == nil || parent == "" || strings.EqualFold(parent, strings.TrimSpace(phys.Name)) {
			addrSrc = vlan
			out.vlanID = vlan.VLANID
		}
	}
	if addrSrc != nil && strings.EqualFold(addrSrc.Method, "static") && strings.TrimSpace(addrSrc.Address) != "" {
		out.address = strings.TrimSpace(addrSrc.Address)
		out.gateway = strings.TrimSpace(addrSrc.Gateway)
		out.dns = addrSrc.DNS
	}
	return out
}

// esxiDone is called from kickstart %post after the installer finishes.
func (s *Server) esxiDone(w http.ResponseWriter, r *http.Request) {
	jobID := r.URL.Query().Get("job")
	token := r.URL.Query().Get("token")
	if jobID == "" || token == "" {
		http.Error(w, "job and token required", http.StatusBadRequest)
		return
	}
	j, err := s.Store.GetJob(jobID)
	if err != nil || j.Type != model.JobInstall {
		http.NotFound(w, r)
		return
	}
	img, err := s.Store.GetImage(j.ImageID)
	if err != nil || !img.IsESXi() {
		http.NotFound(w, r)
		return
	}
	spec, err := model.ParseInstallSpec(j.Params)
	if err != nil || spec.ESXiToken == "" {
		http.NotFound(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(spec.ESXiToken), []byte(token)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if j.Status == model.JobSucceeded {
		writeJSON(w, 200, map[string]any{"ok": true, "already": true})
		return
	}
	if j.Status == model.JobFailed || j.Status == model.JobCancelled {
		http.Error(w, "job is no longer active", http.StatusConflict)
		return
	}
	now := time.Now().UTC()
	j.Status = model.JobSucceeded
	j.Progress = 100
	j.Message = "VMware ESXi 安装完成，主机已重启"
	j.FinishedAt = &now
	if err := s.Store.UpdateJob(j); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	_ = s.Store.SetMachineStatus(j.MachineID, model.MachineProvisioned)
	_ = s.Store.SetBootMode(j.MachineID, model.BootDisk)
	s.Store.AddEvent("info", "VMware ESXi 安装完成 "+j.ID, j.MachineID)
	logging.Infof("esxi job %s completed by installer callback", j.ID)
	writeJSON(w, 200, map[string]any{"ok": true})
}