package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"wada-desktop-go/internal/protocol"
	"wada-desktop-go/internal/relay"
)

func TestIsUnauthorized(t *testing.T) {
	refused := &protocol.RPCError{Code: protocol.ErrCodeUnauthorized, Message: "invalid daemon credential or password"}
	if !IsUnauthorized(refused) || !IsUnauthorized(errors.Join(errors.New("dial direct: refused"), refused)) {
		t.Fatal("a daemon refusal is not unauthorized")
	}
	if IsUnauthorized(&protocol.RPCError{Code: protocol.ErrCodeInternal}) || IsUnauthorized(errors.New("connection refused")) {
		t.Fatal("other failures read as unauthorized")
	}

	// A relay that refuses the relay token.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()
	_, err := DialRelay(context.Background(), srv.URL, [32]byte{1}, Options{RelayAuthToken: "wrong"})
	if !errors.Is(err, relay.ErrUnauthorized) || !IsUnauthorized(err) {
		t.Fatalf("relay refusal = %v", err)
	}
}

func TestDialOfferDoesNotFallBackToPlaintext(t *testing.T) {
	for _, scheme := range []string{"http", "ws"} {
		t.Run(fmt.Sprint(scheme), func(t *testing.T) { checkDialOfferDoesNotFallBackToPlaintext(t, scheme) })
	}
}

func checkDialOfferDoesNotFallBackToPlaintext(t *testing.T, scheme string) {
	relayServer := httptest.NewServer(http.NotFoundHandler())
	defer relayServer.Close()
	var directRequests atomic.Int32
	directServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directRequests.Add(1)
		http.NotFound(w, r)
	}))
	defer directServer.Close()

	offer, err := relay.EncodeOffer(relay.Offer{
		RelayURL: relayServer.URL, DirectURL: scheme + strings.TrimPrefix(directServer.URL, "http"), ServerPubKey: relay.EncodeKey([32]byte{1}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DialOffer(t.Context(), offer, Options{Password: "test-password"}); err == nil ||
		!strings.Contains(err.Error(), "direct fallback requires wss://") {
		t.Fatalf("DialOffer error = %v", err)
	}
	if got := directRequests.Load(); got != 0 {
		t.Fatalf("plaintext endpoint received %d requests", got)
	}
}
