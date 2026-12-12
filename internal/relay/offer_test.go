package relay

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestKeypairPersistenceAndHash(t *testing.T) {
	dir := t.TempDir()
	kp1, err := LoadOrCreateKeypair(dir)
	if err != nil {
		t.Fatal(err)
	}
	kp2, err := LoadOrCreateKeypair(dir)
	if err != nil {
		t.Fatal(err)
	}
	if kp1 != kp2 {
		t.Fatal("LoadOrCreateKeypair generated different key on second load")
	}
	info, err := os.Stat(filepath.Join(dir, keypairFileName))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("keypair file mode = %o, want 0600", mode)
	}
	hash := ServerPubHash(kp1.Public)
	if !isValidServerHash(hash) {
		t.Fatalf("ServerPubHash = %q invalid", hash)
	}
}

func TestOfferEncodeDecodeURLVariants(t *testing.T) {
	kp, err := GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	want := Offer{
		Version:          OfferVersion,
		RelayURL:         "https://relay.wada.dev",
		DirectURL:        "http://100.64.0.9:6767",
		ServerID:         "srv_abc123",
		Hostname:         "mbp.local",
		ServerPubKey:     EncodeKey(kp.Public),
		Token:            "tok_secret",
		RequiresPassword: true,
	}

	link, err := OfferURL("https://app.wada.dev/", want)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link, "https://app.wada.dev/#offer=") {
		t.Fatalf("unexpected link %q", link)
	}

	enc := strings.TrimPrefix(link, "https://app.wada.dev/#offer=")
	for _, input := range []string{link, "#offer=" + enc, enc} {
		got, err := DecodeOffer(input)
		if err != nil {
			t.Fatalf("DecodeOffer(%q): %v", input, err)
		}
		if got != want {
			t.Fatalf("DecodeOffer mismatch:\n got: %+v\nwant: %+v", got, want)
		}
	}

	for _, bad := range []string{"", "not-base64!!!", "https://app.wada.dev/#other=1"} {
		if _, err := DecodeOffer(bad); err == nil {
			t.Fatalf("expected error decoding %q", bad)
		}
	}
}

func TestOfferDirectEndpointValidation(t *testing.T) {
	offer := Offer{Version: OfferVersion, ServerPubKey: EncodeKey([32]byte{1}), DirectURL: "ssh://workstation"}
	if _, err := EncodeOffer(offer); err == nil {
		t.Fatal("encoded an SSH pairing endpoint")
	}
	raw, err := json.Marshal(offer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeOffer(base64.RawURLEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("decoded an SSH pairing endpoint")
	}

	offer.DirectURL = "https://workstation.example/daemon/?route=local"
	got, err := offer.DirectWebSocketURL()
	if err != nil || got != "wss://workstation.example/daemon/ws?route=local" {
		t.Fatalf("TLS endpoint = %q, %v", got, err)
	}
}

// Direct endpoints keep the original query and gain exactly one RPC suffix.
func FuzzDirectOffer(f *testing.F) {
	f.Add(uint8(1), "nested path", "agent 🐺")
	f.Add(uint8(3), "ws", "x&y")
	f.Fuzz(func(t *testing.T, scheme uint8, path, token string) {
		if !utf8.ValidString(token) {
			return
		}
		base := []string{"http", "https", "ws", "wss"}[scheme%4]
		o := Offer{Version: OfferVersion, ServerID: "demo", ServerPubKey: EncodeKey([32]byte{1}), Token: token, DirectURL: base + "://example.test/" + url.PathEscape(path) + "?a=1"}
		link, err := OfferURL("https://example.test", o)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(link, "https://example.test/#offer=") {
			t.Fatal("offer outside fragment")
		}
		got, err := DecodeOffer(link)
		if err != nil || got != o {
			t.Fatalf("round trip failed %v", err)
		}
		first, err := got.DirectWebSocketURL()
		if err != nil {
			t.Fatal(err)
		}
		got.DirectURL = first
		second, err := got.DirectWebSocketURL()
		if err != nil || first != second {
			t.Fatalf("unstable URL %q -> %q", first, second)
		}
		u, err := url.Parse(first)
		if err != nil || !strings.HasSuffix(u.Path, "/ws") || u.RawQuery != "a=1" || u.Scheme != []string{"ws", "wss"}[scheme%2] {
			t.Fatalf("bad endpoint %q", first)
		}
	})
}
