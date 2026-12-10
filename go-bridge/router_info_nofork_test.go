package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fakeSysInfo points every source of GET /router/info at fixtures: fake
// /proc files in a temp dir, a scripted Statfs and a scripted interface.
func fakeSysInfo(t *testing.T, iface func(name string) (ifaceInfo, error)) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	meminfo := write("meminfo", strings.Join([]string{
		"MemTotal:         125440 kB", "MemFree:           32768 kB", "MemAvailable:      65536 kB",
		"Buffers:            4096 kB", "Cached:            40960 kB", "SwapCached:            0 kB",
		"Shmem:               512 kB", "SReclaimable:       2048 kB", "SwapTotal:             0 kB",
		"SwapFree:              0 kB", "",
	}, "\n"))
	prevMeminfo := procMeminfoPath
	procMeminfoPath = meminfo
	prev := sysInfo
	sysInfo = sysInfoSources{
		uptimePath:  write("uptime", "270305.12 240000.00\n"),
		loadavgPath: write("loadavg", "0.12 0.08 0.05 1/60 1234\n"),
		mountsPath: write("mounts", "/dev/root / squashfs ro,relatime 0 0\n"+
			"tmpfs /tmp tmpfs rw,nosuid,nodev,noatime 0 0\n"+
			"/dev/mtdblock5 /overlay jffs2 rw,noatime 0 0\n"),
		uname: func() (unameFields, error) {
			return unameFields{"Linux", "OpenWrt", "5.10.176", "#0 SMP Tue Apr 25 2023", "mips"}, nil
		},
		statfs: func(path string) (fsUsage, error) {
			switch path {
			case "/overlay":
				return fsUsage{Total: 4521984, Used: 434176, Avail: 4087808}, nil
			case "/tmp":
				return fsUsage{Total: 12688384, Used: 319488, Avail: 12368896}, nil
			}
			return fsUsage{}, errors.New("no such file or directory")
		},
		iface: iface,
		now:   func() time.Time { return time.Date(2026, 12, 10, 12, 34, 56, 0, time.UTC) },
	}
	t.Cleanup(func() { sysInfo = prev; procMeminfoPath = prevMeminfo })
}

func fakeUSB0(name string) (ifaceInfo, error) {
	if name != "usb0" {
		return ifaceInfo{}, errors.New("no such network interface")
	}
	_, v4, _ := net.ParseCIDR("192.168.9.2/24")
	v4.IP = net.ParseIP("192.168.9.2").To4()
	_, v6, _ := net.ParseCIDR("fe80::1/64")
	v6.IP = net.ParseIP("fe80::1")
	return ifaceInfo{Index: 5, Name: "usb0", MTU: 1500, Up: true, Running: true, Broadcast: true, Multicast: true,
		MAC: "00:11:22:33:44:55", Addrs: []*net.IPNet{v4, v6}}, nil
}

func routerInfoFields(t *testing.T) map[string]any {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{})
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, lanTestRequest(http.MethodGet, "/router/info", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /router/info: status = %d: %s", rec.Code, rec.Body.String())
	}
	var fields map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &fields); err != nil {
		t.Fatalf("GET /router/info: not JSON: %v", err)
	}
	return fields
}

func wantText(t *testing.T, fields map[string]any, key string, patterns ...string) {
	t.Helper()
	text, _ := fields[key].(string)
	for _, pattern := range patterns {
		if !regexp.MustCompile(pattern).MatchString(text) {
			t.Errorf("%s does not match %q:\n%s", key, pattern, text)
		}
	}
}

// GET /router/info is called on every WebUI overview refresh. On the router
// each forked program costs about 0.14 s of kernel CPU (the 10 MB process is
// forked and busybox is re-read from compressed flash), so the fields come
// from /proc, Statfs, Uname and the interface list, in the text formats the
// WebUI parses (busybox free -m, df -h, uptime, uname -a, ip addr show).
func TestRouterInfoForksNoProgram(t *testing.T) {
	fakeSysInfo(t, fakeUSB0)
	execs := stubRouterExec(t, nil)
	commands := captureSystemCommands(t)

	fields := routerInfoFields(t)

	if lines := execs.lines(); len(lines) != 0 {
		t.Errorf("GET /router/info forked programs through routerExec: %q", lines)
	}
	if calls := commands.Calls(); len(calls) != 0 {
		t.Errorf("GET /router/info forked programs through systemCommand: %q", calls)
	}
	wantText(t, fields, "uname", `^Linux OpenWrt 5\.10\.176 #0 SMP Tue Apr 25 2023 mips$`)
	wantText(t, fields, "uptime", `^12:34:56 up 3 days,  3:05,  load average: 0\.12, 0\.08, 0\.05$`)
	wantText(t, fields, "memory",
		`(?m)^\s*total\s+used\s+free\s+shared\s+buff/cache\s+available$`,
		`(?m)^Mem:\s+122\s+44\s+32\s+0\s+46\s+64$`,
		`(?m)^Swap:\s+0\s+0\s+0$`)
	wantText(t, fields, "storage",
		`(?m)^Filesystem\s+Size\s+Used\s+Available\s+Use%\s+Mounted on$`,
		`(?m)^/dev/mtdblock5\s+4\.3M\s+424\.0K\s+3\.9M\s+10% /overlay$`,
		`(?m)^tmpfs\s+12\.1M\s+312\.0K\s+11\.8M\s+3% /tmp$`)
	wantText(t, fields, "usb0",
		`(?m)^5: usb0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 state UP$`,
		`(?m)^    link/ether 00:11:22:33:44:55 brd ff:ff:ff:ff:ff:ff$`,
		`(?m)^    inet 192\.168\.9\.2/24 brd 192\.168\.9\.255 scope global usb0$`,
		`(?m)^    inet6 fe80::1/64 scope link$`)
	for _, key := range []string{"openwrt", "has_firstboot", "has_sysupgrade", "has_mtd"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("reply lost the %s field", key)
		}
	}
}

// The WebUI's memory meter parses the Mem: line like the output of free -m.
func TestRouterInfoMemoryLineParsesLikeFreeM(t *testing.T) {
	fakeSysInfo(t, fakeUSB0)
	stubRouterExec(t, nil)
	fields := routerInfoFields(t)
	match := regexp.MustCompile(`Mem:\s+(\d+)\s+(\d+)\s+(\d+)`).FindStringSubmatch(fields["memory"].(string))
	if match == nil || match[1] != "122" || match[2] != "44" || match[3] != "32" {
		t.Fatalf("WebUI regexp on memory: %q", match)
	}
}

// A missing interface reads like the message of ip, and an unreadable uname
// falls back to the one program the reply still needs.
func TestRouterInfoFallbacks(t *testing.T) {
	fakeSysInfo(t, func(string) (ifaceInfo, error) { return ifaceInfo{}, errors.New("no such network interface") })
	sysInfo.uname = func() (unameFields, error) { return unameFields{}, errors.New("not supported") }
	execs := stubRouterExec(t, func(line string) ([]byte, error) {
		if line == "uname -a" {
			return []byte("Linux fallback 1.0 #1 mips\n"), nil
		}
		return nil, errors.New("unexpected program: " + line)
	})

	fields := routerInfoFields(t)

	wantText(t, fields, "usb0", `^Device "usb0" does not exist\.$`)
	wantText(t, fields, "uname", `^Linux fallback 1\.0 #1 mips$`)
	if lines := execs.lines(); len(lines) != 1 {
		t.Errorf("only uname -a may fall back to a program, got %q", lines)
	}
}
