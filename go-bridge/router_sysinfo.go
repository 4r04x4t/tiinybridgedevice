package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// GET /router/info used to fork uname, uptime, free, df and ip. On the
// router every fork copies the 10 MB bridge process and re-reads busybox from
// compressed flash: about 0.7 s of kernel CPU per overview refresh. The
// fields below come from /proc, Statfs, Uname and the interface list instead,
// in the busybox text formats the WebUI parses.

// sysInfoSources are the kernel and library sources behind the fields. They
// are variables so a test can feed fake /proc content, a scripted Statfs and
// a scripted interface. /proc/meminfo keeps using procMeminfoPath.
type sysInfoSources struct {
	uptimePath, loadavgPath, mountsPath string
	uname                               func() (unameFields, error)
	statfs                              func(path string) (fsUsage, error)
	iface                               func(name string) (ifaceInfo, error)
	now                                 func() time.Time
}

type unameFields struct{ Sysname, Nodename, Release, Version, Machine string }

// fsUsage is a file system's size in bytes, like df sees it.
type fsUsage struct{ Total, Used, Avail uint64 }

type ifaceInfo struct {
	Index, MTU                                                int
	Name, MAC                                                 string
	Up, Running, Broadcast, Multicast, Loopback, PointToPoint bool
	Addrs                                                     []*net.IPNet
}

var sysInfo = sysInfoSources{
	uptimePath:  "/proc/uptime",
	loadavgPath: "/proc/loadavg",
	mountsPath:  "/proc/mounts",
	uname:       readUname,
	statfs:      statfsUsage,
	iface:       interfaceInfo,
	now:         time.Now,
}

// sysInfoField answers with the native reading, or runs the program the
// field used to come from when the reading is not available on this host.
func sysInfoField(read func() (string, error), fallback ...string) string {
	if text, err := read(); err == nil {
		return strings.TrimSpace(text)
	}
	return runCmdTrimmed(fallback[0], fallback[1:]...)
}

// unameLine is `uname -a` without the trailing operating system name.
func unameLine() (string, error) {
	u, err := sysInfo.uname()
	if err != nil {
		return "", err
	}
	return strings.Join([]string{u.Sysname, u.Nodename, u.Release, u.Version, u.Machine}, " "), nil
}

// uptimeLine formats like busybox uptime:
// ` 12:34:56 up 3 days,  3:05,  load average: 0.12, 0.08, 0.05`.
func uptimeLine() (string, error) {
	raw, err := os.ReadFile(sysInfo.uptimePath)
	if err != nil {
		return "", err
	}
	seconds, err := strconv.ParseFloat(strings.Fields(string(raw) + " 0")[0], 64)
	if err != nil || seconds < 0 || seconds > 1e12 {
		return "", fmt.Errorf("uptime: bad %q", strings.TrimSpace(string(raw)))
	}
	up := int64(seconds)
	days, hours, minutes := up/86400, up%86400/3600, up%3600/60
	var sb strings.Builder
	sb.WriteString(sysInfo.now().Format(" 15:04:05 up "))
	if days == 1 {
		sb.WriteString("1 day, ")
	} else if days > 1 {
		fmt.Fprintf(&sb, "%d days, ", days)
	}
	if hours > 0 {
		fmt.Fprintf(&sb, "%2d:%02d", hours, minutes)
	} else {
		fmt.Fprintf(&sb, "%d min", minutes)
	}
	load := strings.Fields(string(mustReadOr(sysInfo.loadavgPath, "0.00 0.00 0.00")) + " 0.00 0.00 0.00")
	fmt.Fprintf(&sb, ",  load average: %s, %s, %s", load[0], load[1], load[2])
	return sb.String(), nil
}

func mustReadOr(path, fallback string) []byte {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []byte(fallback)
	}
	return raw
}

// parseMeminfoKB reads the kB figures of /proc/meminfo. Lines that are not
// `Name: 123 kB` are skipped; the file has about fifty lines.
func parseMeminfoKB(raw []byte) map[string]uint64 {
	fields := make(map[string]uint64, 64)
	for _, ln := range strings.Split(string(raw), "\n") {
		parts := strings.Fields(ln)
		if len(parts) < 2 {
			continue
		}
		if kb, err := strconv.ParseUint(parts[1], 10, 64); err == nil {
			fields[strings.TrimSuffix(parts[0], ":")] = kb
		}
	}
	return fields
}

// freeMegabytes formats like busybox `free -m`: a header, a Mem: line with
// total, used, free, shared, buff/cache and available, and a Swap: line.
func freeMegabytes() (string, error) {
	raw, err := os.ReadFile(procMeminfoPath)
	if err != nil {
		return "", err
	}
	kb := parseMeminfoKB(raw)
	if kb["MemTotal"] == 0 {
		return "", fmt.Errorf("meminfo: no MemTotal in %s", procMeminfoPath)
	}
	cache := kb["Buffers"] + kb["Cached"] + kb["SReclaimable"]
	used := saturatingSub(kb["MemTotal"], kb["MemFree"]+cache)
	available, ok := kb["MemAvailable"]
	if !ok {
		available = kb["MemFree"]
	}
	mib := func(v uint64) uint64 { return v / 1024 }
	return fmt.Sprintf("       %12s %11s %11s %11s %11s %11s\n", "total", "used", "free", "shared", "buff/cache", "available") +
		fmt.Sprintf("Mem:   %12d %11d %11d %11d %11d %11d\n", mib(kb["MemTotal"]), mib(used), mib(kb["MemFree"]), mib(kb["Shmem"]), mib(cache), mib(available)) +
		fmt.Sprintf("Swap:  %12d %11d %11d", mib(kb["SwapTotal"]), mib(saturatingSub(kb["SwapTotal"], kb["SwapFree"])), mib(kb["SwapFree"])), nil
}

func saturatingSub(a, b uint64) uint64 {
	if b > a {
		return 0
	}
	return a - b
}

func statfsUsage(path string) (fsUsage, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return fsUsage{}, err
	}
	bs := uint64(st.Bsize)
	return fsUsage{
		Total: uint64(st.Blocks) * bs,
		Used:  saturatingSub(uint64(st.Blocks), uint64(st.Bfree)) * bs,
		Avail: uint64(st.Bavail) * bs,
	}, nil
}

// diskUsage formats like busybox `df -h PATH...`: a header and one row per
// path with the device from /proc/mounts, human sizes and Use%. A path that
// cannot be read gets df's error line instead of a row.
func diskUsage(paths ...string) (string, error) {
	devices := mountDevices(sysInfo.mountsPath)
	lines := []string{fmt.Sprintf("%-20s %9s %9s %9s %4s %s", "Filesystem", "Size", "Used", "Available", "Use%", "Mounted on")}
	for _, path := range paths {
		fs, err := sysInfo.statfs(path)
		if err != nil {
			lines = append(lines, fmt.Sprintf("df: %s: %v", path, err))
			continue
		}
		device := devices[path]
		if device == "" {
			device = "-"
		}
		lines = append(lines, fmt.Sprintf("%-20s %9s %9s %9s %3d%% %s", device,
			humanSize(fs.Total), humanSize(fs.Used), humanSize(fs.Avail), usePercent(fs), path))
	}
	return strings.Join(lines, "\n"), nil
}

// usePercent is df's Use%: used against used+available, rounded.
func usePercent(fs fsUsage) uint64 {
	total := fs.Used + fs.Avail
	if total == 0 {
		return 0
	}
	return (fs.Used*100 + total/2) / total
}

// humanSize is busybox's -h form: one decimal and a K, M, G or T suffix,
// bytes below 1 KiB as a plain number.
func humanSize(bytes uint64) string {
	unit, suffix := uint64(1), ""
	for _, next := range "KMGT" {
		if bytes < unit*1024 {
			break
		}
		unit, suffix = unit*1024, string(next)
	}
	if suffix == "" {
		return strconv.FormatUint(bytes, 10)
	}
	tenths := (bytes*10 + unit/2) / unit
	return fmt.Sprintf("%d.%d%s", tenths/10, tenths%10, suffix)
}

// mountDevices maps each mount point of /proc/mounts to its device. A later
// mount of the same point wins, as in df.
func mountDevices(path string) map[string]string {
	devices := map[string]string{}
	for _, ln := range strings.Split(string(mustReadOr(path, "")), "\n") {
		if parts := strings.Fields(ln); len(parts) >= 2 {
			devices[parts[1]] = parts[0]
		}
	}
	return devices
}

func interfaceInfo(name string) (ifaceInfo, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return ifaceInfo{}, err
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		return ifaceInfo{}, err
	}
	info := ifaceInfo{Index: ifc.Index, Name: ifc.Name, MTU: ifc.MTU, MAC: ifc.HardwareAddr.String(),
		Up: ifc.Flags&net.FlagUp != 0, Running: ifc.Flags&net.FlagRunning != 0,
		Broadcast: ifc.Flags&net.FlagBroadcast != 0, Multicast: ifc.Flags&net.FlagMulticast != 0,
		Loopback: ifc.Flags&net.FlagLoopback != 0, PointToPoint: ifc.Flags&net.FlagPointToPoint != 0}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok {
			info.Addrs = append(info.Addrs, ipNet)
		}
	}
	return info, nil
}

// interfaceAddrs formats like `ip addr show NAME`: the flag line with the
// state, the link line and one inet/inet6 line per address. A missing
// interface gets ip's message, as the old fork did.
func interfaceAddrs(name string) (string, error) {
	info, err := sysInfo.iface(name)
	if err != nil {
		return fmt.Sprintf("Device %q does not exist.", name), nil
	}
	state := "DOWN"
	if info.Up && info.Running {
		state = "UP"
	}
	lines := []string{fmt.Sprintf("%d: %s: <%s> mtu %d state %s", info.Index, info.Name, strings.Join(ifaceFlagNames(info), ","), info.MTU, state)}
	if info.MAC != "" {
		lines = append(lines, "    link/ether "+info.MAC+" brd ff:ff:ff:ff:ff:ff")
	}
	for _, addr := range info.Addrs {
		lines = append(lines, "    "+ipAddrLine(addr, info.Name))
	}
	return strings.Join(lines, "\n"), nil
}

// ifaceFlagNames lists the flags in the order ip prints them.
func ifaceFlagNames(info ifaceInfo) []string {
	var names []string
	for _, flag := range []struct {
		set  bool
		name string
	}{{info.Loopback, "LOOPBACK"}, {info.Broadcast, "BROADCAST"}, {info.PointToPoint, "POINTOPOINT"},
		{info.Multicast, "MULTICAST"}, {info.Up, "UP"}, {info.Running, "LOWER_UP"}} {
		if flag.set {
			names = append(names, flag.name)
		}
	}
	return names
}

func ipAddrLine(addr *net.IPNet, ifaceName string) string {
	ones, bits := addr.Mask.Size()
	if v4 := addr.IP.To4(); v4 != nil && bits == 32 {
		brd := make(net.IP, len(v4))
		for i := range v4 {
			brd[i] = v4[i] | ^addr.Mask[i]
		}
		scope := "global"
		if v4.IsLoopback() {
			scope = "host"
		}
		return fmt.Sprintf("inet %s/%d brd %s scope %s %s", v4, ones, brd, scope, ifaceName)
	}
	scope := "global"
	switch {
	case addr.IP.IsLoopback():
		scope = "host"
	case addr.IP.IsLinkLocalUnicast():
		scope = "link"
	}
	return fmt.Sprintf("inet6 %s/%d scope %s", addr.IP, ones, scope)
}
