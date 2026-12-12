package client

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"wada-desktop-go/internal/relay"
)

func TestHostsSaveLoadRemove(t *testing.T) {
	dir := t.TempDir()
	kp, err := relay.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	link, err := relay.OfferURL("https://app.wada.dev", relay.Offer{
		Version:      relay.OfferVersion,
		RelayURL:     "https://relay.wada.dev",
		ServerID:     "srv_home",
		ServerPubKey: relay.EncodeKey(kp.Public),
		Token:        "tok_home",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := SaveHost(dir, HostRecord{Name: "home", Offer: link}); err != nil {
		t.Fatal(err)
	}
	if err := SaveHost(dir, HostRecord{Name: "gpu", Endpoint: "100.64.0.4:6767", Credential: "tok_gpu"}); err != nil {
		t.Fatal(err)
	}

	list, err := LoadHosts(dir)
	if err != nil || len(list) != 2 {
		t.Fatalf("LoadHosts = %+v, err=%v", list, err)
	}
	if list[0].ServerID != "srv_home" || list[0].Credential != "tok_home" {
		t.Fatalf("unexpected decoded host[0]: %+v", list[0])
	}

	info, err := os.Stat(filepath.Join(dir, hostsFileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("hosts file perm = %v, err=%v", info.Mode().Perm(), err)
	}

	if err := RemoveHost(dir, "gpu"); err != nil {
		t.Fatal(err)
	}
	list, err = LoadHosts(dir)
	if err != nil || len(list) != 1 || list[0].Name != "home" {
		t.Fatalf("after remove LoadHosts = %+v, err=%v", list, err)
	}
}

func TestParseHostTarget(t *testing.T) {
	for target, want := range map[string][2]string{
		"my-mac.tailnet.ts.net":         {"", "my-mac.tailnet.ts.net:6767"},
		"100.64.0.4:7000":               {"", "100.64.0.4:7000"},
		"[fd7a::1]":                     {"", "[fd7a::1]:6767"},
		"ws://box:6767/ws":              {"", "ws://box:6767/ws"},
		"https://wada.example/#offer=x": {"https://wada.example/#offer=x", ""},
	} {
		offer, endpoint := ParseHostTarget(target)
		if offer != want[0] || endpoint != want[1] {
			t.Errorf("ParseHostTarget(%q) = %q, %q; want %q, %q", target, offer, endpoint, want[0], want[1])
		}
	}
}

func TestSSHHosts(t *testing.T) {
	if _, endpoint := ParseHostTarget("ssh://me@box:2222"); endpoint != "ssh://me@box:2222" {
		t.Fatalf("ssh target = %q", endpoint)
	}
	dir := t.TempDir()
	if err := SaveHost(dir, HostRecord{Name: "x", Endpoint: "box:6767", SSHCommand: "wadad --stdio-bridge"}); err == nil {
		t.Fatal("saved an ssh command for a WebSocket endpoint")
	}
	if err := SaveHost(dir, HostRecord{Name: "box", Endpoint: "ssh://box", SSHCommand: "~/bin/wadad --stdio-bridge"}); err != nil {
		t.Fatal(err)
	}
	list, _ := LoadHosts(dir)
	if len(list) != 1 || list[0].SSHCommand != "~/bin/wadad --stdio-bridge" {
		t.Fatalf("hosts = %+v", list)
	}
	if _, err := DialSSH(t.Context(), "ssh://", "", Options{}); err == nil {
		t.Fatal("dialed an ssh endpoint without a host")
	}
}

// aff565b, c6097f5: bare addresses get one default port, explicit ports survive.
func FuzzHostTarget(f *testing.F) {
	f.Add([]byte{127, 0, 0, 1}, uint16(6767))
	f.Add(make([]byte, 16), uint16(8080))
	f.Fuzz(func(t *testing.T, raw []byte, port uint16) {
		addr, ok := netip.AddrFromSlice(raw)
		if !ok {
			return
		}
		host := addr.String()
		explicit := net.JoinHostPort(host, strconv.Itoa(int(port)))
		for input, want := range map[string]string{host: net.JoinHostPort(host, DefaultPort), explicit: explicit} {
			offer, endpoint := ParseHostTarget(" " + input + "/ ")
			if offer != "" || endpoint != want {
				t.Fatalf("%q became %q, %q", input, offer, endpoint)
			}
		}
	})
}
