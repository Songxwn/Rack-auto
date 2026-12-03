package bootstrap

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
)

func appendInitrdOverlay(stock, dest, script string) error {
	extra, err := makeInitrdOverlay(script)
	if err != nil {
		return err
	}
	in, err := os.Open(stock)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dest + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if _, err := out.Write(extra); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

func makeInitrdOverlay(script string) ([]byte, error) {
	files := []struct {
		name string
		body []byte
		mode uint32
	}{
		{name: "scripts", mode: 040755},
		{name: "scripts/casper-bottom", mode: 040755},
		{name: "conf", mode: 040755},
		{name: "conf/conf.d", mode: 040755},
		{name: "scripts/casper-bottom/99rackauto", body: []byte(script), mode: 0100755},
		{name: "conf/conf.d/zz-rackauto-stamp", body: []byte("rackauto\n"), mode: 0100644},
	}
	var raw bytes.Buffer
	for _, f := range files {
		if err := writeNewc(&raw, f.name, f.body, f.mode); err != nil {
			return nil, err
		}
	}
	if err := writeNewc(&raw, "TRAILER!!!", nil, 0); err != nil {
		return nil, err
	}
	for raw.Len()%4 != 0 {
		raw.WriteByte(0)
	}
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	if _, err := w.Write(raw.Bytes()); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return gz.Bytes(), nil
}

func writeNewc(w io.Writer, name string, body []byte, mode uint32) error {
	namesize := len(name) + 1
	hdr := fmt.Sprintf("%s%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x",
		"070701",
		0,
		mode,
		0, 0,
		1,
		0,
		len(body),
		0, 0, 0, 0,
		namesize,
		0,
	)
	if _, err := io.WriteString(w, hdr); err != nil {
		return err
	}
	if _, err := io.WriteString(w, name+"\x00"); err != nil {
		return err
	}
	pad := (4 - ((len(hdr) + namesize) % 4)) % 4
	if pad > 0 {
		if _, err := w.Write(make([]byte, pad)); err != nil {
			return err
		}
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if len(body) > 0 {
		pad = (4 - (len(body) % 4)) % 4
		if pad > 0 {
			if _, err := w.Write(make([]byte, pad)); err != nil {
				return err
			}
		}
	}
	return nil
}

func casperBottomScript() string {
	return `#!/bin/sh
PREREQ=""
prereqs() { echo "$PREREQ"; }
case $1 in
prereqs) prereqs; exit 0 ;;
esac
[ -e /scripts/casper-functions ] && . /scripts/casper-functions
rootmnt="${rootmnt:-/root}"

SERVER=""
TOKEN=""
MAC=""
IFACE=""
IFACE_MAC=""
VLAN=""
ADDR=""
GW=""
DNS=""
DHCP=""
for x in $(cat /proc/cmdline); do
	case "$x" in
		rackauto_url=*) SERVER="${x#*=}" ;;
		rackauto_token=*) TOKEN="${x#*=}" ;;
		rackauto_mac=*) MAC="${x#*=}" ;;
		rackauto_iface=*) IFACE="${x#*=}" ;;
		rackauto_iface_mac=*) IFACE_MAC="${x#*=}" ;;
		rackauto_vlan=*) VLAN="${x#*=}" ;;
		rackauto_ip=*) ADDR="${x#*=}" ;;
		rackauto_gw=*) GW="${x#*=}" ;;
		rackauto_dns=*) DNS="${x#*=}" ;;
		rackauto_dhcp=*) DHCP="${x#*=}" ;;
	esac
done
[ -z "$SERVER" ] && exit 0
case "$VLAN" in
	''|*[!0-9]*) VLAN="" ;;
esac
if [ -n "$VLAN" ]; then
	if [ "$VLAN" -lt 1 ] || [ "$VLAN" -gt 4094 ]; then VLAN=""; fi
fi

mkdir -p "${rootmnt}/usr/local/bin" "${rootmnt}/etc/systemd/system/multi-user.target.wants"
cat > "${rootmnt}/usr/local/bin/rackauto-boot.sh" << EOF
#!/bin/bash
set +e
trap 'echo "RAMOS holding"; sleep infinity' EXIT
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export DEBIAN_FRONTEND=noninteractive
SERVER='$SERVER'
MAC='$MAC'
IFACE='$IFACE'
IFACE_MAC='$IFACE_MAC'
VLAN='$VLAN'
ADDR='$ADDR'
GW='$GW'
DNS='$DNS'
DHCP='$DHCP'
mkdir -p /usr/local/bin /var/log /etc/netplan

log() { echo "\$*"; echo "\$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date) \$*" >>/var/log/rackauto.log; }

write_addr_block() {
  pad="\$1"
  if [ -n "\$ADDR" ] && [ "\$DHCP" != "1" ]; then
    echo "\${pad}dhcp4: false"
    echo "\${pad}dhcp6: false"
    echo "\${pad}addresses: [\$ADDR]"
    if [ -n "\$GW" ]; then
      echo "\${pad}routes:"
      echo "\${pad}  - to: default"
      echo "\${pad}    via: \$GW"
    fi
    if [ -n "\$DNS" ]; then
      echo "\${pad}nameservers:"
      echo "\${pad}  addresses: [\$DNS]"
    fi
  else
    echo "\${pad}dhcp4: true"
    echo "\${pad}dhcp6: false"
  fi
}

find_iface() {
  if [ -n "\$IFACE" ]; then return 0; fi
  if [ -n "\$IFACE_MAC" ]; then
    want=\$(echo "\$IFACE_MAC" | tr 'A-F' 'a-f')
    for d in /sys/class/net/*; do
      n=\${d##*/}
      [ "\$n" = lo ] && continue
      got=\$(cat "\$d/address" 2>/dev/null)
      if [ "\$got" = "\$want" ]; then IFACE="\$n"; return 0; fi
    done
  fi
  for d in /sys/class/net/*; do
    n=\${d##*/}
    [ "\$n" = lo ] && continue
    [ -e "\$d/device" ] || continue
    IFACE="\$n"; return 0
  done
  for d in /sys/class/net/*; do
    n=\${d##*/}
    [ "\$n" = lo ] && continue
    IFACE="\$n"; return 0
  done
  return 1
}

setup_network() {
  if [ -z "\$IFACE" ] && [ -z "\$IFACE_MAC" ] && [ -z "\$VLAN" ] && [ -z "\$ADDR" ]; then
    return 0
  fi
  if ! find_iface; then
    log "network: no usable interface"
    return 1
  fi
  ifname="\$IFACE"
  if [ -n "\$VLAN" ]; then
    ifname="\$IFACE.\$VLAN"
    modprobe 8021q 2>/dev/null || true
  fi
  log "network: iface=\$IFACE vlan=\$VLAN target=\$ifname addr=\$ADDR dhcp=\$DHCP"
  {
    echo "network:"
    echo "  version: 2"
    echo "  renderer: networkd"
    echo "  ethernets:"
    echo "    \$IFACE:"
    if [ -n "\$VLAN" ]; then
      echo "      dhcp4: false"
      echo "      dhcp6: false"
      echo "  vlans:"
      echo "    \$ifname:"
      echo "      id: \$VLAN"
      echo "      link: \$IFACE"
      write_addr_block "      "
    else
      write_addr_block "      "
    fi
  } > /etc/netplan/99-rackauto-boot.yaml
  chmod 600 /etc/netplan/99-rackauto-boot.yaml 2>/dev/null || true
  netplan generate >/dev/null 2>&1 || true
  netplan apply >/dev/null 2>&1 || true
  sleep 5
  ip link set "\$ifname" up 2>/dev/null || true
  if [ -n "\$ADDR" ] && [ "\$DHCP" != "1" ]; then
    if ! ip -o addr show dev "\$ifname" 2>/dev/null | grep -q " inet "; then
      ip addr add "\$ADDR" dev "\$ifname" 2>/dev/null || true
    fi
    if [ -n "\$GW" ]; then ip route replace default via "\$GW" dev "\$ifname" 2>/dev/null || true; fi
    if [ -n "\$DNS" ]; then
      echo "nameserver \${DNS%%,*}" > /etc/resolv.conf
    fi
  else
    if ! ip -o addr show dev "\$ifname" 2>/dev/null | grep -q " inet "; then
      if command -v dhclient >/dev/null 2>&1; then
        dhclient -1 "\$ifname" >/dev/null 2>&1 || true
      elif command -v udhcpc >/dev/null 2>&1; then
        udhcpc -i "\$ifname" -q -n -t 5 >/dev/null 2>&1 || true
      fi
    fi
  fi
  if [ -z "\$MAC" ] && [ -r "/sys/class/net/\$ifname/address" ]; then
    MAC=\$(cat "/sys/class/net/\$ifname/address")
  fi
  return 0
}

setup_network
log "RAMOS starting mac=\$MAC server=\$SERVER"

for i in 1 2 3 4 5 6 7 8 9 10; do
  curl -fsS --connect-timeout 3 -o /dev/null "\${SERVER}/" >/dev/null 2>&1 && break
  sleep 2
done

curl -fL --connect-timeout 5 --max-time 60 --retry 8 --retry-delay 2 -o /tmp/ramos.sh "\${SERVER}/ipxe/ramos-start.sh?mac=\${MAC}" || {
  echo "cannot fetch ramos-start.sh from \${SERVER}"
  sleep infinity
}
exec /bin/bash /tmp/ramos.sh
EOF
chmod 0755 "${rootmnt}/usr/local/bin/rackauto-boot.sh"
cat > "${rootmnt}/autoinstall.yaml" << 'EOF'
version: 1
interactive-sections: []
early-commands:
  - /usr/local/bin/rackauto-boot.sh
EOF
mkdir -p "${rootmnt}/etc/cloud/cloud.cfg.d" "${rootmnt}/etc/systemd/system/multi-user.target.wants"
cat > "${rootmnt}/etc/cloud/cloud.cfg.d/99-rackauto.cfg" << 'EOF'
#cloud-config
autoinstall:
  version: 1
  interactive-sections: []
  early-commands:
    - /usr/local/bin/rackauto-boot.sh
EOF
cat > "${rootmnt}/etc/systemd/system/rackauto-agent.service" << 'EOF'
[Unit]
Description=Rack-auto RAMOS agent
Wants=network-online.target
After=network-online.target
[Service]
Type=simple
ExecStart=/usr/local/bin/rackauto-boot.sh
Restart=always
RestartSec=5
[Install]
WantedBy=multi-user.target
EOF
ln -sf /etc/systemd/system/rackauto-agent.service "${rootmnt}/etc/systemd/system/multi-user.target.wants/rackauto-agent.service"
`
}
